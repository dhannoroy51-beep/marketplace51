package main

import (
	"strings"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestPageWindowClampsToRange(t *testing.T) {
	tests := []struct {
		name                string
		total, page, size   int
		wantPage, wantPages int
		wantStart, wantEnd  int
	}{
		{name: "first page", total: 12, page: 1, size: 5, wantPage: 1, wantPages: 3, wantStart: 0, wantEnd: 5},
		{name: "last partial page", total: 12, page: 3, size: 5, wantPage: 3, wantPages: 3, wantStart: 10, wantEnd: 12},
		{name: "page past the end", total: 12, page: 9, size: 5, wantPage: 3, wantPages: 3, wantStart: 10, wantEnd: 12},
		{name: "zero page", total: 12, page: 0, size: 5, wantPage: 1, wantPages: 3, wantStart: 0, wantEnd: 5},
		{name: "empty result", total: 0, page: 1, size: 5, wantPage: 1, wantPages: 1, wantStart: 0, wantEnd: 0},
		{name: "zero size falls back", total: 3, page: 1, size: 0, wantPage: 1, wantPages: 1, wantStart: 0, wantEnd: 3},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			window := newPageWindow(test.total, test.page, test.size)
			if window.Page != test.wantPage || window.Pages != test.wantPages {
				t.Errorf("page/pages = %d/%d, want %d/%d", window.Page, window.Pages, test.wantPage, test.wantPages)
			}
			if window.Start != test.wantStart || window.End != test.wantEnd {
				t.Errorf("start/end = %d/%d, want %d/%d", window.Start, window.End, test.wantStart, test.wantEnd)
			}
		})
	}
}

func TestPageWindowNavigation(t *testing.T) {
	first := newPageWindow(12, 1, 5)
	if first.HasPrev() {
		t.Error("first page should not offer a previous page")
	}
	if !first.HasNext() {
		t.Error("first page should offer a next page")
	}

	last := newPageWindow(12, 3, 5)
	if !last.HasPrev() {
		t.Error("last page should offer a previous page")
	}
	if last.HasNext() {
		t.Error("last page should not offer a next page")
	}
}

func TestEscapeTextNeutralisesHTML(t *testing.T) {
	got := escapeText("  <b>Tom & Jerry</b>  ")

	if strings.Contains(got, "<b>") {
		t.Errorf("escapeText() = %q, want the tag escaped", got)
	}
	if !strings.Contains(got, "&amp;") {
		t.Errorf("escapeText() = %q, want the ampersand escaped", got)
	}
	if strings.Contains(got, "  ") {
		t.Errorf("escapeText() = %q, want trimmed text", got)
	}
}

func TestTruncateText(t *testing.T) {
	if got := truncateText("short", 10); got != "short" {
		t.Errorf("truncateText(short) = %q, want unchanged", got)
	}
	if got := truncateText("a  b\nc", 10); got != "a b c" {
		t.Errorf("truncateText(collapse) = %q, want %q", got, "a b c")
	}

	got := truncateText("abcdefghij", 5)
	if !strings.HasSuffix(got, "…") {
		t.Errorf("truncateText(long) = %q, want an ellipsis", got)
	}
	if len([]rune(got)) != 5 {
		t.Errorf("truncateText(long) = %q, want 5 runes", got)
	}
}

func TestParsePage(t *testing.T) {
	tests := map[string]int{
		"": 1, "1": 1, "4": 4, "abc": 1, "-3": 1, "0": 1, " 7 ": 7,
	}

	for input, want := range tests {
		if got := parsePage(input); got != want {
			t.Errorf("parsePage(%q) = %d, want %d", input, got, want)
		}
	}
}

func TestParseObjectID(t *testing.T) {
	id := bson.NewObjectID()

	parsed, ok := parseObjectID(id.Hex())
	if !ok || parsed != id {
		t.Errorf("parseObjectID(valid) = (%v, %v), want the original ID", parsed, ok)
	}

	if _, ok := parseObjectID("not-an-id"); ok {
		t.Error("parseObjectID(invalid) = ok, want failure")
	}
}

func TestNewKeyboardDropsEmptyRows(t *testing.T) {
	keyboard := newKeyboard(
		[]tgbotapi.InlineKeyboardButton{},
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("One", "one")},
		nil,
	)

	if keyboard == nil || len(keyboard.InlineKeyboard) != 1 {
		t.Fatalf("newKeyboard() = %+v, want exactly one row", keyboard)
	}
}

func TestButtonRowsWidth(t *testing.T) {
	buttons := []tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("a", "a"),
		tgbotapi.NewInlineKeyboardButtonData("b", "b"),
		tgbotapi.NewInlineKeyboardButtonData("c", "c"),
	}

	rows := buttonRows(buttons, 2)
	if len(rows) != 2 || len(rows[0]) != 2 || len(rows[1]) != 1 {
		t.Errorf("buttonRows() = %d rows with widths %d/%d, want 2 rows of 2 and 1", len(rows), len(rows[0]), len(rows[1]))
	}
}

func TestNavRowOnlyShowsAvailablePages(t *testing.T) {
	window := newPageWindow(20, 1, 5)
	row := navRow(window, "prev", "next")

	if len(row) != 1 || row[0].CallbackData == nil || *row[0].CallbackData != "next" {
		t.Errorf("navRow(first page) = %+v, want only a next button", row)
	}
}
