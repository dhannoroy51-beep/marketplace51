package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	productsCollection               = "products"
	productCategoryIndex             = "products_by_category"
	productAvailabilityIndex         = "products_by_availability"
	productCategoryAvailabilityIndex = "products_by_category_availability"
	productUniqueNameIndex           = "uniq_product_name_per_category"
	defaultProductPageLimit          = int64(20)
	maxProductPageLimit              = int64(100)
	productSearchMaxQueryLength      = 64
)

// MongoProductStore persists catalogue products and verifies that the category
// they point at exists before every write.
type MongoProductStore struct {
	products   *mongo.Collection
	categories *mongo.Collection
	now        func() time.Time
}

// NewMongoProductStore builds a store against the application database.
func NewMongoProductStore(db *Database) *MongoProductStore {
	return &MongoProductStore{
		products:   db.Collection(productsCollection),
		categories: db.Collection(categoriesCollection),
		now:        time.Now,
	}
}

// EnsureIndexes adds the lookup indexes used by browsing and search, plus the
// unique index that keeps a category free of duplicate product names.
func (s *MongoProductStore) EnsureIndexes(ctx context.Context) error {
	if s.products == nil {
		return errors.New("product store is not initialised")
	}

	models := []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "category_id", Value: 1}},
			Options: options.Index().SetName(productCategoryIndex),
		},
		{
			Keys:    bson.D{{Key: "availability", Value: 1}},
			Options: options.Index().SetName(productAvailabilityIndex),
		},
		{
			Keys:    bson.D{{Key: "category_id", Value: 1}, {Key: "availability", Value: 1}},
			Options: options.Index().SetName(productCategoryAvailabilityIndex),
		},
		{
			Keys:    bson.D{{Key: "category_id", Value: 1}, {Key: "name_key", Value: 1}},
			Options: options.Index().SetUnique(true).SetName(productUniqueNameIndex),
		},
	}

	if _, err := s.products.Indexes().CreateMany(ctx, models); err != nil {
		return fmt.Errorf("create indexes on %s: %w", productsCollection, err)
	}

	return nil
}

// Create inserts a product after validating it and confirming the category.
func (s *MongoProductStore) Create(ctx context.Context, in ProductInput) (Product, error) {
	if s.products == nil || s.categories == nil {
		return Product{}, errors.New("product store is not initialised")
	}

	in = in.Normalise()
	if err := in.Validate(); err != nil {
		return Product{}, err
	}
	if err := s.requireCategory(ctx, in.CategoryID); err != nil {
		return Product{}, err
	}

	now := s.timestamp()
	product := Product{
		ID:           bson.NewObjectID(),
		Name:         in.Name,
		NameKey:      in.NameKey(),
		Description:  in.Description,
		CategoryID:   in.CategoryID,
		Price:        in.Price,
		Currency:     in.Currency,
		ImageURL:     in.ImageURL,
		ProductType:  in.ProductType,
		DeliveryType: in.DeliveryType,
		Availability: in.Availability,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	if _, err := s.products.InsertOne(ctx, product); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return Product{}, fmt.Errorf("%w: %q", ErrProductDuplicate, in.Name)
		}
		return Product{}, fmt.Errorf("create product: %w", err)
	}

	return product, nil
}

// Update replaces the editable fields and stamps updated_at.
func (s *MongoProductStore) Update(ctx context.Context, id bson.ObjectID, in ProductInput) (Product, error) {
	if id.IsZero() {
		return Product{}, ErrProductNotFound
	}
	if s.products == nil || s.categories == nil {
		return Product{}, errors.New("product store is not initialised")
	}

	in = in.Normalise()
	if err := in.Validate(); err != nil {
		return Product{}, err
	}
	if err := s.requireCategory(ctx, in.CategoryID); err != nil {
		return Product{}, err
	}

	update := bson.D{{Key: "$set", Value: bson.D{
		{Key: "name", Value: in.Name},
		{Key: "name_key", Value: in.NameKey()},
		{Key: "description", Value: in.Description},
		{Key: "category_id", Value: in.CategoryID},
		{Key: "price", Value: in.Price},
		{Key: "currency", Value: in.Currency},
		{Key: "image_url", Value: in.ImageURL},
		{Key: "product_type", Value: in.ProductType},
		{Key: "delivery_type", Value: in.DeliveryType},
		{Key: "availability", Value: in.Availability},
		{Key: "updated_at", Value: s.timestamp()},
	}}}

	var product Product
	err := s.products.FindOneAndUpdate(ctx, bson.D{{Key: "_id", Value: id}}, update,
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&product)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Product{}, ErrProductNotFound
	}
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return Product{}, fmt.Errorf("%w: %q", ErrProductDuplicate, in.Name)
		}
		return Product{}, fmt.Errorf("update product: %w", err)
	}

	return product, nil
}

// UpdateAvailability toggles only the availability flag.
func (s *MongoProductStore) UpdateAvailability(ctx context.Context, id bson.ObjectID, availability ProductAvailability) (Product, error) {
	if id.IsZero() {
		return Product{}, ErrProductNotFound
	}
	if s.products == nil {
		return Product{}, errors.New("product store is not initialised")
	}
	if !availability.IsValid() {
		return Product{}, fmt.Errorf("%w: availability must be %q or %q",
			ErrInvalidProduct, ProductAvailabilityAvailable, ProductAvailabilityUnavailable)
	}

	update := bson.D{{Key: "$set", Value: bson.D{
		{Key: "availability", Value: availability},
		{Key: "updated_at", Value: s.timestamp()},
	}}}

	var product Product
	err := s.products.FindOneAndUpdate(ctx, bson.D{{Key: "_id", Value: id}}, update,
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&product)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Product{}, ErrProductNotFound
	}
	if err != nil {
		return Product{}, fmt.Errorf("update product availability: %w", err)
	}

	return product, nil
}

// Delete removes a product and returns the deleted document.
func (s *MongoProductStore) Delete(ctx context.Context, id bson.ObjectID) (Product, error) {
	if id.IsZero() {
		return Product{}, ErrProductNotFound
	}
	if s.products == nil {
		return Product{}, errors.New("product store is not initialised")
	}

	var product Product
	err := s.products.FindOneAndDelete(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&product)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Product{}, ErrProductNotFound
	}
	if err != nil {
		return Product{}, fmt.Errorf("delete product: %w", err)
	}

	return product, nil
}

// Get returns a product by ID.
func (s *MongoProductStore) Get(ctx context.Context, id bson.ObjectID) (Product, error) {
	if id.IsZero() {
		return Product{}, ErrProductNotFound
	}
	if s.products == nil {
		return Product{}, errors.New("product store is not initialised")
	}

	var product Product
	err := s.products.FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&product)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Product{}, ErrProductNotFound
	}
	if err != nil {
		return Product{}, fmt.Errorf("get product: %w", err)
	}

	return product, nil
}

// List returns products matching the filter, newest first.
func (s *MongoProductStore) List(ctx context.Context, filter ProductFilter) ([]Product, error) {
	if s.products == nil {
		return nil, errors.New("product store is not initialised")
	}

	filter.Query = strings.TrimSpace(filter.Query)
	if len(filter.Query) > productSearchMaxQueryLength {
		filter.Query = filter.Query[:productSearchMaxQueryLength]
	}

	opts := options.Find().
		SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}).
		SetLimit(normaliseLimit(filter.Limit))
	if filter.Offset > 0 {
		opts.SetSkip(filter.Offset)
	}

	cursor, err := s.products.Find(ctx, productFilterDocument(filter), opts)
	if err != nil {
		return nil, fmt.Errorf("list products: %w", err)
	}
	defer cursor.Close(ctx)

	products := make([]Product, 0, 8)
	if err := cursor.All(ctx, &products); err != nil {
		return nil, fmt.Errorf("decode products: %w", err)
	}

	return products, nil
}

// Search lists products whose name or description contains the query.
func (s *MongoProductStore) Search(ctx context.Context, filter ProductFilter) ([]Product, error) {
	if strings.TrimSpace(filter.Query) == "" {
		return []Product{}, nil
	}

	return s.List(ctx, filter)
}

// Count returns how many products match the filter.
func (s *MongoProductStore) Count(ctx context.Context, filter ProductFilter) (int64, error) {
	if s.products == nil {
		return 0, errors.New("product store is not initialised")
	}

	count, err := s.products.CountDocuments(ctx, productFilterDocument(filter))
	if err != nil {
		return 0, fmt.Errorf("count products: %w", err)
	}

	return count, nil
}

// CountByCategory reports how many products reference a category.
func (s *MongoProductStore) CountByCategory(ctx context.Context, categoryID bson.ObjectID) (int64, error) {
	return s.Count(ctx, ProductFilter{CategoryID: categoryID})
}

// ReassignCategory moves every product from one category to another.
func (s *MongoProductStore) ReassignCategory(ctx context.Context, from, to bson.ObjectID) (int64, error) {
	if s.products == nil {
		return 0, errors.New("product store is not initialised")
	}
	if from.IsZero() || to.IsZero() || from == to {
		return 0, fmt.Errorf("%w: source and target categories must differ", ErrInvalidProduct)
	}

	result, err := s.products.UpdateMany(ctx,
		bson.D{{Key: "category_id", Value: from}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "category_id", Value: to},
			{Key: "updated_at", Value: s.timestamp()},
		}}},
	)
	if err != nil {
		return 0, fmt.Errorf("reassign products: %w", err)
	}

	return result.ModifiedCount, nil
}

// DeleteByCategory removes every product in a category.
func (s *MongoProductStore) DeleteByCategory(ctx context.Context, categoryID bson.ObjectID) (int64, error) {
	if s.products == nil {
		return 0, errors.New("product store is not initialised")
	}
	if categoryID.IsZero() {
		return 0, fmt.Errorf("%w: category is required", ErrInvalidProduct)
	}

	result, err := s.products.DeleteMany(ctx, bson.D{{Key: "category_id", Value: categoryID}})
	if err != nil {
		return 0, fmt.Errorf("delete products by category: %w", err)
	}

	return result.DeletedCount, nil
}

func (s *MongoProductStore) timestamp() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

// requireCategory keeps referential integrity: a product always points at a
// category that exists.
func (s *MongoProductStore) requireCategory(ctx context.Context, categoryID bson.ObjectID) error {
	if categoryID.IsZero() {
		return fmt.Errorf("%w: category is required", ErrInvalidProduct)
	}

	err := s.categories.FindOne(ctx, bson.D{{Key: "_id", Value: categoryID}}).Err()
	if errors.Is(err, mongo.ErrNoDocuments) {
		return ErrCategoryNotFound
	}
	if err != nil {
		return fmt.Errorf("look up product category: %w", err)
	}

	return nil
}

func productFilterDocument(filter ProductFilter) bson.D {
	document := bson.D{}

	if !filter.CategoryID.IsZero() {
		document = append(document, bson.E{Key: "category_id", Value: filter.CategoryID})
	}
	if filter.Availability != "" {
		document = append(document, bson.E{Key: "availability", Value: filter.Availability})
	}
	if filter.Query != "" {
		// The query is escaped so a shopper cannot inject regex operators.
		pattern := bson.D{
			{Key: "$regex", Value: regexp.QuoteMeta(filter.Query)},
			{Key: "$options", Value: "i"},
		}
		document = append(document, bson.E{Key: "$or", Value: bson.A{
			bson.D{{Key: "name", Value: pattern}},
			bson.D{{Key: "description", Value: pattern}},
		}})
	}

	return document
}

// normaliseLimit applies the default page size and caps runaway requests.
func normaliseLimit(limit int64) int64 {
	switch {
	case limit <= 0:
		return defaultProductPageLimit
	case limit > maxProductPageLimit:
		return maxProductPageLimit
	default:
		return limit
	}
}
