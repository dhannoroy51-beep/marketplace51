package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// handleAdminCallback routes a button press from an admin screen. The caller
// has already verified that the user is the configured administrator.
func (b *Bot) handleAdminCallback(ctx context.Context, query *tgbotapi.CallbackQuery, user User, data string) {
	parts := strings.Split(data, ":")
	chatID := callbackChatID(query)

	switch parts[0] {
	case "cats":
		text, keyboard, err := b.adminCategoriesPage(ctx, parsePage(argumentAt(parts, 1)))
		b.respondAdmin(ctx, query, text, keyboard, err)

	case "prods":
		text, keyboard, err := b.adminProductsPage(ctx, parsePage(argumentAt(parts, 1)))
		b.respondAdmin(ctx, query, text, keyboard, err)

	case "cat":
		id, ok := parseObjectID(argumentAt(parts, 1))
		if !ok {
			b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
			return
		}
		text, keyboard, err := b.adminCategoryPanel(ctx, id)
		b.respondAdmin(ctx, query, text, keyboard, err)

	case "prod":
		id, ok := parseObjectID(argumentAt(parts, 1))
		if !ok {
			b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
			return
		}
		text, keyboard, err := b.adminProductPanel(ctx, id)
		b.respondAdmin(ctx, query, text, keyboard, err)

	case "newcat":
		b.startAddCategory(ctx, chatID, user.TelegramID)

	case "newproduct":
		b.startAddProduct(ctx, chatID, user.TelegramID)

	case "editcat":
		id, ok := parseObjectID(argumentAt(parts, 1))
		if !ok {
			b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
			return
		}
		b.promptCategoryField(ctx, chatID, user.TelegramID, id, argumentAt(parts, 2))

	case "editprod":
		id, ok := parseObjectID(argumentAt(parts, 1))
		if !ok {
			b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
			return
		}
		b.promptProductField(ctx, chatID, user.TelegramID, id, argumentAt(parts, 2))

	case "togcat":
		b.toggleCategoryStatus(ctx, query, argumentAt(parts, 1))

	case "togprod":
		b.toggleProductAvailability(ctx, query, argumentAt(parts, 1))

	case "delcat":
		b.handleCategoryDeleteCallback(ctx, query, parts)

	case "amv":
		b.deleteCategoryNow(ctx, query, argumentAt(parts, 1), CategoryDeleteOptions{
			ReassignTo: objectIDOrZero(argumentAt(parts, 2)),
		})

	case "delprod":
		b.handleProductDeleteCallback(ctx, query, parts)

	case "setcat":
		b.setProductCategory(ctx, query, argumentAt(parts, 1), argumentAt(parts, 2))

	case "setdlv":
		b.setProductDelivery(ctx, query, argumentAt(parts, 1), argumentAt(parts, 2))

	case "wizcat":
		b.applyWizardCategory(ctx, query, user, argumentAt(parts, 1))

	case "wizdlv":
		b.applyWizardDelivery(ctx, query, user, argumentAt(parts, 1))

	default:
		b.respondAdmin(ctx, query, "That button is no longer valid.", backToAdminKeyboard(), nil)
	}
}

// handleCategoryDeleteCallback covers the confirmation and cascade branches.
func (b *Bot) handleCategoryDeleteCallback(ctx context.Context, query *tgbotapi.CallbackQuery, parts []string) {
	chatID := callbackChatID(query)

	switch argumentAt(parts, 1) {
	case "yes":
		b.deleteCategoryNow(ctx, query, argumentAt(parts, 2), CategoryDeleteOptions{})

	case "move":
		b.showReassignTargets(ctx, query, argumentAt(parts, 2))

	case "cascade":
		if argumentAt(parts, 2) == "yes" {
			b.deleteCategoryNow(ctx, query, argumentAt(parts, 3), CategoryDeleteOptions{CascadeProducts: true})
			return
		}
		b.confirmCategoryCascade(ctx, query, argumentAt(parts, 2))

	default:
		id, ok := parseObjectID(argumentAt(parts, 1))
		if !ok {
			b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
			return
		}
		b.sendCategoryDeletePrompt(ctx, chatID, id)
	}
}

// handleProductDeleteCallback confirms a single product deletion.
func (b *Bot) handleProductDeleteCallback(ctx context.Context, query *tgbotapi.CallbackQuery, parts []string) {
	chatID := callbackChatID(query)

	if argumentAt(parts, 1) == "yes" {
		b.deleteProductNow(ctx, query, argumentAt(parts, 2))
		return
	}

	id, ok := parseObjectID(argumentAt(parts, 1))
	if !ok {
		b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
		return
	}
	b.sendProductDeletePrompt(ctx, chatID, id)
}

// promptCategoryField starts a one-field edit for a category.
func (b *Bot) promptCategoryField(ctx context.Context, chatID, userID int64, id bson.ObjectID, field string) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	category, err := b.categories.Get(opCtx, id)
	if errors.Is(err, ErrCategoryNotFound) {
		b.sendKeyboard(ctx, chatID, "That category no longer exists.", backToAdminKeyboard())
		return
	}
	if err != nil {
		b.log.Error("could not load category for edit", "error", b.sanitize(err))
		b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
		return
	}

	var prompt string
	switch field {
	case "name":
		prompt = fmt.Sprintf("Current name: <b>%s</b>\n\nSend the new name.", escapeText(category.Name))
	case "slug":
		prompt = fmt.Sprintf("Current slug: <code>%s</code>\n\nSend the new slug.", escapeText(category.Slug))
	case "description":
		current := "none"
		if category.Description != "" {
			current = truncateText(category.Description, 200)
		}
		prompt = fmt.Sprintf("Current description: <i>%s</i>\n\nSend the new description, or /skip to clear it.", escapeText(current))
	default:
		b.sendKeyboard(ctx, chatID, "That field cannot be edited.", backToAdminKeyboard())
		return
	}

	b.setSession(userID, &adminSession{
		Flow:   flowEditCategory,
		Step:   stepFieldValue,
		Target: id,
		Draft:  adminDraft{Field: field},
	})

	b.sendKeyboard(ctx, chatID, prompt+"\n\n/cancel aborts.", nil)
}

// promptProductField starts a one-field edit for a product.
func (b *Bot) promptProductField(ctx context.Context, chatID, userID int64, id bson.ObjectID, field string) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	product, err := b.products.Get(opCtx, id)
	if errors.Is(err, ErrProductNotFound) {
		b.sendKeyboard(ctx, chatID, "That product no longer exists.", backToAdminKeyboard())
		return
	}
	if err != nil {
		b.log.Error("could not load product for edit", "error", b.sanitize(err))
		b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
		return
	}

	switch field {
	case "delivery":
		b.sendKeyboard(ctx, chatID, "Choose the new <b>delivery type</b>.", newKeyboard(
			[]tgbotapi.InlineKeyboardButton{
				tgbotapi.NewInlineKeyboardButtonData("ZIP file", fmt.Sprintf("adm:setdlv:%s:%s", id.Hex(), DeliveryTypeZipFile)),
				tgbotapi.NewInlineKeyboardButtonData("Download link", fmt.Sprintf("adm:setdlv:%s:%s", id.Hex(), DeliveryTypeDownloadLink)),
			},
			[]tgbotapi.InlineKeyboardButton{
				tgbotapi.NewInlineKeyboardButtonData("Cancel", "adm:prod:"+id.Hex()),
			},
		))
		return

	case "category":
		b.setSession(userID, &adminSession{
			Flow:   flowEditProduct,
			Step:   stepFieldValue,
			Target: id,
			Draft:  adminDraft{Field: field},
		})
		b.sendCategoryPicker(ctx, chatID, "Choose the new <b>category</b>.")
		return

	case "name", "description", "price", "currency", "image":
	default:
		b.sendKeyboard(ctx, chatID, "That field cannot be edited.", backToAdminKeyboard())
		return
	}

	var prompt string
	switch field {
	case "name":
		prompt = fmt.Sprintf("Current name: <b>%s</b>\n\nSend the new name.", escapeText(product.Name))
	case "description":
		current := "none"
		if product.Description != "" {
			current = truncateText(product.Description, 200)
		}
		prompt = fmt.Sprintf("Current description: <i>%s</i>\n\nSend the new description, or /skip to clear it.", escapeText(current))
	case "price":
		prompt = fmt.Sprintf("Current price: %s\n\nSend the new price, for example <code>12.50</code>.", product.PriceLabel())
	case "currency":
		prompt = fmt.Sprintf("Current currency: %s\n\nSend the new three-letter currency code.", escapeText(product.Currency))
	case "image":
		current := "none"
		if product.ImageURL != "" {
			current = truncateText(product.ImageURL, 120)
		}
		prompt = fmt.Sprintf("Current image URL: <i>%s</i>\n\nSend the new URL, or /skip to clear it.", escapeText(current))
	}

	b.setSession(userID, &adminSession{
		Flow:   flowEditProduct,
		Step:   stepFieldValue,
		Target: id,
		Draft:  adminDraft{Field: field},
	})

	b.sendKeyboard(ctx, chatID, prompt+"\n\n/cancel aborts.", nil)
}

// toggleCategoryStatus flips a category between active and inactive.
func (b *Bot) toggleCategoryStatus(ctx context.Context, query *tgbotapi.CallbackQuery, rawID string) {
	id, ok := parseObjectID(rawID)
	if !ok {
		b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
		return
	}

	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	category, err := b.categories.Get(opCtx, id)
	if err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	status := CategoryStatusInactive
	if !category.IsActive() {
		status = CategoryStatusActive
	}

	_, err = b.categories.Update(opCtx, id, CategoryInput{
		Name:        category.Name,
		Slug:        category.Slug,
		Description: category.Description,
		Status:      status,
	})
	if err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	text, keyboard, err := b.adminCategoryPanel(ctx, id)
	b.respondAdmin(ctx, query, text, keyboard, err)
}

// toggleProductAvailability flips a product between available and unavailable.
func (b *Bot) toggleProductAvailability(ctx context.Context, query *tgbotapi.CallbackQuery, rawID string) {
	id, ok := parseObjectID(rawID)
	if !ok {
		b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
		return
	}

	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	product, err := b.products.Get(opCtx, id)
	if err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	availability := ProductAvailabilityUnavailable
	if !product.IsAvailable() {
		availability = ProductAvailabilityAvailable
	}

	if _, err := b.products.UpdateAvailability(opCtx, id, availability); err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	text, keyboard, err := b.adminProductPanel(ctx, id)
	b.respondAdmin(ctx, query, text, keyboard, err)
}

// setProductCategory moves a product into another category.
func (b *Bot) setProductCategory(ctx context.Context, query *tgbotapi.CallbackQuery, rawProductID, rawCategoryID string) {
	productID, okProduct := parseObjectID(rawProductID)
	categoryID, okCategory := parseObjectID(rawCategoryID)
	if !okProduct || !okCategory {
		b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
		return
	}

	b.updateProduct(ctx, query, productID, func(input *ProductInput) {
		input.CategoryID = categoryID
	})
}

// setProductDelivery changes the delivery type of a product.
func (b *Bot) setProductDelivery(ctx context.Context, query *tgbotapi.CallbackQuery, rawProductID, rawDelivery string) {
	productID, ok := parseObjectID(rawProductID)
	delivery := DeliveryType(strings.ToLower(strings.TrimSpace(rawDelivery)))
	if !ok || !delivery.IsValid() {
		b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
		return
	}

	b.updateProduct(ctx, query, productID, func(input *ProductInput) {
		input.DeliveryType = delivery
	})
}

// updateProduct loads a product, applies one change and re-renders its panel.
func (b *Bot) updateProduct(ctx context.Context, query *tgbotapi.CallbackQuery, id bson.ObjectID, change func(*ProductInput)) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	product, err := b.products.Get(opCtx, id)
	if err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	input := ProductInput{
		Name:         product.Name,
		Description:  product.Description,
		CategoryID:   product.CategoryID,
		Price:        product.Price,
		Currency:     product.Currency,
		ImageURL:     product.ImageURL,
		ProductType:  product.ProductType,
		DeliveryType: product.DeliveryType,
		Availability: product.Availability,
	}
	change(&input)

	if _, err := b.products.Update(opCtx, id, input); err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	text, keyboard, err := b.adminProductPanel(ctx, id)
	b.respondAdmin(ctx, query, text, keyboard, err)
}

// confirmCategoryCascade asks for a second confirmation before deleting
// products together with their category.
func (b *Bot) confirmCategoryCascade(ctx context.Context, query *tgbotapi.CallbackQuery, rawID string) {
	id, ok := parseObjectID(rawID)
	if !ok {
		b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
		return
	}

	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	category, err := b.categories.Get(opCtx, id)
	if err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	count, err := b.products.CountByCategory(opCtx, id)
	if err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	text := fmt.Sprintf("<b>Delete %s and %d products?</b>\n\nEvery product in this category will be deleted permanently.", escapeText(category.Name), count)
	b.respond(ctx, query, text, newKeyboard(
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Yes, delete everything", "adm:delcat:cascade:yes:"+id.Hex())},
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Cancel", "adm:cat:"+id.Hex())},
	))
}

// showReassignTargets lists the categories a product can be moved to.
func (b *Bot) showReassignTargets(ctx context.Context, query *tgbotapi.CallbackQuery, rawID string) {
	id, ok := parseObjectID(rawID)
	if !ok {
		b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
		return
	}

	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	category, err := b.categories.Get(opCtx, id)
	if err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	categories, err := b.categories.List(opCtx, CategoryFilter{Status: CategoryStatusActive, Limit: 20})
	if err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	buttons := make([]tgbotapi.InlineKeyboardButton, 0, len(categories))
	for _, target := range categories {
		if target.ID == id {
			continue
		}
		buttons = append(buttons, tgbotapi.NewInlineKeyboardButtonData(
			truncateText(target.Name, 30),
			fmt.Sprintf("adm:amv:%s:%s", id.Hex(), target.ID.Hex()),
		))
	}

	if len(buttons) == 0 {
		b.respondAdmin(ctx, query,
			fmt.Sprintf("There is no other active category to move the products of <b>%s</b> to. Create one first, or delete the products.", escapeText(category.Name)),
			backToAdminKeyboard(), nil)
		return
	}

	rows := buttonRows(buttons, 2)
	rows = append(rows, []tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("Cancel", "adm:cat:"+id.Hex()),
	})

	text := fmt.Sprintf("<b>Move products out of %s</b>\n\nChoose the category that should receive them. The category is deleted afterwards.", escapeText(category.Name))
	b.respond(ctx, query, text, newKeyboard(rows...))
}

// deleteCategoryNow removes a category with the chosen product strategy.
func (b *Bot) deleteCategoryNow(ctx context.Context, query *tgbotapi.CallbackQuery, rawID string, opts CategoryDeleteOptions) {
	id, ok := parseObjectID(rawID)
	if !ok {
		b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
		return
	}

	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	result, err := b.categories.Delete(opCtx, id, opts)
	if err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	var builder strings.Builder
	fmt.Fprintf(&builder, "Category <b>%s</b> deleted.", escapeText(result.Category.Name))
	if result.ReassignedProducts > 0 {
		fmt.Fprintf(&builder, "\n%d products moved to the new category.", result.ReassignedProducts)
	}
	if result.DeletedProducts > 0 {
		fmt.Fprintf(&builder, "\n%d products deleted with it.", result.DeletedProducts)
	}

	b.respond(ctx, query, builder.String(), backToAdminKeyboard())
}

// deleteProductNow removes a product after confirmation.
func (b *Bot) deleteProductNow(ctx context.Context, query *tgbotapi.CallbackQuery, rawID string) {
	id, ok := parseObjectID(rawID)
	if !ok {
		b.respondAdmin(ctx, query, missingRecordText, backToAdminKeyboard(), nil)
		return
	}

	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	product, err := b.products.Delete(opCtx, id)
	if err != nil {
		b.respondAdmin(ctx, query, "", nil, err)
		return
	}

	b.respond(ctx, query, fmt.Sprintf("Product <b>%s</b> deleted.", escapeText(product.Name)), backToAdminKeyboard())
}

// applyWizardCategory stores a category chosen from the shared picker, either
// mid-way through the add wizard or when changing a product's category.
func (b *Bot) applyWizardCategory(ctx context.Context, query *tgbotapi.CallbackQuery, user User, rawID string) {
	session := b.session(user.TelegramID)
	if session == nil {
		b.respondAdmin(ctx, query, "That selection expired. Use /addproduct to start again.", nil, nil)
		return
	}

	category, err := b.lookupCategory(ctx, rawID)
	if err != nil {
		b.respondAdmin(ctx, query, "That category no longer exists. Pick another one.", nil, nil)
		return
	}

	// The same picker serves the add wizard and the "change category" edit.
	if session.Flow == flowEditProduct && session.Draft.Field == "category" {
		b.clearSession(user.TelegramID)
		b.setProductCategory(ctx, query, session.Target.Hex(), category.ID.Hex())
		return
	}

	if session.Flow != flowAddProduct || session.Step != stepProductCategory {
		b.respondAdmin(ctx, query, "That selection expired. Use /addproduct to start again.", nil, nil)
		return
	}

	session.Draft.CategoryID = category.ID
	session.Step = stepProductPrice
	b.setSession(user.TelegramID, session)

	b.respond(ctx, query, fmt.Sprintf(
		"Category: <b>%s</b>\n\nStep 4/7: send the <b>price</b>, for example <code>12.50</code>.",
		escapeText(category.Name)), nil)
}

// applyWizardDelivery stores the delivery type chosen during the product
// wizard and creates the product.
func (b *Bot) applyWizardDelivery(ctx context.Context, query *tgbotapi.CallbackQuery, user User, rawDelivery string) {
	session := b.session(user.TelegramID)
	if session == nil || session.Flow != flowAddProduct || session.Step != stepProductDelivery {
		b.respondAdmin(ctx, query, "That selection expired. Use /addproduct to start again.", nil, nil)
		return
	}

	delivery := DeliveryType(strings.ToLower(strings.TrimSpace(rawDelivery)))
	if !delivery.IsValid() {
		b.respondAdmin(ctx, query, "Unknown delivery type.", nil, nil)
		return
	}

	b.finishAddProduct(ctx, user.TelegramID, session, delivery, func(ctx context.Context, text string, keyboard *tgbotapi.InlineKeyboardMarkup) {
		b.respond(ctx, query, text, keyboard)
	})
}

// respondAdmin maps store errors onto admin-facing messages and replies.
func (b *Bot) respondAdmin(ctx context.Context, query *tgbotapi.CallbackQuery, text string, keyboard *tgbotapi.InlineKeyboardMarkup, err error) {
	switch {
	case err == nil:
	case errors.Is(err, ErrCategoryNotFound):
		text, keyboard = "That category no longer exists.", backToAdminKeyboard()
	case errors.Is(err, ErrProductNotFound):
		text, keyboard = "That product no longer exists.", backToAdminKeyboard()
	case errors.Is(err, ErrCategoryNotEmpty):
		text, keyboard = "The category still contains products, so it was not deleted.", backToAdminKeyboard()
	case errors.Is(err, ErrProductDuplicate):
		text, keyboard = "That category already has a product with this name.", backToAdminKeyboard()
	case errors.Is(err, ErrCategoryDuplicate):
		text, keyboard = "Another category already uses that name or slug.", backToAdminKeyboard()
	case errors.Is(err, ErrInvalidCategory), errors.Is(err, ErrInvalidProduct):
		text, keyboard = "That value is not valid: "+validationDetail(err), backToAdminKeyboard()
	default:
		b.log.Error("admin catalogue action failed", "error", b.sanitize(err))
		text, keyboard = catalogErrorText, backToAdminKeyboard()
	}

	b.respond(ctx, query, text, keyboard)
}

// objectIDOrZero parses an identifier, returning the zero value when it is
// missing or malformed.
func objectIDOrZero(raw string) bson.ObjectID {
	id, ok := parseObjectID(raw)
	if !ok {
		return bson.ObjectID{}
	}

	return id
}

// callbackChatID finds the chat a button belongs to.
func callbackChatID(query *tgbotapi.CallbackQuery) int64 {
	if query == nil {
		return 0
	}
	if query.Message != nil && query.Message.Chat != nil {
		return query.Message.Chat.ID
	}
	if query.From != nil {
		return query.From.ID
	}

	return 0
}
