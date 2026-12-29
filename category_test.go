package main

import (
	"errors"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestSlugify(t *testing.T) {
	tests := map[string]string{
		"Digital Art":     "digital-art",
		"  C++ & Go  ":    "c-go",
		"Ünïcode":         "n-code",
		"already-a-slug":  "already-a-slug",
		"---":             "",
		"Templates 2026!": "templates-2026",
	}

	for input, want := range tests {
		if got := Slugify(input); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSlugifyTruncatesLongNames(t *testing.T) {
	slug := Slugify(strings.Repeat("a", 80))
	if len(slug) != maxCategorySlugLength {
		t.Errorf("Slugify(long) length = %d, want %d", len(slug), maxCategorySlugLength)
	}
}

func TestNormaliseNameKey(t *testing.T) {
	if got := NormaliseNameKey("  Digital   ART "); got != "digital art" {
		t.Errorf("NormaliseNameKey() = %q, want %q", got, "digital art")
	}
}

func TestCategoryInputNormalise(t *testing.T) {
	input := CategoryInput{Name: "  Digital Art  "}.Normalise()

	if input.Name != "Digital Art" {
		t.Errorf("Name = %q, want trimmed", input.Name)
	}
	if input.Slug != "digital-art" {
		t.Errorf("Slug = %q, want the derived slug", input.Slug)
	}
	if input.Status != CategoryStatusActive {
		t.Errorf("Status = %q, want active by default", input.Status)
	}
	if input.NameKey() != "digital art" {
		t.Errorf("NameKey() = %q", input.NameKey())
	}
}

func TestCategoryInputValidate(t *testing.T) {
	valid := CategoryInput{Name: "Digital Art", Slug: "digital-art", Description: "Nice things"}

	tests := []struct {
		name    string
		input   CategoryInput
		wantErr bool
		problem string
	}{
		{name: "valid", input: valid},
		{name: "name required", input: CategoryInput{Slug: "art"}, wantErr: true, problem: "name is required"},
		{name: "name too short", input: CategoryInput{Name: "A", Slug: "art"}, wantErr: true, problem: "at least"},
		{name: "name too long", input: CategoryInput{Name: strings.Repeat("a", 65), Slug: "art"}, wantErr: true, problem: "at most"},
		{name: "name multiline", input: CategoryInput{Name: "Two\nlines", Slug: "art"}, wantErr: true, problem: "single line"},
		{name: "name without letters", input: CategoryInput{Name: "!!!", Slug: "art"}, wantErr: true, problem: "letter or digit"},
		{name: "slug malformed", input: CategoryInput{Name: "Art", Slug: "Bad Slug!"}, wantErr: true, problem: "slug must use"},
		{name: "slug too long", input: CategoryInput{Name: "Art", Slug: strings.Repeat("a", 65)}, wantErr: true, problem: "slug must be at most"},
		{name: "description too long", input: CategoryInput{Name: "Art", Slug: "art", Description: strings.Repeat("d", 501)}, wantErr: true, problem: "description must be at most"},
		{name: "invalid status", input: CategoryInput{Name: "Art", Slug: "art", Status: "deleted"}, wantErr: true, problem: "status must be"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.input.Normalise().Validate()

			if !test.wantErr {
				if err != nil {
					t.Fatalf("Validate() error = %v, want nil", err)
				}
				return
			}

			if err == nil {
				t.Fatalf("Validate() error = nil, want a failure mentioning %q", test.problem)
			}
			if !errors.Is(err, ErrInvalidCategory) {
				t.Errorf("Validate() error = %v, want it to wrap ErrInvalidCategory", err)
			}
			if !strings.Contains(err.Error(), test.problem) {
				t.Errorf("Validate() error = %q, want it to mention %q", err, test.problem)
			}
		})
	}
}

func TestValidateCategoryNameAndSlug(t *testing.T) {
	if err := ValidateCategoryName("Digital Art"); err != nil {
		t.Errorf("ValidateCategoryName(valid) error = %v", err)
	}
	if err := ValidateCategoryName(" "); err == nil {
		t.Error("ValidateCategoryName(blank) error = nil, want a failure")
	}
	if err := ValidateCategorySlug("digital-art"); err != nil {
		t.Errorf("ValidateCategorySlug(valid) error = %v", err)
	}
	if err := ValidateCategorySlug("Not A Slug"); err == nil {
		t.Error("ValidateCategorySlug(invalid) error = nil, want a failure")
	}
}

func TestCategoryStatusLabels(t *testing.T) {
	tests := map[CategoryStatus]string{
		CategoryStatusActive:   "Active",
		CategoryStatusInactive: "Inactive",
		"other":                "Unknown",
	}

	for status, want := range tests {
		if got := status.Label(); got != want {
			t.Errorf("Label(%q) = %q, want %q", status, got, want)
		}
	}

	if !CategoryStatusActive.IsValid() || !CategoryStatusInactive.IsValid() {
		t.Error("both known statuses must be valid")
	}
	if CategoryStatus("deleted").IsValid() {
		t.Error("unknown status reported as valid")
	}
}

func TestCategoryIsActive(t *testing.T) {
	if !(Category{Status: CategoryStatusActive}).IsActive() {
		t.Error("active category reported as inactive")
	}
	if (Category{Status: CategoryStatusInactive}).IsActive() {
		t.Error("inactive category reported as active")
	}
}

func TestCategoryFilterDocument(t *testing.T) {
	if document := categoryFilterDocument(CategoryFilter{}); len(document) != 0 {
		t.Errorf("empty filter = %v, want no conditions", document)
	}

	document := categoryFilterDocument(CategoryFilter{Status: CategoryStatusActive})
	if len(document) != 1 || document[0].Key != "status" || document[0].Value != CategoryStatusActive {
		t.Errorf("filter = %v, want status = active", document)
	}
}

func TestCategoryDeleteResultCarriesCategory(t *testing.T) {
	category := Category{ID: bson.NewObjectID(), Name: "Art"}
	result := CategoryDeleteResult{Category: category, ReassignedProducts: 2}

	if result.Category.Name != "Art" || result.ReassignedProducts != 2 {
		t.Errorf("result = %+v, want the deleted category and count", result)
	}
}
