package main

import (
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func TestProfileFromTelegram(t *testing.T) {
	tests := []struct {
		name string
		from *tgbotapi.User
		want TelegramProfile
	}{
		{
			name: "full profile",
			from: &tgbotapi.User{ID: 7, UserName: "jamie", FirstName: "Jamie", LastName: "Rivera"},
			want: TelegramProfile{TelegramID: 7, Username: "jamie", FirstName: "Jamie", LastName: "Rivera"},
		},
		{
			name: "no username",
			from: &tgbotapi.User{ID: 8, FirstName: "Sam"},
			want: TelegramProfile{TelegramID: 8, FirstName: "Sam"},
		},
		{
			name: "surrounding whitespace is trimmed",
			from: &tgbotapi.User{ID: 9, UserName: "  kim  ", FirstName: " Kim "},
			want: TelegramProfile{TelegramID: 9, Username: "kim", FirstName: "Kim"},
		},
		{
			name: "nil sender",
			from: nil,
			want: TelegramProfile{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ProfileFromTelegram(tt.from); got != tt.want {
				t.Errorf("ProfileFromTelegram() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestUserDisplayName(t *testing.T) {
	tests := []struct {
		name string
		user User
		want string
	}{
		{name: "first and last", user: User{TelegramID: 1, FirstName: "Jamie", LastName: "Rivera"}, want: "Jamie Rivera"},
		{name: "first only", user: User{TelegramID: 1, FirstName: "Jamie"}, want: "Jamie"},
		{name: "username fallback", user: User{TelegramID: 1, Username: "jamie"}, want: "@jamie"},
		{name: "identifier fallback", user: User{TelegramID: 42}, want: "Telegram user 42"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.user.DisplayName(); got != tt.want {
				t.Errorf("DisplayName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestUserUsernameLabel(t *testing.T) {
	tests := []struct {
		name     string
		username string
		want     string
	}{
		{name: "present", username: "jamie", want: "@jamie"},
		{name: "empty", username: "", want: "not set"},
		{name: "whitespace", username: "   ", want: "not set"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user := User{Username: tt.username}
			if got := user.UsernameLabel(); got != tt.want {
				t.Errorf("UsernameLabel() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestUserIsBlocked(t *testing.T) {
	tests := []struct {
		status UserStatus
		want   bool
	}{
		{status: UserStatusActive, want: false},
		{status: UserStatusBlocked, want: true},
		{status: "", want: false},
	}

	for _, tt := range tests {
		user := User{Status: tt.status}
		if got := user.IsBlocked(); got != tt.want {
			t.Errorf("IsBlocked() for %q = %v, want %v", tt.status, got, tt.want)
		}
	}
}

func TestUserStatusValidationAndLabels(t *testing.T) {
	tests := []struct {
		status UserStatus
		valid  bool
		label  string
	}{
		{status: UserStatusActive, valid: true, label: "Active"},
		{status: UserStatusBlocked, valid: true, label: "Blocked"},
		{status: "suspended", valid: false, label: "Unknown"},
		{status: "", valid: false, label: "Unknown"},
	}

	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			if got := tt.status.IsValid(); got != tt.valid {
				t.Errorf("IsValid() = %v, want %v", got, tt.valid)
			}
			if got := tt.status.Label(); got != tt.label {
				t.Errorf("Label() = %q, want %q", got, tt.label)
			}
		})
	}
}

func TestFormatRegistrationDate(t *testing.T) {
	if got := formatRegistrationDate(time.Time{}); got != "unknown" {
		t.Errorf("formatRegistrationDate(zero) = %q, want %q", got, "unknown")
	}

	stamp := time.Date(2026, time.March, 4, 9, 30, 0, 0, time.UTC)
	if got := formatRegistrationDate(stamp); got != "2026-03-04 09:30 UTC" {
		t.Errorf("formatRegistrationDate() = %q, want %q", got, "2026-03-04 09:30 UTC")
	}
}
