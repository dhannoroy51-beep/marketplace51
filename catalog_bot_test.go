package main

import (
	"context"
	"strings"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// shopperBot builds a bot backed by in-memory catalogue stores.
func shopperBot(t *testing.T) (*Bot, *fakeTelegram, *fakeCategoryStore, *fakeProductStore) {
	t.Helper()

	api := newFakeTelegram()
	categories, products := newFakeCatalog()
	bot := newTestBotWithCatalog(api, nil, newFakeUserStore(), categories, products)

	return bot, api, categories, products
}

// pressButton builds an inline-button update from the shopper with ID 7.
func pressButton(data string) tgbotapi.Update {
	from := tgbotapi.User{ID: 7, UserName: "jamie", FirstName: "Jamie"}

	return tgbotapi.Update{
		UpdateID: 2,
		CallbackQuery: &tgbotapi.CallbackQuery{
			ID:   "cb-1",
			From: &from,
			Data: data,
			Message: &tgbotapi.Message{
				MessageID: 10,
				Chat:      &tgbotapi.Chat{ID: from.ID, Type: "private"},
			},
		},
	}
}

func seedCategory(t *testing.T, store *fakeCategoryStore, name string, status CategoryStatus) Category {
	t.Helper()

	category, err := store.Create(context.Background(), CategoryInput{
		Name:        name,
		Description: name + " category",
		Status:      status,
	})
	if err != nil {
		t.Fatalf("seed category %q: %v", name, err)
	}

	return category
}

func seedProduct(t *testing.T, store *fakeProductStore, category Category, name string, availability ProductAvailability) Product {
	t.Helper()

	product, err := store.Create(context.Background(), ProductInput{
		Name:         name,
		Description:  name + " description",
		CategoryID:   category.ID,
		Price:        1250,
		Currency:     "USD",
		DeliveryType: DeliveryTypeZipFile,
		Availability: availability,
	})
	if err != nil {
		t.Fatalf("seed product %q: %v", name, err)
	}

	return product
}

// findButton returns the first button whose callback data matches.
func findButton(keyboard *tgbotapi.InlineKeyboardMarkup, data string) *tgbotapi.InlineKeyboardButton {
	if keyboard == nil {
		return nil
	}

	for _, row := range keyboard.InlineKeyboard {
		for index := range row {
			if row[index].CallbackData != nil && *row[index].CallbackData == data {
				return &row[index]
			}
		}
	}

	return nil
}

func countButtonsWithPrefix(keyboard *tgbotapi.InlineKeyboardMarkup, prefix string) int {
	if keyboard == nil {
		return 0
	}

	count := 0
	for _, row := range keyboard.InlineKeyboard {
		for _, button := range row {
			if button.CallbackData != nil && strings.HasPrefix(*button.CallbackData, prefix) {
				count++
			}
		}
	}

	return count
}

func TestProductsCommandListsOnlyAvailableProducts(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	category := seedCategory(t, categories, "Tech", "")
	seedProduct(t, products, category, "Visible Pack", ProductAvailabilityAvailable)
	seedProduct(t, products, category, "Hidden Pack", ProductAvailabilityUnavailable)

	bot.handleUpdate(context.Background(), commandUpdate("/products"))

	message := api.lastRendered()
	if !strings.Contains(message.Text, "Visible Pack") {
		t.Errorf("reply = %q, want the available product", message.Text)
	}
	if strings.Contains(message.Text, "Hidden Pack") {
		t.Errorf("reply = %q, must not list an unavailable product", message.Text)
	}
	if !strings.Contains(message.Text, "12.50 USD") {
		t.Errorf("reply = %q, want the formatted price", message.Text)
	}
	if got := countButtonsWithPrefix(message.Keyboard, "prod:"); got != 1 {
		t.Errorf("product buttons = %d, want 1", got)
	}
}

func TestProductsCommandPaginates(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	category := seedCategory(t, categories, "Tech", "")
	for _, name := range []string{"Pack One", "Pack Two", "Pack Three", "Pack Four", "Pack Five", "Pack Six", "Pack Seven"} {
		seedProduct(t, products, category, name, ProductAvailabilityAvailable)
	}

	bot.handleUpdate(context.Background(), commandUpdate("/products"))

	first := api.lastRendered()
	if !strings.Contains(first.Text, "Page 1/2") {
		t.Fatalf("first page = %q, want page 1 of 2", first.Text)
	}
	if findButton(first.Keyboard, "all:2") == nil {
		t.Fatal("first page has no next button")
	}

	bot.handleUpdate(context.Background(), pressButton("all:2"))

	second := api.lastRendered()
	if !strings.Contains(second.Text, "Page 2/2") {
		t.Errorf("second page = %q, want page 2 of 2", second.Text)
	}
	if got := countButtonsWithPrefix(second.Keyboard, "prod:"); got != 2 {
		t.Errorf("second page product buttons = %d, want 2", got)
	}
}

func TestCategoriesCommandShowsCountsAndButtons(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	category := seedCategory(t, categories, "Tech", "")
	seedProduct(t, products, category, "Pack One", ProductAvailabilityAvailable)
	seedProduct(t, products, category, "Pack Two", ProductAvailabilityAvailable)

	bot.handleUpdate(context.Background(), commandUpdate("/categories"))

	message := api.lastRendered()
	if !strings.Contains(message.Text, "Tech") || !strings.Contains(message.Text, "2 products") {
		t.Errorf("reply = %q, want the category and its product count", message.Text)
	}
	if findButton(message.Keyboard, "cat:"+category.ID.Hex()+":0") == nil {
		t.Error("category button is missing")
	}
}

func TestCategoryButtonFiltersProducts(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	tech := seedCategory(t, categories, "Tech", "")
	art := seedCategory(t, categories, "Art", "")
	seedProduct(t, products, tech, "Tech Pack", ProductAvailabilityAvailable)
	seedProduct(t, products, art, "Art Pack", ProductAvailabilityAvailable)

	bot.handleUpdate(context.Background(), pressButton("cat:"+tech.ID.Hex()+":0"))

	message := api.lastRendered()
	if !message.Edited {
		t.Error("category button should edit the message it belongs to")
	}
	if !strings.Contains(message.Text, "Tech Pack") {
		t.Errorf("reply = %q, want the product of the chosen category", message.Text)
	}
	if strings.Contains(message.Text, "Art Pack") {
		t.Errorf("reply = %q, must not include products from another category", message.Text)
	}
}

func TestProductDetailEscapesUserContent(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	category := seedCategory(t, categories, "Tech", "")
	product := seedProduct(t, products, category, "<b>Tom & Jerry</b>", ProductAvailabilityAvailable)

	bot.handleUpdate(context.Background(), pressButton("prod:"+product.ID.Hex()))

	text := api.lastRendered().Text
	if strings.Contains(text, "<b>Tom & Jerry</b>") {
		t.Errorf("detail = %q, want the name escaped", text)
	}
	if !strings.Contains(text, "&lt;b&gt;Tom &amp; Jerry&lt;/b&gt;") {
		t.Errorf("detail = %q, want HTML entities", text)
	}
	for _, want := range []string{"12.50 USD", "Tech", "ZIP file", product.ID.Hex()} {
		if !strings.Contains(text, want) {
			t.Errorf("detail = %q, want it to contain %q", text, want)
		}
	}
}

func TestProductDetailHidesUnavailableProducts(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	category := seedCategory(t, categories, "Tech", "")
	product := seedProduct(t, products, category, "Hidden Pack", ProductAvailabilityUnavailable)

	bot.handleUpdate(context.Background(), pressButton("prod:"+product.ID.Hex()))

	if got := api.lastRendered().Text; !strings.Contains(got, productGoneText) {
		t.Errorf("detail = %q, want %q", got, productGoneText)
	}
}

func TestInactiveCategoryIsHidden(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	category := seedCategory(t, categories, "Archive", CategoryStatusInactive)
	seedProduct(t, products, category, "Old Pack", ProductAvailabilityAvailable)

	bot.handleUpdate(context.Background(), pressButton("cat:"+category.ID.Hex()+":0"))

	if got := api.lastRendered().Text; !strings.Contains(got, categoryGoneText) {
		t.Errorf("reply = %q, want %q", got, categoryGoneText)
	}
}

func TestSearchCommandMatchesNameAndDescription(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	category := seedCategory(t, categories, "Tech", "")
	seedProduct(t, products, category, "Wallpaper Pack", ProductAvailabilityAvailable)
	seedProduct(t, products, category, "Icon Set", ProductAvailabilityAvailable)

	bot.handleUpdate(context.Background(), commandUpdate("/search wallpaper"))

	text := api.lastRendered().Text
	if !strings.Contains(text, "Wallpaper Pack") {
		t.Errorf("search = %q, want the matching product", text)
	}
	if strings.Contains(text, "Icon Set") {
		t.Errorf("search = %q, must not include unrelated products", text)
	}
}

func TestSearchCommandWithoutQueryShowsUsage(t *testing.T) {
	bot, api, _, _ := shopperBot(t)

	bot.handleUpdate(context.Background(), commandUpdate("/search"))

	if got := api.lastRendered().Text; !strings.Contains(got, "/search keyword") {
		t.Errorf("reply = %q, want the usage hint", got)
	}
}

func TestSearchTreatsOperatorsLiterally(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	category := seedCategory(t, categories, "Tech", "")
	seedProduct(t, products, category, "Icon Set", ProductAvailabilityAvailable)

	bot.handleUpdate(context.Background(), commandUpdate("/search .*"))

	if text := api.lastRendered().Text; strings.Contains(text, "Icon Set") {
		t.Errorf("search = %q, want regex operators treated as literal text", text)
	}
}

func TestSearchResultsPaginateWithRememberedQuery(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	category := seedCategory(t, categories, "Tech", "")
	for _, name := range []string{"Pack One", "Pack Two", "Pack Three", "Pack Four", "Pack Five", "Pack Six"} {
		seedProduct(t, products, category, name, ProductAvailabilityAvailable)
	}

	bot.handleUpdate(context.Background(), commandUpdate("/search pack"))

	if text := api.lastRendered().Text; !strings.Contains(text, "Page 1/2") {
		t.Fatalf("search = %q, want page 1 of 2", text)
	}

	bot.handleUpdate(context.Background(), pressButton("srch:2"))

	if text := api.lastRendered().Text; !strings.Contains(text, "Page 2/2") {
		t.Errorf("second search page = %q, want page 2 of 2", text)
	}
}

func TestProductCommandShowsProductByID(t *testing.T) {
	bot, api, categories, products := shopperBot(t)
	category := seedCategory(t, categories, "Tech", "")
	product := seedProduct(t, products, category, "Pack One", ProductAvailabilityAvailable)

	bot.handleUpdate(context.Background(), commandUpdate("/product "+product.ID.Hex()))

	if text := api.lastRendered().Text; !strings.Contains(text, "Pack One") {
		t.Errorf("reply = %q, want the product", text)
	}

	bot.handleUpdate(context.Background(), commandUpdate("/product nope"))

	if text := api.lastRendered().Text; !strings.Contains(text, "/product") {
		t.Errorf("reply = %q, want the usage hint", text)
	}
}

func TestCatalogStoreFailureDoesNotLeakInternals(t *testing.T) {
	bot, api, _, products := shopperBot(t)
	products.data.listProductsErr = errFakeCatalog

	bot.handleUpdate(context.Background(), commandUpdate("/products"))

	text := api.lastRendered().Text
	if !strings.Contains(text, catalogErrorText) {
		t.Errorf("reply = %q, want the generic catalogue error", text)
	}
	if strings.Contains(text, "fake catalogue failure") {
		t.Errorf("reply = %q, must not leak the store error", text)
	}
}

func TestBlockedUserCannotBrowse(t *testing.T) {
	api := newFakeTelegram()
	categories, products := newFakeCatalog()
	users := newFakeUserStore()
	users.users[7] = User{TelegramID: 7, Status: UserStatusBlocked}
	bot := newTestBotWithCatalog(api, nil, users, categories, products)

	bot.handleUpdate(context.Background(), commandUpdate("/products"))
	if text := api.lastRendered().Text; !strings.Contains(text, "blocked") {
		t.Errorf("reply = %q, want the blocked notice", text)
	}

	before := len(api.renderedTexts())
	bot.handleUpdate(context.Background(), pressButton("cats:0"))

	if got := len(api.renderedTexts()); got != before {
		t.Errorf("blocked callback rendered %d extra messages, want none", got-before)
	}
	if got := api.lastCallbackText(); !strings.Contains(got, "blocked") {
		t.Errorf("callback answer = %q, want a blocked notice", got)
	}
}

func TestCatalogMenuButton(t *testing.T) {
	bot, api, _, _ := shopperBot(t)

	bot.handleUpdate(context.Background(), pressButton("menu"))

	message := api.lastRendered()
	if !strings.Contains(message.Text, "Marketplace") {
		t.Errorf("menu = %q, want the marketplace title", message.Text)
	}
	if findButton(message.Keyboard, "cats:0") == nil || findButton(message.Keyboard, "all:0") == nil {
		t.Error("menu is missing its navigation buttons")
	}
}

func TestUnknownCatalogCallbackIsRejected(t *testing.T) {
	bot, api, _, _ := shopperBot(t)

	bot.handleUpdate(context.Background(), pressButton("prod:not-an-id"))

	if got := api.lastRendered().Text; !strings.Contains(got, productGoneText) {
		t.Errorf("reply = %q, want %q", got, productGoneText)
	}
}
