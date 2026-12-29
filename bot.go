package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

const (
	commandStart  = "start"
	commandHelp   = "help"
	commandPing   = "ping"
	commandStatus = "status"

	// telegramClientGrace keeps the HTTP timeout above the long-poll window so
	// GetUpdates is not cancelled before Telegram replies.
	telegramClientGrace = 20 * time.Second
	statusPingTimeout   = 5 * time.Second
)

const welcomeText = `<b>Welcome to Digital Products Marketplace</b>

A Telegram storefront for digital products: browse the catalogue, pay, and get instant access to your files.

The catalogue is being prepared. In the meantime:
/help — see what the bot can do today
/status — check that everything is running`

const helpText = `<b>Available commands</b>

/start — open the marketplace
/help — show this message
/ping — check that the bot is responsive
/status — bot uptime and database health

Product browsing, checkout and instant delivery are coming soon.`

const fallbackText = `I only understand commands right now. Send /help to see the list.`

const unknownCommandText = `Unknown command. Send /help to see what I can do.`

// telegramClient is the slice of tgbotapi.BotAPI the bot depends on. Keeping
// it narrow lets the handlers be tested without network access.
type telegramClient interface {
	GetMe() (tgbotapi.User, error)
	Send(c tgbotapi.Chattable) (tgbotapi.Message, error)
	Request(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error)
	GetUpdatesChan(config tgbotapi.UpdateConfig) tgbotapi.UpdatesChannel
	StopReceivingUpdates()
}

// Bot routes Telegram updates to command handlers.
type Bot struct {
	api       telegramClient
	cfg       *Config
	log       *slog.Logger
	db        *Database
	startedAt time.Time
}

// NewBot authenticates against Telegram and returns a ready bot. Authentication
// is a real API call, so an invalid token fails here rather than at runtime.
func NewBot(cfg *Config, logger *slog.Logger, db *Database) (*Bot, error) {
	client := &http.Client{Timeout: cfg.PollTimeout + telegramClientGrace}

	api, err := tgbotapi.NewBotAPIWithClient(cfg.BotToken, tgbotapi.APIEndpoint, client)
	if err != nil {
		return nil, fmt.Errorf("authenticate with telegram: %w", redactSecret(err, cfg.BotToken))
	}

	return newBot(api, cfg, logger, db), nil
}

func newBot(api telegramClient, cfg *Config, logger *slog.Logger, db *Database) *Bot {
	return &Bot{
		api:       api,
		cfg:       cfg,
		log:       logger,
		db:        db,
		startedAt: time.Now(),
	}
}

// Run polls Telegram for updates until ctx is cancelled or the update stream
// closes. It returns nil on a clean shutdown.
func (b *Bot) Run(ctx context.Context) error {
	me, err := b.api.GetMe()
	if err != nil {
		return fmt.Errorf("fetch bot identity: %w", b.sanitize(err))
	}
	b.log.Info("telegram account authenticated", "username", me.UserName, "bot_id", me.ID)

	b.registerCommands()

	updateConfig := tgbotapi.NewUpdate(0)
	updateConfig.Timeout = int(b.cfg.PollTimeout.Seconds())
	updateConfig.AllowedUpdates = []string{"message", "callback_query"}

	updates := b.api.GetUpdatesChan(updateConfig)
	b.log.Info("long polling started", "poll_timeout", b.cfg.PollTimeout.String())

	for {
		select {
		case <-ctx.Done():
			b.api.StopReceivingUpdates()
			b.log.Info("long polling stopped")
			return nil
		case update, ok := <-updates:
			if !ok {
				b.log.Info("update stream closed")
				return nil
			}
			b.handleUpdate(ctx, update)
		}
	}
}

// registerCommands publishes the command list shown in Telegram's menu. A
// failure here is cosmetic, so it must not stop the bot.
func (b *Bot) registerCommands() {
	commands := []tgbotapi.BotCommand{
		{Command: commandStart, Description: "Open the marketplace"},
		{Command: commandHelp, Description: "List available commands"},
		{Command: commandPing, Description: "Check that the bot is responsive"},
		{Command: commandStatus, Description: "Show bot and database status"},
	}

	if _, err := b.api.Request(tgbotapi.NewSetMyCommands(commands...)); err != nil {
		b.log.Warn("could not register bot commands", "error", b.sanitize(err))
	}
}

func (b *Bot) handleUpdate(ctx context.Context, update tgbotapi.Update) {
	defer func() {
		if recovered := recover(); recovered != nil {
			b.log.Error("recovered from panic while handling update",
				"update_id", update.UpdateID,
				"panic", fmt.Sprint(recovered),
			)
		}
	}()

	switch {
	case update.CallbackQuery != nil:
		b.handleCallback(ctx, update.CallbackQuery)
	case update.Message != nil:
		b.handleMessage(ctx, update.Message)
	default:
		b.log.Debug("ignoring unsupported update type", "update_id", update.UpdateID)
	}
}

func (b *Bot) handleMessage(ctx context.Context, message *tgbotapi.Message) {
	if message.Chat == nil {
		b.log.Debug("ignoring message without a chat")
		return
	}

	if message.From != nil && message.From.IsBot {
		b.log.Debug("ignoring message from another bot", "chat_id", message.Chat.ID)
		return
	}

	if command := commandFrom(message); command != "" {
		b.handleCommand(ctx, message, command)
		return
	}

	if message.Chat.IsPrivate() && message.Text != "" {
		b.send(ctx, message.Chat.ID, fallbackText)
		return
	}

	b.log.Debug("ignoring message", "chat_id", message.Chat.ID)
}

func (b *Bot) handleCommand(ctx context.Context, message *tgbotapi.Message, command string) {
	switch command {
	case commandStart:
		b.send(ctx, message.Chat.ID, welcomeText)
	case commandHelp:
		b.send(ctx, message.Chat.ID, helpText)
	case commandPing:
		b.send(ctx, message.Chat.ID, fmt.Sprintf("Pong. Uptime: %s", formatUptime(time.Since(b.startedAt))))
	case commandStatus:
		b.handleStatus(ctx, message.Chat.ID)
	default:
		b.send(ctx, message.Chat.ID, unknownCommandText)
	}
}

// handleStatus reports process uptime and database health. The database check
// is bounded so a slow cluster cannot stall the polling loop.
func (b *Bot) handleStatus(ctx context.Context, chatID int64) {
	pingCtx, cancel := context.WithTimeout(ctx, statusPingTimeout)
	defer cancel()

	database := "unavailable"
	if err := b.db.Ping(pingCtx); err != nil {
		b.log.Warn("mongodb health check failed", "error", b.sanitize(err))
	} else {
		database = "connected"
	}

	text := fmt.Sprintf("<b>Status</b>\n\nUptime: <code>%s</code>\nDatabase: <code>%s</code>",
		formatUptime(time.Since(b.startedAt)), database)
	b.send(ctx, chatID, text)
}

// handleCallback acknowledges inline-button presses. Phase 1 ships no buttons,
// but unanswered callbacks leave a spinner in the client, so they are cleared.
func (b *Bot) handleCallback(ctx context.Context, query *tgbotapi.CallbackQuery) {
	if ctx.Err() != nil {
		return
	}

	if _, err := b.api.Request(tgbotapi.NewCallback(query.ID, "")); err != nil {
		b.log.Warn("failed to acknowledge callback query", "error", b.sanitize(err))
	}
}

func (b *Bot) send(ctx context.Context, chatID int64, text string) {
	if ctx.Err() != nil {
		return
	}

	message := tgbotapi.NewMessage(chatID, text)
	message.ParseMode = tgbotapi.ModeHTML
	message.DisableWebPagePreview = true

	if _, err := b.api.Send(message); err != nil {
		b.log.Error("failed to send message", "chat_id", chatID, "error", b.sanitize(err))
	}
}

// commandFrom extracts a command name from message text. Telegram always sends
// a bot_command entity, but parsing the text keeps the router working for
// synthetic updates (tests, replays) that omit entities.
func commandFrom(message *tgbotapi.Message) string {
	if message.Text == "" || !strings.HasPrefix(message.Text, "/") {
		return ""
	}

	command := strings.TrimPrefix(message.Text, "/")
	if index := strings.IndexAny(command, "@ "); index >= 0 {
		command = command[:index]
	}

	return strings.ToLower(command)
}

// sanitize removes the bot token from errors before they reach the logs.
func (b *Bot) sanitize(err error) error {
	return redactSecret(err, b.cfg.BotToken)
}

func formatUptime(uptime time.Duration) string {
	return uptime.Round(time.Second).String()
}
