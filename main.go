// Command telegram-marketplace-bot is the Phase 1 worker for a Telegram
// digital-products marketplace. It validates configuration, verifies MongoDB
// connectivity, then serves Telegram updates over long polling until it
// receives SIGINT or SIGTERM.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// version is reported at startup. Override it at build time with
// -ldflags "-X main.version=<commit>".
var version = "0.1.0"

// sensitiveLogKeys are attribute-name fragments that must never be logged.
var sensitiveLogKeys = []string{"token", "password", "secret", "credential", "uri", "dsn", "authorization", "api_key", "apikey"}

func main() {
	// Install a structured logger before configuration so even startup
	// failures are emitted as JSON. run() replaces it with the configured level.
	slog.SetDefault(newLogger(slog.LevelInfo))

	if err := run(); err != nil {
		slog.Error("bot stopped with a fatal error", "error", err)
		os.Exit(1)
	}
	slog.Info("shutdown complete")
}

func run() error {
	cfg, err := LoadConfig()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("starting bot", "app", appName, "version", version, "config", cfg)

	db, err := ConnectMongo(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer closeDatabase(db, logger)

	users := NewMongoUserStore(db)
	categories := NewMongoCategoryStore(db)
	products := NewMongoProductStore(db)

	indexCtx, cancelIndexes := context.WithTimeout(ctx, mongoConnectTimeout)
	defer cancelIndexes()

	if err := users.EnsureIndexes(indexCtx); err != nil {
		return fmt.Errorf("prepare users collection: %w", err)
	}
	if err := categories.EnsureIndexes(indexCtx); err != nil {
		return fmt.Errorf("prepare categories collection: %w", err)
	}
	if err := products.EnsureIndexes(indexCtx); err != nil {
		return fmt.Errorf("prepare products collection: %w", err)
	}

	logger.Info("catalogue indexes ready",
		"collections", []string{usersCollection, categoriesCollection, productsCollection},
		"user_index", telegramIDIndex,
		"category_indexes", []string{categorySlugIndex, categoryNameKeyIndex},
		"product_indexes", []string{productCategoryIndex, productCategoryAvailabilityIndex, productUniqueNameIndex},
	)

	bot, err := NewBot(cfg, logger, db, users, categories, products)
	if err != nil {
		return err
	}

	return runBot(ctx, cfg, logger, bot)
}

// runBot supervises the polling loop: it waits for either a shutdown signal or
// a bot failure, then gives the bot a bounded window to stop cleanly.
func runBot(ctx context.Context, cfg *Config, logger *slog.Logger, bot *Bot) error {
	runErr := make(chan error, 1)
	go func() { runErr <- bot.Run(ctx) }()

	var botErr error
	finished := false

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received, stopping bot")
	case botErr = <-runErr:
		finished = true
	}

	if !finished {
		select {
		case botErr = <-runErr:
		case <-time.After(cfg.ShutdownTimeout):
			logger.Warn("bot did not stop within the shutdown timeout", "timeout", cfg.ShutdownTimeout)
		}
	}

	if botErr != nil {
		return fmt.Errorf("run bot: %w", botErr)
	}

	return nil
}

func closeDatabase(db *Database, logger *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := db.Close(ctx); err != nil {
		logger.Error("failed to close mongodb connection", "error", err)
		return
	}

	logger.Info("mongodb connection closed")
}

func newLogger(level slog.Level) *slog.Logger {
	handler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: redactLogAttr,
	})

	return slog.New(handler)
}

// redactLogAttr is a safety net: any string attribute whose key looks like a
// credential is masked, even if a future change logs one by accident.
func redactLogAttr(_ []string, attr slog.Attr) slog.Attr {
	if attr.Value.Kind() != slog.KindString || attr.Value.String() == "" {
		return attr
	}

	key := strings.ToLower(attr.Key)
	for _, sensitive := range sensitiveLogKeys {
		if strings.Contains(key, sensitive) {
			return slog.String(attr.Key, "[redacted]")
		}
	}

	return attr
}
