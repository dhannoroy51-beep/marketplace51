package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestProductStoreRejectsUninitialisedStore(t *testing.T) {
	store := &MongoProductStore{}
	ctx := context.Background()

	if _, err := store.Create(ctx, ProductInput{Name: "Pack"}); err == nil {
		t.Error("Create() on an empty store returned no error")
	}
	if _, err := store.Get(ctx, bson.NewObjectID()); err == nil {
		t.Error("Get() on an empty store returned no error")
	}
	if _, err := store.List(ctx, ProductFilter{}); err == nil {
		t.Error("List() on an empty store returned no error")
	}
	if _, err := store.Delete(ctx, bson.NewObjectID()); err == nil {
		t.Error("Delete() on an empty store returned no error")
	}
}

func TestProductStoreRejectsZeroIDs(t *testing.T) {
	store := NewMongoProductStore(nil)
	ctx := context.Background()

	if _, err := store.Get(ctx, bson.NilObjectID); !errors.Is(err, ErrProductNotFound) {
		t.Errorf("Get(zero) error = %v, want ErrProductNotFound", err)
	}
	if _, err := store.UpdateAvailability(ctx, bson.NilObjectID, ProductAvailabilityAvailable); !errors.Is(err, ErrProductNotFound) {
		t.Errorf("UpdateAvailability(zero) error = %v, want ErrProductNotFound", err)
	}
	if _, err := store.Delete(ctx, bson.NilObjectID); !errors.Is(err, ErrProductNotFound) {
		t.Errorf("Delete(zero) error = %v, want ErrProductNotFound", err)
	}
}

func TestIntegrationProductLifecycle(t *testing.T) {
	categories, products := integrationCatalogue(t)
	ctx := context.Background()

	category, err := categories.Create(ctx, CategoryInput{Name: "Tech", Slug: "tech"})
	if err != nil {
		t.Fatalf("Create(category) error = %v", err)
	}

	created, err := products.Create(ctx, ProductInput{
		Name:        "Premium Pack",
		Description: "Everything you need",
		CategoryID:  category.ID,
		Price:       1250,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if created.NameKey != "premium pack" {
		t.Errorf("NameKey = %q", created.NameKey)
	}
	if created.Currency != "USD" || created.ProductType != ProductTypeDigital || created.Availability != ProductAvailabilityAvailable {
		t.Errorf("created = %+v, want the normalised defaults", created)
	}
	if created.CreatedAt.IsZero() || !created.CreatedAt.Equal(created.UpdatedAt) {
		t.Errorf("timestamps = %v/%v, want equal and set", created.CreatedAt, created.UpdatedAt)
	}

	fetched, err := products.Get(ctx, created.ID)
	if err != nil || fetched.Name != "Premium Pack" {
		t.Fatalf("Get() = %+v, error = %v", fetched, err)
	}

	if _, err := products.Get(ctx, bson.NewObjectID()); !errors.Is(err, ErrProductNotFound) {
		t.Errorf("Get(missing) error = %v, want ErrProductNotFound", err)
	}

	deleted, err := products.Delete(ctx, created.ID)
	if err != nil || deleted.ID != created.ID {
		t.Fatalf("Delete() = %+v, error = %v", deleted, err)
	}
	if _, err := products.Get(ctx, created.ID); !errors.Is(err, ErrProductNotFound) {
		t.Errorf("Get(deleted) error = %v, want ErrProductNotFound", err)
	}
}

func TestIntegrationProductRequiresExistingCategory(t *testing.T) {
	_, products := integrationCatalogue(t)
	ctx := context.Background()

	_, err := products.Create(ctx, ProductInput{
		Name:       "Orphan",
		CategoryID: bson.NewObjectID(),
		Price:      100,
	})
	if !errors.Is(err, ErrCategoryNotFound) {
		t.Errorf("Create(unknown category) error = %v, want ErrCategoryNotFound", err)
	}
}

func TestIntegrationProductRejectsDuplicatesWithinCategory(t *testing.T) {
	categories, products := integrationCatalogue(t)
	ctx := context.Background()

	first, err := categories.Create(ctx, CategoryInput{Name: "Tech", Slug: "tech"})
	if err != nil {
		t.Fatalf("Create(first category) error = %v", err)
	}
	second, err := categories.Create(ctx, CategoryInput{Name: "Art", Slug: "art"})
	if err != nil {
		t.Fatalf("Create(second category) error = %v", err)
	}

	if _, err := products.Create(ctx, ProductInput{Name: "Pack", CategoryID: first.ID, Price: 100}); err != nil {
		t.Fatalf("first Create() error = %v", err)
	}

	if _, err := products.Create(ctx, ProductInput{Name: "pack", CategoryID: first.ID, Price: 200}); !errors.Is(err, ErrProductDuplicate) {
		t.Errorf("duplicate in same category error = %v, want ErrProductDuplicate", err)
	}

	if _, err := products.Create(ctx, ProductInput{Name: "Pack", CategoryID: second.ID, Price: 300}); err != nil {
		t.Errorf("same name in another category error = %v, want nil", err)
	}
}

func TestIntegrationProductUpdate(t *testing.T) {
	categories, products := integrationCatalogue(t)
	ctx := context.Background()

	category, err := categories.Create(ctx, CategoryInput{Name: "Tech", Slug: "tech"})
	if err != nil {
		t.Fatalf("Create(category) error = %v", err)
	}
	created, err := products.Create(ctx, ProductInput{Name: "Pack", CategoryID: category.ID, Price: 100})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	time.Sleep(2 * time.Millisecond)

	updated, err := products.Update(ctx, created.ID, ProductInput{
		Name:         "Pack Deluxe",
		Description:  "Bigger",
		CategoryID:   category.ID,
		Price:        2500,
		Currency:     "EUR",
		DeliveryType: DeliveryTypeDownloadLink,
		Availability: ProductAvailabilityUnavailable,
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if updated.Name != "Pack Deluxe" || updated.Price != 2500 || updated.Currency != "EUR" {
		t.Errorf("updated = %+v, want the new values", updated)
	}
	if updated.DeliveryType != DeliveryTypeDownloadLink || updated.Availability != ProductAvailabilityUnavailable {
		t.Errorf("updated = %+v, want the new delivery and availability", updated)
	}
	if !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Errorf("UpdatedAt = %v, want it after %v", updated.UpdatedAt, created.UpdatedAt)
	}

	toggled, err := products.UpdateAvailability(ctx, created.ID, ProductAvailabilityAvailable)
	if err != nil || !toggled.IsAvailable() {
		t.Fatalf("UpdateAvailability() = %+v, error = %v", toggled, err)
	}

	if _, err := products.Update(ctx, bson.NewObjectID(), ProductInput{
		Name: "Gone", CategoryID: category.ID, Price: 100,
	}); !errors.Is(err, ErrProductNotFound) {
		t.Errorf("Update(missing) error = %v, want ErrProductNotFound", err)
	}
}

func TestIntegrationProductFiltersAndPaging(t *testing.T) {
	categories, products := integrationCatalogue(t)
	ctx := context.Background()

	tech, err := categories.Create(ctx, CategoryInput{Name: "Tech", Slug: "tech"})
	if err != nil {
		t.Fatalf("Create(tech) error = %v", err)
	}
	art, err := categories.Create(ctx, CategoryInput{Name: "Art", Slug: "art"})
	if err != nil {
		t.Fatalf("Create(art) error = %v", err)
	}

	inputs := []ProductInput{
		{Name: "Wallpaper Pack", CategoryID: tech.ID, Price: 100},
		{Name: "Icon Pack", CategoryID: tech.ID, Price: 200},
		{Name: "Brush Set", Description: "wallpaper friendly brushes", CategoryID: art.ID, Price: 300},
		{Name: "Old Pack", CategoryID: tech.ID, Price: 400, Availability: ProductAvailabilityUnavailable},
	}
	for _, input := range inputs {
		if _, err := products.Create(ctx, input); err != nil {
			t.Fatalf("Create(%q) error = %v", input.Name, err)
		}
	}

	available, err := products.List(ctx, ProductFilter{Availability: ProductAvailabilityAvailable})
	if err != nil || len(available) != 3 {
		t.Fatalf("List(available) = %d products, error = %v, want 3", len(available), err)
	}

	inArt, err := products.List(ctx, ProductFilter{CategoryID: art.ID})
	if err != nil || len(inArt) != 1 || inArt[0].Name != "Brush Set" {
		t.Fatalf("List(art) = %+v, error = %v, want the brush set", inArt, err)
	}

	search, err := products.Search(ctx, ProductFilter{Query: "pack"})
	if err != nil || len(search) != 3 {
		t.Errorf("Search(pack) = %d products, error = %v, want 3", len(search), err)
	}

	descriptionMatch, err := products.Search(ctx, ProductFilter{Query: "friendly"})
	if err != nil || len(descriptionMatch) != 1 || descriptionMatch[0].Name != "Brush Set" {
		t.Errorf("Search(description) = %+v, error = %v, want the brush set", descriptionMatch, err)
	}

	literal, err := products.Search(ctx, ProductFilter{Query: ".*"})
	if err != nil || len(literal) != 0 {
		t.Errorf("Search(.*) = %d products, error = %v, want none", len(literal), err)
	}

	blank, err := products.Search(ctx, ProductFilter{Query: "   "})
	if err != nil || len(blank) != 0 {
		t.Errorf("Search(blank) = %d products, error = %v, want none", len(blank), err)
	}

	firstPage, err := products.List(ctx, ProductFilter{Limit: 2})
	if err != nil || len(firstPage) != 2 {
		t.Fatalf("List(limit 2) = %d products, error = %v, want 2", len(firstPage), err)
	}

	secondPage, err := products.List(ctx, ProductFilter{Limit: 2, Offset: 2})
	if err != nil || len(secondPage) != 2 {
		t.Fatalf("List(offset 2) = %d products, error = %v, want 2", len(secondPage), err)
	}
	if firstPage[0].ID == secondPage[0].ID {
		t.Error("pagination returned the same product on both pages")
	}

	if count, err := products.Count(ctx, ProductFilter{}); err != nil || count != 4 {
		t.Errorf("Count() = %d, error = %v, want 4", count, err)
	}
	if count, err := products.CountByCategory(ctx, tech.ID); err != nil || count != 3 {
		t.Errorf("CountByCategory(tech) = %d, error = %v, want 3", count, err)
	}
}

func TestIntegrationProductBulkCategoryChanges(t *testing.T) {
	categories, products := integrationCatalogue(t)
	ctx := context.Background()

	from, err := categories.Create(ctx, CategoryInput{Name: "From", Slug: "from"})
	if err != nil {
		t.Fatalf("Create(from) error = %v", err)
	}
	to, err := categories.Create(ctx, CategoryInput{Name: "To", Slug: "to"})
	if err != nil {
		t.Fatalf("Create(to) error = %v", err)
	}

	for _, name := range []string{"One", "Two"} {
		if _, err := products.Create(ctx, ProductInput{Name: name, CategoryID: from.ID, Price: 100}); err != nil {
			t.Fatalf("Create(%q) error = %v", name, err)
		}
	}

	moved, err := products.ReassignCategory(ctx, from.ID, to.ID)
	if err != nil || moved != 2 {
		t.Fatalf("ReassignCategory() = %d, error = %v, want 2", moved, err)
	}
	if count, err := products.CountByCategory(ctx, to.ID); err != nil || count != 2 {
		t.Errorf("CountByCategory(to) = %d, error = %v, want 2", count, err)
	}

	if _, err := products.ReassignCategory(ctx, from.ID, from.ID); err == nil {
		t.Error("ReassignCategory(same category) returned no error")
	}

	deleted, err := products.DeleteByCategory(ctx, to.ID)
	if err != nil || deleted != 2 {
		t.Fatalf("DeleteByCategory() = %d, error = %v, want 2", deleted, err)
	}
	if count, err := products.Count(ctx, ProductFilter{}); err != nil || count != 0 {
		t.Errorf("remaining products = %d, error = %v, want 0", count, err)
	}
}
