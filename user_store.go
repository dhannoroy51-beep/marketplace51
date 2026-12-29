package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	usersCollection = "users"
	telegramIDIndex = "uniq_telegram_id"
)

// MongoUserStore persists accounts in the users collection.
type MongoUserStore struct {
	collection *mongo.Collection
	now        func() time.Time
}

// NewMongoUserStore builds a store against the application database.
func NewMongoUserStore(db *Database) *MongoUserStore {
	return &MongoUserStore{
		collection: db.Collection(usersCollection),
		now:        time.Now,
	}
}

// EnsureIndexes creates the unique index that makes duplicate accounts
// impossible, even when two updates race.
func (s *MongoUserStore) EnsureIndexes(ctx context.Context) error {
	if s.collection == nil {
		return errors.New("user store is not initialised")
	}

	model := mongo.IndexModel{
		Keys:    bson.D{{Key: "telegram_id", Value: 1}},
		Options: options.Index().SetUnique(true).SetName(telegramIDIndex),
	}

	if _, err := s.collection.Indexes().CreateOne(ctx, model); err != nil {
		return fmt.Errorf("create index %s on %s: %w", telegramIDIndex, usersCollection, err)
	}

	return nil
}

// Register upserts the account: profile fields and the activity timestamp are
// refreshed on every call, while the status and registration date are written
// only when the record is first created.
func (s *MongoUserStore) Register(ctx context.Context, profile TelegramProfile) (User, bool, error) {
	if s.collection == nil {
		return User{}, false, errors.New("user store is not initialised")
	}
	if profile.TelegramID <= 0 {
		return User{}, false, ErrInvalidTelegramID
	}

	now := time.Now()
	if s.now != nil {
		now = s.now()
	}

	filter, update := registerUpdate(profile, now)

	result, err := s.collection.UpdateOne(ctx, filter, update, options.UpdateOne().SetUpsert(true))
	if err != nil {
		if !mongo.IsDuplicateKeyError(err) {
			return User{}, false, fmt.Errorf("register user: %w", err)
		}

		// A concurrent registration won the race and inserted the document
		// between our upsert and the unique index check. Retry as an update.
		result, err = s.collection.UpdateOne(ctx, filter, update)
		if err != nil {
			return User{}, false, fmt.Errorf("register user: %w", err)
		}
	}

	user, err := s.Get(ctx, profile.TelegramID)
	if err != nil {
		return User{}, false, err
	}

	return user, result.UpsertedCount > 0, nil
}

// Get returns the account for a Telegram ID.
func (s *MongoUserStore) Get(ctx context.Context, telegramID int64) (User, error) {
	if s.collection == nil {
		return User{}, errors.New("user store is not initialised")
	}

	var user User
	err := s.collection.FindOne(ctx, telegramIDFilter(telegramID)).Decode(&user)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("get user: %w", err)
	}

	return user, nil
}

// SetStatus moves an existing account to active or blocked.
func (s *MongoUserStore) SetStatus(ctx context.Context, telegramID int64, status UserStatus) (User, error) {
	if s.collection == nil {
		return User{}, errors.New("user store is not initialised")
	}
	if !status.IsValid() {
		return User{}, fmt.Errorf("%w: %q", ErrInvalidStatus, status)
	}

	update := bson.D{{Key: "$set", Value: bson.D{{Key: "status", Value: status}}}}

	result, err := s.collection.UpdateOne(ctx, telegramIDFilter(telegramID), update)
	if err != nil {
		return User{}, fmt.Errorf("set user status: %w", err)
	}
	if result.MatchedCount == 0 {
		return User{}, ErrUserNotFound
	}

	return s.Get(ctx, telegramID)
}

func telegramIDFilter(telegramID int64) bson.D {
	return bson.D{{Key: "telegram_id", Value: telegramID}}
}

// registerUpdate builds the upsert document. $setOnInsert keeps the original
// registration date and status when a returning user signs in again.
func registerUpdate(profile TelegramProfile, now time.Time) (bson.D, bson.D) {
	filter := telegramIDFilter(profile.TelegramID)

	update := bson.D{
		{Key: "$set", Value: bson.D{
			{Key: "username", Value: profile.Username},
			{Key: "first_name", Value: profile.FirstName},
			{Key: "last_name", Value: profile.LastName},
			{Key: "last_active_at", Value: now},
		}},
		{Key: "$setOnInsert", Value: bson.D{
			{Key: "status", Value: UserStatusActive},
			{Key: "registered_at", Value: now},
		}},
	}

	return filter, update
}
