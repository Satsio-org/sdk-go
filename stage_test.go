//go:build stage

// Read-only checks against a real server. They never place orders or move
// funds. Run:
//
//	SATSIO_URL=https://api.abtas.store/api/v1 \
//	SATSIO_KEY=... SATSIO_SECRET=... \
//	SATSIO_CF_AUTH='<CF_Authorization token, or the whole Cookie header, quoted>' \
//	  go test -tags=stage -run Stage -v ./...
//
// Without SATSIO_KEY only the public checks run. Behind Cloudflare Access, set
// either SATSIO_CF_AUTH (the browser cookie, valid for hours) or
// CF_ACCESS_CLIENT_ID and CF_ACCESS_CLIENT_SECRET (a service token).
package satsio

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func stageClient(t *testing.T, key, secret string) *Client {
	t.Helper()
	base := os.Getenv("SATSIO_URL")
	if base == "" {
		t.Skip("SATSIO_URL not set")
	}
	hc := &http.Client{
		// Access answers a missing or expired token with a redirect to its
		// login page; stop there so the test says so instead of failing to
		// decode HTML.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	opts := []Option{WithHTTPClient(hc)}
	if tok := cfCookie(t); tok != "" {
		opts = append(opts, WithHeader("Cookie", "CF_Authorization="+tok))
	}
	if id := os.Getenv("CF_ACCESS_CLIENT_ID"); id != "" {
		opts = append(opts, WithHeader("CF-Access-Client-Id", id), WithHeader("CF-Access-Client-Secret", os.Getenv("CF_ACCESS_CLIENT_SECRET")))
	}
	if key != "" {
		opts = append(opts, WithAPIKey(key, secret))
	}
	c, err := New(base, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// cfCookie reads SATSIO_CF_AUTH: either the CF_Authorization token alone, or
// a whole Cookie header copied from the browser ("a=1; CF_Authorization=...;
// b=2"), from which only CF_Authorization is used.
func cfCookie(t *testing.T) string {
	v := strings.TrimSpace(os.Getenv("SATSIO_CF_AUTH"))
	if !strings.Contains(v, "=") {
		return v // the token alone (a JWT has no '=')
	}
	cookies, err := http.ParseCookie(v)
	if err == nil {
		for _, c := range cookies {
			if c.Name == "CF_Authorization" {
				return c.Value
			}
		}
	}
	t.Fatal("SATSIO_CF_AUTH has no CF_Authorization cookie; quote the value, since a shell stops at ';'")
	return ""
}

func ok(t *testing.T, what string, err error) {
	t.Helper()
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode/100 == 3 {
		t.Fatalf("%s: redirected (HTTP %d): the Cloudflare Access token is missing or expired", what, apiErr.StatusCode)
	}
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden && apiErr.Code == 0 {
		// The API's own 403s carry an error_code; Cloudflare's do not.
		t.Fatalf("%s: Cloudflare Access refused the request (HTTP 403): SATSIO_CF_AUTH is wrong or expired: %v", what, err)
	}
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func TestStagePublic(t *testing.T) {
	c := stageClient(t, "", "")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	st, err := c.ServerTime(ctx)
	ok(t, "ServerTime", err)
	t.Logf("server time %s, local clock off by %s", st.UTC(), time.Since(st).Round(time.Millisecond))

	markets, err := c.Markets(ctx)
	ok(t, "Markets", err)
	var symbol string
	for _, m := range markets {
		if m.IsActive {
			symbol = m.Symbol
			break
		}
	}
	t.Logf("%d markets, using %q", len(markets), symbol)
	if symbol == "" {
		t.Fatal("no active market")
	}

	m, err := c.Market(ctx, symbol)
	ok(t, "Market", err)
	t.Logf("market %+v", m)

	tk, err := c.Ticker(ctx, symbol)
	ok(t, "Ticker", err)
	t.Logf("ticker last=%v(%v) high=%v low=%v vol=%v", tk.LastPrice.Decimal, tk.LastPrice.Valid, tk.High24h.Decimal, tk.Low24h.Decimal, tk.BaseVolume24h.Decimal)

	all, err := c.Tickers(ctx)
	ok(t, "Tickers", err)
	t.Logf("%d tickers", len(all))

	book, err := c.Depth(ctx, symbol, 5)
	ok(t, "Depth", err)
	t.Logf("depth seq=%d asks=%d bids=%d", book.Sequence, len(book.Asks), len(book.Bids))
	if len(book.Asks) > 0 && len(book.Bids) > 0 && !book.Asks[0].Price.GreaterThan(book.Bids[0].Price) {
		t.Errorf("crossed book: ask %s <= bid %s", book.Asks[0].Price, book.Bids[0].Price)
	}

	trades, err := c.RecentTrades(ctx, symbol)
	ok(t, "RecentTrades", err)
	if len(trades) > 0 {
		t.Logf("%d recent trades, latest %+v at %s", len(trades), trades[0], trades[0].Time().UTC())
	}

	// The depth stream sends the book as its first event on connect.
	ds, err := c.StreamDepth(ctx, symbol, 5)
	ok(t, "StreamDepth", err)
	if !ds.Next() {
		t.Fatalf("StreamDepth: no first event: %v", ds.Err())
	}
	first := ds.Event()
	ds.Close()
	t.Logf("depth stream %s: asks=%d bids=%d", first.Symbol, len(first.Asks), len(first.Bids))
	if first.Symbol != symbol || len(first.Asks) > 5 || len(first.Bids) > 5 {
		t.Errorf("StreamDepth first event = %+v", first)
	}

	kl, err := c.Klines(ctx, KlinesParams{Symbol: symbol, Resolution: "60", From: time.Now().Add(-24 * time.Hour), To: time.Now()})
	ok(t, "Klines", err)
	t.Logf("%d hourly candles", len(kl))
	for i := 1; i < len(kl); i++ {
		if !kl[i].Time.After(kl[i-1].Time) {
			t.Errorf("candles out of order at %d", i)
		}
	}
}

func TestStagePrivate(t *testing.T) {
	key, secret := os.Getenv("SATSIO_KEY"), os.Getenv("SATSIO_SECRET")
	if key == "" {
		t.Skip("SATSIO_KEY not set")
	}
	c := stageClient(t, key, secret)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ok(t, "SyncTime", c.SyncTime(ctx))

	// A wrong secret must be refused with a signature error, proving the
	// server checks what the SDK signs.
	_, err := stageClient(t, key, secret+"x").Balances(ctx)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != CodeSignatureInvalid {
		t.Errorf("wrong secret: err = %v, want code %d", err, CodeSignatureInvalid)
	}

	balances, err := c.Balances(ctx)
	ok(t, "Balances", err)
	for _, b := range balances {
		t.Logf("balance asset=%q id=%s funding=%s spot=%s/%s", b.Asset, b.AssetID, b.Funding.Balance, b.Spot.Available, b.Spot.Frozen)
	}

	fees, err := c.Fees(ctx, "")
	ok(t, "Fees", err)
	t.Logf("%d fee rates, first %+v", len(fees), fees)

	limits, err := c.RateLimits(ctx)
	ok(t, "RateLimits", err)
	t.Logf("rate limits %+v", limits)

	open, err := c.OpenOrders(ctx, OrderFilter{})
	ok(t, "OpenOrders", err)
	t.Logf("open orders: %d (page %d of %d)", open.TotalCount, open.Page, open.TotalPages)

	hist, err := c.OrderHistory(ctx, OrderFilter{Limit: 5})
	ok(t, "OrderHistory", err)
	t.Logf("order history: %d total, page %d", hist.TotalCount, hist.Page)
	if hist.TotalPages > 1 {
		p2, err := c.OrderHistory(ctx, OrderFilter{Limit: 5, Page: 2})
		ok(t, "OrderHistory page 2", err)
		if p2.Page != 2 || (len(p2.Items) > 0 && len(hist.Items) > 0 && p2.Items[0].OrderID == hist.Items[0].OrderID) {
			t.Errorf("page 2 = page %d, first order %d; page 1 first order %d", p2.Page, p2.Items[0].OrderID, hist.Items[0].OrderID)
		}
	}
	if len(hist.Items) > 0 {
		o := hist.Items[0]
		got, err := c.Order(ctx, o.Symbol, o.OrderID)
		ok(t, "Order", err)
		if got.OrderID != o.OrderID || got.Status != o.Status {
			t.Errorf("Order(%d) = %+v, history has %+v", o.OrderID, got, o)
		}
	}

	trades, err := c.MyTrades(ctx, TradeFilter{Limit: 5})
	ok(t, "MyTrades", err)
	t.Logf("my trades: %d total", trades.TotalCount)

	deps, err := c.DepositHistory(ctx, WalletFilter{Limit: 5})
	ok(t, "DepositHistory", err)
	t.Logf("deposits: %d total", deps.TotalCount)

	wds, err := c.WithdrawHistory(ctx, WalletFilter{Limit: 5})
	ok(t, "WithdrawHistory", err)
	t.Logf("withdrawals: %d total", wds.TotalCount)

	// Streams: opening proves auth and framing; read for a few seconds.
	markets, err := c.Markets(ctx)
	ok(t, "Markets", err)
	if len(markets) > 0 {
		sctx, scancel := context.WithTimeout(ctx, 5*time.Second)
		s, err := c.StreamOrders(sctx, markets[0].Symbol)
		ok(t, "StreamOrders", err)
		for s.Next() {
			t.Logf("order event %+v", s.Event())
		}
		if err := s.Err(); err != nil && !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("StreamOrders: %v", err)
		}
		s.Close()
		scancel()
	}
	bs, err := c.StreamBalances(ctx)
	ok(t, "StreamBalances", err)
	bs.Close()
}
