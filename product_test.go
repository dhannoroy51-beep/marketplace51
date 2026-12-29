package main

import (
	"errors"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestParsePrice(t *testing.T) {
	valid := map[string]int64{
		"12":          1200,
		"12.5":        1250,
		"12.50":       1250,
		"0.01":        1,
		" 9.99 ":      999,
		"10000000.00": maxProductPriceMinor,
	}

	for input, want := range valid {
		got, err := ParsePrice(input)
		if err != nil {
			t.Errorf("ParsePrice(%q) error = %v", input, err)
			continue
		}
		if got != want {
			t.Errorf("ParsePrice(%q) = %d, want %d", input, got, want)
		}
	}

	invalid := []string{"", "0", "0.00", "-5", "12.505", "abc", "1,50", "10000000.01", "1234567890"}

	for _, input := range invalid {
		if _, err := ParsePrice(input); err == nil {
			t.Errorf("ParsePrice(%q) error = nil, want a failure", input)
		} else if !errors.Is(err, ErrInvalidProduct) {
			t.Errorf("ParsePrice(%q) error = %v, want it to wrap ErrInvalidProduct", input, err)
		}
	}
}

func TestFormatPrice(t *testing.T) {
	tests := []struct {
		minor    int64
		currency string
		want     string
	}{
		{1250, "USD", "12.50 USD"},
		{0, "EUR", "0.00 EUR"},
		{5, "USD", "0.05 USD"},
		{-1250, "USD", "-12.50 USD"},
		{1000, "", "10.00 USD"},
	}

	for _, test := range tests {
		if got := FormatPrice(test.minor, test.currency); got != test.want {
			t.Errorf("FormatPrice(%d, %q) = %q, want %q", test.minor, test.currency, got, test.want)
		}
	}
}

func TestProductInputNormalise(t *testing.T) {
	input := ProductInput{
		Name:       "  Premium Pack ",
		Currency:   " usd ",
		CategoryID: bson.NewObjectID(),
		Price:      999,
	}.Normalise()

	if input.Name != "Premium Pack" {
		t.Errorf("Name = %q, want trimmed", input.Name)
	}
	if input.Currency != "USD" {
		t.Errorf("Currency = %q, want upper-cased", input.Currency)
	}
	if input.ProductType != ProductTypeDigital {
		t.Errorf("ProductType = %q, want digital", input.ProductType)
	}
	if input.DeliveryType != DeliveryTypeZipFile {
		t.Errorf("DeliveryType = %q, want zip_file", input.DeliveryType)
	}
	if input.Availability != ProductAvailabilityAvailable {
		t.Errorf("Availability = %q, want available", input.Availability)
	}
	if input.NameKey() != "premium pack" {
		t.Errorf("NameKey() = %q", input.NameKey())
	}
}

func TestProductInputValidate(t *testing.T) {
	categoryID := bson.NewObjectID()
	valid := ProductInput{
		Name:         "Premium Pack",
		CategoryID:   categoryID,
		Price:        1250,
		Currency:     "USD",
		ProductType:  ProductTypeDigital,
		DeliveryType: DeliveryTypeZipFile,
		Availability: ProductAvailabilityAvailable,
	}

	tests := []struct {
		name    string
		input   ProductInput
		problem string
	}{
		{name: "valid", input: valid},
		{name: "valid download link", input: withProductField(valid, func(in *ProductInput) {
			in.DeliveryType = DeliveryTypeDownloadLink
			in.ImageURL = "https://cdn.example.com/cover.png"
		})},
		{name: "name required", input: withProductField(valid, func(in *ProductInput) { in.Name = "" }), problem: "name is required"},
		{name: "name too long", input: withProductField(valid, func(in *ProductInput) {
			in.Name = strings.Repeat("a", 101)
		}), problem: "at most"},
		{name: "description too long", input: withProductField(valid, func(in *ProductInput) {
			in.Description = strings.Repeat("d", 2001)
		}), problem: "description must be at most"},
		{name: "category required", input: withProductField(valid, func(in *ProductInput) { in.CategoryID = bson.NilObjectID }), problem: "category is required"},
		{name: "price required", input: withProductField(valid, func(in *ProductInput) { in.Price = 0 }), problem: "price must be greater than zero"},
		{name: "price too high", input: withProductField(valid, func(in *ProductInput) { in.Price = maxProductPriceMinor + 1 }), problem: "price must be at most"},
		{name: "currency malformed", input: withProductField(valid, func(in *ProductInput) { in.Currency = "US" }), problem: "three-letter code"},
		{name: "image not a url", input: withProductField(valid, func(in *ProductInput) { in.ImageURL = "ftp://example.com/a.png" }), problem: "image URL must start"},
		{name: "unknown type", input: withProductField(valid, func(in *ProductInput) { in.ProductType = "physical" }), problem: "product type must be"},
		{name: "unknown delivery", input: withProductField(valid, func(in *ProductInput) { in.DeliveryType = "carrier_pigeon" }), problem: "delivery type must be"},
		{name: "unknown availability", input: withProductField(valid, func(in *ProductInput) { in.Availability = "soon" }), problem: "availability must be"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.input.Normalise().Validate()

			if test.problem == "" {
				if err != nil {
					t.Fatalf("Validate() error = %v, want nil", err)
				}
				return
			}

			if err == nil {
				t.Fatalf("Validate() error = nil, want a failure mentioning %q", test.problem)
			}
			if !errors.Is(err, ErrInvalidProduct) {
				t.Errorf("Validate() error = %v, want it to wrap ErrInvalidProduct", err)
			}
			if !strings.Contains(err.Error(), test.problem) {
				t.Errorf("Validate() error = %q, want it to mention %q", err, test.problem)
			}
		})
	}
}

func withProductField(base ProductInput, change func(*ProductInput)) ProductInput {
	change(&base)
	return base
}

func TestValidateProductName(t *testing.T) {
	if err := ValidateProductName("Premium Pack"); err != nil {
		t.Errorf("ValidateProductName(valid) error = %v", err)
	}
	if err := ValidateProductName(" "); err == nil {
		t.Error("ValidateProductName(blank) error = nil, want a failure")
	}
}

func TestProductEnumLabels(t *testing.T) {
	if got := ProductTypeDigital.Label(); got != "Digital" {
		t.Errorf("ProductTypeDigital.Label() = %q", got)
	}
	if got := ProductType("physical").Label(); got != "Unknown" {
		t.Errorf("unknown ProductType.Label() = %q", got)
	}
	if got := DeliveryTypeZipFile.Label(); got != "ZIP file" {
		t.Errorf("DeliveryTypeZipFile.Label() = %q", got)
	}
	if got := DeliveryTypeDownloadLink.Label(); got != "Secure download link" {
		t.Errorf("DeliveryTypeDownloadLink.Label() = %q", got)
	}
	if !DeliveryTypeZipFile.IsValid() || !DeliveryTypeDownloadLink.IsValid() {
		t.Error("both delivery types must be valid")
	}
	if DeliveryType("ftp").IsValid() {
		t.Error("unknown delivery type reported as valid")
	}
	if got := ProductAvailabilityAvailable.Label(); got != "Available" {
		t.Errorf("ProductAvailabilityAvailable.Label() = %q", got)
	}
	if got := ProductAvailabilityUnavailable.Label(); got != "Unavailable" {
		t.Errorf("ProductAvailabilityUnavailable.Label() = %q", got)
	}
	if ProductAvailability("soon").IsValid() {
		t.Error("unknown availability reported as valid")
	}
}

func TestProductHelpers(t *testing.T) {
	product := Product{Price: 1250, Currency: "EUR", Availability: ProductAvailabilityAvailable}

	if got := product.PriceLabel(); got != "12.50 EUR" {
		t.Errorf("PriceLabel() = %q", got)
	}
	if !product.IsAvailable() {
		t.Error("available product reported as unavailable")
	}

	product.Availability = ProductAvailabilityUnavailable
	if product.IsAvailable() {
		t.Error("unavailable product reported as available")
	}
}

func TestProductFilterDocument(t *testing.T) {
	categoryID := bson.NewObjectID()

	if document := productFilterDocument(ProductFilter{}); len(document) != 0 {
		t.Errorf("empty filter = %v, want no conditions", document)
	}

	document := productFilterDocument(ProductFilter{
		CategoryID:   categoryID,
		Availability: ProductAvailabilityAvailable,
	})
	if len(document) != 2 {
		t.Fatalf("filter = %v, want category and availability", document)
	}

	search := productFilterDocument(ProductFilter{Query: "a.b*"})
	orValue, ok := lookup(t, search, "$or").(bson.A)
	if !ok || len(orValue) != 2 {
		t.Fatalf("search filter = %v, want an $or over two fields", search)
	}

	// The query must be escaped so a shopper cannot inject regex operators.
	first := orValue[0].(bson.D)
	pattern := lookup(t, first, "name").(bson.D)
	if got := lookup(t, pattern, "$regex"); got != `a\.b\*` {
		t.Errorf("regex = %v, want the escaped query", got)
	}
	if got := lookup(t, pattern, "$options"); got != "i" {
		t.Errorf("options = %v, want case-insensitive matching", got)
	}
}

func TestNormaliseLimit(t *testing.T) {
	tests := map[int64]int64{0: defaultProductPageLimit, -3: defaultProductPageLimit, 5: 5, 500: maxProductPageLimit}

	for input, want := range tests {
		if got := normaliseLimit(input); got != want {
			t.Errorf("normaliseLimit(%d) = %d, want %d", input, got, want)
		}
	}
}

func TestIsHTTPSURL(t *testing.T) {
	if !isHTTPSURL("https://example.com/a.png") || !isHTTPSURL("http://example.com") {
		t.Error("valid http(s) URLs rejected")
	}
	for _, raw := range []string{"", "ftp://example.com", "example.com", "https://"} {
		if isHTTPSURL(raw) {
			t.Errorf("isHTTPSURL(%q) = true, want false", raw)
		}
	}
}
