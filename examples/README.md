# Examples

Each folder is a program you can run on its own. They read their settings
from the environment (see [`internal/setup`](internal/setup/setup.go)):

```bash
export SATSIO_KEY=...      # not needed for marketdata
export SATSIO_SECRET=...
go run ./examples/<name> [flags]
```

`SATSIO_URL` defaults to `https://api.satsio.com/api/v1`. For stage, which is
behind Cloudflare Access, also set the Access cookie. Quote it, because the
shell stops at `;`:

```bash
export SATSIO_URL=https://api.abtas.store/api/v1
export SATSIO_CF_AUTH='CF_Authorization=eyJ...'   # or the whole Cookie header from the browser
# or, for a service token: CF_ACCESS_CLIENT_ID=... CF_ACCESS_CLIENT_SECRET=...
```

Only `CF_Authorization` is taken from a pasted Cookie header. Other cookies,
such as a website login, are never sent.

| Example | Shows | Key permission | Moves funds? |
|---|---|---|---|
| [`marketdata`](marketdata/main.go) | Server time, markets and their rules, tickers, order book, recent trades, candles | none | no |
| [`account`](account/main.go) | Balances (all, and one asset), fee rates, rate-limit use | read | no |
| [`orders`](orders/main.go) | Place, read and cancel an order; page through order history and fills; retry when rate limited | read, trade | only with `-yes` |
| [`wallet`](wallet/main.go) | Deposit address and history, withdrawal history, fee estimate, a safe withdrawal with retries | read, withdraw | only with `-send` |
| [`streams`](streams/main.go) | Live order and balance updates that reconnect and catch up after a gap | read | no |
| [`orderbook`](orderbook/main.go) | A live order book from the depth stream: best prices, spread, every level with `-book` | none | no |
| [`bot`](bot/main.go) | All of the above together in one small bot | read, trade | only with `-trade` |

Without their flag, `orders`, `wallet` and `bot` only read. With the flag,
they use real funds, so try them on a test environment first. The `orders`
example places a post-only buy at half the best bid, at the market's minimum
size, so it rests in the book; then it cancels it.

## Patterns worth copying

- **Clock sync:** every example that signs calls `SyncTime` first. The server
  refuses requests more than 5 s old.
- **Retrying reads:** see `retry` in [`orders`](orders/main.go). Wait for
  `APIError.RetryAfter` on a 429. Never retry `PlaceOrder` this way: there is
  no client order ID yet, so a resend can place a second order.
- **Withdrawing safely:** see `withdraw` in [`wallet`](wallet/main.go).
  - If there was no reply, resend with the same `ClientWithdrawID`.
  - If the fee changed, estimate again and send with a **new** ID, because
    the server has already used up the old one.
- **Streams:** see `follow` in [`streams`](streams/main.go).
  - When a stream ends, reconnect with backoff.
  - After you reconnect, read the REST API for anything you missed.
