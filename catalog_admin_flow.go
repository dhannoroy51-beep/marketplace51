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

const (
	// sessionTTL stops a half-finished wizard from lingering forever.
	sessionTTL = 15 * time.Minute
	// searchStateTTL bounds how long "next page" works for a search.
	searchStateTTL = 30 * time.Minute
)

// adminFlow identifies which wizard a chat is inside.
type adminFlow string

const (
	flowAddCategory  adminFlow = "add_category"
	flowEditCategory adminFlow = "edit_category"
	flowAddProduct   adminFlow = "add_product"
	flowEditProduct  adminFlow = "edit_product"
)

// Wizard steps.
const (
	stepCategoryName        = "category_name"
	stepCategorySlug        = "category_slug"
	stepCategoryDescription = "category_description"

	stepProductName        = "product_name"
	stepProductDescription = "product_description"
	stepProductCategory    = "product_category"
	stepProductPrice       = "product_price"
	stepProductCurrency    = "product_currency"
	stepProductImage       = "product_image"
	stepProductDelivery    = "product_delivery"

	stepFieldValue = "field_value"
)

// adminDraft carries the values collected so far by a wizard.
type adminDraft struct {
	CategoryName        string
	CategorySlug        string
	CategoryDescription string

	ProductName        string
	ProductDescription string
	CategoryID         bson.ObjectID
	Price              int64
	Currency           string
	ImageURL           string
	DeliveryType       DeliveryType

	Field string
}

// adminSession is one chat's in-progress admin action.
type adminSession struct {
	Flow      adminFlow
	Step      string
	Target    bson.ObjectID
	Draft     adminDraft
	UpdatedAt time.Time
}

// setSession stores the wizard state for a Telegram user.
func (b *Bot) setSession(userID int64, session *adminSession) {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()

	if b.sessions == nil {
		b.sessions = make(map[int64]*adminSession)
	}
	session.UpdatedAt = time.Now()
	b.sessions[userID] = session
}

// session returns the live wizard state, dropping it when it has expired.
func (b *Bot) session(userID int64) *adminSession {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()

	session, ok := b.sessions[userID]
	if !ok {
		return nil
	}
	if time.Since(session.UpdatedAt) > sessionTTL {
		delete(b.sessions, userID)
		return nil
	}

	return session
}

// clearSession abandons any wizard in progress.
func (b *Bot) clearSession(userID int64) {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()

	delete(b.sessions, userID)
}

// handlePendingInput routes a plain text message into the active wizard. It
// reports whether the message was consumed.
func (b *Bot) handlePendingInput(ctx context.Context, message *tgbotapi.Message, user User) bool {
	if !b.isAdmin(user.TelegramID) || !message.Chat.IsPrivate() {
		return false
	}

	session := b.session(user.TelegramID)
	if session == nil {
		return false
	}

	text := strings.TrimSpace(message.Text)
	if text == "" {
		return false
	}

	// A wizard consumes plain text and /skip, but real commands still reach the
	// router so /cancel and /help keep working mid-flow.
	if command := commandFrom(message); command != "" && command != commandSkip {
		return false
	}

	switch session.Flow {
	case flowAddCategory:
		b.stepAddCategory(ctx, message.Chat.ID, user.TelegramID, session, text)
	case flowEditCategory:
		b.stepEditCategory(ctx, message.Chat.ID, user.TelegramID, session, text)
	case flowAddProduct:
		b.stepAddProduct(ctx, message.Chat.ID, user.TelegramID, session, text)
	case flowEditProduct:
		b.stepEditProduct(ctx, message.Chat.ID, user.TelegramID, session, text)
	default:
		return false
	}

	return true
}

// startAddCategory begins the category wizard.
func (b *Bot) startAddCategory(ctx context.Context, chatID, userID int64) {
	b.setSession(userID, &adminSession{Flow: flowAddCategory, Step: stepCategoryName})
	b.sendKeyboard(ctx, chatID, "<b>New category</b>\n\nStep 1/3: send the category <b>name</b> (2-64 characters).\n\n/cancel aborts.", nil)
}

// startAddProduct begins the product wizard.
func (b *Bot) startAddProduct(ctx context.Context, chatID, userID int64) {
	b.setSession(userID, &adminSession{Flow: flowAddProduct, Step: stepProductName})
	b.sendKeyboard(ctx, chatID, "<b>New product</b>\n\nStep 1/7: send the product <b>name</b> (2-100 characters).\n\n/cancel aborts.", nil)
}

// stepAddCategory advances the category wizard.
func (b *Bot) stepAddCategory(ctx context.Context, chatID, userID int64, session *adminSession, text string) {
	switch session.Step {
	case stepCategoryName:
		if err := ValidateCategoryName(text); err != nil {
			b.sendKeyboard(ctx, chatID, "That name cannot be used: "+validationDetail(err)+".\n\nSend the category name again, or /cancel.", nil)
			return
		}

		session.Draft.CategoryName = strings.TrimSpace(text)
		session.Step = stepCategorySlug
		b.setSession(userID, session)
		b.sendKeyboard(ctx, chatID, fmt.Sprintf(
			"Step 2/3: send the <b>slug</b> (lower-case letters, digits, hyphens) or /skip to use <code>%s</code>.",
			Slugify(session.Draft.CategoryName)), nil)

	case stepCategorySlug:
		slug := text
		if isSkip(text) {
			slug = Slugify(session.Draft.CategoryName)
		}

		if err := ValidateCategorySlug(slug); err != nil {
			b.sendKeyboard(ctx, chatID, "That slug cannot be used: "+validationDetail(err)+".\n\nSend the slug again, or /cancel.", nil)
			return
		}

		session.Draft.CategorySlug = strings.ToLower(strings.TrimSpace(slug))
		session.Step = stepCategoryDescription
		b.setSession(userID, session)
		b.sendKeyboard(ctx, chatID, "Step 3/3: send a <b>description</b>, or /skip to leave it empty.", nil)

	case stepCategoryDescription:
		description := ""
		if !isSkip(text) {
			description = text
		}

		input := CategoryInput{
			Name:        session.Draft.CategoryName,
			Slug:        session.Draft.CategorySlug,
			Description: description,
			Status:      CategoryStatusActive,
		}.Normalise()
		if err := input.Validate(); err != nil {
			b.sendKeyboard(ctx, chatID, "That description cannot be used: "+validationDetail(err)+".\n\nSend it again, or /cancel.", nil)
			return
		}

		opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
		defer cancel()

		category, err := b.categories.Create(opCtx, input)
		switch {
		case errors.Is(err, ErrCategoryDuplicate):
			b.clearSession(userID)
			b.sendKeyboard(ctx, chatID, "A category with that name or slug already exists. Nothing was saved.\n\nUse /addcategory to try again.", nil)
		case err != nil:
			b.log.Error("could not create category", "error", b.sanitize(err))
			b.clearSession(userID)
			b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
		default:
			b.clearSession(userID)
			b.sendKeyboard(ctx, chatID, fmt.Sprintf("Category <b>%s</b> created.", escapeText(category.Name)), nil)
			b.sendCategoryPanel(ctx, chatID, category.ID)
		}
	}
}

// stepAddProduct advances the product wizard.
func (b *Bot) stepAddProduct(ctx context.Context, chatID, userID int64, session *adminSession, text string) {
	switch session.Step {
	case stepProductName:
		if err := ValidateProductName(text); err != nil {
			b.sendKeyboard(ctx, chatID, "That name cannot be used: "+validationDetail(err)+".\n\nSend the product name again, or /cancel.", nil)
			return
		}

		session.Draft.ProductName = strings.TrimSpace(text)
		session.Step = stepProductDescription
		b.setSession(userID, session)
		b.sendKeyboard(ctx, chatID, "Step 2/7: send a <b>description</b>, or /skip to leave it empty.", nil)

	case stepProductDescription:
		if !isSkip(text) {
			if len([]rune(text)) > maxProductDescriptionLength {
				b.sendKeyboard(ctx, chatID, fmt.Sprintf("The description must be at most %d characters.\n\nSend it again, or /skip.", maxProductDescriptionLength), nil)
				return
			}
			session.Draft.ProductDescription = strings.TrimSpace(text)
		}

		session.Step = stepProductCategory
		b.setSession(userID, session)
		b.sendCategoryPicker(ctx, chatID, "Step 3/7: choose the <b>category</b>.")

	case stepProductCategory:
		category, err := b.lookupCategory(ctx, text)
		if err != nil {
			b.sendKeyboard(ctx, chatID, "Category not found. Send its ID or slug, or pick one below.", nil)
			b.sendCategoryPicker(ctx, chatID, "Choose the <b>category</b>.")
			return
		}

		session.Draft.CategoryID = category.ID
		session.Step = stepProductPrice
		b.setSession(userID, session)
		b.sendKeyboard(ctx, chatID, "Step 4/7: send the <b>price</b>, for example <code>12.50</code>.", nil)

	case stepProductPrice:
		price, err := ParsePrice(text)
		if err != nil {
			b.sendKeyboard(ctx, chatID, "That price is not valid: "+validationDetail(err)+".\n\nSend the price again, or /cancel.", nil)
			return
		}

		session.Draft.Price = price
		session.Step = stepProductCurrency
		b.setSession(userID, session)
		b.sendKeyboard(ctx, chatID, "Step 5/7: send the <b>currency</b> code, or /skip to use USD.", nil)

	case stepProductCurrency:
		currency := defaultCurrency
		if !isSkip(text) {
			currency = strings.ToUpper(strings.TrimSpace(text))
			if len(currency) != 3 || !isAlpha(currency) {
				b.sendKeyboard(ctx, chatID, "The currency must be a three-letter code such as USD.\n\nSend it again, or /skip.", nil)
				return
			}
		}

		session.Draft.Currency = currency
		session.Step = stepProductImage
		b.setSession(userID, session)
		b.sendKeyboard(ctx, chatID, "Step 6/7: send an <b>image URL</b> (http or https), or /skip for none.", nil)

	case stepProductImage:
		imageURL := ""
		if !isSkip(text) {
			imageURL = strings.TrimSpace(text)
			if !isHTTPSURL(imageURL) {
				b.sendKeyboard(ctx, chatID, "That is not a valid http(s) URL.\n\nSend the image URL again, or /skip.", nil)
				return
			}
		}

		session.Draft.ImageURL = imageURL
		session.Step = stepProductDelivery
		b.setSession(userID, session)
		b.sendKeyboard(ctx, chatID, "Step 7/7: choose the <b>delivery type</b>.", newKeyboard(
			[]tgbotapi.InlineKeyboardButton{
				tgbotapi.NewInlineKeyboardButtonData("ZIP file", "adm:wizdlv:"+string(DeliveryTypeZipFile)),
				tgbotapi.NewInlineKeyboardButtonData("Download link", "adm:wizdlv:"+string(DeliveryTypeDownloadLink)),
			},
		))

	case stepProductDelivery:
		delivery := DeliveryType(strings.ToLower(strings.TrimSpace(text)))
		if !delivery.IsValid() {
			b.sendKeyboard(ctx, chatID, "Choose the delivery type with the buttons above, or send zip_file / download_link.", nil)
			return
		}

		b.finishAddProduct(ctx, userID, session, delivery, func(ctx context.Context, text string, keyboard *tgbotapi.InlineKeyboardMarkup) {
			b.sendKeyboard(ctx, chatID, text, keyboard)
		})
	}
}

// catalogReply delivers a wizard result, either as a new message or by
// editing the message a button belongs to.
type catalogReply func(ctx context.Context, text string, keyboard *tgbotapi.InlineKeyboardMarkup)

// finishAddProduct validates the collected draft and stores the product.
func (b *Bot) finishAddProduct(ctx context.Context, userID int64, session *adminSession, delivery DeliveryType, reply catalogReply) {
	input := ProductInput{
		Name:         session.Draft.ProductName,
		Description:  session.Draft.ProductDescription,
		CategoryID:   session.Draft.CategoryID,
		Price:        session.Draft.Price,
		Currency:     session.Draft.Currency,
		ImageURL:     session.Draft.ImageURL,
		ProductType:  ProductTypeDigital,
		DeliveryType: delivery,
		Availability: ProductAvailabilityAvailable,
	}.Normalise()

	b.clearSession(userID)

	if err := input.Validate(); err != nil {
		reply(ctx, "The product could not be saved: "+validationDetail(err)+".\n\nUse /addproduct to start again.", nil)
		return
	}

	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	product, err := b.products.Create(opCtx, input)
	switch {
	case errors.Is(err, ErrProductDuplicate):
		reply(ctx, "That category already has a product with this name. Nothing was saved.\n\nUse /addproduct to try again.", nil)
	case errors.Is(err, ErrCategoryNotFound):
		reply(ctx, "The chosen category no longer exists. Nothing was saved.", nil)
	case err != nil:
		b.log.Error("could not create product", "error", b.sanitize(err))
		reply(ctx, catalogErrorText, nil)
	default:
		text, keyboard, err := b.adminProductPanel(ctx, product.ID)
		if err != nil {
			b.log.Error("could not render created product", "error", b.sanitize(err))
			reply(ctx, fmt.Sprintf("Product <b>%s</b> created.", escapeText(product.Name)), backToAdminKeyboard())
			return
		}
		reply(ctx, text, keyboard)
	}
}

// stepEditCategory applies a single field edit.
func (b *Bot) stepEditCategory(ctx context.Context, chatID, userID int64, session *adminSession, text string) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	category, err := b.categories.Get(opCtx, session.Target)
	if errors.Is(err, ErrCategoryNotFound) {
		b.clearSession(userID)
		b.sendKeyboard(ctx, chatID, "That category no longer exists.", backToAdminKeyboard())
		return
	}
	if err != nil {
		b.log.Error("could not load category for edit", "error", b.sanitize(err))
		b.clearSession(userID)
		b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
		return
	}

	input := CategoryInput{
		Name:        category.Name,
		Slug:        category.Slug,
		Description: category.Description,
		Status:      category.Status,
	}

	switch session.Draft.Field {
	case "name":
		input.Name = text
		// Follow the name with a fresh slug while the slug is still the
		// derived one; a hand-written slug is left untouched.
		if input.Slug == Slugify(category.Name) {
			input.Slug = ""
		}
	case "slug":
		input.Slug = text
	case "description":
		input.Description = ""
		if !isSkip(text) {
			input.Description = text
		}
	default:
		b.clearSession(userID)
		b.sendKeyboard(ctx, chatID, "That edit is no longer available.", backToAdminKeyboard())
		return
	}

	input = input.Normalise()
	if err := input.Validate(); err != nil {
		b.sendKeyboard(ctx, chatID, "That value cannot be used: "+validationDetail(err)+".\n\nSend it again, or /cancel.", nil)
		return
	}

	updated, err := b.categories.Update(opCtx, category.ID, input)
	switch {
	case errors.Is(err, ErrCategoryDuplicate):
		b.sendKeyboard(ctx, chatID, "Another category already uses that name or slug.\n\nSend a different value, or /cancel.", nil)
		return
	case err != nil:
		b.log.Error("could not update category", "error", b.sanitize(err))
		b.clearSession(userID)
		b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
		return
	}

	b.clearSession(userID)
	b.sendKeyboard(ctx, chatID, "Category updated.", nil)
	b.sendCategoryPanel(ctx, chatID, updated.ID)
}

// stepEditProduct applies a single field edit.
func (b *Bot) stepEditProduct(ctx context.Context, chatID, userID int64, session *adminSession, text string) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	product, err := b.products.Get(opCtx, session.Target)
	if errors.Is(err, ErrProductNotFound) {
		b.clearSession(userID)
		b.sendKeyboard(ctx, chatID, "That product no longer exists.", backToAdminKeyboard())
		return
	}
	if err != nil {
		b.log.Error("could not load product for edit", "error", b.sanitize(err))
		b.clearSession(userID)
		b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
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

	switch session.Draft.Field {
	case "name":
		input.Name = text
	case "description":
		input.Description = ""
		if !isSkip(text) {
			input.Description = text
		}
	case "price":
		price, err := ParsePrice(text)
		if err != nil {
			b.sendKeyboard(ctx, chatID, "That price is not valid: "+validationDetail(err)+".\n\nSend it again, or /cancel.", nil)
			return
		}
		input.Price = price
	case "currency":
		input.Currency = strings.ToUpper(strings.TrimSpace(text))
	case "image":
		input.ImageURL = ""
		if !isSkip(text) {
			input.ImageURL = strings.TrimSpace(text)
		}
	case "category":
		category, err := b.lookupCategory(ctx, text)
		if err != nil {
			b.sendKeyboard(ctx, chatID, "Category not found. Send its ID or slug, or pick one below.", nil)
			b.sendCategoryPicker(ctx, chatID, "Choose the new <b>category</b>.")
			return
		}
		input.CategoryID = category.ID
	case "delivery":
		input.DeliveryType = DeliveryType(strings.ToLower(strings.TrimSpace(text)))
	default:
		b.clearSession(userID)
		b.sendKeyboard(ctx, chatID, "That edit is no longer available.", backToAdminKeyboard())
		return
	}

	input = input.Normalise()
	if err := input.Validate(); err != nil {
		b.sendKeyboard(ctx, chatID, "That value cannot be used: "+validationDetail(err)+".\n\nSend it again, or /cancel.", nil)
		return
	}

	updated, err := b.products.Update(opCtx, product.ID, input)
	switch {
	case errors.Is(err, ErrProductDuplicate):
		b.sendKeyboard(ctx, chatID, "That category already has a product with this name.\n\nSend a different name, or /cancel.", nil)
		return
	case errors.Is(err, ErrCategoryNotFound):
		b.sendKeyboard(ctx, chatID, "The chosen category no longer exists. Send another one, or /cancel.", nil)
		return
	case err != nil:
		b.log.Error("could not update product", "error", b.sanitize(err))
		b.clearSession(userID)
		b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
		return
	}

	b.clearSession(userID)
	b.sendKeyboard(ctx, chatID, "Product updated.", nil)
	b.sendProductPanel(ctx, chatID, updated.ID)
}

// lookupCategory accepts a category ID or slug typed by an admin.
func (b *Bot) lookupCategory(ctx context.Context, raw string) (Category, error) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	if id, ok := parseObjectID(raw); ok {
		return b.categories.Get(opCtx, id)
	}

	return b.categories.GetBySlug(opCtx, raw)
}

// sendCategoryPicker lists active categories as buttons for the wizard.
func (b *Bot) sendCategoryPicker(ctx context.Context, chatID int64, prompt string) {
	opCtx, cancel := context.WithTimeout(ctx, categoryOperationTimeout)
	defer cancel()

	categories, err := b.categories.List(opCtx, CategoryFilter{Status: CategoryStatusActive, Limit: 20})
	if err != nil {
		b.log.Error("could not list categories for picker", "error", b.sanitize(err))
		b.sendKeyboard(ctx, chatID, catalogErrorText, nil)
		return
	}

	if len(categories) == 0 {
		b.sendKeyboard(ctx, chatID, prompt+"\n\nThere are no active categories yet. Create one with /addcategory first.", nil)
		return
	}

	buttons := make([]tgbotapi.InlineKeyboardButton, 0, len(categories))
	for _, category := range categories {
		buttons = append(buttons, tgbotapi.NewInlineKeyboardButtonData(
			truncateText(category.Name, 30),
			fmt.Sprintf("adm:wizcat:%s", category.ID.Hex()),
		))
	}

	b.sendKeyboard(ctx, chatID, prompt+"\n\nSend the category ID or slug, or tap one below.", newKeyboard(buttonRows(buttons, 2)...))
}

// isSkip reports whether the admin asked to leave an optional value empty.
func isSkip(text string) bool {
	return strings.EqualFold(strings.TrimSpace(text), "/skip")
}

// isAlpha reports whether every rune is an ASCII letter.
func isAlpha(text string) bool {
	for _, r := range text {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
			return false
		}
	}

	return text != ""
}

// validationDetail strips the sentinel prefix from a validation error so the
// message reads naturally in chat.
func validationDetail(err error) string {
	message := err.Error()
	for _, sentinel := range []error{ErrInvalidCategory, ErrInvalidProduct} {
		message = strings.TrimPrefix(message, sentinel.Error()+": ")
	}

	return message
}
