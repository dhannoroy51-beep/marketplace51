package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

const (
	adminCallbackPrefix = "adm:"

	deleteCategoryUsage = "Usage: <code>/deletecategory &lt;category id&gt;</code>"
	deleteProductUsage  = "Usage: <code>/deleteproduct &lt;product id&gt;</code>"
	editCategoryUsage   = "Usage: <code>/editcategory &lt;category id&gt;</code>"
	editProductUsage    = "Usage: <code>/editproduct &lt;product id&gt;</code>"
	missingRecordText   = "No record matches that ID."
)

// requireAdmin refuses the command for anyone but the configured admin.
func (b *Bot) requireAdmin(ctx context.Context, chatID, userID int64) bool {
	if b.isAdmin(userID) {
		return true
	}

	b.sendKeyboard(ctx, chatID, adminOnlyText, nil)
	return false
}

// handleAddCategoryCommand starts the category wizard.
func (b *Bot) handleAddCategoryCommand(ctx context.Context, chatID, userID int64) {
	if !b.requireAdmin(ctx, chatID, userID) {
		return
	}

	b.startAddCategory(ctx, chatID, userID)
}

// handleAddProductCommand starts the product wizard.
func (b *Bot) handleAddProductCommand(ctx context.Context, chatID, userID int64) {
	if !b.requireAdmin(ctx, chatID, userID) {
		return
	}

	b.startAddProduct(ctx, chatID, userID)
}

// handleEditCategoryCommand opens the edit panel for a category.
func (b *Bot) handleEditCategoryCommand(ctx context.Context, chatID, userID int64, args string) {
	if !b.requireAdmin(ctx, chatID, userID) {
		return
	}

	id, ok := parseObjectID(args)
	if !ok {
		b.sendKeyboard(ctx, chatID, editCategoryUsage, nil)
		return
	}

	b.sendCategoryPanel(ctx, chatID, id)
}

// handleEditProductCommand opens the edit panel for a product.
func (b *Bot) handleEditProductCommand(ctx context.Context, chatID, userID int64, args string) {
	if !b.requireAdmin(ctx, chatID, userID) {
		return
	}

	id, ok := parseObjectID(args)
	if !ok {
		b.sendKeyboard(ctx, chatID, editProductUsage, nil)
		return
	}

	b.sendProductPanel(ctx, chatID, id)
}

// handleDeleteCategoryCommand asks how to handle a category's products.
func (b *Bot) handleDeleteCategoryCommand(ctx context.Context, chatID, userID int64, args string) {
	if !b.requireAdmin(ctx, chatID, userID) {
		return
	}

	id, ok := parseObjectID(args)
	if !ok {
		b.sendKeyboard(ctx, chatID, deleteCategoryUsage, nil)
		return
	}

	b.sendCategoryDeletePrompt(ctx, chatID, id)
}

// handleDeleteProductCommand asks for confirmation before deleting a product.
func (b *Bot) handleDeleteProductCommand(ctx context.Context, chatID, userID int64, args string) {
	if !b.requireAdmin(ctx, chatID, userID) {
		return
	}

	id, ok := parseObjectID(args)
	if !ok {
		b.sendKeyboard(ctx, chatID, deleteProductUsage, nil)
		return
	}

	b.sendProductDeletePrompt(ctx, chatID, id)
}

// handleCategoriesAdminCommand lists every category with its status.
func (b *Bot) handleCategoriesAdminCommand(ctx context.Context, chatID, userID int64, args string) {
	if !b.requireAdmin(ctx, chatID, userID) {
		return
	}

	text, keyboard, err := b.adminCategoriesPage(ctx, parsePage(args))
	b.replyAdmin(ctx, chatID, text, keyboard, err)
}

// handleProductsAdminCommand lists every product, including unavailable ones.
func (b *Bot) handleProductsAdminCommand(ctx context.Context, chatID, userID int64, args string) {
	if !b.requireAdmin(ctx, chatID, userID) {
		return
	}

	text, keyboard, err := b.adminProductsPage(ctx, parsePage(args))
	b.replyAdmin(ctx, chatID, text, keyboard, err)
}

// handleCancelCommand abandons any wizard in progress.
func (b *Bot) handleCancelCommand(ctx context.Context, chatID, userID int64) {
	if b.session(userID) == nil {
		b.sendKeyboard(ctx, chatID, "Nothing to cancel.", nil)
		return
	}

	b.clearSession(userID)
	b.sendKeyboard(ctx, chatID, "Cancelled.", nil)
}

// replyAdmin sends an admin screen or maps a store error onto a message.
func (b *Bot) replyAdmin(ctx context.Context, chatID int64, text string, keyboard *tgbotapi.InlineKeyboardMarkup, err error) {
	switch {
	case err == nil:
		b.sendKeyboard(ctx, chatID, text, keyboard)
	case errors.Is(err, ErrCategoryNotFound):
		b.sendKeyboard(ctx, chatID, "That category no longer exists.", backToAdminKeyboard())
	case errors.Is(err, ErrProductNotFound):
		b.sendKeyboard(ctx, chatID, "That product no longer exists.", backToAdminKeyboard())
	default:
		b.log.Error("admin catalogue request failed", "chat_id", chatID, "error", b.sanitize(err))
		b.sendKeyboard(ctx, chatID, catalogErrorText, backToAdminKeyboard())
	}
}

// adminCategoriesPage renders one page of the admin category list.
func (b *Bot) adminCategoriesPage(ctx context.Context, page int) (string, *tgbotapi.InlineKeyboardMarkup, error) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	total, err := b.categories.Count(opCtx, CategoryFilter{})
	if err != nil {
		return "", nil, err
	}

	window := newPageWindow(int(total), page, adminPageSize)
	categories, err := b.categories.List(opCtx, CategoryFilter{Limit: adminPageSize, Offset: int64(window.Start)})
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

	text, keyboard := renderAdminCategoryList(categories, counts, window)
	return text, keyboard, nil
}

// adminProductsPage renders one page of the admin product list.
func (b *Bot) adminProductsPage(ctx context.Context, page int) (string, *tgbotapi.InlineKeyboardMarkup, error) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	total, err := b.products.Count(opCtx, ProductFilter{})
	if err != nil {
		return "", nil, err
	}

	window := newPageWindow(int(total), page, adminPageSize)
	products, err := b.products.List(opCtx, ProductFilter{Limit: adminPageSize, Offset: int64(window.Start)})
	if err != nil {
		return "", nil, err
	}

	names := make(map[bson.ObjectID]string, len(products))
	for _, product := range products {
		if _, ok := names[product.CategoryID]; ok {
			continue
		}
		category, err := b.categories.Get(opCtx, product.CategoryID)
		if errors.Is(err, ErrCategoryNotFound) {
			names[product.CategoryID] = "unknown category"
			continue
		}
		if err != nil {
			return "", nil, err
		}
		names[product.CategoryID] = category.Name
	}

	text, keyboard := renderAdminProductList(products, names, window)
	return text, keyboard, nil
}

// sendCategoryPanel fetches and sends the category admin panel.
func (b *Bot) sendCategoryPanel(ctx context.Context, chatID int64, id bson.ObjectID) {
	text, keyboard, err := b.adminCategoryPanel(ctx, id)
	b.replyAdmin(ctx, chatID, text, keyboard, err)
}

// sendProductPanel fetches and sends the product admin panel.
func (b *Bot) sendProductPanel(ctx context.Context, chatID int64, id bson.ObjectID) {
	text, keyboard, err := b.adminProductPanel(ctx, id)
	b.replyAdmin(ctx, chatID, text, keyboard, err)
}

// adminCategoryPanel renders one category with its edit controls.
func (b *Bot) adminCategoryPanel(ctx context.Context, id bson.ObjectID) (string, *tgbotapi.InlineKeyboardMarkup, error) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	category, err := b.categories.Get(opCtx, id)
	if err != nil {
		return "", nil, err
	}

	count, err := b.products.CountByCategory(opCtx, id)
	if err != nil {
		return "", nil, err
	}

	var builder strings.Builder
	fmt.Fprintf(&builder, "<b>%s</b>\n\n", escapeText(category.Name))
	fmt.Fprintf(&builder, "<b>Slug:</b> <code>%s</code>\n", escapeText(category.Slug))
	fmt.Fprintf(&builder, "<b>Status:</b> %s\n", category.Status.Label())
	fmt.Fprintf(&builder, "<b>Products:</b> %d\n", count)
	if description := truncateText(category.Description, 300); description != "" {
		fmt.Fprintf(&builder, "<b>Description:</b> %s\n", escapeText(description))
	}
	fmt.Fprintf(&builder, "<b>Updated:</b> %s\n", category.UpdatedAt.UTC().Format("2006-01-02 15:04 UTC"))
	fmt.Fprintf(&builder, "\n<code>%s</code>", category.ID.Hex())

	nextStatus := "Deactivate"
	if !category.IsActive() {
		nextStatus = "Activate"
	}

	rows := [][]tgbotapi.InlineKeyboardButton{
		{
			tgbotapi.NewInlineKeyboardButtonData("Name", "adm:editcat:"+category.ID.Hex()+":name"),
			tgbotapi.NewInlineKeyboardButtonData("Slug", "adm:editcat:"+category.ID.Hex()+":slug"),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("Description", "adm:editcat:"+category.ID.Hex()+":description"),
			tgbotapi.NewInlineKeyboardButtonData(nextStatus, "adm:togcat:"+category.ID.Hex()),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("Delete category", "adm:delcat:"+category.ID.Hex()),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("« All categories", "adm:cats:0"),
		},
	}

	return builder.String(), newKeyboard(rows...), nil
}

// adminProductPanel renders one product with its edit controls.
func (b *Bot) adminProductPanel(ctx context.Context, id bson.ObjectID) (string, *tgbotapi.InlineKeyboardMarkup, error) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	product, err := b.products.Get(opCtx, id)
	if err != nil {
		return "", nil, err
	}

	categoryName := "unknown category"
	category, err := b.categories.Get(opCtx, product.CategoryID)
	switch {
	case err == nil:
		categoryName = category.Name
	case errors.Is(err, ErrCategoryNotFound):
	default:
		return "", nil, err
	}

	var builder strings.Builder
	fmt.Fprintf(&builder, "<b>%s</b>\n\n", escapeText(product.Name))
	fmt.Fprintf(&builder, "<b>Price:</b> %s\n", product.PriceLabel())
	fmt.Fprintf(&builder, "<b>Category:</b> %s\n", escapeText(categoryName))
	fmt.Fprintf(&builder, "<b>Type:</b> %s\n", product.ProductType.Label())
	fmt.Fprintf(&builder, "<b>Delivery:</b> %s\n", product.DeliveryType.Label())
	fmt.Fprintf(&builder, "<b>Availability:</b> %s\n", product.Availability.Label())
	if product.ImageURL != "" {
		fmt.Fprintf(&builder, "<b>Image:</b> %s\n", escapeText(truncateText(product.ImageURL, 120)))
	}
	if description := truncateText(product.Description, 300); description != "" {
		fmt.Fprintf(&builder, "<b>Description:</b> %s\n", escapeText(description))
	}
	fmt.Fprintf(&builder, "<b>Updated:</b> %s\n", product.UpdatedAt.UTC().Format("2006-01-02 15:04 UTC"))
	fmt.Fprintf(&builder, "\n<code>%s</code>", product.ID.Hex())

	nextAvailability := "Mark unavailable"
	if !product.IsAvailable() {
		nextAvailability = "Mark available"
	}

	rows := [][]tgbotapi.InlineKeyboardButton{
		{
			tgbotapi.NewInlineKeyboardButtonData("Name", "adm:editprod:"+product.ID.Hex()+":name"),
			tgbotapi.NewInlineKeyboardButtonData("Description", "adm:editprod:"+product.ID.Hex()+":description"),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("Price", "adm:editprod:"+product.ID.Hex()+":price"),
			tgbotapi.NewInlineKeyboardButtonData("Currency", "adm:editprod:"+product.ID.Hex()+":currency"),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("Category", "adm:editprod:"+product.ID.Hex()+":category"),
			tgbotapi.NewInlineKeyboardButtonData("Image URL", "adm:editprod:"+product.ID.Hex()+":image"),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("Delivery", "adm:editprod:"+product.ID.Hex()+":delivery"),
			tgbotapi.NewInlineKeyboardButtonData(nextAvailability, "adm:togprod:"+product.ID.Hex()),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("Delete product", "adm:delprod:"+product.ID.Hex()),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("« All products", "adm:prods:0"),
		},
	}

	return builder.String(), newKeyboard(rows...), nil
}

// renderAdminCategoryList formats the category list for admins.
func renderAdminCategoryList(categories []Category, counts map[bson.ObjectID]int64, window pageWindow) (string, *tgbotapi.InlineKeyboardMarkup) {
	var builder strings.Builder
	builder.WriteString("<b>Categories (admin)</b>\n\n")

	if len(categories) == 0 {
		builder.WriteString("No categories yet. Use /addcategory to create one.")
		return builder.String(), newKeyboard(
			[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Add category", "adm:newcat")},
		)
	}

	buttons := make([]tgbotapi.InlineKeyboardButton, 0, len(categories))
	for index, category := range categories {
		fmt.Fprintf(&builder, "<b>%d. %s</b> — %s — %d products\n",
			window.Start+index+1, escapeText(category.Name), category.Status.Label(), counts[category.ID])
		fmt.Fprintf(&builder, "<code>%s</code>\n\n", escapeText(category.Slug))

		buttons = append(buttons, tgbotapi.NewInlineKeyboardButtonData(
			fmt.Sprintf("%d. %s", window.Start+index+1, truncateText(category.Name, 28)),
			"adm:cat:"+category.ID.Hex(),
		))
	}

	fmt.Fprintf(&builder, "%s · %d categories", window.Label(), window.Total)

	rows := buttonRows(buttons, 2)
	rows = append(rows, navRow(window, fmt.Sprintf("adm:cats:%d", window.Page-1), fmt.Sprintf("adm:cats:%d", window.Page+1)))
	rows = append(rows, []tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("Add category", "adm:newcat"),
	})

	return strings.TrimRight(builder.String(), "\n"), newKeyboard(rows...)
}

// renderAdminProductList formats the product list for admins.
func renderAdminProductList(products []Product, categoryNames map[bson.ObjectID]string, window pageWindow) (string, *tgbotapi.InlineKeyboardMarkup) {
	var builder strings.Builder
	builder.WriteString("<b>Products (admin)</b>\n\n")

	if len(products) == 0 {
		builder.WriteString("No products yet. Use /addproduct to create one.")
		return builder.String(), newKeyboard(
			[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Add product", "adm:newproduct")},
		)
	}

	buttons := make([]tgbotapi.InlineKeyboardButton, 0, len(products))
	for index, product := range products {
		fmt.Fprintf(&builder, "<b>%d. %s</b> — %s\n", window.Start+index+1, escapeText(product.Name), product.PriceLabel())
		fmt.Fprintf(&builder, "%s · %s\n\n", escapeText(categoryNames[product.CategoryID]), product.Availability.Label())

		buttons = append(buttons, tgbotapi.NewInlineKeyboardButtonData(
			fmt.Sprintf("%d. %s", window.Start+index+1, truncateText(product.Name, 28)),
			"adm:prod:"+product.ID.Hex(),
		))
	}

	fmt.Fprintf(&builder, "%s · %d products", window.Label(), window.Total)

	rows := buttonRows(buttons, 2)
	rows = append(rows, navRow(window, fmt.Sprintf("adm:prods:%d", window.Page-1), fmt.Sprintf("adm:prods:%d", window.Page+1)))
	rows = append(rows, []tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("Add product", "adm:newproduct"),
	})

	return strings.TrimRight(builder.String(), "\n"), newKeyboard(rows...)
}

// sendCategoryDeletePrompt explains the consequences of deleting a category.
func (b *Bot) sendCategoryDeletePrompt(ctx context.Context, chatID int64, id bson.ObjectID) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	category, err := b.categories.Get(opCtx, id)
	if errors.Is(err, ErrCategoryNotFound) {
		b.sendKeyboard(ctx, chatID, "That category no longer exists.", backToAdminKeyboard())
		return
	}
	if err != nil {
		b.log.Error("could not load category for deletion", "error", b.sanitize(err))
		b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
		return
	}

	count, err := b.products.CountByCategory(opCtx, id)
	if err != nil {
		b.log.Error("could not count products for deletion", "error", b.sanitize(err))
		b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
		return
	}

	if count == 0 {
		text := fmt.Sprintf("<b>Delete %s?</b>\n\nThis category has no products, so nothing else is affected.", escapeText(category.Name))
		b.sendKeyboard(ctx, chatID, text, newKeyboard(
			[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Yes, delete", "adm:delcat:yes:"+id.Hex())},
			[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Cancel", "adm:cat:"+id.Hex())},
		))
		return
	}

	text := fmt.Sprintf("<b>Delete %s?</b>\n\nThis category still contains <b>%d</b> products. Choose what happens to them.", escapeText(category.Name), count)
	b.sendKeyboard(ctx, chatID, text, newKeyboard(
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Move products elsewhere", "adm:delcat:move:"+id.Hex())},
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Delete products too", "adm:delcat:cascade:"+id.Hex())},
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Cancel", "adm:cat:"+id.Hex())},
	))
}

// sendProductDeletePrompt asks for confirmation before deleting a product.
func (b *Bot) sendProductDeletePrompt(ctx context.Context, chatID int64, id bson.ObjectID) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	product, err := b.products.Get(opCtx, id)
	if errors.Is(err, ErrProductNotFound) {
		b.sendKeyboard(ctx, chatID, "That product no longer exists.", backToAdminKeyboard())
		return
	}
	if err != nil {
		b.log.Error("could not load product for deletion", "error", b.sanitize(err))
		b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
		return
	}

	text := fmt.Sprintf("<b>Delete %s?</b>\n\n%s\n\nThis cannot be undone.", escapeText(product.Name), product.PriceLabel())
	b.sendKeyboard(ctx, chatID, text, newKeyboard(
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Yes, delete", "adm:delprod:yes:"+id.Hex())},
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("Cancel", "adm:prod:"+id.Hex())},
	))
}

// backToAdminKeyboard is the recovery keyboard for admin screens.
func backToAdminKeyboard() *tgbotapi.InlineKeyboardMarkup {
	return newKeyboard(
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("« Categories", "adm:cats:0")},
		[]tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData("« Products", "adm:prods:0")},
	)
}
