package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// CategoryStatus controls whether a category is visible to shoppers.
type CategoryStatus string

const (
	CategoryStatusActive   CategoryStatus = "active"
	CategoryStatusInactive CategoryStatus = "inactive"
)

// Field limits are enforced before anything reaches MongoDB so malformed
// documents can never be stored.
const (
	minCategoryNameLength        = 2
	maxCategoryNameLength        = 64
	minCategorySlugLength        = 2
	maxCategorySlugLength        = 64
	maxCategoryDescriptionLength = 500
)

// categoryOperationTimeout bounds every catalogue call made from a handler so
// a slow database cannot stall the polling loop.
const categoryOperationTimeout = 5 * time.Second

var (
	// ErrCategoryNotFound is returned when no category matches the ID or slug.
	ErrCategoryNotFound = errors.New("category not found")
	// ErrCategoryDuplicate is returned when the name or slug is already taken.
	ErrCategoryDuplicate = errors.New("category already exists")
	// ErrCategoryNotEmpty is returned when products still reference the category.
	ErrCategoryNotEmpty = errors.New("category still contains products")
	// ErrInvalidCategory marks input that failed validation. Handlers use it to
	// tell a user mistake apart from an internal failure.
	ErrInvalidCategory = errors.New("invalid category")
)

// categorySlugPattern accepts lower-case words joined by single hyphens.
var categorySlugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// IsValid reports whether s is a status the marketplace understands.
func (s CategoryStatus) IsValid() bool {
	return s == CategoryStatusActive || s == CategoryStatusInactive
}

// Label returns a human-readable status name for messages.
func (s CategoryStatus) Label() string {
	switch s {
	case CategoryStatusActive:
		return "Active"
	case CategoryStatusInactive:
		return "Inactive"
	default:
		return "Unknown"
	}
}

// Category groups products in the catalogue.
type Category struct {
	ID          bson.ObjectID  `bson:"_id,omitempty"`
	Name        string         `bson:"name"`
	NameKey     string         `bson:"name_key"`
	Slug        string         `bson:"slug"`
	Description string         `bson:"description"`
	Status      CategoryStatus `bson:"status"`
	CreatedAt   time.Time      `bson:"created_at"`
	UpdatedAt   time.Time      `bson:"updated_at"`
}

// IsActive reports whether shoppers can see the category.
func (c Category) IsActive() bool {
	return c.Status == CategoryStatusActive
}

// CategoryInput is the validated shape used to create or edit a category.
type CategoryInput struct {
	Name        string
	Slug        string
	Description string
	Status      CategoryStatus
}

// Normalise trims the text, derives the slug when it is empty and defaults the
// status to active. It never fails: Validate reports the problems.
func (in CategoryInput) Normalise() CategoryInput {
	in.Name = strings.TrimSpace(in.Name)
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	in.Description = strings.TrimSpace(in.Description)

	if in.Slug == "" {
		in.Slug = Slugify(in.Name)
	}
	if in.Status == "" {
		in.Status = CategoryStatusActive
	}

	return in
}

// Validate reports every problem in the input as a single error.
func (in CategoryInput) Validate() error {
	problems := categoryNameProblems(in.Name)
	problems = append(problems, categorySlugProblems(in.Slug)...)

	if utf8.RuneCountInString(in.Description) > maxCategoryDescriptionLength {
		problems = append(problems, fmt.Sprintf("description must be at most %d characters", maxCategoryDescriptionLength))
	}

	if !in.Status.IsValid() {
		problems = append(problems, fmt.Sprintf("status must be %q or %q", CategoryStatusActive, CategoryStatusInactive))
	}

	return joinProblems(ErrInvalidCategory, problems)
}

// ValidateCategoryName checks a name on its own, which lets the admin wizard
// reject a bad value before asking for the rest.
func ValidateCategoryName(name string) error {
	return joinProblems(ErrInvalidCategory, categoryNameProblems(strings.TrimSpace(name)))
}

// ValidateCategorySlug checks a slug on its own.
func ValidateCategorySlug(slug string) error {
	return joinProblems(ErrInvalidCategory, categorySlugProblems(strings.ToLower(strings.TrimSpace(slug))))
}

func categoryNameProblems(name string) []string {
	switch {
	case name == "":
		return []string{"name is required"}
	case utf8.RuneCountInString(name) < minCategoryNameLength:
		return []string{fmt.Sprintf("name must be at least %d characters", minCategoryNameLength)}
	case utf8.RuneCountInString(name) > maxCategoryNameLength:
		return []string{fmt.Sprintf("name must be at most %d characters", maxCategoryNameLength)}
	case strings.ContainsFunc(name, isControlRune):
		return []string{"name must be a single line"}
	case !strings.ContainsFunc(name, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }):
		return []string{"name must contain at least one letter or digit"}
	default:
		return nil
	}
}

func categorySlugProblems(slug string) []string {
	switch {
	case slug == "":
		return []string{"slug is required"}
	case utf8.RuneCountInString(slug) < minCategorySlugLength:
		return []string{fmt.Sprintf("slug must be at least %d characters", minCategorySlugLength)}
	case utf8.RuneCountInString(slug) > maxCategorySlugLength:
		return []string{fmt.Sprintf("slug must be at most %d characters", maxCategorySlugLength)}
	case !categorySlugPattern.MatchString(slug):
		return []string{"slug must use lower-case letters, digits and single hyphens"}
	default:
		return nil
	}
}

// joinProblems renders a validation failure, or nil when there is nothing to
// report.
func joinProblems(sentinel error, problems []string) error {
	if len(problems) == 0 {
		return nil
	}

	return fmt.Errorf("%w: %s", sentinel, strings.Join(problems, "; "))
}

// NameKey is the normalised name used to reject duplicate categories whose
// names differ only by case or spacing.
func (in CategoryInput) NameKey() string {
	return NormaliseNameKey(in.Name)
}

// Slugify turns a human name into a URL-safe slug. Characters outside ASCII
// letters and digits collapse into single hyphens.
func Slugify(name string) string {
	var builder strings.Builder
	lastHyphen := false

	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			builder.WriteRune(r)
			lastHyphen = false
		default:
			if !lastHyphen && builder.Len() > 0 {
				builder.WriteByte('-')
				lastHyphen = true
			}
		}
	}

	slug := strings.Trim(builder.String(), "-")
	if utf8.RuneCountInString(slug) > maxCategorySlugLength {
		slug = strings.Trim(slug[:maxCategorySlugLength], "-")
	}

	return slug
}

// NormaliseNameKey lower-cases the name and collapses whitespace so "Digital
// Art" and "digital  art" are recognised as the same category.
func NormaliseNameKey(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

func isControlRune(r rune) bool {
	return r == '\n' || r == '\r' || r == '\t' || unicode.IsControl(r)
}

// CategoryFilter narrows a category listing. A zero value lists everything.
type CategoryFilter struct {
	Status CategoryStatus
	Limit  int64
	Offset int64
}

// CategoryDeleteOptions decides what happens to products when a category is
// removed. Without either option a non-empty category is protected.
type CategoryDeleteOptions struct {
	ReassignTo      bson.ObjectID
	CascadeProducts bool
}

// CategoryDeleteResult reports what a delete actually changed.
type CategoryDeleteResult struct {
	Category           Category
	ReassignedProducts int64
	DeletedProducts    int64
}

// CategoryStore persists catalogue categories.
type CategoryStore interface {
	Create(ctx context.Context, in CategoryInput) (Category, error)
	Update(ctx context.Context, id bson.ObjectID, in CategoryInput) (Category, error)
	Delete(ctx context.Context, id bson.ObjectID, opts CategoryDeleteOptions) (CategoryDeleteResult, error)
	Get(ctx context.Context, id bson.ObjectID) (Category, error)
	GetBySlug(ctx context.Context, slug string) (Category, error)
	List(ctx context.Context, filter CategoryFilter) ([]Category, error)
	Count(ctx context.Context, filter CategoryFilter) (int64, error)
}
