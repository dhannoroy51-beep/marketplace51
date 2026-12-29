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
	categoriesCollection = "categories"
	categorySlugIndex    = "uniq_category_slug"
	categoryNameKeyIndex = "uniq_category_name_key"
	categoryStatusIndex  = "category_by_status"
)

// MongoCategoryStore persists categories and guards the products that point at
// them, so a delete can never orphan a product.
type MongoCategoryStore struct {
	categories *mongo.Collection
	products   *mongo.Collection
	now        func() time.Time
}

// NewMongoCategoryStore builds a store against the application database.
func NewMongoCategoryStore(db *Database) *MongoCategoryStore {
	return &MongoCategoryStore{
		categories: db.Collection(categoriesCollection),
		products:   db.Collection(productsCollection),
		now:        time.Now,
	}
}

// EnsureIndexes makes slugs and normalised names unique, which is what stops
// duplicate categories under concurrent writes.
func (s *MongoCategoryStore) EnsureIndexes(ctx context.Context) error {
	if s.categories == nil {
		return errors.New("category store is not initialised")
	}

	models := []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "slug", Value: 1}},
			Options: options.Index().SetUnique(true).SetName(categorySlugIndex),
		},
		{
			Keys:    bson.D{{Key: "name_key", Value: 1}},
			Options: options.Index().SetUnique(true).SetName(categoryNameKeyIndex),
		},
		{
			Keys:    bson.D{{Key: "status", Value: 1}},
			Options: options.Index().SetName(categoryStatusIndex),
		},
	}

	if _, err := s.categories.Indexes().CreateMany(ctx, models); err != nil {
		return fmt.Errorf("create indexes on %s: %w", categoriesCollection, err)
	}

	return nil
}

// Create inserts a category after normalising and validating the input.
func (s *MongoCategoryStore) Create(ctx context.Context, in CategoryInput) (Category, error) {
	if s.categories == nil {
		return Category{}, errors.New("category store is not initialised")
	}

	in = in.Normalise()
	if err := in.Validate(); err != nil {
		return Category{}, err
	}

	now := s.timestamp()
	category := Category{
		ID:          bson.NewObjectID(),
		Name:        in.Name,
		NameKey:     in.NameKey(),
		Slug:        in.Slug,
		Description: in.Description,
		Status:      in.Status,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	if _, err := s.categories.InsertOne(ctx, category); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return Category{}, s.duplicateError(ctx, in)
		}
		return Category{}, fmt.Errorf("create category: %w", err)
	}

	return category, nil
}

// Update replaces the editable fields and stamps updated_at.
func (s *MongoCategoryStore) Update(ctx context.Context, id bson.ObjectID, in CategoryInput) (Category, error) {
	if id.IsZero() {
		return Category{}, ErrCategoryNotFound
	}
	if s.categories == nil {
		return Category{}, errors.New("category store is not initialised")
	}

	in = in.Normalise()
	if err := in.Validate(); err != nil {
		return Category{}, err
	}

	update := bson.D{{Key: "$set", Value: bson.D{
		{Key: "name", Value: in.Name},
		{Key: "name_key", Value: in.NameKey()},
		{Key: "slug", Value: in.Slug},
		{Key: "description", Value: in.Description},
		{Key: "status", Value: in.Status},
		{Key: "updated_at", Value: s.timestamp()},
	}}}

	var category Category
	err := s.categories.FindOneAndUpdate(ctx, bson.D{{Key: "_id", Value: id}}, update,
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&category)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Category{}, ErrCategoryNotFound
	}
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return Category{}, s.duplicateError(ctx, in)
		}
		return Category{}, fmt.Errorf("update category: %w", err)
	}

	return category, nil
}

// Delete removes a category. A category that still contains products is
// refused unless the caller explicitly reassigns them or cascades the delete.
func (s *MongoCategoryStore) Delete(ctx context.Context, id bson.ObjectID, opts CategoryDeleteOptions) (CategoryDeleteResult, error) {
	if id.IsZero() {
		return CategoryDeleteResult{}, ErrCategoryNotFound
	}
	if s.categories == nil || s.products == nil {
		return CategoryDeleteResult{}, errors.New("category store is not initialised")
	}

	category, err := s.Get(ctx, id)
	if err != nil {
		return CategoryDeleteResult{}, err
	}

	result := CategoryDeleteResult{Category: category}
	now := s.timestamp()

	productFilter := bson.D{{Key: "category_id", Value: id}}

	productCount, err := s.products.CountDocuments(ctx, productFilter)
	if err != nil {
		return CategoryDeleteResult{}, fmt.Errorf("count products in category: %w", err)
	}

	switch {
	case productCount == 0:
		// Nothing references the category, it is safe to remove.

	case !opts.ReassignTo.IsZero() && opts.ReassignTo != id:
		target, err := s.Get(ctx, opts.ReassignTo)
		if err != nil {
			return CategoryDeleteResult{}, err
		}
		if !target.IsActive() {
			return CategoryDeleteResult{}, fmt.Errorf("%w: target category %q is inactive", ErrInvalidCategory, target.Name)
		}

		moved, err := s.products.UpdateMany(ctx, productFilter, bson.D{{Key: "$set", Value: bson.D{
			{Key: "category_id", Value: target.ID},
			{Key: "updated_at", Value: now},
		}}})
		if err != nil {
			return CategoryDeleteResult{}, fmt.Errorf("reassign products: %w", err)
		}
		result.ReassignedProducts = moved.ModifiedCount

	case opts.CascadeProducts:
		deleted, err := s.products.DeleteMany(ctx, productFilter)
		if err != nil {
			return CategoryDeleteResult{}, fmt.Errorf("delete products in category: %w", err)
		}
		result.DeletedProducts = deleted.DeletedCount

	default:
		return CategoryDeleteResult{}, fmt.Errorf("%w: %d products", ErrCategoryNotEmpty, productCount)
	}

	deleted, err := s.categories.DeleteOne(ctx, bson.D{{Key: "_id", Value: id}})
	if err != nil {
		return CategoryDeleteResult{}, fmt.Errorf("delete category: %w", err)
	}
	if deleted.DeletedCount == 0 {
		return CategoryDeleteResult{}, ErrCategoryNotFound
	}

	return result, nil
}

// Get returns a category by ID.
func (s *MongoCategoryStore) Get(ctx context.Context, id bson.ObjectID) (Category, error) {
	if id.IsZero() {
		return Category{}, ErrCategoryNotFound
	}
	if s.categories == nil {
		return Category{}, errors.New("category store is not initialised")
	}

	var category Category
	err := s.categories.FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&category)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Category{}, ErrCategoryNotFound
	}
	if err != nil {
		return Category{}, fmt.Errorf("get category: %w", err)
	}

	return category, nil
}

// GetBySlug returns a category by its URL slug.
func (s *MongoCategoryStore) GetBySlug(ctx context.Context, slug string) (Category, error) {
	if s.categories == nil {
		return Category{}, errors.New("category store is not initialised")
	}

	slug = Slugify(slug)
	if slug == "" {
		return Category{}, ErrCategoryNotFound
	}

	var category Category
	err := s.categories.FindOne(ctx, bson.D{{Key: "slug", Value: slug}}).Decode(&category)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Category{}, ErrCategoryNotFound
	}
	if err != nil {
		return Category{}, fmt.Errorf("get category by slug: %w", err)
	}

	return category, nil
}

// List returns categories ordered by name.
func (s *MongoCategoryStore) List(ctx context.Context, filter CategoryFilter) ([]Category, error) {
	if s.categories == nil {
		return nil, errors.New("category store is not initialised")
	}

	opts := options.Find().SetSort(bson.D{{Key: "name_key", Value: 1}, {Key: "_id", Value: 1}})
	if filter.Limit > 0 {
		opts.SetLimit(normaliseLimit(filter.Limit))
	}
	if filter.Offset > 0 {
		opts.SetSkip(filter.Offset)
	}

	cursor, err := s.categories.Find(ctx, categoryFilterDocument(filter), opts)
	if err != nil {
		return nil, fmt.Errorf("list categories: %w", err)
	}
	defer cursor.Close(ctx)

	categories := make([]Category, 0, 8)
	if err := cursor.All(ctx, &categories); err != nil {
		return nil, fmt.Errorf("decode categories: %w", err)
	}

	return categories, nil
}

// Count returns how many categories match the filter.
func (s *MongoCategoryStore) Count(ctx context.Context, filter CategoryFilter) (int64, error) {
	if s.categories == nil {
		return 0, errors.New("category store is not initialised")
	}

	count, err := s.categories.CountDocuments(ctx, categoryFilterDocument(filter))
	if err != nil {
		return 0, fmt.Errorf("count categories: %w", err)
	}

	return count, nil
}

func (s *MongoCategoryStore) timestamp() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

// duplicateError turns a unique-index violation into a message naming the
// conflicting field, which is what the admin needs to fix it.
func (s *MongoCategoryStore) duplicateError(ctx context.Context, in CategoryInput) error {
	if _, err := s.GetBySlug(ctx, in.Slug); err == nil {
		return fmt.Errorf("%w: slug %q is already used", ErrCategoryDuplicate, in.Slug)
	}

	var existing Category
	err := s.categories.FindOne(ctx, bson.D{{Key: "name_key", Value: in.NameKey()}}).Decode(&existing)
	if err == nil {
		return fmt.Errorf("%w: name %q is already used", ErrCategoryDuplicate, in.Name)
	}

	return ErrCategoryDuplicate
}

func categoryFilterDocument(filter CategoryFilter) bson.D {
	document := bson.D{}
	if filter.Status != "" {
		document = append(document, bson.E{Key: "status", Value: filter.Status})
	}
	return document
}
