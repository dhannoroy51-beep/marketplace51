package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"
)

const (
	mongoConnectTimeout         = 10 * time.Second
	mongoServerSelectionTimeout = 10 * time.Second
)

// Database owns the MongoDB client and the application database handle.
type Database struct {
	client *mongo.Client
	db     *mongo.Database
}

// ConnectMongo dials the deployment described by cfg and verifies it with a
// ping before returning, so the process fails fast on bad credentials or an
// unreachable cluster.
func ConnectMongo(ctx context.Context, cfg *Config, logger *slog.Logger) (*Database, error) {
	opts := options.Client().
		ApplyURI(cfg.MongoURI).
		SetAppName(appName).
		SetConnectTimeout(mongoConnectTimeout).
		SetServerSelectionTimeout(mongoServerSelectionTimeout)

	client, err := mongo.Connect(opts)
	if err != nil {
		return nil, fmt.Errorf("create mongodb client: %w", sanitizeMongoError(err, cfg))
	}

	pingCtx, cancel := context.WithTimeout(ctx, mongoConnectTimeout)
	defer cancel()

	if err := client.Ping(pingCtx, readpref.Primary()); err != nil {
		disconnectQuietly(client, logger)
		return nil, fmt.Errorf("ping mongodb at %s: %w", redactURI(cfg.MongoURI), sanitizeMongoError(err, cfg))
	}

	logger.Info("mongodb connection verified",
		"database", cfg.MongoDatabase,
		"host", redactURI(cfg.MongoURI),
	)

	return &Database{client: client, db: client.Database(cfg.MongoDatabase)}, nil
}

// Collection returns a handle to a collection in the application database.
// It returns nil when the database is not connected.
func (d *Database) Collection(name string) *mongo.Collection {
	if d == nil || d.db == nil {
		return nil
	}
	return d.db.Collection(name)
}

// Ping reports whether the deployment is reachable right now.
func (d *Database) Ping(ctx context.Context) error {
	if d == nil || d.client == nil {
		return errors.New("mongodb client is not initialised")
	}
	return d.client.Ping(ctx, readpref.Primary())
}

// Close disconnects the client and releases its connection pool.
func (d *Database) Close(ctx context.Context) error {
	if d == nil || d.client == nil {
		return nil
	}
	return d.client.Disconnect(ctx)
}

func disconnectQuietly(client *mongo.Client, logger *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Disconnect(ctx); err != nil {
		logger.Warn("failed to disconnect mongodb client after a failed ping", "error", err)
	}
}

// sanitizeMongoError strips the connection string and password from driver
// errors, which can echo the URI back to the caller.
func sanitizeMongoError(err error, cfg *Config) error {
	if err == nil {
		return nil
	}

	secrets := []string{cfg.MongoURI}
	if password := uriPassword(cfg.MongoURI); password != "" {
		secrets = append(secrets, password)
	}

	return redactSecret(err, secrets...)
}
