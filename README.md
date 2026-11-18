# Satsio Go SDK

A Go client for the Satsio external trading API (`/api/v1/ext`). It signs
requests for you, decodes replies into typed structs, and reads the live
order and balance streams.

The full API reference is at `https://api.satsio.com/api/v1/ext/docs`.

```bash
go get github.com/Satsio-org/sdk-go
```

Go 1.26 or newer. The only dependency is
[`shopspring/decimal`](https://github.com/shopspring/decimal): every price,
amount and fee is a `decimal.Decimal`, never a `float64`.

## Quick start

```go
c, err := satsio.New(satsio.DefaultURL,
    satsio.WithAPIKey(os.Getenv("SATSIO_KEY"), os.Getenv("SATSIO_SECRET")))
if err != nil { log.Fatal(err) }

// Fix any gap between your clock and the server's (see "Signing").
if err := c.SyncTime(ctx); err != nil { log.Fatal(err) }

book, err := c.Depth(ctx, "BTC_USDT", 10)

order, err := c.PlaceOrder(ctx, satsio.PlaceOrderRequest{
    Symbol:   "BTC_USDT",
    Side:     satsio.Buy,
    Type:     satsio.LimitOrder,
    Amount:   decimal.RequireFromString("0.01"),
    Price:    decimal.RequireFromString("60000"),
    PostOnly: true,
})

_, err = c.CancelOrder(ctx, "BTC_USDT", order.OrderID)
```

For public market data only, leave out `WithAPIKey`.

[`examples/`](examples/README.md) has a program you can run for each area:
market data, account, orders, wallet and streams. There is also a small bot
that uses all of them.

## API keys

Create keys on the website. The secret is shown only once. A key has any of
three permissions:

| Permission | Methods |
|---|---|
| `read` | `Balances`, `Fees`, `RateLimits`, `Order`, `OpenOrders`, `OrderHistory`, `MyTrades`, deposit and withdrawal history, `EstimateWithdraw`, streams |
| `trade` | `PlaceOrder`, `CancelOrder`, `CancelOpenOrders`, `CancelAllOrders` |
| `withdraw` | `Withdraw`. Works only for a key that has an IP allowlist. |

Market data (`Markets`, `Ticker`, `Depth`, `RecentTrades`, `Klines`,
`ServerTime`) needs no key.

## Methods

| Area | Methods |
|---|---|
| Market data | `ServerTime`, `Markets`, `Market`, `Ticker`, `Tickers`, `Depth`, `RecentTrades`, `Klines` |
| Account | `Balances`, `Balance`, `Fees`, `RateLimits` |
| Orders | `PlaceOrder`, `CancelOrder`, `CancelOpenOrders`, `CancelAllOrders`, `Order`, `OpenOrders`, `OrderHistory`, `MyTrades` |
| Wallet | `DepositAddress`, `DepositHistory`, `EstimateWithdraw`, `Withdraw`, `WithdrawHistory` |
| Streams | `StreamOrders`, `StreamBalances`, `StreamDepth` (order book, no key needed) |

Every method takes a `context.Context` first. Use it for timeouts.

## Signing

The SDK signs every private request for you. The server rejects a request
whose timestamp is more than 5 s old or more than 1 s in the future.

- Call `SyncTime` at start-up. Call it again if calls fail with
  `CodeTimestampInvalid`.
- On a slow network, allow more time with `WithRecvWindow` (at most 60 s).

To sign requests yourself, `satsio.Sign` builds the `X-SIGNATURE` value.

## Behind a proxy

`WithHeader` adds a header to every request. Use it for a proxy that needs
credentials, such as Cloudflare Access on a test server:

```go
c, err := satsio.New(url,
    satsio.WithAPIKey(key, secret),
    satsio.WithHeader("CF-Access-Client-Id", cfID),
    satsio.WithHeader("CF-Access-Client-Secret", cfSecret))
```

If such a proxy answers with its login page, calls fail with "got an HTML
page, not JSON".

## Errors

A reply that is not 2xx becomes an `*APIError`. It has the HTTP status, the
API's `error_code`, the message and the request ID.

```go
var apiErr *satsio.APIError
if errors.As(err, &apiErr) {
    log.Printf("code %d: %s (request %s)", apiErr.Code, apiErr.Message, apiErr.RequestID)
}
if satsio.IsRateLimited(err) {
    time.Sleep(apiErr.RetryAfter)
}
```

The SDK does not retry anything itself, because only you know when a retry is
safe:

- **Orders:** `PlaceOrder` has no client order ID yet. After a timeout, check
  `OpenOrders` before you send the order again, or you may place it twice.
- **Withdrawals:** `Withdraw` needs a `ClientWithdrawID` you choose. After a
  timeout, resend with the **same** ID. If the first request went through,
  the second is refused (`IsDuplicateWithdraw`), so it never pays out twice.
- **Fee changes:** if the fee changed since `EstimateWithdraw`, the server
  refuses with `CodeWithdrawFeeChanged`, and `apiErr.Details` holds the new
  fee. Estimate again, then retry with a **new** `ClientWithdrawID`. The
  server has already used up the old one, so the old ID would get a 409.

## Withdrawals

`EstimateWithdraw` and `Withdraw` take the asset's UUID, not its ticker. Get
it from `Balances`:

```go
balances, _ := c.Balances(ctx)
for _, b := range balances {
    if b.Asset == "USDT" {
        est, _ := c.EstimateWithdraw(ctx, satsio.WithdrawEstimateRequest{
            AssetID: b.AssetID, Network: "TRON", Amount: amount})
        res, err := c.Withdraw(ctx, satsio.WithdrawRequest{
            AssetID: b.AssetID, Network: "TRON", ToAddress: to, Amount: amount,
            ExpectedFee: est.Fee, ClientWithdrawID: "payout-2026-11-16-001"})
    }
}
```

## Lists

`OpenOrders`, `OrderHistory`, `MyTrades`, `DepositHistory` and
`WithdrawHistory` return a `Page[T]` with `Items`, `Page`, `TotalCount` and
`TotalPages`. Pages start at 1 (`Page: 0` also means the first page). A page
holds at most 100 items.

## Streams

```go
s, err := c.StreamOrders(ctx, "BTC_USDT") // or c.StreamBalances(ctx)
if err != nil { return err }
defer s.Close()
for s.Next() {
    o := s.Event()
    log.Printf("order %d is %s", o.OrderID, o.Status)
}
if err := s.Err(); err != nil { return err }
// Err is nil: the server ended the stream. Reconnect.
```

The server ends a stream within 30 s of its key being changed or deleted, and
when it restarts. The SDK does not reconnect for you. After you reconnect,
read the REST API for anything you missed.

### Order book

`StreamDepth` streams a market's order book and needs no key. Each event is
the whole top of the book, up to `limit` levels per side (5, 10, 20, 50, 100
or 500). So replace your copy with each event; there is nothing to merge.
The first event is the current book, so a reconnect needs no extra resync.

```go
s, err := c.StreamDepth(ctx, "BTC_USDT", 20)
if err != nil { return err }
defer s.Close()
for s.Next() {
    book := s.Event() // asks lowest first, bids highest first
    if len(book.Bids) > 0 && len(book.Asks) > 0 {
        log.Printf("bid %s ask %s", book.Bids[0].Price, book.Asks[0].Price)
    }
}
```

Updates come at most about every 100 ms. Unlike `Depth`, the stream's
`OrderBook` has no `Sequence`.

## Values that may be missing

Some fields use `satsio.NullDecimal` instead of `decimal.Decimal`. For
example, a market's `LastPrice` is missing until the market has traded. Check
`.Valid` before you use `.Decimal`.

## Development

```bash
go test -race ./...
```

To run read-only checks against a real server (stage is behind Cloudflare
Access, so also pass its `CF_Authorization` cookie, or a service token in
`CF_ACCESS_CLIENT_ID` / `CF_ACCESS_CLIENT_SECRET`):

```bash
SATSIO_URL=https://api.abtas.store/api/v1 SATSIO_CF_AUTH=... \
SATSIO_KEY=... SATSIO_SECRET=... go test -tags=stage -run Stage -v .
```

They never place orders or move funds. Without `SATSIO_KEY`, only the public
checks run. [`stage_test.go`](stage_test.go) also shows how to add headers to
every request through `WithHTTPClient`.

The unit tests run against fake servers that check signatures the same way the
backend does (`backend/internal/delivery/http/middleware/apikey.go`). Their
reply bodies are copied from the backend's handlers.
