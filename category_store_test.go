package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestCategoryStoreRejectsUninitialisedStore(t *testing.T) {
	store := &MongoCategoryStore{}
	ctx := context.Background()

	if _, err := store.Create(ctx, CategoryInput{Name: "Tech", Slug: "tech"}); err == nil {
		t.Error("Create() on an empty store returned no error")
	}
	if _, err := store.Get(ctx, bson.NewObjectID()); err == nil {
		t.Error("Get() on an empty store returned no error")
	}
	if _, err := store.List(ctx, CategoryFilter{}); err == nil {
		t.Error("List() on an empty store returned no error")
	}
	if _, err := store.Delete(ctx, bson.NewObjectID(), CategoryDeleteOptions{}); err == nil {
		t.Error("Delete() on an empty store returned no error")
	}
}

func TestCategoryStoreRejectsZeroIDs(t *testing.T) {
	store := NewMongoCategoryStore(nil)
	ctx := context.Background()

	if _, err := store.Get(ctx, bson.NilObjectID); !errors.Is(err, ErrCategoryNotFound) {
		t.Errorf("Get(zero) error = %v, want ErrCategoryNotFound", err)
	}
	if _, err := store.Update(ctx, bson.NilObjectID, CategoryInput{Name: "Tech", Slug: "tech"}); !errors.Is(err, ErrCategoryNotFound) {
		t.Errorf("Update(zero) error = %v, want ErrCategoryNotFound", err)
	}
}

// integrationCatalogue connects to MONGODB_TEST_URI and returns both catalogue
// stores backed by a throwaway database. Tests are skipped when it is unset.
func integrationCatalogue(t *testing.T) (*MongoCategoryStore, *MongoProductStore) {
	t.Helper()

	uri := strings.TrimSpace(os.Getenv("MONGODB_TEST_URI"))
	if uri == "" {
		t.Skip("MONGODB_TEST_URI is not set; skipping MongoDB integration test")
	}

	cfg := &Config{
		MongoURI:      uri,
		MongoDatabase: fmt.Sprintf("marketplace_catalogue_test_%d", time.Now().UnixNano()),
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := ConnectMongo(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("connect mongodb: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()

		for _, name := range []string{categoriesCollection, productsCollection} {
			if err := db.Collection(name).Drop(cleanupCtx); err != nil {
				t.Logf("drop %s: %v", name, err)
			}
		}
		if err := db.Close(cleanupCtx); err != nil {
			t.Logf("close test database: %v", err)
		}
	})

	categories := NewMongoCategoryStore(db)
	products := NewMongoProductStore(db)

	for _, ensure := range []func(context.Context) error{categories.EnsureIndexes, products.EnsureIndexes} {
		if err := ensure(ctx); err != nil {
			t.Fatalf("ensure indexes: %v", err)
		}
	}

	return categories, products
}

func TestIntegrationCategoryLifecycle(t *testing.T) {
	store, _ := integrationCatalogue(t)
	ctx := context.Background()

	created, err := store.Create(ctx, CategoryInput{Name: "Digital Art", Description: "Wallpapers"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if created.ID.IsZero() || created.Slug != "digital-art" || created.NameKey != "digital art" {
		t.Fatalf("created = %+v, want a persisted category", created)
	}
	if created.CreatedAt.IsZero() || !created.CreatedAt.Equal(created.UpdatedAt) {
		t.Errorf("timestamps = %v/%v, want equal and set", created.CreatedAt, created.UpdatedAt)
	}

	fetched, err := store.Get(ctx, created.ID)
	if err != nil || fetched.Name != "Digital Art" {
		t.Fatalf("Get() = %+v, error = %v", fetched, err)
	}

	bySlug, err := store.GetBySlug(ctx, "digital-art")
	if err != nil || bySlug.ID != created.ID {
		t.Fatalf("GetBySlug() = %+v, error = %v", bySlug, err)
	}

	if _, err := store.GetBySlug(ctx, "missing"); !errors.Is(err, ErrCategoryNotFound) {
		t.Errorf("GetBySlug(missing) error = %v, want ErrCategoryNotFound", err)
	}
}

func TestIntegrationCategoryRejectsDuplicates(t *testing.T) {
	store, _ := integrationCatalogue(t)
	ctx := context.Background()

	if _, err := store.Create(ctx, CategoryInput{Name: "Tech", Slug: "tech"}); err != nil {
		t.Fatalf("first Create() error = %v", err)
	}

	if _, err := store.Create(ctx, CategoryInput{Name: "tech", Slug: "other"}); !errors.Is(err, ErrCategoryDuplicate) {
		t.Errorf("duplicate name error = %v, want ErrCategoryDuplicate", err)
	}
	if _, err := store.Create(ctx, CategoryInput{Name: "Another", Slug: "tech"}); !errors.Is(err, ErrCategoryDuplicate) {
		t.Errorf("duplicate slug error = %v, want ErrCategoryDuplicate", err)
	}
}

func TestIntegrationCategoryUpdate(t *testing.T) {
	store, _ := integrationCatalogue(t)
	ctx := context.Background()

	created, err := store.Create(ctx, CategoryInput{Name: "Tech", Slug: "tech"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	time.Sleep(2 * time.Millisecond)

	updated, err := store.Update(ctx, created.ID, CategoryInput{
		Name:   "Technology",
		Slug:   "technology",
		Status: CategoryStatusInactive,
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if updated.Name != "Technology" || updated.NameKey != "technology" || updated.Status != CategoryStatusInactive {
		t.Errorf("updated = %+v, want the new values", updated)
	}
	if !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Errorf("UpdatedAt = %v, want it after %v", updated.UpdatedAt, created.UpdatedAt)
	}

	if _, err := store.Update(ctx, bson.NewObjectID(), CategoryInput{Name: "Gone", Slug: "gone"}); !errors.Is(err, ErrCategoryNotFound) {
		t.Errorf("Update(missing) error = %v, want ErrCategoryNotFound", err)
	}
}

func TestIntegrationCategoryListAndCount(t *testing.T) {
	store, _ := integrationCatalogue(t)
	ctx := context.Background()

	for _, input := range []CategoryInput{
		{Name: "Alpha", Slug: "alpha"},
		{Name: "Beta", Slug: "beta"},
		{Name: "Gamma", Slug: "gamma", Status: CategoryStatusInactive},
	} {
		if _, err := store.Create(ctx, input); err != nil {
			t.Fatalf("Create(%q) error = %v", input.Name, err)
		}
	}

	all, err := store.List(ctx, CategoryFilter{})
	if err != nil || len(all) != 3 {
		t.Fatalf("List() = %d categories, error = %v, want 3", len(all), err)
	}

	active, err := store.List(ctx, CategoryFilter{Status: CategoryStatusActive})
	if err != nil || len(active) != 2 {
		t.Fatalf("List(active) = %d categories, error = %v, want 2", len(active), err)
	}

	count, err := store.Count(ctx, CategoryFilter{Status: CategoryStatusInactive})
	if err != nil || count != 1 {
		t.Errorf("Count(inactive) = %d, error = %v, want 1", count, err)
	}

	paged, err := store.List(ctx, CategoryFilter{Limit: 1, Offset: 1})
	if err != nil || len(paged) != 1 {
		t.Errorf("List(paged) = %d categories, error = %v, want 1", len(paged), err)
	}
}

func TestIntegrationCategoryDeleteRules(t *testing.T) {
	categories, products := integrationCatalogue(t)
	ctx := context.Background()

	empty, err := categories.Create(ctx, CategoryInput{Name: "Empty", Slug: "empty"})
	if err != nil {
		t.Fatalf("Create(empty) error = %v", err)
	}
	if _, err := categories.Delete(ctx, empty.ID, CategoryDeleteOptions{}); err != nil {
		t.Fatalf("Delete(empty) error = %v", err)
	}
	if _, err := categories.Get(ctx, empty.ID); !errors.Is(err, ErrCategoryNotFound) {
		t.Errorf("Get(deleted) error = %v, want ErrCategoryNotFound", err)
	}

	source, err := categories.Create(ctx, CategoryInput{Name: "Source", Slug: "source"})
	if err != nil {
		t.Fatalf("Create(source) error = %v", err)
	}
	if _, err := products.Create(ctx, ProductInput{
		Name: "Pack", CategoryID: source.ID, Price: 500, Currency: "USD",
	}); err != nil {
		t.Fatalf("Create(product) error = %v", err)
	}

	if _, err := categories.Delete(ctx, source.ID, CategoryDeleteOptions{}); !errors.Is(err, ErrCategoryNotEmpty) {
		t.Errorf("Delete(non-empty) error = %v, want ErrCategoryNotEmpty", err)
	}

	target, err := categories.Create(ctx, CategoryInput{Name: "Target", Slug: "target"})
	if err != nil {
		t.Fatalf("Create(target) error = %v", err)
	}

	result, err := categories.Delete(ctx, source.ID, CategoryDeleteOptions{ReassignTo: target.ID})
	if err != nil {
		t.Fatalf("Delete(reassign) error = %v", err)
	}
	if result.ReassignedProducts != 1 {
		t.Errorf("ReassignedProducts = %d, want 1", result.ReassignedProducts)
	}

	moved, err := products.CountByCategory(ctx, target.ID)
	if err != nil || moved != 1 {
		t.Errorf("CountByCategory(target) = %d, error = %v, want 1", moved, err)
	}

	if _, err := categories.Delete(ctx, bson.NewObjectID(), CategoryDeleteOptions{}); !errors.Is(err, ErrCategoryNotFound) {
		t.Errorf("Delete(missing) error = %v, want ErrCategoryNotFound", err)
	}
}

func TestIntegrationCategoryCascadeDelete(t *testing.T) {
	categories, products := integrationCatalogue(t)
	ctx := context.Background()

	category, err := categories.Create(ctx, CategoryInput{Name: "Doomed", Slug: "doomed"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	for _, name := range []string{"One", "Two"} {
		if _, err := products.Create(ctx, ProductInput{
			Name: name, CategoryID: category.ID, Price: 100, Currency: "USD",
		}); err != nil {
			t.Fatalf("Create(%q) error = %v", name, err)
		}
	}

	result, err := categories.Delete(ctx, category.ID, CategoryDeleteOptions{CascadeProducts: true})
	if err != nil {
		t.Fatalf("Delete(cascade) error = %v", err)
	}
	if result.DeletedProducts != 2 {
		t.Errorf("DeletedProducts = %d, want 2", result.DeletedProducts)
	}

	if count, err := products.CountByCategory(ctx, category.ID); err != nil || count != 0 {
		t.Errorf("remaining products = %d, error = %v, want 0", count, err)
	}
}

func TestIntegrationCategoryRejectsInactiveReassignTarget(t *testing.T) {
	categories, products := integrationCatalogue(t)
	ctx := context.Background()

	source, err := categories.Create(ctx, CategoryInput{Name: "Source", Slug: "source"})
	if err != nil {
		t.Fatalf("Create(source) error = %v", err)
	}
	target, err := categories.Create(ctx, CategoryInput{Name: "Closed", Slug: "closed", Status: CategoryStatusInactive})
	if err != nil {
		t.Fatalf("Create(target) error = %v", err)
	}
	if _, err := products.Create(ctx, ProductInput{
		Name: "Pack", CategoryID: source.ID, Price: 100, Currency: "USD",
	}); err != nil {
		t.Fatalf("Create(product) error = %v", err)
	}

	if _, err := categories.Delete(ctx, source.ID, CategoryDeleteOptions{ReassignTo: target.ID}); !errors.Is(err, ErrInvalidCategory) {
		t.Errorf("Delete(reassign to inactive) error = %v, want ErrInvalidCategory", err)
	}
}
