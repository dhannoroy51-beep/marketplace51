# AGENTS notes: marketplace51

Telegram digital-products marketplace bot in Go, single `main` package at the repo root.

## Build and test

```bash
export PATH=$PATH:/usr/local/go/bin
gofmt -l . && go vet ./... && go test -count=1 .
```

- 138 tests total; 20 are MongoDB integration tests gated on `MONGODB_TEST_URI`
  (each creates `marketplace*_test_<nanos>` and drops it in cleanup).
- A throwaway mongod may already be running on 127.0.0.1:27017 from
  `/tmp/mongodb-linux-x86_64-ubuntu2204-7.0.14/bin/mongod --dbpath /tmp/mongodata`.
  Run integration tests with
  `MONGODB_TEST_URI="mongodb://127.0.0.1:27017" go test -count=1 .`
- Docker is installed but cannot start (`dockerd` needs root); use the mongod tarball instead.

## Architecture

- `bot.go`: `handleUpdate` → `handleMessage`/`handleCallback`; command constants live here.
  Wizard input is consumed **before** command routing so `/skip` works mid-flow, while
  real commands (`/cancel`, `/help`) still route.
- Shopper handlers live in `catalog_bot.go`; admin entry points in `catalog_admin.go`,
  the wizard state machine in `catalog_admin_flow.go`, and the callback router in
  `catalog_admin_actions.go`.
- Stores take a `*Database`; both `CategoryStore`/`ProductStore` and fakes live behind
  interfaces in `category.go` / `product.go`.
- Sentinels: `ErrCategoryNotFound`, `ErrCategoryDuplicate`, `ErrCategoryNotEmpty`,
  `ErrInvalidCategory`, `ErrProductNotFound`, `ErrProductDuplicate`, `ErrInvalidProduct`.
  `respondAdmin` maps them onto fixed sentences; never leak raw driver errors.
- Money is int64 minor units (`ParsePrice`/`FormatPrice`); never store floats.
- User-supplied text must go through `escapeText` before HTML messages; search input
  through `regexp.QuoteMeta`.

## Test fakes

`catalog_fakes_test.go` holds `fakeCategoryStore`/`fakeProductStore` (shared data struct,
duplicate checks, injectable `*Err` fields). `bot_test.go`'s `fakeTelegram` records
`sent`, `rendered` (with keyboard), `callbacks` and `requests`; `lastRendered()` is the
assertion helper. Helpers: `adminBot`, `adminMessage`, `adminPress`, `seedCategory`,
`seedProduct`, `findButton`, `sendAll`.

## Conventions

- Doc comments on exported and on non-obvious unexported functions; no changelog comments.
- Validate input before checking internal state (zero-ID guards come first).
- Commit messages: imperative summary, short body explaining behaviour, `Co-authored-by: openhands <openhands@all-hands.dev>`.
