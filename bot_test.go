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
	rendered     []renderedMessage
	callbacks    []tgbotapi.CallbackConfig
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
	f.rendered = append(f.rendered, renderedMessage{
		ChatID:   message.ChatID,
		Text:     message.Text,
		Keyboard: keyboardOf(message.ReplyMarkup),
	})

	return tgbotapi.Message{Text: message.Text}, nil
}

func (f *fakeTelegram) Request(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.requestTypes = append(f.requestTypes, typeName(c))
	if f.requestErr != nil {
		return nil, f.requestErr
	}

	if callback, ok := c.(tgbotapi.CallbackConfig); ok {
		f.callbacks = append(f.callbacks, callback)
	}

	if edit, ok := c.(tgbotapi.EditMessageTextConfig); ok {
		f.rendered = append(f.rendered, renderedMessage{
			ChatID:   edit.ChatID,
			Text:     edit.Text,
			Keyboard: edit.ReplyMarkup,
			Edited:   true,
		})
	}

	return &tgbotapi.APIResponse{Ok: true}, nil
}

// renderedMessage is one message the bot produced, whether sent or edited.
type renderedMessage struct {
	ChatID   int64
	Text     string
	Keyboard *tgbotapi.InlineKeyboardMarkup
	Edited   bool
}

// keyboardOf normalises the interface-typed ReplyMarkup field.
func keyboardOf(markup any) *tgbotapi.InlineKeyboardMarkup {
	keyboard, _ := markup.(*tgbotapi.InlineKeyboardMarkup)
	return keyboard
}

// lastRendered returns the most recent message the bot produced.
func (f *fakeTelegram) lastRendered() renderedMessage {
	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.rendered) == 0 {
		return renderedMessage{}
	}

	return f.rendered[len(f.rendered)-1]
}

// renderedTexts lists every message text in the order it was produced.
func (f *fakeTelegram) renderedTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	texts := make([]string, 0, len(f.rendered))
	for _, message := range f.rendered {
		texts = append(texts, message.Text)
	}

	return texts
}

// lastCallbackText returns the notice attached to the most recent callback
// acknowledgement, or an empty string when none was shown.
func (f *fakeTelegram) lastCallbackText() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.callbacks) == 0 {
		return ""
	}

	return f.callbacks[len(f.callbacks)-1].Text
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
	case tgbotapi.EditMessageTextConfig:
		return "EditMessageText"
	case tgbotapi.MessageConfig:
		return "Message"
	default:
		return "Other"
	}
}

func newTestBot(api telegramClient, db *Database) *Bot {
	categories, products := newFakeCatalog()
	return newTestBotWithCatalog(api, db, newFakeUserStore(), categories, products)
}

func newTestBotWithStore(api telegramClient, db *Database, store UserStore) *Bot {
	categories, products := newFakeCatalog()
	return newTestBotWithCatalog(api, db, store, categories, products)
}

func newTestBotWithCatalog(api telegramClient, db *Database, store UserStore, categories CategoryStore, products ProductStore) *Bot {
	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	cfg := &Config{
		BotToken:        testBotToken,
		MongoURI:        testMongoURI,
		MongoDatabase:   "test",
		PollTimeout:     time.Second,
		ShutdownTimeout: time.Second,
	}

	return newBot(api, cfg, logger, db, store, categories, products)
}

func commandUpdate(command string) tgbotapi.Update {
	return messageUpdate(command, tgbotapi.User{ID: 7, UserName: "jamie", FirstName: "Jamie"})
}

func messageUpdate(text string, from tgbotapi.User) tgbotapi.Update {
	return tgbotapi.Update{
		UpdateID: 1,
		Message: &tgbotapi.Message{
			MessageID: 10,
			From:      &from,
			Chat:      &tgbotapi.Chat{ID: from.ID, Type: "private"},
			Text:      text,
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

// fakeUserStore is an in-memory UserStore that mirrors the upsert semantics of
// the MongoDB implementation, so handler tests need no database.
type fakeUserStore struct {
	mu            sync.Mutex
	users         map[int64]User
	registerErr   error
	setStatusErr  error
	registerCalls int
	creations     int
}

func newFakeUserStore() *fakeUserStore {
	return &fakeUserStore{users: make(map[int64]User)}
}

func (f *fakeUserStore) Register(_ context.Context, profile TelegramProfile) (User, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.registerCalls++

	if f.registerErr != nil {
		return User{}, false, f.registerErr
	}

	now := time.Now().UTC()
	if existing, ok := f.users[profile.TelegramID]; ok {
		existing.Username = profile.Username
		existing.FirstName = profile.FirstName
		existing.LastName = profile.LastName
		existing.LastActiveAt = now
		f.users[profile.TelegramID] = existing
		return existing, false, nil
	}

	user := User{
		TelegramID:   profile.TelegramID,
		Username:     profile.Username,
		FirstName:    profile.FirstName,
		LastName:     profile.LastName,
		Status:       UserStatusActive,
		RegisteredAt: now,
		LastActiveAt: now,
	}
	f.users[profile.TelegramID] = user
	f.creations++

	return user, true, nil
}

func (f *fakeUserStore) Get(_ context.Context, telegramID int64) (User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	user, ok := f.users[telegramID]
	if !ok {
		return User{}, ErrUserNotFound
	}

	return user, nil
}

func (f *fakeUserStore) SetStatus(_ context.Context, telegramID int64, status UserStatus) (User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.setStatusErr != nil {
		return User{}, f.setStatusErr
	}

	user, ok := f.users[telegramID]
	if !ok {
		return User{}, ErrUserNotFound
	}

	user.Status = status
	f.users[telegramID] = user

	return user, nil
}

func (f *fakeUserStore) seed(users ...User) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, user := range users {
		if user.RegisteredAt.IsZero() {
			user.RegisteredAt = time.Now().UTC()
		}
		if user.Status == "" {
			user.Status = UserStatusActive
		}
		f.users[user.TelegramID] = user
	}
}

func (f *fakeUserStore) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.users)
}

func (f *fakeUserStore) creationCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.creations
}

func (f *fakeUserStore) registerCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.registerCalls
}

func lastText(t *testing.T, api *fakeTelegram) string {
	t.Helper()

	messages := api.sentMessages()
	if len(messages) == 0 {
		t.Fatal("no message was sent")
	}

	return messages[len(messages)-1].Text
}

func TestBotRegistersUserOnStart(t *testing.T) {
	api := newFakeTelegram()
	store := newFakeUserStore()
	bot := newTestBotWithStore(api, nil, store)

	bot.handleUpdate(context.Background(), commandUpdate("/start"))

	user, err := store.Get(context.Background(), 7)
	if err != nil {
		t.Fatalf("Get() error = %v, want the registered user", err)
	}

	if user.TelegramID != 7 {
		t.Errorf("TelegramID = %d, want 7", user.TelegramID)
	}
	if user.Username != "jamie" {
		t.Errorf("Username = %q, want %q", user.Username, "jamie")
	}
	if user.FirstName != "Jamie" {
		t.Errorf("FirstName = %q, want %q", user.FirstName, "Jamie")
	}
	if user.Status != UserStatusActive {
		t.Errorf("Status = %q, want %q", user.Status, UserStatusActive)
	}
	if user.RegisteredAt.IsZero() || user.LastActiveAt.IsZero() {
		t.Error("timestamps were not recorded")
	}
	if store.count() != 1 || store.creationCount() != 1 {
		t.Errorf("users = %d, creations = %d, want 1 and 1", store.count(), store.creationCount())
	}
	if !strings.Contains(lastText(t, api), "Welcome") {
		t.Errorf("reply = %q, want the welcome message", lastText(t, api))
	}
}

func TestBotStartTwiceKeepsSingleUser(t *testing.T) {
	api := newFakeTelegram()
	store := newFakeUserStore()
	bot := newTestBotWithStore(api, nil, store)

	bot.handleUpdate(context.Background(), commandUpdate("/start"))
	first, err := store.Get(context.Background(), 7)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	bot.handleUpdate(context.Background(), commandUpdate("/start"))
	second, err := store.Get(context.Background(), 7)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	if store.count() != 1 {
		t.Errorf("user count = %d, want a single record", store.count())
	}
	if store.creationCount() != 1 {
		t.Errorf("creations = %d, want 1", store.creationCount())
	}
	if store.registerCount() != 2 {
		t.Errorf("register calls = %d, want 2 (upsert on every /start)", store.registerCount())
	}
	if !first.RegisteredAt.Equal(second.RegisteredAt) {
		t.Errorf("RegisteredAt changed: %v -> %v, want it preserved", first.RegisteredAt, second.RegisteredAt)
	}
}

func TestBotUpdatesReturningUserProfile(t *testing.T) {
	store := newFakeUserStore()
	bot := newTestBotWithStore(newFakeTelegram(), nil, store)

	bot.handleUpdate(context.Background(), messageUpdate("/start", tgbotapi.User{
		ID: 7, UserName: "old_name", FirstName: "Old",
	}))
	before, err := store.Get(context.Background(), 7)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	bot.handleUpdate(context.Background(), messageUpdate("/start", tgbotapi.User{
		ID: 7, UserName: "new_name", FirstName: "New", LastName: "Name",
	}))

	after, err := store.Get(context.Background(), 7)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	if after.Username != "new_name" || after.FirstName != "New" || after.LastName != "Name" {
		t.Errorf("profile = %+v, want the refreshed values", after)
	}
	if store.count() != 1 {
		t.Errorf("user count = %d, want 1", store.count())
	}
	if !after.RegisteredAt.Equal(before.RegisteredAt) {
		t.Error("registration date changed for a returning user")
	}
}

func TestBotProfileShowsAccountDetails(t *testing.T) {
	api := newFakeTelegram()
	store := newFakeUserStore()
	bot := newTestBotWithStore(api, nil, store)

	bot.handleUpdate(context.Background(), commandUpdate("/profile"))

	text := lastText(t, api)
	for _, want := range []string{"Your profile", "<code>7</code>", "@jamie", "Jamie", "Active", "UTC"} {
		if !strings.Contains(text, want) {
			t.Errorf("profile text = %q, want it to contain %q", text, want)
		}
	}
}

func TestBotProfileHandlesMissingUsername(t *testing.T) {
	api := newFakeTelegram()
	bot := newTestBotWithStore(api, nil, newFakeUserStore())

	bot.handleUpdate(context.Background(), messageUpdate("/profile", tgbotapi.User{
		ID: 11, FirstName: "Sam",
	}))

	text := lastText(t, api)
	if !strings.Contains(text, "not set") {
		t.Errorf("profile text = %q, want the username placeholder", text)
	}
	if !strings.Contains(text, "Sam") {
		t.Errorf("profile text = %q, want the display name", text)
	}
}

func TestBotProfileEscapesUserSuppliedNames(t *testing.T) {
	api := newFakeTelegram()
	bot := newTestBotWithStore(api, nil, newFakeUserStore())

	bot.handleUpdate(context.Background(), messageUpdate("/profile", tgbotapi.User{
		ID: 12, FirstName: "<b>Mallory</b>", UserName: "mal&lory",
	}))

	text := lastText(t, api)
	if strings.Contains(text, "<b>Mallory</b>") {
		t.Errorf("profile text = %q, want the name escaped", text)
	}
	if !strings.Contains(text, "&lt;b&gt;Mallory&lt;/b&gt;") {
		t.Errorf("profile text = %q, want escaped HTML", text)
	}
	if !strings.Contains(text, "mal&amp;lory") {
		t.Errorf("profile text = %q, want the username escaped", text)
	}
}

func TestBotBlockedUserIsDenied(t *testing.T) {
	api := newFakeTelegram()
	store := newFakeUserStore()
	store.seed(User{TelegramID: 7, Username: "jamie", FirstName: "Jamie", Status: UserStatusBlocked})
	bot := newTestBotWithStore(api, nil, store)

	bot.handleUpdate(context.Background(), commandUpdate("/profile"))

	text := lastText(t, api)
	if !strings.Contains(text, "blocked") {
		t.Errorf("reply = %q, want the blocked notice", text)
	}
	if strings.Contains(text, "Your profile") {
		t.Error("blocked user still received the profile screen")
	}
}

func TestBotBlockedUserIsDeniedOnEveryFeature(t *testing.T) {
	for _, command := range []string{"/start", "/help", "/ping", "/status", "/profile", "hello"} {
		t.Run(command, func(t *testing.T) {
			api := newFakeTelegram()
			store := newFakeUserStore()
			store.seed(User{TelegramID: 7, FirstName: "Jamie", Status: UserStatusBlocked})
			bot := newTestBotWithStore(api, nil, store)

			bot.handleUpdate(context.Background(), commandUpdate(command))

			messages := api.sentMessages()
			if len(messages) != 1 {
				t.Fatalf("sent %d messages, want exactly the blocked notice", len(messages))
			}
			if !strings.Contains(messages[0].Text, "blocked") {
				t.Errorf("reply = %q, want the blocked notice", messages[0].Text)
			}
		})
	}
}

func TestBotRegistrationFailureIsReported(t *testing.T) {
	api := newFakeTelegram()
	store := newFakeUserStore()
	store.registerErr = errors.New("mongo unavailable")
	bot := newTestBotWithStore(api, nil, store)

	bot.handleUpdate(context.Background(), commandUpdate("/start"))

	if text := lastText(t, api); !strings.Contains(text, "could not load your account") {
		t.Errorf("reply = %q, want the registration error notice", text)
	}
	if strings.Contains(lastText(t, api), "mongo unavailable") {
		t.Error("internal database error leaked to the user")
	}
}

func TestBotAdminCanBlockAndUnblockUser(t *testing.T) {
	api := newFakeTelegram()
	store := newFakeUserStore()
	store.seed(User{TelegramID: 99, FirstName: "Target"})
	bot := newTestBotWithStore(api, nil, store)
	bot.cfg.AdminTelegramID = 7

	bot.handleUpdate(context.Background(), commandUpdate("/block 99"))

	blocked, err := store.Get(context.Background(), 99)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if blocked.Status != UserStatusBlocked {
		t.Errorf("status = %q, want %q", blocked.Status, UserStatusBlocked)
	}
	if !strings.Contains(lastText(t, api), "Blocked") {
		t.Errorf("reply = %q, want a confirmation", lastText(t, api))
	}

	bot.handleUpdate(context.Background(), commandUpdate("/unblock 99"))

	active, err := store.Get(context.Background(), 99)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if active.Status != UserStatusActive {
		t.Errorf("status = %q, want %q", active.Status, UserStatusActive)
	}
}

func TestBotAdminCommandsRejectedForNonAdmins(t *testing.T) {
	api := newFakeTelegram()
	store := newFakeUserStore()
	store.seed(User{TelegramID: 99, FirstName: "Target"})
	bot := newTestBotWithStore(api, nil, store)
	bot.cfg.AdminTelegramID = 500

	bot.handleUpdate(context.Background(), commandUpdate("/block 99"))

	target, err := store.Get(context.Background(), 99)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if target.Status != UserStatusActive {
		t.Errorf("status = %q, want it unchanged", target.Status)
	}
	if !strings.Contains(lastText(t, api), "administrators") {
		t.Errorf("reply = %q, want the admin-only notice", lastText(t, api))
	}
}

func TestBotAdminCommandsAreDisabledWithoutAdminID(t *testing.T) {
	api := newFakeTelegram()
	store := newFakeUserStore()
	store.seed(User{TelegramID: 99})
	bot := newTestBotWithStore(api, nil, store)

	bot.handleUpdate(context.Background(), commandUpdate("/block 99"))

	if !strings.Contains(lastText(t, api), "administrators") {
		t.Errorf("reply = %q, want the admin-only notice", lastText(t, api))
	}
}

func TestBotBlockCommandValidatesArgument(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    string
	}{
		{name: "missing argument", command: "/block", want: "Usage"},
		{name: "not a number", command: "/block abc", want: "Usage"},
		{name: "unknown user", command: "/block 12345", want: "No account found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeTelegram()
			store := newFakeUserStore()
			bot := newTestBotWithStore(api, nil, store)
			bot.cfg.AdminTelegramID = 7

			bot.handleUpdate(context.Background(), commandUpdate(tt.command))

			if text := lastText(t, api); !strings.Contains(text, tt.want) {
				t.Errorf("reply = %q, want it to contain %q", text, tt.want)
			}
		})
	}
}

func TestParseTelegramID(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    int64
		wantErr bool
	}{
		{name: "valid", raw: "123456789", want: 123456789},
		{name: "padded", raw: "  42  ", want: 42},
		{name: "empty", raw: "", wantErr: true},
		{name: "text", raw: "jamie", wantErr: true},
		{name: "negative", raw: "-5", wantErr: true},
		{name: "two values", raw: "1 2", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTelegramID(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseTelegramID(%q) error = nil, want an error", tt.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseTelegramID(%q) error = %v", tt.raw, err)
			}
			if got != tt.want {
				t.Errorf("parseTelegramID(%q) = %d, want %d", tt.raw, got, tt.want)
			}
		})
	}
}
