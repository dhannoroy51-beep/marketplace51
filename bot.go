package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

const (
	commandStart   = "start"
	commandHelp    = "help"
	commandPing    = "ping"
	commandStatus  = "status"
	commandProfile = "profile"
	commandBlock   = "block"
	commandUnblock = "unblock"
	commandCancel  = "cancel"
	commandSkip    = "skip"

	commandProducts   = "products"
	commandCategories = "categories"
	commandSearch     = "search"
	commandProduct    = "product"

	commandAddCategory     = "addcategory"
	commandEditCategory    = "editcategory"
	commandDeleteCategory  = "deletecategory"
	commandCategoriesAdmin = "categoriesadmin"
	commandAddProduct      = "addproduct"
	commandEditProduct     = "editproduct"
	commandDeleteProduct   = "deleteproduct"
	commandProductsAdmin   = "productsadmin"

	// telegramClientGrace keeps the HTTP timeout above the long-poll window so
	// GetUpdates is not cancelled before Telegram replies.
	telegramClientGrace = 20 * time.Second
	statusPingTimeout   = 5 * time.Second
)

const welcomeText = `<b>Welcome to Digital Products Marketplace</b>

A Telegram storefront for digital products: browse the catalogue, pay, and get instant access to your files.

Browse now:
/products — every product on sale
/categories — shop by category
/search — find a product by keyword

/help — see every command
/status — check that everything is running`

const helpText = `<b>Available commands</b>

/start — open the marketplace
/products — browse every product
/categories — browse by category
/search — find a product by keyword
/profile — your account details
/help — show this message
/ping — check that the bot is responsive
/status — bot uptime and database health

Checkout and instant delivery are coming soon.`

const fallbackText = `I only understand commands right now. Send /help to see the list.`

const unknownCommandText = `Unknown command. Send /help to see what I can do.`

const blockedText = `<b>Account blocked</b>

Your account is blocked, so marketplace features are unavailable.

If you think this is a mistake, contact the marketplace administrator.`

const registrationErrorText = `I could not load your account just now. Please try again in a moment.`

const adminOnlyText = `That command is restricted to marketplace administrators.`

const blockUsageText = `Usage: <code>/block &lt;telegram_id&gt;</code> or <code>/unblock &lt;telegram_id&gt;</code>`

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
	api        telegramClient
	cfg        *Config
	log        *slog.Logger
	db         *Database
	users      UserStore
	categories CategoryStore
	products   ProductStore
	startedAt  time.Time

	// stateMu guards the per-user wizard sessions and last searches, because
	// updates from different chats are handled concurrently.
	stateMu  sync.Mutex
	sessions map[int64]*adminSession
	searches map[int64]searchState
}

// NewBot authenticates against Telegram and returns a ready bot. Authentication
// is a real API call, so an invalid token fails here rather than at runtime.
func NewBot(cfg *Config, logger *slog.Logger, db *Database, users UserStore, categories CategoryStore, products ProductStore) (*Bot, error) {
	client := &http.Client{Timeout: cfg.PollTimeout + telegramClientGrace}

	api, err := tgbotapi.NewBotAPIWithClient(cfg.BotToken, tgbotapi.APIEndpoint, client)
	if err != nil {
		return nil, fmt.Errorf("authenticate with telegram: %w", redactSecret(err, cfg.BotToken))
	}

	return newBot(api, cfg, logger, db, users, categories, products), nil
}

func newBot(api telegramClient, cfg *Config, logger *slog.Logger, db *Database, users UserStore, categories CategoryStore, products ProductStore) *Bot {
	return &Bot{
		api:        api,
		cfg:        cfg,
		log:        logger,
		db:         db,
		users:      users,
		categories: categories,
		products:   products,
		startedAt:  time.Now(),
		sessions:   make(map[int64]*adminSession),
		searches:   make(map[int64]searchState),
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
		{Command: commandProducts, Description: "Browse every product"},
		{Command: commandCategories, Description: "Browse by category"},
		{Command: commandSearch, Description: "Search products"},
		{Command: commandProfile, Description: "Show your account details"},
		{Command: commandHelp, Description: "List available commands"},
		{Command: commandPing, Description: "Check that the bot is responsive"},
		{Command: commandStatus, Description: "Show bot and database status"},
	}

	if _, err := b.api.Request(tgbotapi.NewSetMyCommands(commands...)); err != nil {
		b.log.Warn("could not register bot commands", "error", b.sanitize(err))
	}

	// Admin commands are registered only in the admin's private chat, so they
	// never appear in the menu of ordinary users.
	if b.cfg.AdminTelegramID == 0 {
		return
	}

	adminCommands := []tgbotapi.BotCommand{
		{Command: commandAddCategory, Description: "Create a category"},
		{Command: commandEditCategory, Description: "Edit a category"},
		{Command: commandDeleteCategory, Description: "Delete a category"},
		{Command: commandCategoriesAdmin, Description: "Manage categories"},
		{Command: commandAddProduct, Description: "Create a product"},
		{Command: commandEditProduct, Description: "Edit a product"},
		{Command: commandDeleteProduct, Description: "Delete a product"},
		{Command: commandProductsAdmin, Description: "Manage products"},
	}

	scope := tgbotapi.NewBotCommandScopeChat(b.cfg.AdminTelegramID)
	if _, err := b.api.Request(tgbotapi.NewSetMyCommandsWithScope(scope, adminCommands...)); err != nil {
		b.log.Warn("could not register admin commands", "error", b.sanitize(err))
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

	if message.From == nil {
		b.log.Debug("ignoring message without a sender", "chat_id", message.Chat.ID)
		return
	}

	if message.From.IsBot {
		b.log.Debug("ignoring message from another bot", "chat_id", message.Chat.ID)
		return
	}

	// Every interaction refreshes the account: /start registers new users, and
	// returning users have their profile fields and activity timestamp updated.
	user, err := b.registerUser(ctx, message.From)
	if err != nil {
		b.log.Error("could not register user", "telegram_id", message.From.ID, "error", b.sanitize(err))
		b.send(ctx, message.Chat.ID, registrationErrorText)
		return
	}

	if user.IsBlocked() && !b.isAdmin(user.TelegramID) {
		b.log.Info("blocked user denied access", "telegram_id", user.TelegramID)
		b.send(ctx, message.Chat.ID, blockedText)
		return
	}

	command := commandFrom(message)

	// An open wizard claims the next message before the router sees it, so
	// optional steps can be skipped with /skip.
	if message.Chat.IsPrivate() && message.Text != "" && b.handlePendingInput(ctx, message, user) {
		return
	}

	switch {
	case command != "":
		b.handleCommand(ctx, message, command, user)
	case message.Chat.IsPrivate() && message.Text != "":
		b.send(ctx, message.Chat.ID, fallbackText)
	default:
		b.log.Debug("ignoring message", "chat_id", message.Chat.ID)
	}
}

func (b *Bot) handleCommand(ctx context.Context, message *tgbotapi.Message, command string, user User) {
	chatID := message.Chat.ID
	args := commandArguments(message)

	switch command {
	case commandStart:
		b.send(ctx, chatID, welcomeText)
	case commandHelp:
		b.send(ctx, chatID, helpText)
	case commandPing:
		b.send(ctx, chatID, fmt.Sprintf("Pong. Uptime: %s", formatUptime(time.Since(b.startedAt))))
	case commandStatus:
		b.handleStatus(ctx, chatID)
	case commandProfile:
		b.handleProfile(ctx, chatID, user)
	case commandCancel:
		b.handleCancelCommand(ctx, chatID, user.TelegramID)

	case commandProducts:
		b.handleProductsCommand(ctx, chatID, args)
	case commandCategories:
		b.handleCategoriesCommand(ctx, chatID, args)
	case commandSearch:
		b.handleSearchCommand(ctx, chatID, user.TelegramID, args)
	case commandProduct:
		b.handleProductCommand(ctx, chatID, args)

	case commandAddCategory:
		b.handleAddCategoryCommand(ctx, chatID, user.TelegramID)
	case commandEditCategory:
		b.handleEditCategoryCommand(ctx, chatID, user.TelegramID, args)
	case commandDeleteCategory:
		b.handleDeleteCategoryCommand(ctx, chatID, user.TelegramID, args)
	case commandCategoriesAdmin:
		b.handleCategoriesAdminCommand(ctx, chatID, user.TelegramID, args)
	case commandAddProduct:
		b.handleAddProductCommand(ctx, chatID, user.TelegramID)
	case commandEditProduct:
		b.handleEditProductCommand(ctx, chatID, user.TelegramID, args)
	case commandDeleteProduct:
		b.handleDeleteProductCommand(ctx, chatID, user.TelegramID, args)
	case commandProductsAdmin:
		b.handleProductsAdminCommand(ctx, chatID, user.TelegramID, args)

	case commandBlock:
		b.handleStatusChange(ctx, message, UserStatusBlocked)
	case commandUnblock:
		b.handleStatusChange(ctx, message, UserStatusActive)
	default:
		b.send(ctx, chatID, unknownCommandText)
	}
}

// registerUser creates or refreshes the account behind an update.
func (b *Bot) registerUser(ctx context.Context, from *tgbotapi.User) (User, error) {
	opCtx, cancel := context.WithTimeout(ctx, userOperationTimeout)
	defer cancel()

	user, created, err := b.users.Register(opCtx, ProfileFromTelegram(from))
	if err != nil {
		return User{}, err
	}

	if created {
		b.log.Info("registered new user", "telegram_id", user.TelegramID)
	}

	return user, nil
}

// handleProfile renders the account details. Names are escaped because they
// come from the Telegram profile and are rendered as HTML.
func (b *Bot) handleProfile(ctx context.Context, chatID int64, user User) {
	text := fmt.Sprintf(`<b>Your profile</b>

<b>Telegram ID:</b> <code>%d</code>
<b>Username:</b> %s
<b>Name:</b> %s
<b>Status:</b> %s
<b>Registered:</b> %s`,
		user.TelegramID,
		html.EscapeString(user.UsernameLabel()),
		html.EscapeString(user.DisplayName()),
		user.Status.Label(),
		formatRegistrationDate(user.RegisteredAt),
	)

	b.send(ctx, chatID, text)
}

// handleStatusChange implements the administrator-only /block and /unblock
// commands.
func (b *Bot) handleStatusChange(ctx context.Context, message *tgbotapi.Message, status UserStatus) {
	if !b.isAdmin(message.From.ID) {
		b.send(ctx, message.Chat.ID, adminOnlyText)
		return
	}

	target, err := parseTelegramID(commandArguments(message))
	if err != nil {
		b.send(ctx, message.Chat.ID, blockUsageText)
		return
	}

	opCtx, cancel := context.WithTimeout(ctx, userOperationTimeout)
	defer cancel()

	user, err := b.users.SetStatus(opCtx, target, status)
	if errors.Is(err, ErrUserNotFound) {
		b.send(ctx, message.Chat.ID, fmt.Sprintf("No account found for <code>%d</code>.", target))
		return
	}
	if err != nil {
		b.log.Error("could not change user status",
			"telegram_id", target,
			"status", string(status),
			"error", b.sanitize(err),
		)
		b.send(ctx, message.Chat.ID, registrationErrorText)
		return
	}

	b.log.Info("user status changed", "telegram_id", user.TelegramID, "status", string(user.Status))
	b.send(ctx, message.Chat.ID,
		fmt.Sprintf("Account <code>%d</code> is now <b>%s</b>.", user.TelegramID, user.Status.Label()))
}

// isAdmin reports whether the Telegram ID owns the admin commands.
func (b *Bot) isAdmin(telegramID int64) bool {
	return b.cfg.AdminTelegramID != 0 && telegramID == b.cfg.AdminTelegramID
}

// parseTelegramID reads the single argument of /block and /unblock.
func parseTelegramID(raw string) (int64, error) {
	fields := strings.Fields(raw)
	if len(fields) != 1 {
		return 0, ErrInvalidTelegramID
	}

	id, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || id <= 0 {
		return 0, ErrInvalidTelegramID
	}

	return id, nil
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

// handleCallback acknowledges inline-button presses, registers the shopper and
// routes the button to the catalogue or admin handlers.
func (b *Bot) handleCallback(ctx context.Context, query *tgbotapi.CallbackQuery) {
	if ctx.Err() != nil {
		return
	}

	if query.From == nil {
		b.answerCallback(query, "")
		return
	}

	user, err := b.registerUser(ctx, query.From)
	if err != nil {
		b.log.Error("could not register user for callback", "telegram_id", query.From.ID, "error", b.sanitize(err))
		b.answerCallback(query, "Please try again in a moment.")
		return
	}

	if user.IsBlocked() && !b.isAdmin(user.TelegramID) {
		b.answerCallback(query, "Your account is blocked.")
		return
	}

	data := query.Data
	if strings.HasPrefix(data, adminCallbackPrefix) {
		if !b.isAdmin(user.TelegramID) {
			b.log.Warn("non-admin pressed an admin button", "telegram_id", user.TelegramID)
			b.answerCallback(query, "Admins only.")
			return
		}

		b.answerCallback(query, "")
		b.handleAdminCallback(ctx, query, user, strings.TrimPrefix(data, adminCallbackPrefix))
		return
	}

	b.answerCallback(query, "")
	b.handleCatalogCallback(ctx, query, data)
}

// answerCallback clears the spinner on a pressed button, optionally showing a
// short notice to the user.
func (b *Bot) answerCallback(query *tgbotapi.CallbackQuery, text string) {
	if query == nil {
		return
	}

	if _, err := b.api.Request(tgbotapi.NewCallback(query.ID, text)); err != nil {
		b.log.Warn("failed to acknowledge callback query", "error", b.sanitize(err))
	}
}

func (b *Bot) send(ctx context.Context, chatID int64, text string) {
	b.sendKeyboard(ctx, chatID, text, nil)
}

// sendKeyboard sends an HTML message with an optional inline keyboard.
func (b *Bot) sendKeyboard(ctx context.Context, chatID int64, text string, keyboard *tgbotapi.InlineKeyboardMarkup) {
	if ctx.Err() != nil {
		return
	}

	message := tgbotapi.NewMessage(chatID, text)
	message.ParseMode = tgbotapi.ModeHTML
	message.DisableWebPagePreview = true
	if keyboard != nil && len(keyboard.InlineKeyboard) > 0 {
		message.ReplyMarkup = keyboard
	}

	if _, err := b.api.Send(message); err != nil {
		b.log.Error("failed to send message", "chat_id", chatID, "error", b.sanitize(err))
	}
}

// respond edits the message a button belongs to, falling back to a new message
// when the edit is rejected (for example when the content is unchanged).
func (b *Bot) respond(ctx context.Context, query *tgbotapi.CallbackQuery, text string, keyboard *tgbotapi.InlineKeyboardMarkup) {
	if ctx.Err() != nil || query == nil {
		return
	}

	chatID := callbackChatID(query)
	if query.Message != nil && query.Message.MessageID != 0 && chatID != 0 {
		edit := tgbotapi.NewEditMessageText(chatID, query.Message.MessageID, text)
		edit.ParseMode = tgbotapi.ModeHTML
		edit.DisableWebPagePreview = true
		if keyboard != nil && len(keyboard.InlineKeyboard) > 0 {
			edit.ReplyMarkup = keyboard
		}

		if _, err := b.api.Request(edit); err == nil {
			return
		}
	}

	if chatID == 0 {
		return
	}

	b.sendKeyboard(ctx, chatID, text, keyboard)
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

// commandArguments returns everything after the command token. Like
// commandFrom it parses the text, so commands still work for updates that
// omit bot_command entities.
func commandArguments(message *tgbotapi.Message) string {
	fields := strings.SplitN(strings.TrimSpace(message.Text), " ", 2)
	if len(fields) < 2 {
		return ""
	}

	return strings.TrimSpace(fields[1])
}

// sanitize removes the bot token from errors before they reach the logs.
func (b *Bot) sanitize(err error) error {
	return redactSecret(err, b.cfg.BotToken)
}

func formatUptime(uptime time.Duration) string {
	return uptime.Round(time.Second).String()
}
