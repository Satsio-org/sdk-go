package satsio

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"
)

type call struct{ method, uri, body string }

// signedRoute checks every request's signature, records it, and replies with
// routes[METHOD + " " + request URI].
func signedRoute(t *testing.T, routes map[string]string, calls *[]call) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !verify(r, body) {
			t.Errorf("bad signature on %s %s", r.Method, r.RequestURI)
		}
		if calls != nil {
			*calls = append(*calls, call{r.Method, r.RequestURI, string(body)})
		}
		reply, ok := routes[r.Method+" "+r.RequestURI]
		if !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(reply))
	}
}

// Bodies copy what the backend handlers and mappers write.
func TestAccount(t *testing.T) {
	const p = "/api/v1/ext"
	c := newTestClient(t, signedRoute(t, map[string]string{
		"GET " + p + "/account/balances": `{"data":[{"asset_id":"0190-uuid","asset":"BTC","balance_precision":8,
			"funding_wallet":{"balance":"1.5"},"spot_wallet":{"available":"0.4","frozen":"0.1","total":"0.5"}}]}`,
		"GET " + p + "/account/balances/BTC":         `{"asset_id":"0190-uuid","asset":"BTC","balance_precision":8,"funding_wallet":{"balance":"0"},"spot_wallet":{"available":"2","frozen":"0","total":"2"}}`,
		"GET " + p + "/account/fees?symbol=BTC_USDT": `[{"symbol":"BTC_USDT","maker_fee":"-0.0001","taker_fee":"0.00099"}]`,
		"GET " + p + "/account/fees":                 `[]`,
		"GET " + p + "/account/rate-limit":           `[{"name":"requests","limit":1200,"window_seconds":60,"used":3}]`,
	}, nil))
	ctx := context.Background()

	bs, err := c.Balances(ctx)
	if err != nil || len(bs) != 1 || bs[0].Asset != "BTC" || !bs[0].Funding.Balance.Equal(dec("1.5")) || !bs[0].Spot.Frozen.Equal(dec("0.1")) || bs[0].BalancePrecision != 8 {
		t.Errorf("Balances = %+v, %v", bs, err)
	}
	b, err := c.Balance(ctx, "BTC")
	if err != nil || b.Asset != "BTC" || !b.Spot.Available.Equal(dec("2")) {
		t.Errorf("Balance = %+v, %v", b, err)
	}
	fees, err := c.Fees(ctx, "BTC_USDT")
	if err != nil || len(fees) != 1 || !fees[0].MakerFee.Equal(dec("-0.0001")) || !fees[0].TakerFee.Equal(dec("0.00099")) {
		t.Errorf("Fees = %+v, %v", fees, err)
	}
	if _, err := c.Fees(ctx, ""); err != nil {
		t.Errorf("Fees(all) err = %v", err)
	}
	rl, err := c.RateLimits(ctx)
	if err != nil || len(rl) != 1 || rl[0] != (RateLimit{"requests", 1200, 60, 3}) {
		t.Errorf("RateLimits = %+v, %v", rl, err)
	}
}

func TestPlaceOrderBody(t *testing.T) {
	const p = "/api/v1/ext"
	var calls []call
	reply := `{"order_id":77,"type":"LIMIT","status":"NEW","symbol":"BTC_USDT","side":"BUY","amount":"0.1",
		"filled_amount":"0","price":"100","quote_amount":"10","filled_quote_amount":"0","post_only":true,"created_at":"2026-11-16T10:00:00Z"}`
	c := newTestClient(t, signedRoute(t, map[string]string{"POST " + p + "/orders": reply}, &calls))
	ctx := context.Background()

	o, err := c.PlaceOrder(ctx, PlaceOrderRequest{Symbol: "BTC_USDT", Side: Buy, Type: LimitOrder,
		Amount: dec("0.10"), Price: dec("100.0"), PostOnly: true})
	if err != nil || o.OrderID != 77 || o.Status != StatusNew || !o.Price.Decimal.Equal(dec("100")) || !o.QuoteAmount.Decimal.Equal(dec("10")) || !o.PostOnly || o.CreatedAt.IsZero() {
		t.Errorf("PlaceOrder = %+v, %v", o, err)
	}
	if _, err := c.PlaceOrder(ctx, PlaceOrderRequest{Symbol: "BTC_USDT", Side: Sell, Type: MarketOrder, Amount: dec("5"), ByTotal: true}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`{"symbol":"BTC_USDT","side":"BUY","type":"LIMIT","amount":"0.1","price":"100","post_only":true}`,
		`{"symbol":"BTC_USDT","side":"SELL","type":"MARKET","amount":"5","by_total":true}`, // no price
	}
	for i, w := range want {
		if calls[i].body != w {
			t.Errorf("body %d = %s, want %s", i, calls[i].body, w)
		}
	}
}

func TestOrderCalls(t *testing.T) {
	const p = "/api/v1/ext"
	order := `{"order_id":9,"symbol":"BTC_USDT","side":"sell","type":"MARKET","status":"FILLED","price":null,
		"amount":"1","filled_amount":"1","quote_amount":null,"filled_quote_amount":"100","post_only":false,"created_at":"2026-11-16T10:00:00Z"}`
	page := func(items string, page int) string {
		return `{"data":[` + items + `],"pagination":{"total_count":41,"page":` + strconv.Itoa(page) + `,"limit":20,"total_pages":3}}`
	}
	c := newTestClient(t, signedRoute(t, map[string]string{
		"DELETE " + p + "/orders/9?symbol=BTC_USDT":                          `{"order_id":9,"symbol":"BTC_USDT","side":"BUY","type":"LIMIT","status":"CANCELED","price":"1","amount":"1","filled_amount":"0","quote_amount":"1","filled_quote_amount":"0","post_only":false,"created_at":"2026-11-16T10:00:00Z"}`,
		"DELETE " + p + "/orders/open?symbol=BTC_USDT":                       `{"orders_cancelled":3}`,
		"DELETE " + p + "/orders/all":                                        `{"orders_cancelled":5}`,
		"GET " + p + "/orders/9?symbol=BTC_USDT":                             order,
		"GET " + p + "/orders/open?limit=20&page=2&side=BUY&symbol=BTC_USDT": page(order, 2),
		"GET " + p + "/orders/history?from=2026-11-04T00%3A00%3A00Z&page=2&status=FILLED&to=2026-11-05T00%3A00%3A00Z&type=MARKET": page(order, 2),
		"GET " + p + "/orders/history?status=closed":                              page(order, 1),
		"GET " + p + "/orders/history":                                            page("", 1),
		"GET " + p + "/trades/my?from=2026-11-16T00%3A00%3A00Z&order_id=9&page=3": page(`{"trade_id":1,"order_id":9,"symbol":"BTC_USDT","side":"BUY","price":"100","amount":"1","quote_amount":"100","fee":"0.1","quote_amount_after_fee":"100.1","created_at":"2026-11-16T10:00:00Z"}`, 3),
	}, nil))
	ctx := context.Background()

	o, err := c.CancelOrder(ctx, "BTC_USDT", 9)
	if err != nil || o.Status != StatusCanceled || o.CreatedAt.IsZero() {
		t.Errorf("CancelOrder = %+v, %v", o, err)
	}
	if n, err := c.CancelOpenOrders(ctx, "BTC_USDT"); n != 3 || err != nil {
		t.Errorf("CancelOpenOrders = %d, %v", n, err)
	}
	if n, err := c.CancelAllOrders(ctx); n != 5 || err != nil {
		t.Errorf("CancelAllOrders = %d, %v", n, err)
	}
	o, err = c.Order(ctx, "BTC_USDT", 9)
	if err != nil || o.Side != Sell || o.Price.Valid || o.Type != MarketOrder || o.QuoteAmount.Valid || !o.FilledQuoteAmount.Equal(dec("100")) {
		t.Errorf("Order = %+v, %v", o, err)
	}

	op, err := c.OpenOrders(ctx, OrderFilter{Symbol: "BTC_USDT", Side: Buy, Page: 2, Limit: 20})
	if err != nil || len(op.Items) != 1 || op.Page != 2 || op.TotalCount != 41 || op.TotalPages != 3 {
		t.Errorf("OpenOrders = %+v, %v", op, err)
	}
	from := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
	hp, err := c.OrderHistory(ctx, OrderFilter{Type: MarketOrder, Status: StatusFilled, From: from, To: from.Add(24 * time.Hour), Page: 2})
	if err != nil || len(hp.Items) != 1 || hp.Page != 2 {
		t.Errorf("OrderHistory = %+v, %v", hp, err)
	}
	if hp, err = c.OrderHistory(ctx, OrderFilter{Status: FilterClosed}); err != nil || len(hp.Items) != 1 {
		t.Errorf("OrderHistory closed = %+v, %v", hp, err)
	}
	if hp, err = c.OrderHistory(ctx, OrderFilter{Page: 1}); err != nil || len(hp.Items) != 0 {
		t.Errorf("OrderHistory page 1 = %+v, %v", hp, err)
	}
	tp, err := c.MyTrades(ctx, TradeFilter{OrderID: 9, From: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC), Page: 3})
	if err != nil || len(tp.Items) != 1 || !tp.Items[0].Amount.Equal(dec("1")) ||
		!tp.Items[0].QuoteAmount.Equal(dec("100")) || !tp.Items[0].QuoteAmountAfterFee.Equal(dec("100.1")) || tp.Page != 3 {
		t.Errorf("MyTrades = %+v, %v", tp, err)
	}
}

func TestOrderCallsCheckInputs(t *testing.T) {
	c := newTestClient(t, signedRoute(t, nil, nil)) // any request fails the test
	ctx := context.Background()
	checks := []struct {
		name string
		err  error
		want error
	}{
		{"PlaceOrder no symbol", second(c.PlaceOrder(ctx, PlaceOrderRequest{})), errNoSymbol},
		{"CancelOrder no symbol", second(c.CancelOrder(ctx, "", 1)), errNoSymbol},
		{"CancelOrder no id", second(c.CancelOrder(ctx, "BTC_USDT", 0)), errNoOrderID},
		{"CancelOpenOrders no symbol", second(c.CancelOpenOrders(ctx, "")), errNoSymbol},
		{"Order no id", second(c.Order(ctx, "BTC_USDT", 0)), errNoOrderID},
	}
	for _, ch := range checks {
		if !errors.Is(ch.err, ch.want) {
			t.Errorf("%s: err = %v, want %v", ch.name, ch.err, ch.want)
		}
	}
}

func second[T any](_ T, err error) error { return err }
