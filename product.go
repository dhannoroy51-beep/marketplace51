package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// ProductType distinguishes the kinds of goods the marketplace sells. Only
// digital goods exist today; the type keeps the door open for physical goods.
type ProductType string

const (
	ProductTypeDigital ProductType = "digital"
)

// DeliveryType describes how a purchased product will be handed over. Phase 3
// stores the choice only; delivery itself arrives in a later phase.
type DeliveryType string

const (
	// DeliveryTypeZipFile is a packaged archive delivered by the bot.
	DeliveryTypeZipFile DeliveryType = "zip_file"
	// DeliveryTypeDownloadLink is a secure, expiring download URL.
	DeliveryTypeDownloadLink DeliveryType = "download_link"
)

// ProductAvailability controls whether shoppers can see and buy a product.
type ProductAvailability string

const (
	ProductAvailabilityAvailable   ProductAvailability = "available"
	ProductAvailabilityUnavailable ProductAvailability = "unavailable"
)

const (
	minProductNameLength        = 2
	maxProductNameLength        = 100
	maxProductDescriptionLength = 2000
	maxProductPriceMinor        = 1_000_000_000 // 10,000,000.00 in minor units
	maxImageURLLength           = 512

	// Prices are stored in minor units (cents) so arithmetic never loses
	// precision to floating point.
	priceScale = 100

	defaultCurrency     = "USD"
	defaultDeliveryType = DeliveryTypeZipFile
	defaultAvailability = ProductAvailabilityAvailable
)

var (
	// ErrProductNotFound is returned when no product matches the ID.
	ErrProductNotFound = errors.New("product not found")
	// ErrProductDuplicate is returned when a category already has a product
	// with the same name.
	ErrProductDuplicate = errors.New("product already exists in this category")
	// ErrInvalidProduct marks input that failed validation.
	ErrInvalidProduct = errors.New("invalid product")
)

var (
	pricePattern    = regexp.MustCompile(`^[0-9]{1,9}(?:\.[0-9]{1,2})?$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
)

// IsValid reports whether t is a supported product type.
func (t ProductType) IsValid() bool {
	return t == ProductTypeDigital
}

// Label returns a human-readable product type.
func (t ProductType) Label() string {
	switch t {
	case ProductTypeDigital:
		return "Digital"
	default:
		return "Unknown"
	}
}

// IsValid reports whether d is a supported delivery type.
func (d DeliveryType) IsValid() bool {
	return d == DeliveryTypeZipFile || d == DeliveryTypeDownloadLink
}

// Label returns a human-readable delivery type.
func (d DeliveryType) Label() string {
	switch d {
	case DeliveryTypeZipFile:
		return "ZIP file"
	case DeliveryTypeDownloadLink:
		return "Secure download link"
	default:
		return "Unknown"
	}
}

// IsValid reports whether a is a supported availability value.
func (a ProductAvailability) IsValid() bool {
	return a == ProductAvailabilityAvailable || a == ProductAvailabilityUnavailable
}

// Label returns a human-readable availability value.
func (a ProductAvailability) Label() string {
	switch a {
	case ProductAvailabilityAvailable:
		return "Available"
	case ProductAvailabilityUnavailable:
		return "Unavailable"
	default:
		return "Unknown"
	}
}

// Product is a catalogue item.
type Product struct {
	ID           bson.ObjectID       `bson:"_id,omitempty"`
	Name         string              `bson:"name"`
	NameKey      string              `bson:"name_key"`
	Description  string              `bson:"description"`
	CategoryID   bson.ObjectID       `bson:"category_id"`
	Price        int64               `bson:"price"`
	Currency     string              `bson:"currency"`
	ImageURL     string              `bson:"image_url,omitempty"`
	ProductType  ProductType         `bson:"product_type"`
	DeliveryType DeliveryType        `bson:"delivery_type"`
	Availability ProductAvailability `bson:"availability"`
	CreatedAt    time.Time           `bson:"created_at"`
	UpdatedAt    time.Time           `bson:"updated_at"`
}

// IsAvailable reports whether shoppers can see the product.
func (p Product) IsAvailable() bool {
	return p.Availability == ProductAvailabilityAvailable
}

// PriceLabel renders the price with its currency, for example "12.50 USD".
func (p Product) PriceLabel() string {
	return FormatPrice(p.Price, p.Currency)
}

// ProductInput is the validated shape used to create or edit a product.
type ProductInput struct {
	Name         string
	Description  string
	CategoryID   bson.ObjectID
	Price        int64
	Currency     string
	ImageURL     string
	ProductType  ProductType
	DeliveryType DeliveryType
	Availability ProductAvailability
}

// Normalise trims text, upper-cases the currency and fills in defaults for the
// optional enum fields.
func (in ProductInput) Normalise() ProductInput {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.Currency = strings.ToUpper(strings.TrimSpace(in.Currency))
	in.ImageURL = strings.TrimSpace(in.ImageURL)

	if in.Currency == "" {
		in.Currency = defaultCurrency
	}
	if in.ProductType == "" {
		in.ProductType = ProductTypeDigital
	}
	if in.DeliveryType == "" {
		in.DeliveryType = defaultDeliveryType
	}
	if in.Availability == "" {
		in.Availability = defaultAvailability
	}

	return in
}

// Validate reports every problem in the input as a single error.
func (in ProductInput) Validate() error {
	problems := productNameProblems(in.Name)

	if utf8.RuneCountInString(in.Description) > maxProductDescriptionLength {
		problems = append(problems, fmt.Sprintf("description must be at most %d characters", maxProductDescriptionLength))
	}

	if in.CategoryID.IsZero() {
		problems = append(problems, "category is required")
	}

	switch {
	case in.Price <= 0:
		problems = append(problems, "price must be greater than zero")
	case in.Price > maxProductPriceMinor:
		problems = append(problems, fmt.Sprintf("price must be at most %s", FormatPrice(maxProductPriceMinor, defaultCurrency)))
	}

	if !currencyPattern.MatchString(in.Currency) {
		problems = append(problems, "currency must be a three-letter code such as USD")
	}

	if in.ImageURL != "" {
		if utf8.RuneCountInString(in.ImageURL) > maxImageURLLength {
			problems = append(problems, fmt.Sprintf("image URL must be at most %d characters", maxImageURLLength))
		} else if !isHTTPSURL(in.ImageURL) {
			problems = append(problems, "image URL must start with http:// or https://")
		}
	}

	if !in.ProductType.IsValid() {
		problems = append(problems, fmt.Sprintf("product type must be %q", ProductTypeDigital))
	}
	if !in.DeliveryType.IsValid() {
		problems = append(problems, fmt.Sprintf("delivery type must be %q or %q", DeliveryTypeZipFile, DeliveryTypeDownloadLink))
	}
	if !in.Availability.IsValid() {
		problems = append(problems, fmt.Sprintf("availability must be %q or %q", ProductAvailabilityAvailable, ProductAvailabilityUnavailable))
	}

	return joinProblems(ErrInvalidProduct, problems)
}

// ValidateProductName checks a name on its own, which lets the admin wizard
// reject a bad value before asking for the rest.
func ValidateProductName(name string) error {
	return joinProblems(ErrInvalidProduct, productNameProblems(strings.TrimSpace(name)))
}

func productNameProblems(name string) []string {
	switch {
	case name == "":
		return []string{"name is required"}
	case utf8.RuneCountInString(name) < minProductNameLength:
		return []string{fmt.Sprintf("name must be at least %d characters", minProductNameLength)}
	case utf8.RuneCountInString(name) > maxProductNameLength:
		return []string{fmt.Sprintf("name must be at most %d characters", maxProductNameLength)}
	case strings.ContainsFunc(name, isControlRune):
		return []string{"name must be a single line"}
	case !strings.ContainsFunc(name, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }):
		return []string{"name must contain at least one letter or digit"}
	default:
		return nil
	}
}

// NameKey is the normalised name used to reject duplicate products inside one
// category.
func (in ProductInput) NameKey() string {
	return NormaliseNameKey(in.Name)
}

func isHTTPSURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}

	return (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

// ParsePrice converts a decimal price typed by an admin into minor units.
// "12", "12.5" and "12.50" all become 1250.
func ParsePrice(raw string) (int64, error) {
	value := strings.TrimSpace(raw)
	if !pricePattern.MatchString(value) {
		return 0, fmt.Errorf("%w: price must be a positive amount with at most two decimals", ErrInvalidProduct)
	}

	whole, fraction, hasFraction := strings.Cut(value, ".")
	minor, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: price is not a valid amount", ErrInvalidProduct)
	}

	cents := int64(0)
	if hasFraction {
		cents, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%w: price is not a valid amount", ErrInvalidProduct)
		}
		switch len(fraction) {
		case 1:
			cents *= 10
		case 2:
		default:
			return 0, fmt.Errorf("%w: price must have at most two decimals", ErrInvalidProduct)
		}
	}

	minor = minor*priceScale + cents
	if minor <= 0 {
		return 0, fmt.Errorf("%w: price must be greater than zero", ErrInvalidProduct)
	}
	if minor > maxProductPriceMinor {
		return 0, fmt.Errorf("%w: price must be at most %s", ErrInvalidProduct, FormatPrice(maxProductPriceMinor, defaultCurrency))
	}

	return minor, nil
}

// FormatPrice renders minor units as "12.50 USD".
func FormatPrice(minor int64, currency string) string {
	if currency == "" {
		currency = defaultCurrency
	}

	sign := ""
	if minor < 0 {
		sign = "-"
		minor = -minor
	}

	return fmt.Sprintf("%s%d.%02d %s", sign, minor/priceScale, minor%priceScale, currency)
}

// ProductFilter narrows a product listing. A zero value lists everything.
type ProductFilter struct {
	CategoryID   bson.ObjectID
	Query        string
	Availability ProductAvailability
	Limit        int64
	Offset       int64
}

// ProductStore persists catalogue products.
type ProductStore interface {
	Create(ctx context.Context, in ProductInput) (Product, error)
	Update(ctx context.Context, id bson.ObjectID, in ProductInput) (Product, error)
	UpdateAvailability(ctx context.Context, id bson.ObjectID, availability ProductAvailability) (Product, error)
	Delete(ctx context.Context, id bson.ObjectID) (Product, error)
	Get(ctx context.Context, id bson.ObjectID) (Product, error)
	List(ctx context.Context, filter ProductFilter) ([]Product, error)
	Search(ctx context.Context, filter ProductFilter) ([]Product, error)
	Count(ctx context.Context, filter ProductFilter) (int64, error)
	CountByCategory(ctx context.Context, categoryID bson.ObjectID) (int64, error)
	ReassignCategory(ctx context.Context, from, to bson.ObjectID) (int64, error)
	DeleteByCategory(ctx context.Context, categoryID bson.ObjectID) (int64, error)
}
