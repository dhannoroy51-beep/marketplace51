package main

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const (
	testBotToken = "123456789:unit-test-token-not-a-real-credential"
	testMongoURI = "mongodb+srv://alex:super-secret-password@cluster0.example.mongodb.net/?retryWrites=true&w=majority"
)

func envFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadConfigUsesDefaults(t *testing.T) {
	cfg, err := loadConfig(envFrom(map[string]string{
		"TELEGRAM_BOT_TOKEN": testBotToken,
		"MONGODB_URI":        testMongoURI,
	}))
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}

	if cfg.MongoDatabase != defaultMongoDatabase {
		t.Errorf("MongoDatabase = %q, want %q", cfg.MongoDatabase, defaultMongoDatabase)
	}
	if cfg.PollTimeout != defaultPollTimeout {
		t.Errorf("PollTimeout = %v, want %v", cfg.PollTimeout, defaultPollTimeout)
	}
	if cfg.ShutdownTimeout != defaultShutdownTimeout {
		t.Errorf("ShutdownTimeout = %v, want %v", cfg.ShutdownTimeout, defaultShutdownTimeout)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
	}
	if cfg.AdminTelegramID != 0 {
		t.Errorf("AdminTelegramID = %d, want 0 (admin commands disabled)", cfg.AdminTelegramID)
	}
}

func TestLoadConfigReadsOverrides(t *testing.T) {
	cfg, err := loadConfig(envFrom(map[string]string{
		"TELEGRAM_BOT_TOKEN":       testBotToken,
		"MONGODB_URI":              testMongoURI,
		"MONGODB_DATABASE":         "store_dev",
		"POLL_TIMEOUT_SECONDS":     "15",
		"SHUTDOWN_TIMEOUT_SECONDS": "5",
		"LOG_LEVEL":                "debug",
		"ADMIN_TELEGRAM_ID":        "555000111",
	}))
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}

	if cfg.MongoDatabase != "store_dev" {
		t.Errorf("MongoDatabase = %q, want store_dev", cfg.MongoDatabase)
	}
	if cfg.PollTimeout != 15*time.Second {
		t.Errorf("PollTimeout = %v, want 15s", cfg.PollTimeout)
	}
	if cfg.ShutdownTimeout != 5*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 5s", cfg.ShutdownTimeout)
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v, want debug", cfg.LogLevel)
	}
	if cfg.AdminTelegramID != 555000111 {
		t.Errorf("AdminTelegramID = %d, want 555000111", cfg.AdminTelegramID)
	}
}

func TestLoadConfigRejectsInvalidInput(t *testing.T) {
	base := map[string]string{
		"TELEGRAM_BOT_TOKEN": testBotToken,
		"MONGODB_URI":        testMongoURI,
	}

	tests := []struct {
		name    string
		mutate  func(map[string]string)
		wantErr string
	}{
		{"missing token", func(env map[string]string) { delete(env, "TELEGRAM_BOT_TOKEN") }, "TELEGRAM_BOT_TOKEN is required"},
		{"malformed token", func(env map[string]string) { env["TELEGRAM_BOT_TOKEN"] = "not-a-token" }, "malformed"},
		{"missing uri", func(env map[string]string) { delete(env, "MONGODB_URI") }, "MONGODB_URI is required"},
		{"wrong scheme", func(env map[string]string) { env["MONGODB_URI"] = "postgres://localhost:5432/db" }, "scheme"},
		{"no host", func(env map[string]string) { env["MONGODB_URI"] = "mongodb:///db" }, "at least one host"},
		{"non numeric poll timeout", func(env map[string]string) { env["POLL_TIMEOUT_SECONDS"] = "soon" }, "POLL_TIMEOUT_SECONDS"},
		{"poll timeout too large", func(env map[string]string) { env["POLL_TIMEOUT_SECONDS"] = "120" }, "must not exceed"},
		{"negative shutdown timeout", func(env map[string]string) { env["SHUTDOWN_TIMEOUT_SECONDS"] = "-1" }, "SHUTDOWN_TIMEOUT_SECONDS"},
		{"unknown log level", func(env map[string]string) { env["LOG_LEVEL"] = "verbose" }, "LOG_LEVEL"},
		{"invalid database name", func(env map[string]string) { env["MONGODB_DATABASE"] = "bad name" }, "MONGODB_DATABASE"},
		{"non numeric admin id", func(env map[string]string) { env["ADMIN_TELEGRAM_ID"] = "admin" }, "ADMIN_TELEGRAM_ID"},
		{"zero admin id", func(env map[string]string) { env["ADMIN_TELEGRAM_ID"] = "0" }, "ADMIN_TELEGRAM_ID"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := make(map[string]string, len(base))
			for key, value := range base {
				env[key] = value
			}
			tt.mutate(env)

			cfg, err := loadConfig(envFrom(env))
			if err == nil {
				t.Fatalf("loadConfig() error = nil, want error containing %q", tt.wantErr)
			}
			if cfg != nil {
				t.Fatalf("loadConfig() config = %+v, want nil", cfg)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestConfigErrorsDoNotLeakSecrets(t *testing.T) {
	_, err := loadConfig(envFrom(map[string]string{
		"TELEGRAM_BOT_TOKEN": testBotToken,
		"MONGODB_URI":        "redis://alex:super-secret-password@localhost:6379",
	}))
	if err == nil {
		t.Fatal("loadConfig() error = nil, want an error for the invalid scheme")
	}
	if strings.Contains(err.Error(), "super-secret-password") || strings.Contains(err.Error(), "alex") {
		t.Fatalf("configuration error leaked credentials: %q", err.Error())
	}
}

func TestConfigLogValueRedactsSecrets(t *testing.T) {
	cfg := &Config{
		BotToken:        testBotToken,
		MongoURI:        testMongoURI,
		MongoDatabase:   "store",
		PollTimeout:     30 * time.Second,
		ShutdownTimeout: 20 * time.Second,
		LogLevel:        slog.LevelInfo,
	}

	var buffer bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buffer, &slog.HandlerOptions{ReplaceAttr: redactLogAttr}))
	logger.Info("starting", "config", cfg)

	output := buffer.String()
	if strings.Contains(output, testBotToken) {
		t.Fatalf("log output contains the bot token: %s", output)
	}
	if strings.Contains(output, "super-secret-password") || strings.Contains(output, "alex") {
		t.Fatalf("log output contains database credentials: %s", output)
	}
	if !strings.Contains(output, "[redacted]") {
		t.Fatalf("log output does not mark the token as redacted: %s", output)
	}
}

func TestRedactURI(t *testing.T) {
	got := redactURI(testMongoURI)

	if strings.Contains(got, "alex") || strings.Contains(got, "super-secret-password") {
		t.Fatalf("redactURI() leaked credentials: %q", got)
	}
	if !strings.Contains(got, "cluster0.example.mongodb.net") {
		t.Fatalf("redactURI() = %q, want the host preserved", got)
	}
	if !strings.HasPrefix(got, "mongodb+srv://") {
		t.Fatalf("redactURI() = %q, want the scheme preserved", got)
	}
}

func TestRedactURIMasksSensitiveQueryParameters(t *testing.T) {
	got := redactURI("mongodb://host:27017/db?authMechanismProperties=AWS_SESSION_TOKEN:abc123")
	if strings.Contains(got, "abc123") {
		t.Fatalf("redactURI() leaked a query parameter: %q", got)
	}
}

func TestRedactSecret(t *testing.T) {
	cause := errors.New(`Post "https://api.telegram.org/bot` + testBotToken + `/getMe": dial tcp: i/o timeout`)

	got := redactSecret(cause, testBotToken)
	if strings.Contains(got.Error(), testBotToken) {
		t.Fatalf("redactSecret() leaked the token: %q", got.Error())
	}
	if !strings.Contains(got.Error(), "[redacted]") {
		t.Fatalf("redactSecret() = %q, want a redaction marker", got.Error())
	}
	if redactSecret(nil, testBotToken) != nil {
		t.Fatal("redactSecret(nil) should return nil")
	}
}

func TestURIPassword(t *testing.T) {
	if got := uriPassword(testMongoURI); got != "super-secret-password" {
		t.Errorf("uriPassword() = %q, want the configured password", got)
	}
	if got := uriPassword("mongodb://localhost:27017"); got != "" {
		t.Errorf("uriPassword() = %q, want an empty string when no credentials are set", got)
	}
}

func TestParseLogLevel(t *testing.T) {
	tests := map[string]slog.Level{
		"":        slog.LevelInfo,
		"info":    slog.LevelInfo,
		"DEBUG":   slog.LevelDebug,
		"warning": slog.LevelWarn,
		"error":   slog.LevelError,
	}

	for input, want := range tests {
		got, err := parseLogLevel(input)
		if err != nil {
			t.Fatalf("parseLogLevel(%q) error = %v", input, err)
		}
		if got != want {
			t.Errorf("parseLogLevel(%q) = %v, want %v", input, got, want)
		}
	}

	if _, err := parseLogLevel("chatty"); err == nil {
		t.Error("parseLogLevel(\"chatty\") error = nil, want an error")
	}
}
