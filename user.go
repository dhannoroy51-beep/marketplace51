package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// UserStatus is the lifecycle state of a marketplace account.
type UserStatus string

const (
	// UserStatusActive is the default state for every new account.
	UserStatusActive UserStatus = "active"
	// UserStatusBlocked denies access to normal bot features.
	UserStatusBlocked UserStatus = "blocked"
)

// userOperationTimeout bounds every user-store call made from a handler so a
// slow database cannot stall the polling loop.
const userOperationTimeout = 5 * time.Second

var (
	// ErrUserNotFound is returned when no account matches the Telegram ID.
	ErrUserNotFound = errors.New("user not found")
	// ErrInvalidTelegramID guards against malformed identifiers.
	ErrInvalidTelegramID = errors.New("invalid telegram id")
	// ErrInvalidStatus guards against unsupported status values.
	ErrInvalidStatus = errors.New("invalid user status")
)

// IsValid reports whether s is a status the marketplace understands.
func (s UserStatus) IsValid() bool {
	return s == UserStatusActive || s == UserStatusBlocked
}

// Label returns a human-readable status name for messages.
func (s UserStatus) Label() string {
	switch s {
	case UserStatusActive:
		return "Active"
	case UserStatusBlocked:
		return "Blocked"
	default:
		return "Unknown"
	}
}

// User is a marketplace account. TelegramID is the natural key and is the only
// identifier shared with Telegram; nothing else is trusted as unique.
type User struct {
	ID           bson.ObjectID `bson:"_id,omitempty"`
	TelegramID   int64         `bson:"telegram_id"`
	Username     string        `bson:"username"`
	FirstName    string        `bson:"first_name"`
	LastName     string        `bson:"last_name"`
	Status       UserStatus    `bson:"status"`
	RegisteredAt time.Time     `bson:"registered_at"`
	LastActiveAt time.Time     `bson:"last_active_at"`
}

// IsBlocked reports whether the account is denied access.
func (u User) IsBlocked() bool {
	return u.Status == UserStatusBlocked
}

// DisplayName prefers the Telegram name and falls back to the username, then
// to a stable identifier, so messages never render an empty name.
func (u User) DisplayName() string {
	full := strings.TrimSpace(strings.TrimSpace(u.FirstName) + " " + strings.TrimSpace(u.LastName))
	switch {
	case full != "":
		return full
	case u.Username != "":
		return "@" + u.Username
	default:
		return fmt.Sprintf("Telegram user %d", u.TelegramID)
	}
}

// UsernameLabel renders the username or an explicit placeholder, because
// Telegram accounts are allowed to have none.
func (u User) UsernameLabel() string {
	if strings.TrimSpace(u.Username) == "" {
		return "not set"
	}
	return "@" + u.Username
}

// TelegramProfile is the subset of Telegram account data that is persisted.
type TelegramProfile struct {
	TelegramID int64
	Username   string
	FirstName  string
	LastName   string
}

// ProfileFromTelegram maps a Telegram user onto the stored profile fields.
// Telegram may omit the username or last name, so both stay optional.
func ProfileFromTelegram(from *tgbotapi.User) TelegramProfile {
	if from == nil {
		return TelegramProfile{}
	}

	return TelegramProfile{
		TelegramID: from.ID,
		Username:   strings.TrimSpace(from.UserName),
		FirstName:  strings.TrimSpace(from.FirstName),
		LastName:   strings.TrimSpace(from.LastName),
	}
}

// UserStore persists marketplace accounts.
type UserStore interface {
	// Register creates the account or refreshes its profile fields. The bool
	// reports whether a new record was created.
	Register(ctx context.Context, profile TelegramProfile) (User, bool, error)
	Get(ctx context.Context, telegramID int64) (User, error)
	SetStatus(ctx context.Context, telegramID int64, status UserStatus) (User, error)
}

// formatRegistrationDate renders a timestamp for the profile screen.
func formatRegistrationDate(registeredAt time.Time) string {
	if registeredAt.IsZero() {
		return "unknown"
	}
	return registeredAt.UTC().Format("2006-01-02 15:04 UTC")
}
