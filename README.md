# Telegram Digital Products Marketplace Bot — Phase 2

Foundation for a Telegram marketplace that sells digital products. Phase 1 built the
runtime skeleton (configuration, MongoDB connectivity, long polling, graceful shutdown).
Phase 2 adds user management: automatic registration, profiles and account status.
Catalogue, checkout and delivery remain out of scope.

## What Phase 2 provides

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
| `ADMIN_TELEGRAM_ID` | no | disabled | Telegram user ID allowed to run `/block` and `/unblock` |

Invalid or missing values fail fast at startup with a single aggregated error that lists
every problem, so a misconfigured deploy never reaches Telegram.

## Commands

| Command | Behaviour |
| --- | --- |
| `/start` | Registers the user if needed, then shows the welcome message |
| `/profile` | Telegram ID, username, display name, status and registration date |
| `/help` | List of available commands |
| `/ping` | Liveness check with process uptime |
| `/status` | Uptime plus MongoDB health (bounded 5 s ping) |
| `/block <id>` | Admin only: set an account to `blocked` |
| `/unblock <id>` | Admin only: set an account to `active` |

Any other text in a private chat receives a short hint pointing at `/help`.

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
| `bot.go` | Telegram client, long-polling loop, command handlers, access control |
| `config_test.go` | Configuration, redaction and log-safety tests |
| `bot_test.go` | Handler, routing, registration, profile and blocked-user tests |
| `user_test.go` | Model, profile mapping and formatting tests |
| `user_store_test.go` | Upsert document tests plus MongoDB integration tests |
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
- User-supplied names are HTML-escaped before rendering in `/profile`.
- Admin commands are gated on `ADMIN_TELEGRAM_ID`; when it is unset they stay disabled.
- No payment or cryptocurrency logic exists in this phase; no mainnet interaction.

## Verification status

`gofmt`, `go vet`, `go test ./...`, `go test -race ./...` and `go build` all pass.

- Unit tests use a fake Telegram client and a fake user store; they never touch the
  network.
- MongoDB integration tests (unique index, idempotent upsert, concurrent registration,
  status changes) were executed against a local **MongoDB 8.0.14** server and passed.
- **Live Telegram connectivity was not exercised here** because no bot token was
  available; the first real check is `/start` against a real bot.

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| `TELEGRAM_BOT_TOKEN is malformed` | Token copied with quotes/spaces, or placeholder left in place |
| `authenticate with telegram: ... Unauthorized` | Token revoked or regenerated in BotFather |
| `ping mongodb ... server selection error` | Wrong host, Atlas IP allowlist, or DNS/SRV blocked |
| `invalid configuration: ...` | One or more variables listed in the error need fixing |
| Bot silent after deploy | Worker logs show `long polling started`? If not, check env vars in the dashboard |

## Next phase (not implemented)

Phase 3 will add catalogue storage and product browsing. Checkout, file delivery and
payment providers are not implemented. No payment or cryptocurrency logic exists in the
codebase, and none will be added.
