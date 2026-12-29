package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Application metadata and defaults. Everything that varies between
// environments is read from the environment in LoadConfig.
const (
	appName = "telegram-marketplace-bot"

	defaultMongoDatabase   = "telegram_marketplace"
	defaultPollTimeout     = 30 * time.Second
	defaultShutdownTimeout = 20 * time.Second
	maxPollTimeout         = 50 * time.Second
)

// botTokenPattern matches the "<bot_id>:<secret>" shape Telegram issues. It
// catches copy/paste mistakes; it cannot tell whether a token is still valid.
var botTokenPattern = regexp.MustCompile(`^[0-9]{5,}:[A-Za-z0-9_-]{30,}$`)

// Config holds every runtime setting. Secrets are never serialised: LogValue
// reports them as redacted so structured logs stay clean.
type Config struct {
	BotToken        string
	MongoURI        string
	MongoDatabase   string
	AdminTelegramID int64
	PollTimeout     time.Duration
	ShutdownTimeout time.Duration
	LogLevel        slog.Level
}

// LoadConfig reads configuration from the process environment.
func LoadConfig() (*Config, error) {
	return loadConfig(os.Getenv)
}

// loadConfig is the testable form of LoadConfig: it takes a lookup function
// instead of reading the environment directly.
func loadConfig(getenv func(string) string) (*Config, error) {
	cfg := &Config{
		BotToken:      strings.TrimSpace(getenv("TELEGRAM_BOT_TOKEN")),
		MongoURI:      strings.TrimSpace(getenv("MONGODB_URI")),
		MongoDatabase: strings.TrimSpace(getenv("MONGODB_DATABASE")),
	}

	var problems []error

	if err := validateBotToken(cfg.BotToken); err != nil {
		problems = append(problems, err)
	}
	if err := validateMongoURI(cfg.MongoURI); err != nil {
		problems = append(problems, err)
	}

	if cfg.MongoDatabase == "" {
		cfg.MongoDatabase = defaultMongoDatabase
	}
	if err := validateDatabaseName(cfg.MongoDatabase); err != nil {
		problems = append(problems, err)
	}

	pollTimeout, err := durationFromEnv(getenv, "POLL_TIMEOUT_SECONDS", defaultPollTimeout)
	if err != nil {
		problems = append(problems, err)
	} else if pollTimeout > maxPollTimeout {
		problems = append(problems, fmt.Errorf("POLL_TIMEOUT_SECONDS must not exceed %d", int(maxPollTimeout.Seconds())))
	} else {
		cfg.PollTimeout = pollTimeout
	}

	shutdownTimeout, err := durationFromEnv(getenv, "SHUTDOWN_TIMEOUT_SECONDS", defaultShutdownTimeout)
	if err != nil {
		problems = append(problems, err)
	} else {
		cfg.ShutdownTimeout = shutdownTimeout
	}

	level, err := parseLogLevel(getenv("LOG_LEVEL"))
	if err != nil {
		problems = append(problems, err)
	} else {
		cfg.LogLevel = level
	}

	adminID, err := int64FromEnv(getenv, "ADMIN_TELEGRAM_ID")
	if err != nil {
		problems = append(problems, err)
	} else {
		cfg.AdminTelegramID = adminID
	}

	if len(problems) > 0 {
		return nil, fmt.Errorf("invalid configuration: %w", errors.Join(problems...))
	}

	return cfg, nil
}

func validateBotToken(token string) error {
	switch {
	case token == "":
		return errors.New("TELEGRAM_BOT_TOKEN is required")
	case !botTokenPattern.MatchString(token):
		return errors.New("TELEGRAM_BOT_TOKEN is malformed, expected <bot_id>:<secret> as issued by BotFather")
	}
	return nil
}

func validateMongoURI(raw string) error {
	if raw == "" {
		return errors.New("MONGODB_URI is required")
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return errors.New("MONGODB_URI is not a valid URI")
	}

	switch parsed.Scheme {
	case "mongodb", "mongodb+srv":
	default:
		return fmt.Errorf("MONGODB_URI must use the mongodb:// or mongodb+srv:// scheme, got %q", parsed.Scheme)
	}

	if parsed.Host == "" {
		return errors.New("MONGODB_URI must include at least one host")
	}

	return nil
}

func validateDatabaseName(name string) error {
	if name == "" {
		return errors.New("MONGODB_DATABASE must not be empty")
	}
	if len(name) > 63 {
		return errors.New("MONGODB_DATABASE must be at most 63 characters")
	}
	for _, r := range name {
		switch r {
		case ' ', '/', '\\', '.', '"', '$', '*', '<', '>', ':', '|', '?', 0:
			return errors.New(`MONGODB_DATABASE must not contain spaces or any of / \ . " $ * < > : | ?`)
		}
	}
	return nil
}

func durationFromEnv(getenv func(string) string, key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}

	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		return 0, fmt.Errorf("%s must be a positive number of seconds", key)
	}

	return time.Duration(seconds) * time.Second, nil
}

// int64FromEnv reads an optional positive identifier. Zero means "disabled".
func int64FromEnv(getenv func(string) string, key string) (int64, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return 0, nil
	}

	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive Telegram user ID", key)
	}

	return value, nil
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("LOG_LEVEL must be one of debug, info, warn or error, got %q", raw)
	}
}

// redactSecret replaces every occurrence of the given secrets in an error
// message. Transport errors often echo the request URL, and Telegram URLs
// embed the bot token, so errors are cleaned before they are logged.
func redactSecret(err error, secrets ...string) error {
	if err == nil {
		return nil
	}

	message := err.Error()
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		message = strings.ReplaceAll(message, secret, "[redacted]")
	}

	return errors.New(message)
}

// uriPassword extracts the password from a connection URI, if any.
func uriPassword(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User == nil {
		return ""
	}

	password, _ := parsed.User.Password()
	return password
}

// redactURI removes credentials from a MongoDB URI so it is safe to log.
func redactURI(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "[unparsable mongodb uri]"
	}

	parsed.User = nil

	query := parsed.Query()
	for key := range query {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "password") ||
			strings.Contains(lower, "secret") ||
			strings.Contains(lower, "token") ||
			strings.Contains(lower, "authmechanismproperties") {
			query.Set(key, "redacted")
		}
	}
	parsed.RawQuery = query.Encode()

	return parsed.String()
}

// LogValue implements slog.LogValuer so a Config can be logged safely.
func (c *Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("mongo_database", c.MongoDatabase),
		slog.String("mongo_host", redactURI(c.MongoURI)),
		slog.String("bot_token", "[redacted]"),
		slog.Int64("admin_telegram_id", c.AdminTelegramID),
		slog.Duration("poll_timeout", c.PollTimeout),
		slog.Duration("shutdown_timeout", c.ShutdownTimeout),
		slog.String("log_level", c.LogLevel.String()),
	)
}
