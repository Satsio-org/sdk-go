//go:build live

// Read-only checks against the live API. They never place orders or move
// funds. Run:
//
//	SATSIO_KEY=... SATSIO_SECRET=... go test -tags=live -run Live -v .
//
// Without SATSIO_KEY only the public checks run. SATSIO_URL sets another API
// root; the default is DefaultURL.
package satsio

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func liveClient(t *testing.T, key, secret string) *Client {
	t.Helper()
	base := os.Getenv("SATSIO_URL")
	if base == "" {
		base = DefaultURL
	}
	var opts []Option
	if key != "" {
		opts = append(opts, WithAPIKey(key, secret))
	}
	c, err := New(base, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func ok(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func TestLivePublic(t *testing.T) {
	c := liveClient(t, "", "")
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
	t.Logf("depth stream %s: seq=%d asks=%d bids=%d", first.Symbol, first.Sequence, len(first.Asks), len(first.Bids))
	if first.Symbol != symbol || first.Sequence == 0 || len(first.Asks) > 5 || len(first.Bids) > 5 {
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

func TestLivePrivate(t *testing.T) {
	key, secret := os.Getenv("SATSIO_KEY"), os.Getenv("SATSIO_SECRET")
	if key == "" {
		t.Skip("SATSIO_KEY not set")
	}
	c := liveClient(t, key, secret)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ok(t, "SyncTime", c.SyncTime(ctx))

	// A wrong secret must be refused with a signature error, proving the
	// server checks what the SDK signs.
	_, err := liveClient(t, key, secret+"x").Balances(ctx)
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

	// Both streams send a snapshot on connect. Then read orders for a few seconds.
	sctx, scancel := context.WithTimeout(ctx, 5*time.Second)
	defer scancel()
	s, err := c.StreamOrders(sctx, "")
	ok(t, "StreamOrders", err)
	defer s.Close()
	if !s.Next() || !s.Event().Snapshot {
		t.Fatalf("StreamOrders: no snapshot first: %+v, %v", s.Event(), s.Err())
	}
	t.Logf("order stream: %d open", len(s.Event().Items))
	for s.Next() {
		t.Logf("order event %+v", s.Event())
	}
	if err := s.Err(); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("StreamOrders: %v", err)
	}
	bs, err := c.StreamBalances(ctx)
	ok(t, "StreamBalances", err)
	defer bs.Close()
	if !bs.Next() || !bs.Event().Snapshot {
		t.Fatalf("StreamBalances: no snapshot first: %+v, %v", bs.Event(), bs.Err())
	}
	t.Logf("balance stream: %d assets", len(bs.Event().Items))
}
