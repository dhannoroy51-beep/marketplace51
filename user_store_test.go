package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// lookup returns a value from a bson.D, failing the test when the key is absent.
func lookup(t *testing.T, doc bson.D, key string) any {
	t.Helper()

	for _, element := range doc {
		if element.Key == key {
			return element.Value
		}
	}

	t.Fatalf("key %q not found in %v", key, doc)
	return nil
}

func TestRegisterUpdateDocument(t *testing.T) {
	now := time.Date(2026, time.March, 4, 9, 30, 0, 0, time.UTC)
	profile := TelegramProfile{TelegramID: 99, Username: "jamie", FirstName: "Jamie", LastName: "Rivera"}

	filter, update := registerUpdate(profile, now)

	if got := lookup(t, filter, "telegram_id"); got != int64(99) {
		t.Errorf("filter telegram_id = %v, want 99", got)
	}

	set, ok := lookup(t, update, "$set").(bson.D)
	if !ok {
		t.Fatalf("$set is %T, want bson.D", lookup(t, update, "$set"))
	}

	if got := lookup(t, set, "username"); got != "jamie" {
		t.Errorf("$set.username = %v, want jamie", got)
	}
	if got := lookup(t, set, "first_name"); got != "Jamie" {
		t.Errorf("$set.first_name = %v, want Jamie", got)
	}
	if got := lookup(t, set, "last_name"); got != "Rivera" {
		t.Errorf("$set.last_name = %v, want Rivera", got)
	}
	if got := lookup(t, set, "last_active_at"); got != now {
		t.Errorf("$set.last_active_at = %v, want %v", got, now)
	}

	insert, ok := lookup(t, update, "$setOnInsert").(bson.D)
	if !ok {
		t.Fatalf("$setOnInsert is %T, want bson.D", lookup(t, update, "$setOnInsert"))
	}

	if got := lookup(t, insert, "status"); got != UserStatusActive {
		t.Errorf("$setOnInsert.status = %v, want %v", got, UserStatusActive)
	}
	if got := lookup(t, insert, "registered_at"); got != now {
		t.Errorf("$setOnInsert.registered_at = %v, want %v", got, now)
	}

	// A returning user must not have their status or registration date
	// overwritten, so those fields must stay out of $set.
	for _, element := range set {
		if element.Key == "status" || element.Key == "registered_at" {
			t.Errorf("%q must not be in $set", element.Key)
		}
	}
}

// integrationStore connects to the MongoDB deployment in MONGODB_TEST_URI and
// uses a throwaway database. Tests are skipped when the variable is unset, so
// the default suite stays hermetic.
func integrationStore(t *testing.T) *MongoUserStore {
	t.Helper()

	uri := strings.TrimSpace(os.Getenv("MONGODB_TEST_URI"))
	if uri == "" {
		t.Skip("MONGODB_TEST_URI is not set; skipping MongoDB integration test")
	}

	cfg := &Config{
		MongoURI:      uri,
		MongoDatabase: fmt.Sprintf("marketplace_test_%d", time.Now().UnixNano()),
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	connectCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := ConnectMongo(connectCtx, cfg, logger)
	if err != nil {
		t.Fatalf("connect mongodb: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()

		if err := db.Collection(usersCollection).Drop(cleanupCtx); err != nil {
			t.Logf("drop test collection: %v", err)
		}
		if err := db.Close(cleanupCtx); err != nil {
			t.Logf("close test database: %v", err)
		}
	})

	store := NewMongoUserStore(db)
	if err := store.EnsureIndexes(connectCtx); err != nil {
		t.Fatalf("ensure indexes: %v", err)
	}

	return store
}

func TestIntegrationRegisterCreatesUser(t *testing.T) {
	store := integrationStore(t)
	ctx := context.Background()

	user, created, err := store.Register(ctx, TelegramProfile{
		TelegramID: 1001, Username: "jamie", FirstName: "Jamie", LastName: "Rivera",
	})
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if !created {
		t.Error("Register() created = false, want true for a new user")
	}
	if user.Status != UserStatusActive {
		t.Errorf("Status = %q, want %q", user.Status, UserStatusActive)
	}
	if user.RegisteredAt.IsZero() || user.LastActiveAt.IsZero() {
		t.Error("timestamps were not stored")
	}

	stored, err := store.Get(ctx, 1001)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if stored.Username != "jamie" || stored.FirstName != "Jamie" || stored.LastName != "Rivera" {
		t.Errorf("stored profile = %+v, want the registered values", stored)
	}
}

func TestIntegrationRegisterIsIdempotent(t *testing.T) {
	store := integrationStore(t)
	ctx := context.Background()

	first, created, err := store.Register(ctx, TelegramProfile{TelegramID: 1002, FirstName: "Jamie", Username: "old"})
	if err != nil || !created {
		t.Fatalf("first Register() = (%v, %v), want a creation", err, created)
	}

	second, created, err := store.Register(ctx, TelegramProfile{TelegramID: 1002, FirstName: "Jamie", Username: "new"})
	if err != nil {
		t.Fatalf("second Register() error = %v", err)
	}
	if created {
		t.Error("second Register() created = true, want false for an existing user")
	}
	if second.Username != "new" {
		t.Errorf("Username = %q, want the refreshed value", second.Username)
	}
	if !second.RegisteredAt.Equal(first.RegisteredAt) {
		t.Errorf("RegisteredAt = %v, want it preserved as %v", second.RegisteredAt, first.RegisteredAt)
	}

	count, err := store.collection.CountDocuments(ctx, bson.D{})
	if err != nil {
		t.Fatalf("CountDocuments() error = %v", err)
	}
	if count != 1 {
		t.Errorf("document count = %d, want 1", count)
	}
}

func TestIntegrationBlockedStatusSurvivesReregistration(t *testing.T) {
	store := integrationStore(t)
	ctx := context.Background()

	if _, _, err := store.Register(ctx, TelegramProfile{TelegramID: 1003, FirstName: "Jamie"}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if _, err := store.SetStatus(ctx, 1003, UserStatusBlocked); err != nil {
		t.Fatalf("SetStatus() error = %v", err)
	}

	returning, created, err := store.Register(ctx, TelegramProfile{TelegramID: 1003, FirstName: "Jamie", LastName: "Rivera"})
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if created {
		t.Error("Register() created = true, want false")
	}
	if returning.Status != UserStatusBlocked {
		t.Errorf("Status = %q, want %q to survive re-registration", returning.Status, UserStatusBlocked)
	}
	if returning.LastName != "Rivera" {
		t.Errorf("LastName = %q, want the refreshed value", returning.LastName)
	}
}

func TestIntegrationUniqueIndexRejectsDuplicate(t *testing.T) {
	store := integrationStore(t)
	ctx := context.Background()

	if _, _, err := store.Register(ctx, TelegramProfile{TelegramID: 1004, FirstName: "Jamie"}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	_, err := store.collection.InsertOne(ctx, bson.D{{Key: "telegram_id", Value: int64(1004)}})
	if err == nil {
		t.Fatal("InsertOne() error = nil, want the unique index to reject a duplicate")
	}
	if !mongo.IsDuplicateKeyError(err) {
		t.Errorf("InsertOne() error = %v, want a duplicate key error", err)
	}
}

func TestIntegrationConcurrentRegistrationCreatesOneUser(t *testing.T) {
	store := integrationStore(t)
	ctx := context.Background()

	const workers = 8

	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			if _, _, err := store.Register(ctx, TelegramProfile{
				TelegramID: 1005,
				FirstName:  fmt.Sprintf("worker-%d", index),
			}); err != nil {
				errs <- err
			}
		}(i)
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("concurrent Register() error = %v", err)
	}

	count, err := store.collection.CountDocuments(ctx, bson.D{{Key: "telegram_id", Value: int64(1005)}})
	if err != nil {
		t.Fatalf("CountDocuments() error = %v", err)
	}
	if count != 1 {
		t.Errorf("document count = %d, want exactly 1", count)
	}
}

func TestIntegrationSetStatusUnknownUser(t *testing.T) {
	store := integrationStore(t)

	if _, err := store.SetStatus(context.Background(), 999999, UserStatusBlocked); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("SetStatus() error = %v, want ErrUserNotFound", err)
	}
}

func TestIntegrationGetUnknownUser(t *testing.T) {
	store := integrationStore(t)

	if _, err := store.Get(context.Background(), 999999); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("Get() error = %v, want ErrUserNotFound", err)
	}
}
