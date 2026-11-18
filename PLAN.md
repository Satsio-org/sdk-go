# Go SDK for the External Trading API — Plan

Goal: a Go package that lets bot authors call the backend's external API
(`/api/v1/ext`) without writing signing, HTTP or JSON code themselves.

Sources of truth:
- Routes: `backend/internal/delivery/routes/external.go`
- Spec: `backend/internal/delivery/routes/openapi/external.yaml`. Many of its
  operations only say `x-same-as: user ...`. The **self-contained** spec is
  the bundled one served at `GET /api/v1/ext/docs/openapi.yaml`
  (built by `bundleSpec` in `docs_bundle.go`). Use that one.
- Feature list: `docs/backend/external-trading-api.md`

## 1. Decisions

| Topic | Choice | Why |
|---|---|---|
| Repo | `sdk-go/` becomes its own git repo, like every other service here | Matches the folder layout rule in the root `CLAUDE.md` |
| Module path | `github.com/Satsio-org/sdk-go` | Must match the GitHub repo URL for `go get`; same org as the other repos |
| Go version | Same as `backend/go.mod` | One toolchain |
| How to build | **Hand-written** client, types written by hand from the bundled spec | ~30 routes only. Generated code (oapi-codegen) gives ugly names and pointer-heavy types, and the spec uses `x-same-as`. Revisit if the API grows past ~60 routes. |
| Dependencies | stdlib + `github.com/shopspring/decimal` | Money is decimal everywhere in this project. No HTTP or SSE library needed. |
| Money fields | `decimal.Decimal` | Never `float64` for prices, amounts or fees |
| Context | Every method takes `context.Context` first | Timeouts and cancel for bots |

## 2. Package layout

Flat, one package. Split files by API area, not by layer.

```
sdk-go/
  go.mod
  README.md            usage + quick start
  client.go            Client, New(), options, do() (sign + send + decode)
  sign.go              Sign(secret, ts, method, pathWithQuery, body) string
  errors.go            APIError, error code constants, IsRateLimited() etc.
  market.go            public market data
  account.go           balances, fees, rate-limit usage
  orders.go            place / cancel / query orders, my trades
  wallet.go            deposit address & history, withdraw, estimate, history
  stream.go            SSE reader for /stream/orders and /stream/balances
  types.go             shared request/response structs
  *_test.go            unit tests against httptest.Server
  examples/bot/main.go one small runnable example
```

## 3. Core client (`client.go`, `sign.go`)

```go
c := satsio.New(satsio.DefaultURL, // https://api.satsio.com/api/v1
    satsio.WithAPIKey(key, secret),          // optional: public-only without it
    satsio.WithHTTPClient(httpClient),       // optional
    satsio.WithRecvWindow(10*time.Second))   // optional, max 60s
```

Signing rules (from the spec and `middleware/apikey.go`):
- Headers: `X-API-KEY`, `X-TIMESTAMP` (Unix **ms**), `X-SIGNATURE`,
  optional `X-RECV-WINDOW` (ms, at most 60000).
- `X-SIGNATURE = hex(HMAC-SHA256(secret, ts + METHOD + PATH + BODY))`.
- `PATH` is the full path **with the query string**, exactly as sent,
  e.g. `/api/v1/ext/orders/open?symbol=BTC_USDT`.
- `BODY` is the raw bytes sent. Marshal the body **once**, sign those bytes,
  send those same bytes. Empty for GET/DELETE without a body.
- Build the query with `url.Values.Encode()` once and use that same string for
  both the URL and the signature.

Clock skew: the server rejects requests older than 5 s or more than 1 s in
the future. Add `c.SyncTime(ctx)`, which calls `GET /time` and stores an
offset that is added to every timestamp. Not automatic; the bot calls it.

Public routes skip signing. Calling a private method without a key returns an
error before any request is sent.

## 4. Errors (`errors.go`)

Error body: `{"error_code": 3202, "message": "...", "request_id": "..."}`.

```go
type APIError struct {
    StatusCode int
    Code       int    // error_code
    Message    string
    RequestID  string
    RetryAfter time.Duration // from Retry-After on 429
}
```

Constants for the known codes: 3201 key missing/unknown, 3202 bad signature,
3203 bad timestamp, 3204 IP not allowed, 3205 missing permission,
5006 duplicate `client_withdraw_id`, 1505 bad stream symbol.
Helpers: `IsRateLimited(err)`, `IsDuplicateWithdraw(err)`.

No automatic retries in v1. A bot must decide for itself whether resending
an order is safe (there is no `clientOrderId` yet).

## 5. Methods (one per route)

Public, no key:

| Method | Route |
|---|---|
| `ServerTime(ctx)` | `GET /time` |
| `Markets(ctx)` / `Market(ctx, symbol)` | `GET /markets`, `GET /markets/{symbol}` |
| `Ticker(ctx, symbol)` / `Tickers(ctx)` | `GET /ticker` (one, or all keyed by symbol) |
| `Depth(ctx, symbol, limit)` | `GET /depth` |
| `RecentTrades(ctx, market)` | `GET /trades/recent/{market}` |
| `Klines(ctx, KlinesParams)` | `GET /klines` |

Account (`read`):

| Method | Route |
|---|---|
| `Balances(ctx)` / `Balance(ctx, asset)` | `GET /account/balances[/{asset}]` |
| `Fees(ctx, symbol)` | `GET /account/fees` |
| `RateLimits(ctx)` | `GET /account/rate-limit` |

Trading (`trade` for writes, `read` for reads):

| Method | Route |
|---|---|
| `PlaceOrder(ctx, PlaceOrderRequest)` | `POST /orders` |
| `CancelOrder(ctx, symbol, orderID)` | `DELETE /orders/{order_id}?symbol=` (the engine needs the market) |
| `CancelOpenOrders(ctx, symbol)` | `DELETE /orders/open?symbol=` |
| `CancelAllOrders(ctx)` | `DELETE /orders/all` |
| `Order(ctx, symbol, orderID)` | `GET /orders/{order_id}` |
| `OpenOrders(ctx, OrderFilter)` | `GET /orders/open` (returns `Page[Order]`) |
| `OrderHistory(ctx, OrderFilter)` | `GET /orders/history` |
| `MyTrades(ctx, TradeFilter)` | `GET /trades/my` |

Wallet:

| Method | Route |
|---|---|
| `DepositAddress(ctx, network)` | `GET /deposit/address/{blockchain}` |
| `DepositHistory(ctx, WalletFilter)` | `GET /deposit/history` |
| `EstimateWithdraw(ctx, WithdrawEstimateRequest)` | `POST /withdraw/estimate` |
| `Withdraw(ctx, WithdrawRequest)` | `POST /withdraw` (needs `ClientWithdrawID`, 1–64 chars; SDK checks it). Fee changed → 409 `CodeWithdrawFeeChanged` with `APIError.Details` |
| `WithdrawHistory(ctx, WalletFilter)` | `GET /withdraw/history` |

Guard: `CancelOrder` / `Order` with an empty symbol or `orderID == 0` return an
error locally. The routes file warns that an empty ID path can hit a broader
cancel route.

Paging: every list route counts pages from 1 (`request.Paginate` turns page N
into offset N−1), and so does the SDK's `Page`. Found on stage: an earlier
version wrongly subtracted 1 for history and trades.
`/trades/my` takes `from`/`to` as RFC 3339; `/orders/history` as Unix seconds.

Enums as typed strings: `Side` (`Buy`, `Sell`), `OrderType` (`LimitOrder`,
`MarketOrder`), `OrderStatus`.

## 6. Streams (`stream.go`)

`GET /stream/orders?symbol=` and `GET /stream/balances` are SSE (signed, `read`).

```go
s, err := c.StreamOrders(ctx, "BTC_USDT")   // or c.StreamBalances(ctx)
defer s.Close()
for s.Next() { ev := s.Event() /* typed */ }
if err := s.Err(); err != nil { ... }
```

- Parse with `bufio.Scanner`: skip lines starting with `:` (`: connected`,
  `: keepalive`), decode `data: {json}` lines.
- Use an HTTP client with **no** overall timeout for streams; rely on `ctx`.
- The server closes a stream within 30 s of the key being changed or deleted.
  v1 does **not** auto-reconnect; `Next()` returns false and the bot reconnects.
  A helper with backoff can come later if bot authors ask.

Public market SSE (`/api/v1/sse/depth|trades|ticker|candles`) is outside
`/ext`, at `<API root>/sse`. Done: `StreamDepth` (`/sse/depth`, unsigned;
each event is a whole limited book, the first one the current book). Not
done: trades, ticker, candles.

## 7. Testing

- `sign_test.go`: fixed key/secret/timestamp → known signature. Cross-check
  the vector against `backend/internal/delivery/http/middleware/apikey_test.go`
  (`signedReq.build`) so the SDK and server agree.
- One `httptest.Server` that checks the signature the same way the middleware
  does, then table tests per method: right method, path, query, body, and
  decoding of the response and of the error body.
- Stream test: server writes `: connected`, two `data:` events, `: keepalive`,
  then closes.
- Optional: an integration test behind a build tag (`-tags=stage`) that runs
  public calls plus `Balances` against stage with a key from env vars.

## 8. Steps

Status (2026-11-16): steps 1–6 done; step 7 tagged locally, not pushed.


1. `git init sdk-go`, `go.mod`, `client.go`, `sign.go`, `errors.go`, sign test.
2. Public market methods + tests. Check the response shapes against the
   bundled spec and a real stage response.
3. Account + trading methods + tests.
4. Wallet methods + tests (withdraw guarded by `ClientWithdrawID`).
5. Streams + test.
6. README with quick start, `examples/bot`.
7. Tag `v0.1.0`. Link the SDK from `/api/v1/ext/docs` (the spec description
   in `external.yaml`).

## 9. Open questions

- Public or private Go module? Decides whether bot authors can `go get` it.
- Add batch orders and `clientOrderId` once the backend has them
  (listed as 🆕 / skipped in `docs/backend/external-trading-api.md`).
- Response shapes for routes that reuse web handlers can change when the web
  routes change. Agree that `/ext` responses are frozen, or add a contract
  test in `backend` that compares them to the SDK types.
