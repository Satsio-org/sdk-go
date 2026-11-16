package satsio

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// route replies body to METHOD + request URI (path?query) and 404s anything else.
func route(t *testing.T, routes map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, ok := routes[r.Method+" "+r.RequestURI]
		if !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("X-SIGNATURE") != "" {
			t.Errorf("public call %s was signed", r.RequestURI)
		}
		_, _ = w.Write([]byte(body))
	}
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// Response bodies below copy what the backend handlers write.
func TestMarketData(t *testing.T) {
	const p = "/api/v1/ext"
	c := newTestClient(t, route(t, map[string]string{
		"GET " + p + "/time": `{"server_time":1793750400123}`,
		"GET " + p + "/markets": `[{"symbol":"BTC_USDT","base":"BTC","quote":"USDT","amount_precision":6,
			"price_precision":2,"fee_precision":8,"min_amount":"0.0001","min_total":"5","max_amount":"0",
			"max_market_amount":"10","is_active":true,"last_price":"","change_24h":"","base_volume_24h":"",
			"quote_volume_24h":""}]`,
		"GET " + p + "/markets/BTC_USDT":       `{"symbol":"BTC_USDT","min_total":"5","last_price":"65000.5","is_active":false}`,
		"GET " + p + "/ticker?symbol=BTC_USDT": `{"data":{"symbol":"BTC_USDT","last_price":"65000","last_side":"BUY","high_24h":"","bid_count":3}}`,
		"GET " + p + "/ticker":                 `{"data":{"ETH_USDT":{"symbol":"ETH_USDT","last_price":"3000"}}}`,
		"GET " + p + "/depth?limit=2&symbol=BTC_USDT": `{"message_type":"snapshot","symbol":"BTC_USDT","sequence":42,
			"asks":[{"price":"101","amount":"1.5"}],"bids":[{"price":"99","amount":"2"},{"price":"98","amount":"3"}]}`,
		"GET " + p + "/trades/recent/BTC_USDT": `{"data":[{"price":"100","amount":"0.5","quote_amount":"50",
			"symbol":"BTC_USDT","side":"SELL","timestamp":1793750400123456}]}`,
		"GET " + p + "/klines?countback=2&from=1793750400&resolution=60&symbol=BTC_USDT&to=1793757600": `{"s":"ok",
			"t":[1793750400,1793754000],"o":["1","2"],"h":["3","4"],"l":["0.5","1.5"],"c":["2","3"],"v":["10","0"]}`,
		"GET " + p + "/klines?from=1&resolution=1D&symbol=ETH_USDT&to=2": `{"s":"no_data"}`,
	}))
	ctx := context.Background()

	st, err := c.ServerTime(ctx)
	if err != nil || st.UnixMilli() != 1793750400123 {
		t.Errorf("ServerTime = %v, %v", st, err)
	}

	markets, err := c.Markets(ctx)
	if err != nil || len(markets) != 1 {
		t.Fatalf("Markets = %v, %v", markets, err)
	}
	m := markets[0]
	if !m.MinAmount.Equal(dec("0.0001")) || !m.MaxMarketAmount.Equal(dec("10")) || !m.IsActive || m.LastPrice.Valid {
		t.Errorf("Markets[0] = %+v", m)
	}

	m, err = c.Market(ctx, "BTC_USDT")
	if err != nil || !m.LastPrice.Valid || !m.LastPrice.Decimal.Equal(dec("65000.5")) || m.IsActive {
		t.Errorf("Market = %+v, %v", m, err)
	}

	tk, err := c.Ticker(ctx, "BTC_USDT")
	if err != nil || tk.LastSide != Buy || !tk.LastPrice.Decimal.Equal(dec("65000")) || tk.High24h.Valid || tk.BidCount != 3 {
		t.Errorf("Ticker = %+v, %v", tk, err)
	}

	all, err := c.Tickers(ctx)
	if err != nil || !all["ETH_USDT"].LastPrice.Decimal.Equal(dec("3000")) {
		t.Errorf("Tickers = %+v, %v", all, err)
	}

	ob, err := c.Depth(ctx, "BTC_USDT", 2)
	if err != nil || ob.Sequence != 42 || len(ob.Asks) != 1 || len(ob.Bids) != 2 || !ob.Bids[1].Amount.Equal(dec("3")) {
		t.Errorf("Depth = %+v, %v", ob, err)
	}

	trades, err := c.RecentTrades(ctx, "BTC_USDT")
	if err != nil || len(trades) != 1 || trades[0].Side != Sell || trades[0].Time().UnixMicro() != 1793750400123456 {
		t.Errorf("RecentTrades = %+v, %v", trades, err)
	}

	kl, err := c.Klines(ctx, KlinesParams{Symbol: "BTC_USDT", Resolution: "60",
		From: time.Unix(1793750400, 0), To: time.Unix(1793757600, 0), Countback: 2})
	if err != nil || len(kl) != 2 || kl[1].Time.Unix() != 1793754000 || !kl[0].Low.Equal(dec("0.5")) || !kl[1].Volume.IsZero() {
		t.Errorf("Klines = %+v, %v", kl, err)
	}

	kl, err = c.Klines(ctx, KlinesParams{Symbol: "ETH_USDT", Resolution: "1D", From: time.Unix(1, 0), To: time.Unix(2, 0)})
	if err != nil || kl == nil || len(kl) != 0 {
		t.Errorf("Klines no_data = %#v, %v", kl, err)
	}
}

func TestMarketDataNeedsSymbol(t *testing.T) {
	c := newTestClient(t, route(t, nil)) // any request fails the test
	ctx := context.Background()
	calls := map[string]func() error{
		"Market":       func() error { _, err := c.Market(ctx, ""); return err },
		"Ticker":       func() error { _, err := c.Ticker(ctx, ""); return err },
		"Depth":        func() error { _, err := c.Depth(ctx, "", 0); return err },
		"RecentTrades": func() error { _, err := c.RecentTrades(ctx, ""); return err },
		"Klines":       func() error { _, err := c.Klines(ctx, KlinesParams{}); return err },
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, errNoSymbol) {
			t.Errorf("%s(\"\") err = %v, want errNoSymbol", name, err)
		}
	}
}

func TestKlinesErrorBody(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"s":"error","errmsg":"invalid symbol"}`))
	})
	_, err := c.Klines(context.Background(), KlinesParams{Symbol: "NOPE", Resolution: "1", From: time.Unix(1, 0), To: time.Unix(2, 0)})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 400 || apiErr.Message != "invalid symbol" {
		t.Errorf("err = %v", err)
	}
}

func TestNullDecimal(t *testing.T) {
	for in, want := range map[string]string{`""`: "", `null`: "", `"1.50"`: "1.5", `2`: "2"} {
		var n NullDecimal
		if err := n.UnmarshalJSON([]byte(in)); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := map[bool]string{true: n.Decimal.String(), false: ""}[n.Valid]; got != want {
			t.Errorf("%s -> %q, want %q", in, got, want)
		}
	}
	var n NullDecimal
	if err := n.UnmarshalJSON([]byte(`"abc"`)); err == nil {
		t.Error(`"abc" accepted`)
	}
}
