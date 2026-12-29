# Telegram Digital Products Marketplace Bot — Phase 1

Foundation for a Telegram marketplace that sells digital products. Phase 1 covers the
runtime skeleton only: configuration, MongoDB connectivity, the long-polling Telegram
loop, and graceful shutdown. Catalogue, checkout and delivery are intentionally out of
scope.

## What Phase 1 provides

- Environment-driven configuration with validation and safe defaults.
- MongoDB connection verified with `Ping` before the bot starts.
- Telegram Bot API client using **long polling** (no public webhook required).
- Commands: `/start`, `/help`, `/ping`, `/status` (uptime + database health).
- Graceful shutdown on `SIGINT`/`SIGTERM` with a bounded wait for in-flight work.
- Structured JSON logs via `log/slog`, with secret redaction.
- Unit tests that run without network access or credentials.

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

Invalid or missing values fail fast at startup with a single aggregated error that lists
every problem, so a misconfigured deploy never reaches Telegram.

## Commands

| Command | Behaviour |
| --- | --- |
| `/start` | Welcome message describing the marketplace |
| `/help` | List of available commands |
| `/ping` | Liveness check with process uptime |
| `/status` | Uptime plus MongoDB health (bounded 5 s ping) |

Any other text in a private chat receives a short hint pointing at `/help`.

## Quality checks

```bash
gofmt -l .          # formatting: must print nothing
go vet ./...        # static analysis
go test ./...       # unit tests
go test -race ./... # optional: race detector
go build -o bot .   # production build
```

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
| `bot.go` | Telegram client, long-polling loop, command handlers |
| `config_test.go` | Configuration, redaction and log-safety tests |
| `bot_test.go` | Handler, routing, shutdown and error-path tests |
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
- No payment or cryptocurrency logic exists in this phase; no mainnet interaction.

## Verification status

`gofmt`, `go vet`, `go test ./...` and `go build` all pass locally. The tests use a fake
Telegram client and never contact the network. **Live Telegram and MongoDB connectivity
were not exercised here** because no credentials were available; the first real check is
the startup sequence described in Setup.

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| `TELEGRAM_BOT_TOKEN is malformed` | Token copied with quotes/spaces, or placeholder left in place |
| `authenticate with telegram: ... Unauthorized` | Token revoked or regenerated in BotFather |
| `ping mongodb ... server selection error` | Wrong host, Atlas IP allowlist, or DNS/SRV blocked |
| `invalid configuration: ...` | One or more variables listed in the error need fixing |
| Bot silent after deploy | Worker logs show `long polling started`? If not, check env vars in the dashboard |

## Next phase (not implemented)

Catalogue storage, product browsing, order flow and file delivery. No payment provider
is wired up, and no cryptocurrency/mainnet integration will be added.
