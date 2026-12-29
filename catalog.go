package main

import (
	"fmt"
	"html"
	"strings"
	"unicode/utf8"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

const (
	// catalogPageSize keeps a browse screen readable on a phone.
	catalogPageSize = 5
	// adminPageSize fits more rows because admins scan lists quickly.
	adminPageSize = 8

	maxSearchQueryLength = 64
)

// pageWindow is the slice of a result set shown on one screen.
type pageWindow struct {
	Page  int
	Pages int
	Start int
	End   int
	Total int
}

// newPageWindow clamps the requested page into range and reports the slice to
// render. Empty result sets still render as page 1 of 1.
func newPageWindow(total, page, size int) pageWindow {
	if size <= 0 {
		size = catalogPageSize
	}
	if page < 1 {
		page = 1
	}

	pages := (total + size - 1) / size
	if pages < 1 {
		pages = 1
	}
	if page > pages {
		page = pages
	}

	start := (page - 1) * size
	end := start + size
	if end > total {
		end = total
	}

	return pageWindow{Page: page, Pages: pages, Start: start, End: end, Total: total}
}

// HasPrev reports whether a previous page exists.
func (w pageWindow) HasPrev() bool { return w.Page > 1 }

// HasNext reports whether a following page exists.
func (w pageWindow) HasNext() bool { return w.Page < w.Pages }

// Label renders "Page 2/3".
func (w pageWindow) Label() string {
	return fmt.Sprintf("Page %d/%d", w.Page, w.Pages)
}

// escapeText prepares user-supplied text for an HTML-mode message.
func escapeText(text string) string {
	return html.EscapeString(strings.TrimSpace(text))
}

// truncateText shortens a description to one readable line.
func truncateText(text string, limit int) string {
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	if utf8.RuneCountInString(text) <= limit {
		return text
	}

	runes := []rune(text)
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}

// parseObjectID accepts a 24-character hex identifier.
func parseObjectID(raw string) (bson.ObjectID, bool) {
	id, err := bson.ObjectIDFromHex(strings.TrimSpace(raw))
	if err != nil {
		return bson.ObjectID{}, false
	}

	return id, true
}

// newKeyboard assembles an inline keyboard, dropping empty rows.
func newKeyboard(rows ...[]tgbotapi.InlineKeyboardButton) *tgbotapi.InlineKeyboardMarkup {
	keyboard := tgbotapi.NewInlineKeyboardMarkup()
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		keyboard.InlineKeyboard = append(keyboard.InlineKeyboard, row)
	}

	return &keyboard
}

// navRow builds the previous/next row for a paged screen.
func navRow(window pageWindow, prevData, nextData string) []tgbotapi.InlineKeyboardButton {
	row := make([]tgbotapi.InlineKeyboardButton, 0, 2)
	if window.HasPrev() {
		row = append(row, tgbotapi.NewInlineKeyboardButtonData("« Previous", prevData))
	}
	if window.HasNext() {
		row = append(row, tgbotapi.NewInlineKeyboardButtonData("Next »", nextData))
	}

	return row
}

// buttonRows lays buttons out in rows of the given width.
func buttonRows(buttons []tgbotapi.InlineKeyboardButton, width int) [][]tgbotapi.InlineKeyboardButton {
	if width <= 0 {
		width = 2
	}

	var rows [][]tgbotapi.InlineKeyboardButton
	for len(buttons) > 0 {
		size := width
		if size > len(buttons) {
			size = len(buttons)
		}
		rows = append(rows, buttons[:size])
		buttons = buttons[size:]
	}

	return rows
}

// parsePage reads a page number from command arguments, defaulting to 1.
func parsePage(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 1
	}

	page := 0
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 1
		}
		page = page*10 + int(r-'0')
		if page > 10000 {
			return 10000
		}
	}

	if page < 1 {
		return 1
	}

	return page
}
