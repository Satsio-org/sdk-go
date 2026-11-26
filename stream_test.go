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

// Events copy what backend services/engine/handlers.go publishes, framed the
// way delivery/sse/manager.go writes them.
func TestStreamOrders(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !verify(r, nil) || r.RequestURI != "/api/v1/ext/stream/orders?symbol=BTC_USDT" {
			t.Errorf("bad stream request %s", r.RequestURI)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": connected\n\n"+
			`data: {"type":"order_update","order":{"order_id":7,"symbol":"BTC_USDT","side":"BUY","status":"NEW",`+
			`"amount":"1","filled_amount":"0","price":"100","total":"0","type":"LIMIT"}}`+"\n\n"+
			": keepalive\n\n"+
			`data: {"type":"something_new","other":{}}`+"\n\n"+ // unknown events are skipped
			`data: {"type":"order_update","order":{"order_id":7,"symbol":"BTC_USDT","side":"BUY","status":"FILLED",`+
			`"amount":"1","filled_amount":"1","price":"100","total":"100"}}`+"\n\n")
	})
	s, err := c.StreamOrders(context.Background(), "BTC_USDT")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var got []Order
	for s.Next() {
		got = append(got, s.Event())
	}
	if err := s.Err(); err != nil {
		t.Fatalf("Err = %v, want nil when the server ends the stream", err)
	}
	if len(got) != 2 || got[0].Status != StatusNew || got[0].Type != LimitOrder ||
		got[1].Status != StatusFilled || !got[1].Total.Decimal.Equal(dec("100")) || got[1].Type != "" {
		t.Errorf("events = %+v", got)
	}
}

func TestStreamBalancesAndClose(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, ": connected\n\n"+
			`data: {"type":"balance_update","balance":{"asset":"USDT","available":"90","frozen":"10","total":"100"}}`+"\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done() // stay open like a real stream
	})
	s, err := c.StreamBalances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !s.Next() || s.Event().Asset != "USDT" || !s.Event().Frozen.Equal(dec("10")) {
		t.Fatalf("first event = %+v, err %v", s.Event(), s.Err())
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
	if !errors.As(err, &e) || e.Code != CodeStreamSymbolInvalid {
		t.Errorf("err = %v", err)
	}
	if _, err := c.StreamOrders(context.Background(), ""); !errors.Is(err, errNoSymbol) {
		t.Errorf("empty symbol err = %v", err)
	}
}

// Messages copy backend delivery/sse/routes.go: the snapshot on connect, then
// whole books (limited and sorted) as the engine publishes them.
func TestStreamDepth(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/api/v1/ext/stream/depth?limit=5&symbol=BTC_USDT" {
			t.Errorf("request %s", r.RequestURI)
		}
		if r.Header.Get("X-SIGNATURE") != "" {
			t.Error("public stream was signed")
		}
		_, _ = io.WriteString(w, ": connected\n\n"+
			`data: {"symbol":"BTC_USDT","asks":[{"price":"101","amount":"1"}],"bids":[{"price":"99","amount":"2"}]}`+"\n\n"+
			": keepalive\n\n"+
			`data: {"symbol":"BTC_USDT","asks":[],"bids":[{"price":"99.5","amount":"0.5"},{"price":"99","amount":"2"}]}`+"\n\n")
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
	if len(books) != 2 || books[0].Symbol != "BTC_USDT" || !books[0].Asks[0].Price.Equal(dec("101")) ||
		len(books[1].Asks) != 0 || !books[1].Bids[0].Price.Equal(dec("99.5")) {
		t.Errorf("books = %+v", books)
	}
}

func TestStreamDepthNeedsNoKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `data: {"symbol":"X_Y","asks":[],"bids":[]}`+"\n\n")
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
