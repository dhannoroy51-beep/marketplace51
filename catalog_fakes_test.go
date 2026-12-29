package main

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// fakeCatalogData is shared by the in-memory category and product stores so a
// category delete can see the products that reference it.
type fakeCatalogData struct {
	mu         sync.Mutex
	categories map[bson.ObjectID]Category
	products   map[bson.ObjectID]Product

	createCategoryErr error
	updateCategoryErr error
	createProductErr  error
	updateProductErr  error
	listProductsErr   error
}

func newFakeCatalog() (*fakeCategoryStore, *fakeProductStore) {
	data := &fakeCatalogData{
		categories: make(map[bson.ObjectID]Category),
		products:   make(map[bson.ObjectID]Product),
	}

	return &fakeCategoryStore{data: data}, &fakeProductStore{data: data}
}

type fakeCategoryStore struct {
	data *fakeCatalogData
}

func (f *fakeCategoryStore) Create(_ context.Context, in CategoryInput) (Category, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	if f.data.createCategoryErr != nil {
		return Category{}, f.data.createCategoryErr
	}

	in = in.Normalise()
	if err := in.Validate(); err != nil {
		return Category{}, err
	}
	if err := f.duplicateLocked(in, bson.NilObjectID); err != nil {
		return Category{}, err
	}

	now := time.Now().UTC()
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
	f.data.categories[category.ID] = category

	return category, nil
}

func (f *fakeCategoryStore) Update(_ context.Context, id bson.ObjectID, in CategoryInput) (Category, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	if f.data.updateCategoryErr != nil {
		return Category{}, f.data.updateCategoryErr
	}

	existing, ok := f.data.categories[id]
	if !ok {
		return Category{}, ErrCategoryNotFound
	}

	in = in.Normalise()
	if err := in.Validate(); err != nil {
		return Category{}, err
	}
	if err := f.duplicateLocked(in, id); err != nil {
		return Category{}, err
	}

	existing.Name = in.Name
	existing.NameKey = in.NameKey()
	existing.Slug = in.Slug
	existing.Description = in.Description
	existing.Status = in.Status
	existing.UpdatedAt = time.Now().UTC()
	f.data.categories[id] = existing

	return existing, nil
}

func (f *fakeCategoryStore) Delete(_ context.Context, id bson.ObjectID, opts CategoryDeleteOptions) (CategoryDeleteResult, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	category, ok := f.data.categories[id]
	if !ok {
		return CategoryDeleteResult{}, ErrCategoryNotFound
	}

	result := CategoryDeleteResult{Category: category}

	var productIDs []bson.ObjectID
	for productID, product := range f.data.products {
		if product.CategoryID == id {
			productIDs = append(productIDs, productID)
		}
	}

	switch {
	case len(productIDs) == 0:
	case !opts.ReassignTo.IsZero() && opts.ReassignTo != id:
		target, ok := f.data.categories[opts.ReassignTo]
		if !ok {
			return CategoryDeleteResult{}, ErrCategoryNotFound
		}
		if !target.IsActive() {
			return CategoryDeleteResult{}, ErrInvalidCategory
		}
		for _, productID := range productIDs {
			product := f.data.products[productID]
			product.CategoryID = target.ID
			f.data.products[productID] = product
		}
		result.ReassignedProducts = int64(len(productIDs))
	case opts.CascadeProducts:
		for _, productID := range productIDs {
			delete(f.data.products, productID)
		}
		result.DeletedProducts = int64(len(productIDs))
	default:
		return CategoryDeleteResult{}, ErrCategoryNotEmpty
	}

	delete(f.data.categories, id)

	return result, nil
}

func (f *fakeCategoryStore) Get(_ context.Context, id bson.ObjectID) (Category, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	category, ok := f.data.categories[id]
	if !ok {
		return Category{}, ErrCategoryNotFound
	}

	return category, nil
}

func (f *fakeCategoryStore) GetBySlug(_ context.Context, slug string) (Category, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	slug = Slugify(slug)
	for _, category := range f.data.categories {
		if category.Slug == slug {
			return category, nil
		}
	}

	return Category{}, ErrCategoryNotFound
}

func (f *fakeCategoryStore) List(_ context.Context, filter CategoryFilter) ([]Category, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	categories := make([]Category, 0, len(f.data.categories))
	for _, category := range f.data.categories {
		if filter.Status != "" && category.Status != filter.Status {
			continue
		}
		categories = append(categories, category)
	}

	sort.Slice(categories, func(i, j int) bool { return categories[i].NameKey < categories[j].NameKey })

	return applyWindow(categories, filter.Limit, filter.Offset), nil
}

func (f *fakeCategoryStore) Count(_ context.Context, filter CategoryFilter) (int64, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	var count int64
	for _, category := range f.data.categories {
		if filter.Status != "" && category.Status != filter.Status {
			continue
		}
		count++
	}

	return count, nil
}

func (f *fakeCategoryStore) duplicateLocked(in CategoryInput, ignore bson.ObjectID) error {
	for id, category := range f.data.categories {
		if id == ignore {
			continue
		}
		if category.Slug == in.Slug {
			return ErrCategoryDuplicate
		}
		if category.NameKey == in.NameKey() {
			return ErrCategoryDuplicate
		}
	}

	return nil
}

type fakeProductStore struct {
	data *fakeCatalogData
}

func (f *fakeProductStore) Create(_ context.Context, in ProductInput) (Product, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	if f.data.createProductErr != nil {
		return Product{}, f.data.createProductErr
	}

	in = in.Normalise()
	if err := in.Validate(); err != nil {
		return Product{}, err
	}
	if _, ok := f.data.categories[in.CategoryID]; !ok {
		return Product{}, ErrCategoryNotFound
	}
	if f.duplicateNameLocked(in, bson.NilObjectID) != nil {
		return Product{}, ErrProductDuplicate
	}

	now := time.Now().UTC()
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
	f.data.products[product.ID] = product

	return product, nil
}

func (f *fakeProductStore) Update(_ context.Context, id bson.ObjectID, in ProductInput) (Product, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	if f.data.updateProductErr != nil {
		return Product{}, f.data.updateProductErr
	}

	existing, ok := f.data.products[id]
	if !ok {
		return Product{}, ErrProductNotFound
	}

	in = in.Normalise()
	if err := in.Validate(); err != nil {
		return Product{}, err
	}
	if _, ok := f.data.categories[in.CategoryID]; !ok {
		return Product{}, ErrCategoryNotFound
	}
	if f.duplicateNameLocked(in, id) != nil {
		return Product{}, ErrProductDuplicate
	}

	existing.Name = in.Name
	existing.NameKey = in.NameKey()
	existing.Description = in.Description
	existing.CategoryID = in.CategoryID
	existing.Price = in.Price
	existing.Currency = in.Currency
	existing.ImageURL = in.ImageURL
	existing.ProductType = in.ProductType
	existing.DeliveryType = in.DeliveryType
	existing.Availability = in.Availability
	existing.UpdatedAt = time.Now().UTC()
	f.data.products[id] = existing

	return existing, nil
}

func (f *fakeProductStore) UpdateAvailability(_ context.Context, id bson.ObjectID, availability ProductAvailability) (Product, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	product, ok := f.data.products[id]
	if !ok {
		return Product{}, ErrProductNotFound
	}
	if !availability.IsValid() {
		return Product{}, ErrInvalidProduct
	}

	product.Availability = availability
	product.UpdatedAt = time.Now().UTC()
	f.data.products[id] = product

	return product, nil
}

func (f *fakeProductStore) Delete(_ context.Context, id bson.ObjectID) (Product, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	product, ok := f.data.products[id]
	if !ok {
		return Product{}, ErrProductNotFound
	}
	delete(f.data.products, id)

	return product, nil
}

func (f *fakeProductStore) Get(_ context.Context, id bson.ObjectID) (Product, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	product, ok := f.data.products[id]
	if !ok {
		return Product{}, ErrProductNotFound
	}

	return product, nil
}

func (f *fakeProductStore) List(_ context.Context, filter ProductFilter) ([]Product, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	if f.data.listProductsErr != nil {
		return nil, f.data.listProductsErr
	}

	products := make([]Product, 0, len(f.data.products))
	for _, product := range f.data.products {
		if !matchesProductFilter(product, filter) {
			continue
		}
		products = append(products, product)
	}

	sort.Slice(products, func(i, j int) bool { return products[i].CreatedAt.After(products[j].CreatedAt) })

	return applyWindow(products, normaliseLimit(filter.Limit), filter.Offset), nil
}

func (f *fakeProductStore) Search(ctx context.Context, filter ProductFilter) ([]Product, error) {
	if strings.TrimSpace(filter.Query) == "" {
		return []Product{}, nil
	}

	return f.List(ctx, filter)
}

func (f *fakeProductStore) Count(_ context.Context, filter ProductFilter) (int64, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	if f.data.listProductsErr != nil {
		return 0, f.data.listProductsErr
	}

	var count int64
	for _, product := range f.data.products {
		if matchesProductFilter(product, filter) {
			count++
		}
	}

	return count, nil
}

func (f *fakeProductStore) CountByCategory(_ context.Context, categoryID bson.ObjectID) (int64, error) {
	return f.Count(context.Background(), ProductFilter{CategoryID: categoryID})
}

func (f *fakeProductStore) ReassignCategory(_ context.Context, from, to bson.ObjectID) (int64, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	if from.IsZero() || to.IsZero() || from == to {
		return 0, ErrInvalidProduct
	}

	var moved int64
	for id, product := range f.data.products {
		if product.CategoryID != from {
			continue
		}
		product.CategoryID = to
		f.data.products[id] = product
		moved++
	}

	return moved, nil
}

func (f *fakeProductStore) DeleteByCategory(_ context.Context, categoryID bson.ObjectID) (int64, error) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	var deleted int64
	for id, product := range f.data.products {
		if product.CategoryID != categoryID {
			continue
		}
		delete(f.data.products, id)
		deleted++
	}

	return deleted, nil
}

func (f *fakeProductStore) duplicateNameLocked(in ProductInput, ignore bson.ObjectID) error {
	for id, product := range f.data.products {
		if id == ignore {
			continue
		}
		if product.CategoryID == in.CategoryID && product.NameKey == in.NameKey() {
			return ErrProductDuplicate
		}
	}

	return nil
}

func (f *fakeProductStore) seed(products ...Product) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	for _, product := range products {
		if product.CreatedAt.IsZero() {
			product.CreatedAt = time.Now().UTC()
		}
		product.UpdatedAt = product.CreatedAt
		f.data.products[product.ID] = product
	}
}

func (f *fakeCategoryStore) seed(categories ...Category) {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	for _, category := range categories {
		if category.Status == "" {
			category.Status = CategoryStatusActive
		}
		if category.NameKey == "" {
			category.NameKey = NormaliseNameKey(category.Name)
		}
		if category.Slug == "" {
			category.Slug = Slugify(category.Name)
		}
		if category.CreatedAt.IsZero() {
			category.CreatedAt = time.Now().UTC()
		}
		category.UpdatedAt = category.CreatedAt
		f.data.categories[category.ID] = category
	}
}

func (f *fakeProductStore) count() int {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	return len(f.data.products)
}

func (f *fakeCategoryStore) count() int {
	f.data.mu.Lock()
	defer f.data.mu.Unlock()

	return len(f.data.categories)
}

func matchesProductFilter(product Product, filter ProductFilter) bool {
	if !filter.CategoryID.IsZero() && product.CategoryID != filter.CategoryID {
		return false
	}
	if filter.Availability != "" && product.Availability != filter.Availability {
		return false
	}
	if query := strings.ToLower(strings.TrimSpace(filter.Query)); query != "" {
		if !strings.Contains(strings.ToLower(product.Name), query) &&
			!strings.Contains(strings.ToLower(product.Description), query) {
			return false
		}
	}

	return true
}

func applyWindow[T any](items []T, limit, offset int64) []T {
	if offset >= int64(len(items)) {
		return []T{}
	}
	items = items[offset:]
	if limit > 0 && int64(len(items)) > limit {
		items = items[:limit]
	}

	return items
}

// fakeCatalogError is used by tests that need a store failure.
var errFakeCatalog = errors.New("fake catalogue failure")
