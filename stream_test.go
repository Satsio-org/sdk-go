package satsio

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// openOrder is the wire form of an order in the given state.
func openOrder(id, status, filled, filledQuote string) string {
	return `{"order_id":` + id + `,"symbol":"BTC_USDT","side":"BUY","type":"LIMIT","status":"` + status +
		`","price":"100","amount":"1","filled_amount":"` + filled + `","quote_amount":"100","filled_quote_amount":"` +
		filledQuote + `","post_only":false,"created_at":"2026-11-16T10:00:00Z"}`
}

func TestStreamOrders(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !verify(r, nil) || r.RequestURI != "/api/v1/ext/stream/orders?symbol=BTC_USDT" {
			t.Errorf("bad stream request %s", r.RequestURI)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": connected\n\n"+
			"event: snapshot\ndata: {\"data\":["+openOrder("7", "NEW", "0", "0")+","+openOrder("8", "NEW", "0", "0")+"]}\n\n"+
			": keepalive\n\n"+
			"event: something_new\ndata: {\"other\":{}}\n\n"+ // unknown events are skipped
			"event: update\ndata: "+openOrder("7", "FILLED", "1", "99.5")+"\n\n"+
			"event: update\ndata: {\"order_id\":8") // cut off mid-event: dropped
	})
	s, err := c.StreamOrders(context.Background(), "BTC_USDT")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var got []StreamEvent[Order]
	for s.Next() {
		got = append(got, s.Event())
	}
	if err := s.Err(); err != nil {
		t.Fatalf("Err = %v, want nil when the server ends the stream", err)
	}
	if len(got) != 2 {
		t.Fatalf("events = %+v", got)
	}
	if snap := got[0]; !snap.Snapshot || len(snap.Items) != 2 || snap.Items[1].OrderID != 8 || snap.Items[0].Status != StatusNew {
		t.Errorf("snapshot = %+v", snap)
	}
	if up := got[1]; up.Snapshot || len(up.Items) != 1 || up.Items[0].OrderID != 7 || up.Items[0].Status != StatusFilled ||
		!up.Items[0].FilledQuoteAmount.Equal(dec("99.5")) {
		t.Errorf("update = %+v", up)
	}
}

// Without a symbol the stream covers every market. An empty snapshot is still
// an event: it says there are no open orders. A big one is a single long line.
func TestStreamOrdersEveryMarket(t *testing.T) {
	const n = 10000 // about 2.5 MB
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !verify(r, nil) || r.RequestURI != "/api/v1/ext/stream/orders" {
			t.Errorf("bad stream request %s", r.RequestURI)
		}
		many := strings.Repeat(openOrder("7", "NEW", "0", "0")+",", n-1) + openOrder("7", "NEW", "0", "0")
		_, _ = io.WriteString(w, "event: snapshot\ndata: {\"data\":[]}\n\n"+
			"event: snapshot\ndata: {\"data\":["+many+"]}\n\n")
	})
	s, err := c.StreamOrders(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, want := range []int{0, n} {
		if !s.Next() || !s.Event().Snapshot || len(s.Event().Items) != want {
			t.Fatalf("got %d items, want a snapshot of %d; err %v", len(s.Event().Items), want, s.Err())
		}
	}
}

func TestStreamBadEvent(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "event: update\ndata: {oops\n\n")
	})
	s, err := c.StreamOrders(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Next() || s.Err() == nil {
		t.Errorf("Next accepted bad JSON: %+v, err %v", s.Event(), s.Err())
	}
}

func TestStreamBalancesAndClose(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, ": connected\n\n"+
			`event: snapshot
data: {"data":[{"asset":"BTC","spot_wallet":{"available":"1","frozen":"0","total":"1"}},{"asset":"USDT","spot_wallet":{"available":"100","frozen":"0","total":"100"}}]}

event: update
data: {"asset":"USDT","spot_wallet":{"available":"90","frozen":"10","total":"100"}}

`)
		w.(http.Flusher).Flush()
		<-r.Context().Done() // stay open like a real stream
	})
	s, err := c.StreamBalances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !s.Next() || !s.Event().Snapshot || len(s.Event().Items) != 2 || !s.Event().Items[1].Spot.Available.Equal(dec("100")) {
		t.Fatalf("snapshot = %+v, err %v", s.Event(), s.Err())
	}
	if !s.Next() || s.Event().Snapshot || len(s.Event().Items) != 1 || s.Event().Items[0].Asset != "USDT" ||
		!s.Event().Items[0].Spot.Frozen.Equal(dec("10")) {
		t.Fatalf("update = %+v, err %v", s.Event(), s.Err())
	}
	// Close from another goroutine unblocks Next, and is not an error.
	time.AfterFunc(20*time.Millisecond, func() { _ = s.Close() })
	if s.Next() {
		t.Fatal("Next returned an event after Close")
	}
	if err := s.Err(); err != nil {
		t.Errorf("Err after Close = %v, want nil", err)
	}
}

func TestStreamContextCancel(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, ": connected\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	s, err := c.StreamBalances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	time.AfterFunc(20*time.Millisecond, cancel)
	if s.Next() {
		t.Fatal("Next returned an event")
	}
	if err := s.Err(); !errors.Is(err, context.Canceled) {
		t.Errorf("Err = %v, want context.Canceled", err)
	}
}

func TestStreamOpenErrors(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error_code":1505,"message":"unknown market"}`)
	})
	_, err := c.StreamOrders(context.Background(), "NOPE_USDT")
	var e *APIError
	if !errors.As(err, &e) || e.Code != CodeInvalidRequest {
		t.Errorf("err = %v", err)
	}
}

// Every depth message is a snapshot with the body of GET /depth.
func TestStreamDepth(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/api/v1/ext/stream/depth?limit=5&symbol=BTC_USDT" {
			t.Errorf("request %s", r.RequestURI)
		}
		if r.Header.Get("X-SIGNATURE") != "" {
			t.Error("public stream was signed")
		}
		_, _ = io.WriteString(w, ": connected\n\n"+
			"event: snapshot\n"+`data: {"symbol":"BTC_USDT","sequence":41,"asks":[{"price":"101","amount":"1"}],"bids":[{"price":"99","amount":"2"}]}`+"\n\n"+
			": keepalive\n\n"+
			"event: snapshot\n"+`data: {"symbol":"BTC_USDT","sequence":42,"asks":[],"bids":[{"price":"99.5","amount":"0.5"},{"price":"99","amount":"2"}]}`+"\n\n")
	})
	s, err := c.StreamDepth(context.Background(), "BTC_USDT", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var books []OrderBook
	for s.Next() {
		books = append(books, s.Event())
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	if len(books) != 2 || books[0].Sequence != 41 || books[1].Sequence != 42 || books[0].Symbol != "BTC_USDT" || !books[0].Asks[0].Price.Equal(dec("101")) ||
		len(books[1].Asks) != 0 || !books[1].Bids[0].Price.Equal(dec("99.5")) {
		t.Errorf("books = %+v", books)
	}
}

func TestStreamDepthNeedsNoKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "event: snapshot\n"+`data: {"symbol":"X_Y","asks":[],"bids":[]}`+"\n\n")
	}))
	defer srv.Close()
	c, err := New(srv.URL + "/api/v1") // no WithAPIKey
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.StreamDepth(context.Background(), "X_Y", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !s.Next() || s.Event().Symbol != "X_Y" {
		t.Errorf("event %+v, err %v", s.Event(), s.Err())
	}
	if _, err := c.StreamDepth(context.Background(), "", 0); !errors.Is(err, errNoSymbol) {
		t.Errorf("empty symbol err = %v", err)
	}
}

func TestStreamHTMLReply(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>Sign in</html>")
	})
	if _, err := c.StreamDepth(context.Background(), "BTC_USDT", 0); err == nil || !strings.Contains(err.Error(), "got an HTML page") {
		t.Errorf("err = %v", err)
	}
}
