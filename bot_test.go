package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// fakeTelegram records outbound calls so handlers can be tested without
// reaching api.telegram.org.
type fakeTelegram struct {
	mu           sync.Mutex
	me           tgbotapi.User
	meErr        error
	sendErr      error
	sendPanic    bool
	requestErr   error
	sent         []tgbotapi.MessageConfig
	requestTypes []string
	updates      chan tgbotapi.Update
	stopped      bool
	stopOnce     sync.Once
}

func newFakeTelegram() *fakeTelegram {
	return &fakeTelegram{
		me:      tgbotapi.User{ID: 42, UserName: "marketplace_bot"},
		updates: make(chan tgbotapi.Update, 4),
	}
}

func (f *fakeTelegram) GetMe() (tgbotapi.User, error) {
	return f.me, f.meErr
}

func (f *fakeTelegram) Send(c tgbotapi.Chattable) (tgbotapi.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.sendPanic {
		panic("fake telegram: send exploded")
	}

	if f.sendErr != nil {
		return tgbotapi.Message{}, f.sendErr
	}

	message, ok := c.(tgbotapi.MessageConfig)
	if !ok {
		return tgbotapi.Message{}, errors.New("fake: unexpected chattable for Send")
	}

	f.sent = append(f.sent, message)
	return tgbotapi.Message{Text: message.Text}, nil
}

func (f *fakeTelegram) Request(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.requestTypes = append(f.requestTypes, typeName(c))
	if f.requestErr != nil {
		return nil, f.requestErr
	}

	return &tgbotapi.APIResponse{Ok: true}, nil
}

func (f *fakeTelegram) GetUpdatesChan(tgbotapi.UpdateConfig) tgbotapi.UpdatesChannel {
	return f.updates
}

func (f *fakeTelegram) StopReceivingUpdates() {
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()

	f.stopOnce.Do(func() { close(f.updates) })
}

func (f *fakeTelegram) sentMessages() []tgbotapi.MessageConfig {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]tgbotapi.MessageConfig(nil), f.sent...)
}

func (f *fakeTelegram) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.requestTypes...)
}

func (f *fakeTelegram) wasStopped() bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.stopped
}

func typeName(c tgbotapi.Chattable) string {
	switch c.(type) {
	case tgbotapi.SetMyCommandsConfig:
		return "SetMyCommands"
	case tgbotapi.CallbackConfig:
		return "Callback"
	case tgbotapi.MessageConfig:
		return "Message"
	default:
		return "Other"
	}
}

func newTestBot(api telegramClient, db *Database) *Bot {
	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	cfg := &Config{
		BotToken:        testBotToken,
		MongoURI:        testMongoURI,
		MongoDatabase:   "test",
		PollTimeout:     time.Second,
		ShutdownTimeout: time.Second,
	}

	return newBot(api, cfg, logger, db)
}

func commandUpdate(command string) tgbotapi.Update {
	return tgbotapi.Update{
		UpdateID: 1,
		Message: &tgbotapi.Message{
			MessageID: 10,
			From:      &tgbotapi.User{ID: 7, FirstName: "Jamie"},
			Chat:      &tgbotapi.Chat{ID: 7, Type: "private"},
			Text:      command,
		},
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}

	t.Fatal("condition was not met within the timeout")
}

func TestBotCommandsReply(t *testing.T) {
	tests := []struct {
		command string
		want    string
	}{
		{"/start", "Welcome"},
		{"/help", "Available commands"},
		{"/ping", "Uptime"},
		{"/status", "Database"},
		{"/unknown", "Unknown command"},
	}

	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			api := newFakeTelegram()
			bot := newTestBot(api, nil)

			bot.handleUpdate(context.Background(), commandUpdate(tt.command))

			messages := api.sentMessages()
			if len(messages) != 1 {
				t.Fatalf("sent %d messages, want 1", len(messages))
			}
			if !strings.Contains(messages[0].Text, tt.want) {
				t.Errorf("reply = %q, want it to contain %q", messages[0].Text, tt.want)
			}
			if messages[0].ChatID != 7 {
				t.Errorf("reply chat = %d, want 7", messages[0].ChatID)
			}
			if messages[0].ParseMode != tgbotapi.ModeHTML {
				t.Errorf("ParseMode = %q, want HTML", messages[0].ParseMode)
			}
		})
	}
}

func TestBotStatusReportsDatabaseState(t *testing.T) {
	api := newFakeTelegram()
	bot := newTestBot(api, nil)

	bot.handleUpdate(context.Background(), commandUpdate("/status"))

	messages := api.sentMessages()
	if len(messages) != 1 {
		t.Fatalf("sent %d messages, want 1", len(messages))
	}
	if !strings.Contains(messages[0].Text, "unavailable") {
		t.Errorf("status reply = %q, want it to report the database as unavailable", messages[0].Text)
	}
}

func TestBotRepliesToPlainTextInPrivateChat(t *testing.T) {
	api := newFakeTelegram()
	bot := newTestBot(api, nil)

	update := commandUpdate("hello there")
	bot.handleUpdate(context.Background(), update)

	messages := api.sentMessages()
	if len(messages) != 1 || !strings.Contains(messages[0].Text, "/help") {
		t.Fatalf("replies = %+v, want a single fallback pointing at /help", messages)
	}
}

func TestBotIgnoresBotsAndGroupChatter(t *testing.T) {
	api := newFakeTelegram()
	bot := newTestBot(api, nil)

	fromBot := commandUpdate("hello")
	fromBot.Message.From = &tgbotapi.User{ID: 99, IsBot: true}

	groupMessage := commandUpdate("hello")
	groupMessage.Message.Chat = &tgbotapi.Chat{ID: -100, Type: "group"}

	bot.handleUpdate(context.Background(), fromBot)
	bot.handleUpdate(context.Background(), groupMessage)

	if messages := api.sentMessages(); len(messages) != 0 {
		t.Fatalf("sent %d messages, want none", len(messages))
	}
}

func TestBotAcknowledgesCallbackQueries(t *testing.T) {
	api := newFakeTelegram()
	bot := newTestBot(api, nil)

	bot.handleUpdate(context.Background(), tgbotapi.Update{
		UpdateID:      3,
		CallbackQuery: &tgbotapi.CallbackQuery{ID: "cb-1", From: &tgbotapi.User{ID: 7}},
	})

	requests := api.requests()
	if len(requests) != 1 || requests[0] != "Callback" {
		t.Fatalf("requests = %v, want a single Callback acknowledgement", requests)
	}
}

func TestBotSurvivesSendFailures(t *testing.T) {
	api := newFakeTelegram()
	api.sendErr = errors.New("network is unreachable")
	bot := newTestBot(api, nil)

	bot.handleUpdate(context.Background(), commandUpdate("/start"))

	if messages := api.sentMessages(); len(messages) != 0 {
		t.Fatalf("sent %d messages, want none", len(messages))
	}
}

func TestBotRecoversFromHandlerPanics(t *testing.T) {
	api := newFakeTelegram()
	api.sendPanic = true
	bot := newTestBot(api, nil)

	// The recovery guard must keep the polling loop alive if a handler panics.
	bot.handleUpdate(context.Background(), commandUpdate("/start"))

	if messages := api.sentMessages(); len(messages) != 0 {
		t.Fatalf("sent %d messages, want none", len(messages))
	}
}

func TestBotIgnoresMessagesWithoutChat(t *testing.T) {
	api := newFakeTelegram()
	bot := newTestBot(api, nil)

	bot.handleUpdate(context.Background(), tgbotapi.Update{
		UpdateID: 5,
		Message:  &tgbotapi.Message{Text: "/start"},
	})

	if messages := api.sentMessages(); len(messages) != 0 {
		t.Fatalf("sent %d messages, want none", len(messages))
	}
}

func TestBotRunAuthenticatesAndRegistersCommands(t *testing.T) {
	api := newFakeTelegram()
	bot := newTestBot(api, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- bot.Run(ctx) }()

	waitFor(t, func() bool { return len(api.requests()) > 0 })
	if requests := api.requests(); requests[0] != "SetMyCommands" {
		t.Errorf("first request = %q, want SetMyCommands", requests[0])
	}

	cancel()
	if err := waitForRun(t, done); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !api.wasStopped() {
		t.Error("Run() did not stop receiving updates")
	}
}

func TestBotRunProcessesUpdates(t *testing.T) {
	api := newFakeTelegram()
	bot := newTestBot(api, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- bot.Run(ctx) }()

	waitFor(t, func() bool { return len(api.requests()) > 0 })
	api.updates <- commandUpdate("/help")

	waitFor(t, func() bool { return len(api.sentMessages()) == 1 })

	cancel()
	if err := waitForRun(t, done); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
}

func TestBotRunRedactsAuthenticationErrors(t *testing.T) {
	api := newFakeTelegram()
	api.meErr = errors.New(`Post "https://api.telegram.org/bot` + testBotToken + `/getMe": dial tcp: i/o timeout`)
	bot := newTestBot(api, nil)

	err := bot.Run(context.Background())
	if err == nil {
		t.Fatal("Run() error = nil, want an authentication error")
	}
	if strings.Contains(err.Error(), testBotToken) {
		t.Fatalf("Run() error leaked the bot token: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "fetch bot identity") {
		t.Errorf("Run() error = %q, want it to describe the failure", err.Error())
	}
}

func TestRunBotStopsOnContextCancellation(t *testing.T) {
	api := newFakeTelegram()
	bot := newTestBot(api, nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runBot(ctx, bot.cfg, logger, bot) }()

	waitFor(t, func() bool { return len(api.requests()) > 0 })
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runBot() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runBot() did not return after cancellation")
	}

	if !api.wasStopped() {
		t.Error("runBot() did not stop the polling loop")
	}
}

func TestRunBotPropagatesFailures(t *testing.T) {
	api := newFakeTelegram()
	api.meErr = errors.New("telegram is unreachable")
	bot := newTestBot(api, nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	err := runBot(context.Background(), bot.cfg, logger, bot)
	if err == nil {
		t.Fatal("runBot() error = nil, want the bot failure to propagate")
	}
	if !strings.Contains(err.Error(), "run bot") {
		t.Errorf("runBot() error = %q, want it to be wrapped", err.Error())
	}
}

func waitForRun(t *testing.T, done <-chan error) error {
	t.Helper()

	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("Run() did not return after cancellation")
		return nil
	}
}
