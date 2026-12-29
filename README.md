# Telegram Digital Products Marketplace Bot — Phase 3

Foundation for a Telegram marketplace that sells digital products. Phase 1 built the
runtime skeleton (configuration, MongoDB connectivity, long polling, graceful shutdown).
Phase 2 added user management: automatic registration, profiles and account status.
Phase 3 adds the catalogue: categories, products, browsing, search and the admin tools
that maintain them. Checkout and delivery remain out of scope.

## What Phase 3 provides

- Environment-driven configuration with validation and safe defaults.
- MongoDB connection verified with `Ping` before the bot starts.
- Telegram Bot API client using **long polling** (no public webhook required).
- Automatic user registration on `/start` (and on any first interaction), with
  atomic upserts and a unique index so an account can never be duplicated.
- Returning users have their username, name and activity timestamp refreshed while
  the registration date and account status are preserved.
- `/profile` shows Telegram ID, username, display name, status and registration date.
- Account status: `active` and `blocked`. Blocked users get a notice instead of any
  marketplace feature.
- Admin commands `/block` and `/unblock`, restricted to `ADMIN_TELEGRAM_ID`.
- **Catalogue browsing**: `/products`, `/categories`, `/product <id>` and `/search <text>`
  with inline keyboards, pagination and product detail cards.
- **Categories** with a unique slug and a case-insensitive unique name, active/inactive
  status and a product count shown to shoppers.
- **Products** with price stored in minor units, currency, description, optional cover
  image, product type, delivery type and availability.
- **Admin catalogue tools** behind `ADMIN_TELEGRAM_ID`: `/addcategory`, `/editcategory`,
  `/deletecategory`, `/categoriesadmin`, `/addproduct`, `/editproduct`, `/deleteproduct`
  and `/productsadmin`, with guided wizards, inline editing and safe deletes.
- Deleting a category that still holds products requires an explicit choice: reassign
  the products to another category or delete them together. Nothing is orphaned.
- Graceful shutdown on `SIGINT`/`SIGTERM` with a bounded wait for in-flight work.
- Structured JSON logs via `log/slog`, with secret redaction.
- Unit tests that run without network access, plus optional MongoDB integration tests.

## Requirements

| Tool | Version |
| --- | --- |
| Go | 1.22 or newer (developed and tested with 1.27.5) |
| Telegram bot | token from [@BotFather](https://t.me/BotFather) |
| MongoDB | 6.0+ (MongoDB Atlas or self-hosted) |

## Setup

1. Create the bot token with @BotFather (`/newbot`) and copy the token.
2. Create a MongoDB database user and copy the connection string. For Atlas, allow
   connections from your host (or `0.0.0.0/0` while testing).
3. Copy the environment template and fill in both values:

   ```bash
   cp .env.example .env
   ```

4. Export the variables into your shell. The application reads the process
   environment directly and does not parse `.env` itself:

   ```bash
   set -a
   . ./.env
   set +a
   ```

5. Download modules and run:

   ```bash
   go mod download
   go run .
   ```

On success the log shows `mongodb connection verified`, then
`telegram account authenticated`, then `long polling started`. Send `/start` to the bot
in Telegram.

## Configuration

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `TELEGRAM_BOT_TOKEN` | yes | — | Token from BotFather, format `<bot_id>:<secret>` |
| `MONGODB_URI` | yes | — | `mongodb://` or `mongodb+srv://` connection string |
| `MONGODB_DATABASE` | no | `telegram_marketplace` | Database name |
| `POLL_TIMEOUT_SECONDS` | no | `30` | Long-poll timeout, 1–50 seconds |
| `SHUTDOWN_TIMEOUT_SECONDS` | no | `20` | Max wait for shutdown |
| `LOG_LEVEL` | no | `info` | `debug`, `info`, `warn` or `error` |
| `ADMIN_TELEGRAM_ID` | no | disabled | Telegram user ID allowed to run the admin and catalogue-management commands |

Invalid or missing values fail fast at startup with a single aggregated error that lists
every problem, so a misconfigured deploy never reaches Telegram.

## Commands

| Command | Behaviour |
| --- | --- |
| `/start` | Registers the user if needed, then shows the welcome message |
| `/products` | Paginated list of available products across every active category |
| `/categories` | Active categories with their product counts |
| `/product <id>` | Detail card for one product, with a back button |
| `/search <text>` | Case-insensitive search over product names and descriptions |
| `/profile` | Telegram ID, username, display name, status and registration date |
| `/help` | List of available commands |
| `/ping` | Liveness check with process uptime |
| `/status` | Uptime plus MongoDB health (bounded 5 s ping) |
| `/block <id>` | Admin only: set an account to `blocked` |
| `/unblock <id>` | Admin only: set an account to `active` |
| `/addcategory` | Admin only: three-step wizard for a new category |
| `/editcategory <id>` | Admin only: category panel with rename, slug, description and status buttons |
| `/deletecategory <id>` | Admin only: delete, with reassignment or cascade when products exist |
| `/categoriesadmin` | Admin only: every category, including inactive ones |
| `/addproduct` | Admin only: seven-step wizard for a new product |
| `/editproduct <id>` | Admin only: product panel with per-field editing |
| `/deleteproduct <id>` | Admin only: delete behind a confirmation button |
| `/productsadmin` | Admin only: every product, including unavailable ones |
| `/cancel` | Abandon the current wizard |

Any other text in a private chat receives a short hint pointing at `/help`. While a
wizard is open the next message is treated as its answer; `/skip` leaves an optional
step empty, and `/cancel` abandons the flow.

Blocked accounts receive a single notice and no feature reply, whatever they send.
Administrator commands are ignored unless `ADMIN_TELEGRAM_ID` matches the sender, and
they are not advertised in Telegram's command menu.

## User data model

Accounts live in the `users` collection, one document per Telegram user:

| Field | Type | Notes |
| --- | --- | --- |
| `telegram_id` | int64 | Natural key, protected by the unique index `uniq_telegram_id` |
| `username` | string | Optional; Telegram users may have none |
| `first_name` | string | As reported by Telegram |
| `last_name` | string | Optional |
| `status` | string | `active` (default) or `blocked` |
| `registered_at` | date | Written once, on creation |
| `last_active_at` | date | Refreshed on every interaction |

Registration is a single atomic `UpdateOne` with `upsert: true`:

- `$set` refreshes `username`, `first_name`, `last_name` and `last_active_at`.
- `$setOnInsert` writes `status` and `registered_at` only for new documents.

Because `telegram_id` is unique, two simultaneous `/start` updates cannot create two
records. If a race does produce a duplicate-key error, the store retries the same
update without upserting and returns the existing document.

## Catalogue data model

Two collections back the catalogue. Both are created on first write; indexes are
created at startup by `EnsureIndexes`.

### `categories`

| Field | Type | Notes |
| --- | --- | --- |
| `_id` | ObjectID | Primary key, also the value used in callback data |
| `name` | string | Display name, 2–64 characters |
| `name_key` | string | Lower-cased, space-collapsed name; unique index `uniq_category_name_key` |
| `slug` | string | URL-safe identifier; unique index `uniq_category_slug` |
| `description` | string | Optional, up to 500 characters |
| `status` | string | `active` (default) or `inactive`; index `category_by_status` |
| `created_at` / `updated_at` | date | UTC timestamps |

### `products`

| Field | Type | Notes |
| --- | --- | --- |
| `_id` | ObjectID | Primary key |
| `name` | string | 2–100 characters |
| `name_key` | string | Lower-cased name; unique together with `category_id` |
| `description` | string | Optional, up to 2000 characters |
| `category_id` | ObjectID | Reference to `categories._id`, validated on write |
| `price` | int64 | **Minor units** (cents). `12.50 USD` is stored as `1250` |
| `currency` | string | Three-letter ISO code, upper-cased, default `USD` |
| `image_url` | string | Optional `http(s)` cover image |
| `product_type` | string | `digital` |
| `delivery_type` | string | `zip_file` or `download_link` |
| `availability` | string | `available` or `unavailable` |
| `created_at` / `updated_at` | date | UTC timestamps |

Indexes: unique `{category_id, name_key}`, `{availability, created_at}`, and
`{category_id, availability}` for category pages.

Money is never stored as a float. `ParsePrice("12.50")` converts admin input into
minor units, and `FormatPrice` renders it back, so totals cannot drift.

## Catalogue behaviour

**Browsing.** `/products` lists available products newest-first, five per page, with
`Prev`/`Next` buttons whose callback data carries the target page number. `/categories`
lists active categories with product counts. Tapping a category reuses the same list
renderer with a category filter, and tapping a product opens a detail card showing the
price, category, delivery type and the document ID an admin can reuse in commands.

**Search.** `/search <text>` matches product names and descriptions with a
case-insensitive regular expression. The query is escaped with `regexp.QuoteMeta`, so
characters such as `.*` are treated literally, and it is capped at 64 characters.
Pagination buttons remember the query so page two keeps the same filter.

**Rendering.** Every user-controlled string is escaped before it reaches an HTML
message, so a product named `<b>free</b>` cannot inject formatting. Long descriptions
are truncated on one line in lists and shown in full on the detail card.

**Admin wizards.** `/addcategory` asks for name, slug and description; `/addproduct`
asks for name, description, category, price, currency, cover image and delivery type.
Optional steps accept `/skip`. Every step validates before advancing, and a failed
validation keeps the wizard open on the same step.

**Safe deletes.** `/deleteproduct` and `/deletecategory` always ask for confirmation.
Deleting a category that still contains products is refused unless the admin chooses
either *reassign* (products move to another active category) or *cascade* (products are
deleted first, behind a second confirmation). The store performs both paths, so a
product can never point at a category that no longer exists.

## Quality checks

```bash
gofmt -l .          # formatting: must print nothing
go vet ./...        # static analysis
go test ./...       # unit tests (no database needed)
go test -race ./... # race detector
go build -o bot .   # production build
```

MongoDB integration tests are skipped by default. To run them against a real
deployment (a local `mongod`, a container, or a throwaway Atlas database):

```bash
MONGODB_TEST_URI="mongodb://127.0.0.1:27017" go test -run Integration -v ./...
```

Each test creates its own `marketplace_test_<nanoseconds>` database and drops it
afterwards, so it never touches application data.

## Deploy to Render

`render.yaml` defines a **background worker** (`type: worker`) using the native Go
runtime. Render builds with:

```bash
go build -trimpath -ldflags="-s -w -X main.version=${RENDER_GIT_COMMIT:-dev}" -o bot .
```

and runs `./bot`. No inbound port is opened, which suits long polling.

Steps:

1. Push the repository to GitHub/GitLab.
2. In Render, choose **New → Blueprint** and select the repository.
3. Set `TELEGRAM_BOT_TOKEN` and `MONGODB_URI` when prompted. Both are declared with
   `sync: false`, so they are never stored in the repository and must be entered in the
   Render dashboard.
4. Deploy. On redeploy or shutdown Render sends `SIGTERM`; the bot stops polling,
   waits for the current update, then closes MongoDB.

Background workers require a paid instance type on Render (`plan: starter` here).

## Project layout

| File | Purpose |
| --- | --- |
| `main.go` | Entry point, logger setup, signal handling, supervisor and shutdown |
| `config.go` | Environment parsing, validation, secret redaction helpers |
| `database.go` | MongoDB client, startup ping, health check, disconnect |
| `user.go` | User model, statuses, profile mapping, `UserStore` interface |
| `user_store.go` | MongoDB `users` store: unique index, atomic upsert, status changes |
| `category.go` | Category model, statuses, validation, slugify, `CategoryStore` interface |
| `category_store.go` | MongoDB `categories` store: indexes, CRUD, guarded delete with reassign/cascade |
| `product.go` | Product model, price parsing/formatting, validation, `ProductStore` interface |
| `product_store.go` | MongoDB `products` store: indexes, CRUD, filters, search, bulk category moves |
| `catalog.go` | Shared catalogue limits, escaping and rendering helpers |
| `catalog_bot.go` | Shopper commands: product list, categories, detail card, search |
| `catalog_admin.go` | Admin entry points and list/detail panels for categories and products |
| `catalog_admin_flow.go` | Wizard state machine for adding and editing records |
| `catalog_admin_actions.go` | Callback router for admin buttons, delete flows and error mapping |
| `bot.go` | Telegram client, long-polling loop, command routing, access control |
| `config_test.go` | Configuration, redaction and log-safety tests |
| `bot_test.go` | Handler, routing, registration, profile and blocked-user tests |
| `user_test.go` | Model, profile mapping and formatting tests |
| `user_store_test.go` | Upsert document tests plus MongoDB integration tests |
| `category_test.go` | Category validation, slug and filter tests |
| `product_test.go` | Price parsing, product validation and filter tests |
| `catalog_test.go` | Catalogue limits, escaping and renderer tests |
| `catalog_bot_test.go` | Shopper command, pagination and search tests |
| `catalog_admin_test.go` | Admin command, wizard, edit and delete tests |
| `catalog_fakes_test.go` | In-memory catalogue stores shared by the handler tests |
| `category_store_test.go` | Category store unit and MongoDB integration tests |
| `product_store_test.go` | Product store unit and MongoDB integration tests |
| `.env.example` | Documented environment template (no real credentials) |
| `render.yaml` | Render Blueprint for the background worker |
| `go.mod` / `go.sum` | Module definition and pinned dependency checksums |

## Security notes

- Credentials are read only from the environment; nothing is hardcoded.
- `.env` is ignored by Git, and `.env.example` ships placeholders that fail validation.
- Structured logs redact any attribute whose key looks like a credential, and
  connection strings are stripped of userinfo and sensitive query parameters.
- Transport errors are scrubbed of the bot token before they are logged, because
  Telegram URLs embed it.
- Logs record `telegram_id` only; usernames and names are never written to logs.
- Database failures are wrapped internally and answered with a generic message, so
  driver details never reach a chat.
- User-supplied names are HTML-escaped before rendering in `/profile`, in product
  lists, detail cards and admin panels.
- Search input is escaped with `regexp.QuoteMeta` before it reaches MongoDB, so a
  query cannot inject regular-expression operators.
- Catalogue writes are admin-only, including every callback button: the handler
  re-checks `ADMIN_TELEGRAM_ID` on each callback, not just on the command.
- Admin error replies map store sentinels onto fixed sentences; unexpected errors are
  logged with the sanitised cause and answered with a generic message.
- Admin commands are gated on `ADMIN_TELEGRAM_ID`; when it is unset they stay disabled.
- No payment or cryptocurrency logic exists in this phase; no mainnet interaction.

## Verification status

`gofmt`, `go vet`, `go test ./...`, `go test -race ./...` and `go build` all pass.

- 138 tests: 118 run with no database, 20 are MongoDB integration tests that are
  skipped unless `MONGODB_TEST_URI` is set. Handler tests drive a fake Telegram client
  and in-memory catalogue stores, so they never touch the network.
- MongoDB integration tests (unique user index, idempotent upsert, concurrent
  registration, category CRUD and delete rules, product CRUD, filters, search and bulk
  category moves) were executed against a local **MongoDB 7.0.14** server and passed.
- `go test -cover` reports 74.9% of statements with the integration tests enabled.
- **Live Telegram connectivity was not exercised here** because no bot token was
  available; the first real check is `/start` against a real bot.

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| `TELEGRAM_BOT_TOKEN is malformed` | Token copied with quotes/spaces, or placeholder left in place |
| `authenticate with telegram: ... Unauthorized` | Token revoked or regenerated in BotFather |
| `ping mongodb ... server selection error` | Wrong host, Atlas IP allowlist, or DNS/SRV blocked |
| `invalid configuration: ...` | One or more variables listed in the error need fixing |
| `/products` shows `No products are available yet` | No available products in active categories; add one with `/addproduct` |
| `That command is restricted to marketplace administrators.` | `ADMIN_TELEGRAM_ID` is unset or does not match your Telegram ID |
| Deleting a category is refused | It still holds products; choose reassign or cascade in the prompt |
| `Another category already uses that name or slug` | Names and slugs are unique; pick a different one |
| Bot silent after deploy | Worker logs show `long polling started`? If not, check env vars in the dashboard |

## Next phase (not implemented)

Phase 4 will add checkout and delivery: orders, payment instructions and handing over
the ZIP file or download link after payment. No payment or cryptocurrency logic exists in
the codebase yet, and none will be added beyond a documented provider integration.
