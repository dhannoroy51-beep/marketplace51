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

// Callback data roots used by the shopper screens.
const (
	callbackMenu     = "menu"
	callbackCats     = "cats"
	callbackCategory = "cat"
	callbackAll      = "all"
	callbackProduct  = "prod"
	callbackSearch   = "srch"
)

const (
	catalogErrorText = "Something went wrong loading the catalogue. Please try again in a moment."
	searchUsageText  = "Usage: <code>/search keyword</code>\n\nFor example: <code>/search wallpaper</code>"
	productUsageText = "Usage: <code>/product &lt;product id&gt;</code>"
	productGoneText  = "That product is not available any more."
	categoryGoneText = "That category is not available any more."
	emptyCatalogue   = "No products are available yet. Please check back soon."
)

// searchState remembers the last query so result pages can be paged without
// stuffing the query into callback data.
type searchState struct {
	Query     string
	CreatedAt time.Time
}

// handleProductsCommand lists every available product.
func (b *Bot) handleProductsCommand(ctx context.Context, chatID int64, args string) {
	text, keyboard, err := b.catalogProductsPage(ctx, parsePage(args))
	b.replyCatalog(ctx, chatID, text, keyboard, err)
}

// handleCategoriesCommand lists the active categories.
func (b *Bot) handleCategoriesCommand(ctx context.Context, chatID int64, args string) {
	text, keyboard, err := b.catalogCategoriesPage(ctx, parsePage(args))
	b.replyCatalog(ctx, chatID, text, keyboard, err)
}

// handleSearchCommand searches names and descriptions.
func (b *Bot) handleSearchCommand(ctx context.Context, chatID, userID int64, args string) {
	query := strings.TrimSpace(args)
	if query == "" {
		b.sendKeyboard(ctx, chatID, searchUsageText, nil)
		return
	}
	if len(query) > maxSearchQueryLength {
		query = query[:maxSearchQueryLength]
	}

	b.rememberSearch(userID, query)

	text, keyboard, err := b.catalogSearchPage(ctx, query, 1)
	b.replyCatalog(ctx, chatID, text, keyboard, err)
}

// handleProductCommand shows one product by identifier.
func (b *Bot) handleProductCommand(ctx context.Context, chatID int64, args string) {
	id, ok := parseObjectID(args)
	if !ok {
		b.sendKeyboard(ctx, chatID, productUsageText, nil)
		return
	}

	text, keyboard, err := b.catalogProductDetail(ctx, id)
	b.replyCatalog(ctx, chatID, text, keyboard, err)
}

// replyCatalog sends a rendered screen or maps a store error onto a message.
func (b *Bot) replyCatalog(ctx context.Context, chatID int64, text string, keyboard *tgbotapi.InlineKeyboardMarkup, err error) {
	switch {
	case err == nil:
		b.sendKeyboard(ctx, chatID, text, keyboard)
	case errors.Is(err, ErrCategoryNotFound):
		b.sendKeyboard(ctx, chatID, categoryGoneText, backToMenuKeyboard())
	case errors.Is(err, ErrProductNotFound):
		b.sendKeyboard(ctx, chatID, productGoneText, backToMenuKeyboard())
	default:
		b.log.Error("catalogue request failed", "chat_id", chatID, "error", b.sanitize(err))
		b.sendKeyboard(ctx, chatID, catalogErrorText, backToMenuKeyboard())
	}
}

// handleCatalogCallback routes a shopper button press.
func (b *Bot) handleCatalogCallback(ctx context.Context, query *tgbotapi.CallbackQuery, data string) {
	parts := strings.Split(data, ":")
	action := parts[0]

	var (
		text     string
		keyboard *tgbotapi.InlineKeyboardMarkup
		err      error
	)

	switch action {
	case callbackMenu:
		text, keyboard = b.catalogMenu()

	case callbackCats:
		text, keyboard, err = b.catalogCategoriesPage(ctx, parsePage(argumentAt(parts, 1)))

	case callbackAll:
		text, keyboard, err = b.catalogProductsPage(ctx, parsePage(argumentAt(parts, 1)))

	case callbackCategory:
		id, ok := parseObjectID(argumentAt(parts, 1))
		if !ok {
			b.respondCatalog(ctx, query, categoryGoneText, backToMenuKeyboard(), nil)
			return
		}
		text, keyboard, err = b.catalogCategoryProductsPage(ctx, id, parsePage(argumentAt(parts, 2)))

	case callbackProduct:
		id, ok := parseObjectID(argumentAt(parts, 1))
		if !ok {
			b.respondCatalog(ctx, query, productGoneText, backToMenuKeyboard(), nil)
			return
		}
		text, keyboard, err = b.catalogProductDetail(ctx, id)

	case callbackSearch:
		search := b.lastSearch(callbackUserID(query))
		if search == "" {
			b.respondCatalog(ctx, query, searchUsageText, nil, nil)
			return
		}
		text, keyboard, err = b.catalogSearchPage(ctx, search, parsePage(argumentAt(parts, 1)))

	default:
		b.respondCatalog(ctx, query, "That button is no longer valid.", backToMenuKeyboard(), nil)
		return
	}

	b.respondCatalog(ctx, query, text, keyboard, err)
}

// respondCatalog edits the message the button belongs to, falling back to a
// fresh message when editing is not possible.
func (b *Bot) respondCatalog(ctx context.Context, query *tgbotapi.CallbackQuery, text string, keyboard *tgbotapi.InlineKeyboardMarkup, err error) {
	switch {
	case err == nil:
	case errors.Is(err, ErrCategoryNotFound):
		text, keyboard = categoryGoneText, backToMenuKeyboard()
	case errors.Is(err, ErrProductNotFound):
		text, keyboard = productGoneText, backToMenuKeyboard()
	default:
		b.log.Error("catalogue callback failed", "error", b.sanitize(err))
		text, keyboard = catalogErrorText, backToMenuKeyboard()
	}

	b.respond(ctx, query, text, keyboard)
}

// catalogMenu renders the entry screen.
func (b *Bot) catalogMenu() (string, *tgbotapi.InlineKeyboardMarkup) {
	text := "<b>Marketplace</b>\n\nBrowse by category, or list every product. Use /search to look for something specific."

	keyboard := newKeyboard(
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Categories", "cats:0")},
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("All products", "all:0")},
	)

	return text, keyboard
}

// catalogCategoriesPage renders one page of active categories.
func (b *Bot) catalogCategoriesPage(ctx context.Context, page int) (string, *tgbotapi.InlineKeyboardMarkup, error) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	filter := CategoryFilter{Status: CategoryStatusActive}
	total, err := b.categories.Count(opCtx, filter)
	if err != nil {
		return "", nil, err
	}

	window := newPageWindow(int(total), page, catalogPageSize)
	filter.Limit = catalogPageSize
	filter.Offset = int64(window.Start)

	categories, err := b.categories.List(opCtx, filter)
	if err != nil {
		return "", nil, err
	}

	counts := make(map[bson.ObjectID]int64, len(categories))
	for _, category := range categories {
		count, err := b.products.CountByCategory(opCtx, category.ID)
		if err != nil {
			return "", nil, err
		}
		counts[category.ID] = count
	}

	text, keyboard := renderCategoryList(categories, counts, window)
	return text, keyboard, nil
}

// catalogProductsPage renders one page of available products.
func (b *Bot) catalogProductsPage(ctx context.Context, page int) (string, *tgbotapi.InlineKeyboardMarkup, error) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	filter := ProductFilter{Availability: ProductAvailabilityAvailable}
	total, err := b.products.Count(opCtx, filter)
	if err != nil {
		return "", nil, err
	}

	window := newPageWindow(int(total), page, catalogPageSize)
	filter.Limit = catalogPageSize
	filter.Offset = int64(window.Start)

	products, err := b.products.List(opCtx, filter)
	if err != nil {
		return "", nil, err
	}

	text, keyboard := renderProductList("All products", products, window, callbackAll,
		tgbotapi.NewInlineKeyboardButtonData("Categories", "cats:0"))
	return text, keyboard, nil
}

// catalogCategoryProductsPage renders one page of products in a category.
func (b *Bot) catalogCategoryProductsPage(ctx context.Context, categoryID bson.ObjectID, page int) (string, *tgbotapi.InlineKeyboardMarkup, error) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	category, err := b.categories.Get(opCtx, categoryID)
	if err != nil {
		return "", nil, err
	}
	if !category.IsActive() {
		return "", nil, ErrCategoryNotFound
	}

	filter := ProductFilter{CategoryID: categoryID, Availability: ProductAvailabilityAvailable}
	total, err := b.products.Count(opCtx, filter)
	if err != nil {
		return "", nil, err
	}

	window := newPageWindow(int(total), page, catalogPageSize)
	filter.Limit = catalogPageSize
	filter.Offset = int64(window.Start)

	products, err := b.products.List(opCtx, filter)
	if err != nil {
		return "", nil, err
	}

	title := escapeText(category.Name)
	text, keyboard := renderProductList(title, products, window,
		fmt.Sprintf("%s:%s", callbackCategory, categoryID.Hex()),
		tgbotapi.NewInlineKeyboardButtonData("« Categories", "cats:0"))
	return text, keyboard, nil
}

// catalogProductDetail renders a single product.
func (b *Bot) catalogProductDetail(ctx context.Context, productID bson.ObjectID) (string, *tgbotapi.InlineKeyboardMarkup, error) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	product, err := b.products.Get(opCtx, productID)
	if err != nil {
		return "", nil, err
	}
	if !product.IsAvailable() {
		return "", nil, ErrProductNotFound
	}

	var category Category
	category, err = b.categories.Get(opCtx, product.CategoryID)
	if err != nil && !errors.Is(err, ErrCategoryNotFound) {
		return "", nil, err
	}
	if errors.Is(err, ErrCategoryNotFound) || !category.IsActive() {
		return "", nil, ErrProductNotFound
	}

	text, keyboard := renderProductDetail(product, category)
	return text, keyboard, nil
}

// catalogSearchPage renders one page of search results.
func (b *Bot) catalogSearchPage(ctx context.Context, query string, page int) (string, *tgbotapi.InlineKeyboardMarkup, error) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	filter := ProductFilter{Query: query, Availability: ProductAvailabilityAvailable}
	total, err := b.products.Count(opCtx, filter)
	if err != nil {
		return "", nil, err
	}

	window := newPageWindow(int(total), page, catalogPageSize)
	filter.Limit = catalogPageSize
	filter.Offset = int64(window.Start)

	products, err := b.products.Search(opCtx, filter)
	if err != nil {
		return "", nil, err
	}

	title := fmt.Sprintf("Search: %s", escapeText(query))
	text, keyboard := renderProductList(title, products, window, callbackSearch,
		tgbotapi.NewInlineKeyboardButtonData("Categories", "cats:0"))
	return text, keyboard, nil
}

// renderCategoryList formats categories and their product counts.
func renderCategoryList(categories []Category, counts map[bson.ObjectID]int64, window pageWindow) (string, *tgbotapi.InlineKeyboardMarkup) {
	var builder strings.Builder
	builder.WriteString("<b>Categories</b>\n\n")

	if len(categories) == 0 {
		builder.WriteString("No categories yet. Please check back soon.")
		return builder.String(), newKeyboard(
			[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("All products", "all:0")},
		)
	}

	buttons := make([]tgbotapi.InlineKeyboardButton, 0, len(categories))
	for _, category := range categories {
		count := counts[category.ID]
		fmt.Fprintf(&builder, "• <b>%s</b> — %d products\n", escapeText(category.Name), count)
		if description := truncateText(category.Description, 80); description != "" {
			fmt.Fprintf(&builder, "  <i>%s</i>\n", escapeText(description))
		}

		buttons = append(buttons, tgbotapi.NewInlineKeyboardButtonData(
			fmt.Sprintf("%s (%d)", truncateText(category.Name, 24), count),
			fmt.Sprintf("%s:%s:0", callbackCategory, category.ID.Hex()),
		))
	}

	builder.WriteString("\n" + window.Label())

	rows := buttonRows(buttons, 2)
	rows = append(rows, navRow(window,
		fmt.Sprintf("%s:%d", callbackCats, window.Page-1),
		fmt.Sprintf("%s:%d", callbackCats, window.Page+1)))
	rows = append(rows, []tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("All products", "all:0"),
	})

	return builder.String(), newKeyboard(rows...)
}

// renderProductList formats a page of products.
func renderProductList(title string, products []Product, window pageWindow, pagePrefix string, back tgbotapi.InlineKeyboardButton) (string, *tgbotapi.InlineKeyboardMarkup) {
	var builder strings.Builder
	fmt.Fprintf(&builder, "<b>%s</b>\n\n", title)

	if len(products) == 0 {
		builder.WriteString(emptyCatalogue)
		rows := [][]tgbotapi.InlineKeyboardButton{}
		if back.Text != "" {
			rows = append(rows, []tgbotapi.InlineKeyboardButton{back})
		}
		return builder.String(), newKeyboard(rows...)
	}

	buttons := make([]tgbotapi.InlineKeyboardButton, 0, len(products))
	for index, product := range products {
		fmt.Fprintf(&builder, "<b>%d. %s</b>\n%s\n", window.Start+index+1, escapeText(product.Name), product.PriceLabel())
		if description := truncateText(product.Description, 90); description != "" {
			fmt.Fprintf(&builder, "%s\n", escapeText(description))
		}
		builder.WriteString("\n")

		buttons = append(buttons, tgbotapi.NewInlineKeyboardButtonData(
			fmt.Sprintf("%d. %s", window.Start+index+1, truncateText(product.Name, 32)),
			fmt.Sprintf("%s:%s", callbackProduct, product.ID.Hex()),
		))
	}

	fmt.Fprintf(&builder, "%s · %d products", window.Label(), window.Total)

	rows := buttonRows(buttons, 1)
	rows = append(rows, navRow(window,
		fmt.Sprintf("%s:%d", pagePrefix, window.Page-1),
		fmt.Sprintf("%s:%d", pagePrefix, window.Page+1)))
	if back.Text != "" {
		rows = append(rows, []tgbotapi.InlineKeyboardButton{back})
	}

	return strings.TrimRight(builder.String(), "\n"), newKeyboard(rows...)
}

// renderProductDetail formats one product.
func renderProductDetail(product Product, category Category) (string, *tgbotapi.InlineKeyboardMarkup) {
	var builder strings.Builder

	fmt.Fprintf(&builder, "<b>%s</b>\n\n", escapeText(product.Name))
	fmt.Fprintf(&builder, "<b>Price:</b> %s\n", product.PriceLabel())
	fmt.Fprintf(&builder, "<b>Category:</b> %s\n", escapeText(category.Name))
	fmt.Fprintf(&builder, "<b>Type:</b> %s\n", product.ProductType.Label())
	fmt.Fprintf(&builder, "<b>Delivery:</b> %s\n", product.DeliveryType.Label())

	if description := strings.TrimSpace(product.Description); description != "" {
		fmt.Fprintf(&builder, "\n%s\n", escapeText(description))
	}

	fmt.Fprintf(&builder, "\n<code>%s</code>", product.ID.Hex())

	rows := [][]tgbotapi.InlineKeyboardButton{
		{tgbotapi.NewInlineKeyboardButtonData(
			fmt.Sprintf("« %s", truncateText(category.Name, 28)),
			fmt.Sprintf("%s:%s:0", callbackCategory, category.ID.Hex()),
		)},
		{tgbotapi.NewInlineKeyboardButtonData("All products", "all:0")},
	}

	return builder.String(), newKeyboard(rows...)
}

// backToMenuKeyboard is the recovery keyboard for expired or missing records.
func backToMenuKeyboard() *tgbotapi.InlineKeyboardMarkup {
	return newKeyboard(
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Categories", "cats:0")},
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("All products", "all:0")},
	)
}

func argumentAt(parts []string, index int) string {
	if index < 0 || index >= len(parts) {
		return ""
	}

	return parts[index]
}

func callbackUserID(query *tgbotapi.CallbackQuery) int64 {
	if query == nil || query.From == nil {
		return 0
	}

	return query.From.ID
}

// rememberSearch stores the shopper's last query with a short lifetime.
func (b *Bot) rememberSearch(userID int64, query string) {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()

	if b.searches == nil {
		b.searches = make(map[int64]searchState)
	}
	b.searches[userID] = searchState{Query: query, CreatedAt: time.Now()}
}

// lastSearch returns the shopper's last query, if it is still fresh.
func (b *Bot) lastSearch(userID int64) string {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()

	state, ok := b.searches[userID]
	if !ok {
		return ""
	}
	if time.Since(state.CreatedAt) > searchStateTTL {
		delete(b.searches, userID)
		return ""
	}

	return state.Query
}
