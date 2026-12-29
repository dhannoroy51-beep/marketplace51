package main

import (
	"context"
	"strings"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

const testAdminID int64 = 4242

// adminBot builds a bot whose configured administrator is testAdminID.
func adminBot(t *testing.T) (*Bot, *fakeTelegram, *fakeCategoryStore, *fakeProductStore) {
	t.Helper()

	api := newFakeTelegram()
	categories, products := newFakeCatalog()
	bot := newTestBotWithCatalog(api, nil, newFakeUserStore(), categories, products)
	bot.cfg.AdminTelegramID = testAdminID

	return bot, api, categories, products
}

func adminMessage(text string) tgbotapi.Update {
	from := tgbotapi.User{ID: testAdminID, UserName: "owner", FirstName: "Owner"}
	return messageUpdate(text, from)
}

func adminPress(data string) tgbotapi.Update {
	from := tgbotapi.User{ID: testAdminID, UserName: "owner", FirstName: "Owner"}

	return tgbotapi.Update{
		UpdateID: 3,
		CallbackQuery: &tgbotapi.CallbackQuery{
			ID:   "cb-admin",
			From: &from,
			Data: data,
			Message: &tgbotapi.Message{
				MessageID: 20,
				Chat:      &tgbotapi.Chat{ID: from.ID, Type: "private"},
			},
		},
	}
}

// sendAll feeds several messages to the bot in order.
func sendAll(bot *Bot, updates ...tgbotapi.Update) {
	for _, update := range updates {
		bot.handleUpdate(context.Background(), update)
	}
}

func TestNonAdminDeniedAdminCommands(t *testing.T) {
	commands := []string{
		"/addcategory",
		"/editcategory 0123456789abcdef01234567",
		"/deletecategory 0123456789abcdef01234567",
		"/categoriesadmin",
		"/addproduct",
		"/editproduct 0123456789abcdef01234567",
		"/deleteproduct 0123456789abcdef01234567",
		"/productsadmin",
	}

	for _, command := range commands {
		t.Run(command, func(t *testing.T) {
			bot, api, categories, products := shopperBot(t)

			bot.handleUpdate(context.Background(), commandUpdate(command))

			if text := api.lastRendered().Text; !strings.Contains(text, adminOnlyText) {
				t.Errorf("reply = %q, want the admin-only notice", text)
			}
			if categories.count() != 0 || products.count() != 0 {
				t.Error("a denied command changed the catalogue")
			}
		})
	}
}

func TestNonAdminDeniedAdminCallback(t *testing.T) {
	bot, api, categories, _ := shopperBot(t)

	bot.handleUpdate(context.Background(), pressButton("adm:newcat"))

	if got := api.lastCallbackText(); !strings.Contains(got, "Admins only") {
		t.Errorf("callback answer = %q, want an admin-only notice", got)
	}
	if bot.session(7) != nil {
		t.Error("a denied callback started a wizard")
	}
	if categories.count() != 0 {
		t.Error("a denied callback changed the catalogue")
	}
}

func TestAddCategoryWizard(t *testing.T) {
	bot, api, categories, _ := adminBot(t)

	sendAll(bot, adminMessage("/addcategory"))
	if text := api.lastRendered().Text; !strings.Contains(text, "Step 1/3") {
		t.Fatalf("first prompt = %q, want step 1", text)
	}

	sendAll(bot, adminMessage("Digital Art"))
	if text := api.lastRendered().Text; !strings.Contains(text, "digital-art") {
		t.Fatalf("slug prompt = %q, want the suggested slug", text)
	}

	sendAll(bot, adminMessage("/skip"))
	if text := api.lastRendered().Text; !strings.Contains(text, "Step 3/3") {
		t.Fatalf("description prompt = %q, want step 3", text)
	}

	sendAll(bot, adminMessage("/skip"))

	panel := api.lastRendered().Text
	if !strings.Contains(panel, "Digital Art") || !strings.Contains(panel, "digital-art") {
		t.Errorf("panel = %q, want the created category", panel)
	}
	if categories.count() != 1 {
		t.Errorf("categories = %d, want 1", categories.count())
	}
	if bot.session(testAdminID) != nil {
		t.Error("the wizard session was not cleared after creation")
	}
}

func TestAddCategoryRejectsDuplicate(t *testing.T) {
	bot, api, categories, _ := adminBot(t)
	seedCategory(t, categories, "Tech", "")

	sendAll(bot,
		adminMessage("/addcategory"),
		adminMessage("Tech"),
		adminMessage("tech"),
		adminMessage("/skip"),
	)

	if text := api.lastRendered().Text; !strings.Contains(text, "already exists") {
		t.Errorf("reply = %q, want a duplicate warning", text)
	}
	if categories.count() != 1 {
		t.Errorf("categories = %d, want the original only", categories.count())
	}
}

func TestAddCategoryKeepsSessionOnValidationError(t *testing.T) {
	bot, api, _, _ := adminBot(t)

	sendAll(bot, adminMessage("/addcategory"), adminMessage("A"))

	if text := api.lastRendered().Text; !strings.Contains(text, "at least") {
		t.Errorf("reply = %q, want a validation message", text)
	}

	session := bot.session(testAdminID)
	if session == nil || session.Step != stepCategoryName {
		t.Fatalf("session = %+v, want the name step still open", session)
	}
}

func TestAddProductWizard(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")

	sendAll(bot, adminMessage("/addproduct"))
	if text := api.lastRendered().Text; !strings.Contains(text, "Step 1/7") {
		t.Fatalf("first prompt = %q, want step 1", text)
	}

	sendAll(bot, adminMessage("Premium Pack"))
	sendAll(bot, adminMessage("A great pack"))

	picker := api.lastRendered()
	if !strings.Contains(picker.Text, "Step 3/7") {
		t.Fatalf("category prompt = %q, want step 3", picker.Text)
	}
	if findButton(picker.Keyboard, "adm:wizcat:"+category.ID.Hex()) == nil {
		t.Fatal("category picker has no button for the seeded category")
	}

	bot.handleUpdate(context.Background(), adminPress("adm:wizcat:"+category.ID.Hex()))
	if text := api.lastRendered().Text; !strings.Contains(text, "Step 4/7") {
		t.Fatalf("price prompt = %q, want step 4", text)
	}

	sendAll(bot, adminMessage("12.50"))
	if text := api.lastRendered().Text; !strings.Contains(text, "Step 5/7") {
		t.Fatalf("currency prompt = %q, want step 5", text)
	}

	sendAll(bot, adminMessage("/skip"))
	sendAll(bot, adminMessage("/skip"))

	delivery := api.lastRendered()
	if findButton(delivery.Keyboard, "adm:wizdlv:"+string(DeliveryTypeDownloadLink)) == nil {
		t.Fatal("delivery step has no download-link button")
	}

	bot.handleUpdate(context.Background(), adminPress("adm:wizdlv:"+string(DeliveryTypeDownloadLink)))

	panel := api.lastRendered().Text
	for _, want := range []string{"Premium Pack", "12.50 USD", "Secure download link"} {
		if !strings.Contains(panel, want) {
			t.Errorf("panel = %q, want it to contain %q", panel, want)
		}
	}
	if products.count() != 1 {
		t.Errorf("products = %d, want 1", products.count())
	}

	list, err := products.List(context.Background(), ProductFilter{})
	if err != nil || len(list) != 1 {
		t.Fatalf("stored products = %v, error = %v", list, err)
	}
	stored := list[0]
	if stored.DeliveryType != DeliveryTypeDownloadLink || stored.ProductType != ProductTypeDigital {
		t.Errorf("stored product = %+v, want the wizard choices", stored)
	}
}

func TestEditCategoryName(t *testing.T) {
	bot, api, categories, _ := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")

	sendAll(bot, adminMessage("/editcategory "+category.ID.Hex()))
	if panel := api.lastRendered().Text; !strings.Contains(panel, "Tech") {
		t.Fatalf("panel = %q, want the category", panel)
	}

	bot.handleUpdate(context.Background(), adminPress("adm:editcat:"+category.ID.Hex()+":name"))
	sendAll(bot, adminMessage("Technology"))

	panel := api.lastRendered().Text
	if !strings.Contains(panel, "Technology") {
		t.Errorf("panel = %q, want the new name", panel)
	}

	updated, err := categories.Get(context.Background(), category.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if updated.Name != "Technology" || updated.Slug != "technology" {
		t.Errorf("stored category = %+v, want the renamed values", updated)
	}
}

func TestEditProductPrice(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")
	product := seedProduct(t, products, category, "Pack", ProductAvailabilityAvailable)

	sendAll(bot, adminMessage("/editproduct "+product.ID.Hex()))
	bot.handleUpdate(context.Background(), adminPress("adm:editprod:"+product.ID.Hex()+":price"))
	sendAll(bot, adminMessage("9.99"))

	if panel := api.lastRendered().Text; !strings.Contains(panel, "9.99 USD") {
		t.Errorf("panel = %q, want the new price", panel)
	}

	updated, err := products.Get(context.Background(), product.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if updated.Price != 999 {
		t.Errorf("Price = %d, want 999", updated.Price)
	}
}

func TestEditProductRejectsInvalidPrice(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")
	product := seedProduct(t, products, category, "Pack", ProductAvailabilityAvailable)

	sendAll(bot, adminMessage("/editproduct "+product.ID.Hex()))
	bot.handleUpdate(context.Background(), adminPress("adm:editprod:"+product.ID.Hex()+":price"))
	sendAll(bot, adminMessage("free"))

	if text := api.lastRendered().Text; !strings.Contains(text, "not valid") {
		t.Errorf("reply = %q, want a validation message", text)
	}
	if bot.session(testAdminID) == nil {
		t.Error("the edit session was cleared on a validation error")
	}
}

func TestEditProductCategory(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	from := seedCategory(t, categories, "Tech", "")
	to := seedCategory(t, categories, "Art", "")
	product := seedProduct(t, products, from, "Pack", ProductAvailabilityAvailable)

	sendAll(bot, adminMessage("/editproduct "+product.ID.Hex()))
	bot.handleUpdate(context.Background(), adminPress("adm:editprod:"+product.ID.Hex()+":category"))

	picker := api.lastRendered()
	if findButton(picker.Keyboard, "adm:wizcat:"+to.ID.Hex()) == nil {
		t.Fatal("category picker has no button for the target category")
	}

	bot.handleUpdate(context.Background(), adminPress("adm:wizcat:"+to.ID.Hex()))

	if panel := api.lastRendered().Text; !strings.Contains(panel, "Art") {
		t.Errorf("panel = %q, want the new category", panel)
	}

	updated, err := products.Get(context.Background(), product.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if updated.CategoryID != to.ID {
		t.Error("the product was not moved to the chosen category")
	}
	if bot.session(testAdminID) != nil {
		t.Error("the edit session was not cleared after the change")
	}
}

func TestEditProductDelivery(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")
	product := seedProduct(t, products, category, "Pack", ProductAvailabilityAvailable)

	sendAll(bot, adminMessage("/editproduct "+product.ID.Hex()))
	bot.handleUpdate(context.Background(), adminPress("adm:editprod:"+product.ID.Hex()+":delivery"))

	choice := api.lastRendered()
	button := "adm:setdlv:" + product.ID.Hex() + ":" + string(DeliveryTypeDownloadLink)
	if findButton(choice.Keyboard, button) == nil {
		t.Fatal("delivery picker is missing the download-link button")
	}

	bot.handleUpdate(context.Background(), adminPress(button))

	if panel := api.lastRendered().Text; !strings.Contains(panel, "Secure download link") {
		t.Errorf("panel = %q, want the new delivery type", panel)
	}

	updated, err := products.Get(context.Background(), product.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if updated.DeliveryType != DeliveryTypeDownloadLink {
		t.Errorf("DeliveryType = %q, want download_link", updated.DeliveryType)
	}
}

func TestEditCategoryRejectsDuplicateName(t *testing.T) {
	bot, api, categories, _ := adminBot(t)
	seedCategory(t, categories, "Tech", "")
	art := seedCategory(t, categories, "Art", "")

	sendAll(bot, adminMessage("/editcategory "+art.ID.Hex()))
	bot.handleUpdate(context.Background(), adminPress("adm:editcat:"+art.ID.Hex()+":name"))
	sendAll(bot, adminMessage("Tech"))

	if text := api.lastRendered().Text; !strings.Contains(text, "already uses that name") {
		t.Errorf("reply = %q, want a duplicate warning", text)
	}

	unchanged, err := categories.Get(context.Background(), art.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if unchanged.Name != "Art" {
		t.Errorf("Name = %q, want the original", unchanged.Name)
	}
}

func TestEditProductFields(t *testing.T) {
	tests := []struct {
		field string
		value string
		check func(Product) bool
	}{
		{field: "name", value: "Renamed Pack", check: func(p Product) bool { return p.Name == "Renamed Pack" }},
		{field: "description", value: "Fresh copy", check: func(p Product) bool { return p.Description == "Fresh copy" }},
		{field: "currency", value: "EUR", check: func(p Product) bool { return p.Currency == "EUR" }},
		{field: "image", value: "https://cdn.example.com/cover.png", check: func(p Product) bool {
			return p.ImageURL == "https://cdn.example.com/cover.png"
		}},
	}

	for _, test := range tests {
		t.Run(test.field, func(t *testing.T) {
			bot, _, categories, products := adminBot(t)
			category := seedCategory(t, categories, "Tech", "")
			product := seedProduct(t, products, category, "Pack", ProductAvailabilityAvailable)

			sendAll(bot, adminMessage("/editproduct "+product.ID.Hex()))
			bot.handleUpdate(context.Background(), adminPress("adm:editprod:"+product.ID.Hex()+":"+test.field))
			sendAll(bot, adminMessage(test.value))

			updated, err := products.Get(context.Background(), product.ID)
			if err != nil {
				t.Fatalf("Get() error = %v", err)
			}
			if !test.check(updated) {
				t.Errorf("product = %+v, want the edited %s", updated, test.field)
			}
		})
	}
}

func TestAddProductRejectsInvalidCurrency(t *testing.T) {
	bot, api, categories, _ := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")

	sendAll(bot,
		adminMessage("/addproduct"),
		adminMessage("Premium Pack"),
		adminMessage("/skip"),
	)
	bot.handleUpdate(context.Background(), adminPress("adm:wizcat:"+category.ID.Hex()))
	sendAll(bot, adminMessage("12.50"), adminMessage("US"))

	if text := api.lastRendered().Text; !strings.Contains(text, "three-letter") {
		t.Errorf("reply = %q, want a currency warning", text)
	}

	session := bot.session(testAdminID)
	if session == nil || session.Step != stepProductCurrency {
		t.Fatalf("session = %+v, want the currency step still open", session)
	}
}

func TestToggleProductAvailability(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")
	product := seedProduct(t, products, category, "Pack", ProductAvailabilityAvailable)

	bot.handleUpdate(context.Background(), adminPress("adm:togprod:"+product.ID.Hex()))

	if panel := api.lastRendered().Text; !strings.Contains(panel, "Unavailable") {
		t.Errorf("panel = %q, want the product marked unavailable", panel)
	}

	updated, err := products.Get(context.Background(), product.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if updated.IsAvailable() {
		t.Error("product is still available after the toggle")
	}
}

func TestToggleCategoryStatus(t *testing.T) {
	bot, api, categories, _ := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")

	bot.handleUpdate(context.Background(), adminPress("adm:togcat:"+category.ID.Hex()))

	if panel := api.lastRendered().Text; !strings.Contains(panel, "Inactive") {
		t.Errorf("panel = %q, want the category deactivated", panel)
	}

	updated, err := categories.Get(context.Background(), category.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if updated.IsActive() {
		t.Error("category is still active after the toggle")
	}
}

func TestDeleteProductNeedsConfirmation(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")
	product := seedProduct(t, products, category, "Pack", ProductAvailabilityAvailable)

	sendAll(bot, adminMessage("/deleteproduct "+product.ID.Hex()))

	prompt := api.lastRendered()
	if !strings.Contains(prompt.Text, "Delete") {
		t.Fatalf("prompt = %q, want a confirmation", prompt.Text)
	}
	if findButton(prompt.Keyboard, "adm:delprod:yes:"+product.ID.Hex()) == nil {
		t.Fatal("confirmation button is missing")
	}
	if products.count() != 1 {
		t.Error("the product was deleted before confirmation")
	}

	bot.handleUpdate(context.Background(), adminPress("adm:delprod:yes:"+product.ID.Hex()))

	if text := api.lastRendered().Text; !strings.Contains(text, "deleted") {
		t.Errorf("reply = %q, want a deletion notice", text)
	}
	if products.count() != 0 {
		t.Errorf("products = %d, want 0", products.count())
	}
}

func TestDeleteEmptyCategoryNeedsConfirmation(t *testing.T) {
	bot, api, categories, _ := adminBot(t)
	category := seedCategory(t, categories, "Empty", "")

	sendAll(bot, adminMessage("/deletecategory "+category.ID.Hex()))

	prompt := api.lastRendered()
	if !strings.Contains(prompt.Text, "no products") {
		t.Fatalf("prompt = %q, want the empty-category notice", prompt.Text)
	}
	if findButton(prompt.Keyboard, "adm:delcat:yes:"+category.ID.Hex()) == nil {
		t.Fatal("confirmation button is missing")
	}

	bot.handleUpdate(context.Background(), adminPress("adm:delcat:yes:"+category.ID.Hex()))

	if categories.count() != 0 {
		t.Errorf("categories = %d, want 0", categories.count())
	}
}

func TestDeleteCategoryWithProductsRequiresStrategy(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")
	seedProduct(t, products, category, "Pack", ProductAvailabilityAvailable)

	sendAll(bot, adminMessage("/deletecategory "+category.ID.Hex()))

	prompt := api.lastRendered()
	if !strings.Contains(prompt.Text, "1") || !strings.Contains(prompt.Text, "products") {
		t.Errorf("prompt = %q, want the product count", prompt.Text)
	}
	if findButton(prompt.Keyboard, "adm:delcat:move:"+category.ID.Hex()) == nil {
		t.Error("prompt has no reassign option")
	}
	if findButton(prompt.Keyboard, "adm:delcat:cascade:"+category.ID.Hex()) == nil {
		t.Error("prompt has no cascade option")
	}
	if categories.count() != 1 {
		t.Error("the category was deleted without a strategy")
	}
}

func TestDeleteCategoryReassignsProducts(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	from := seedCategory(t, categories, "Tech", "")
	to := seedCategory(t, categories, "Archive", "")
	product := seedProduct(t, products, from, "Pack", ProductAvailabilityAvailable)

	bot.handleUpdate(context.Background(), adminPress("adm:delcat:move:"+from.ID.Hex()))
	if text := api.lastRendered().Text; !strings.Contains(text, "Move products") {
		t.Fatalf("reply = %q, want the reassign picker", text)
	}

	bot.handleUpdate(context.Background(), adminPress("adm:amv:"+from.ID.Hex()+":"+to.ID.Hex()))

	if text := api.lastRendered().Text; !strings.Contains(text, "moved") {
		t.Errorf("reply = %q, want a reassignment notice", text)
	}
	if categories.count() != 1 {
		t.Errorf("categories = %d, want the target only", categories.count())
	}

	moved, err := products.Get(context.Background(), product.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if moved.CategoryID != to.ID {
		t.Error("the product was not moved to the target category")
	}
}

func TestDeleteCategoryCascadeNeedsSecondConfirmation(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	category := seedCategory(t, categories, "Tech", "")
	seedProduct(t, products, category, "Pack", ProductAvailabilityAvailable)

	bot.handleUpdate(context.Background(), adminPress("adm:delcat:cascade:"+category.ID.Hex()))

	confirm := api.lastRendered()
	if !strings.Contains(confirm.Text, "1 products") {
		t.Errorf("confirmation = %q, want the number of products", confirm.Text)
	}
	if findButton(confirm.Keyboard, "adm:delcat:cascade:yes:"+category.ID.Hex()) == nil {
		t.Fatal("second confirmation button is missing")
	}
	if categories.count() != 1 || products.count() != 1 {
		t.Fatal("the cascade ran before the second confirmation")
	}

	bot.handleUpdate(context.Background(), adminPress("adm:delcat:cascade:yes:"+category.ID.Hex()))

	if text := api.lastRendered().Text; !strings.Contains(text, "deleted with it") {
		t.Errorf("reply = %q, want a cascade notice", text)
	}
	if categories.count() != 0 || products.count() != 0 {
		t.Errorf("categories/products = %d/%d, want 0/0", categories.count(), products.count())
	}
}

func TestAdminListsShowHiddenRecords(t *testing.T) {
	bot, api, categories, products := adminBot(t)
	active := seedCategory(t, categories, "Tech", "")
	inactive := seedCategory(t, categories, "Archive", CategoryStatusInactive)
	seedProduct(t, products, active, "Visible Pack", ProductAvailabilityAvailable)
	seedProduct(t, products, active, "Hidden Pack", ProductAvailabilityUnavailable)

	sendAll(bot, adminMessage("/categoriesadmin"))

	categoryList := api.lastRendered()
	for _, want := range []string{"Tech", "Archive", "Inactive"} {
		if !strings.Contains(categoryList.Text, want) {
			t.Errorf("category list = %q, want it to contain %q", categoryList.Text, want)
		}
	}
	if findButton(categoryList.Keyboard, "adm:cat:"+inactive.ID.Hex()) == nil {
		t.Error("inactive category has no admin button")
	}

	sendAll(bot, adminMessage("/productsadmin"))

	productList := api.lastRendered()
	for _, want := range []string{"Visible Pack", "Hidden Pack", "Unavailable"} {
		if !strings.Contains(productList.Text, want) {
			t.Errorf("product list = %q, want it to contain %q", productList.Text, want)
		}
	}
}

func TestAdminUsageHints(t *testing.T) {
	bot, api, _, _ := adminBot(t)

	tests := map[string]string{
		"/editcategory":   "/editcategory",
		"/deletecategory": "/deletecategory",
		"/editproduct":    "/editproduct",
		"/deleteproduct":  "/deleteproduct",
	}

	for command, want := range tests {
		bot.handleUpdate(context.Background(), adminMessage(command))
		if text := api.lastRendered().Text; !strings.Contains(text, want) {
			t.Errorf("%s reply = %q, want a usage hint", command, text)
		}
	}
}

func TestCancelClearsWizard(t *testing.T) {
	bot, api, _, _ := adminBot(t)

	sendAll(bot, adminMessage("/addcategory"))
	if bot.session(testAdminID) == nil {
		t.Fatal("the wizard did not start")
	}

	sendAll(bot, adminMessage("/cancel"))

	if text := api.lastRendered().Text; !strings.Contains(text, "Cancelled") {
		t.Errorf("reply = %q, want a cancellation notice", text)
	}
	if bot.session(testAdminID) != nil {
		t.Error("the session survived /cancel")
	}
}

func TestAdminStoreFailureDoesNotLeakInternals(t *testing.T) {
	bot, api, _, products := adminBot(t)
	products.data.listProductsErr = errFakeCatalog

	sendAll(bot, adminMessage("/productsadmin"))

	text := api.lastRendered().Text
	if !strings.Contains(text, catalogErrorText) {
		t.Errorf("reply = %q, want the generic catalogue error", text)
	}
	if strings.Contains(text, "fake catalogue failure") {
		t.Errorf("reply = %q, must not leak the store error", text)
	}
}
