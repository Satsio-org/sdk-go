package satsio

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
)

// SpotBalance is one asset's spot balance, as StreamBalances sends it.
type SpotBalance struct {
	Asset string     `json:"asset"` // ticker, e.g. BTC
	Spot  SpotWallet `json:"spot_wallet"`
}

// StreamEvent is one event of StreamOrders or StreamBalances.
type StreamEvent[T any] struct {
	// Snapshot true means Items is the whole current state, possibly empty:
	// drop everything you have and keep Items instead. False means Items is
	// one changed item: replace your copy of it. A snapshot may already hold
	// a change that then comes again as an update.
	Snapshot bool
	Items    []T
}

// maxStreamLine bounds one line of a stream. A snapshot is a single line with
// every open order or asset.
const maxStreamLine = 16 << 20

// Stream reads live events (Server-Sent Events). Use it like bufio.Scanner:
//
//	for s.Next() { ev := s.Event() }
//	if err := s.Err(); err != nil { ... }
//
// Next returns false when the stream ends. Err is nil if the server ended it,
// which it does when the client falls behind, within 30 s of the key being
// deleted or losing the read permission, and on restarts. Reconnect: the new
// stream starts with a snapshot that replaces the old state, so there is no
// need to read the REST API again.
//
// Too many open streams give a 429 APIError with CodeTooManyRequests. The
// limits, per server, are 100 order book streams per IP address, and 20 order
// and balance streams per user over all keys.
//
// It is not safe to call Next from more than one goroutine.
type Stream[T any] struct {
	body   io.ReadCloser
	lines  *bufio.Scanner
	decode decodeFunc[T]
	ev     T
	err    error
	closed atomic.Bool
}

// decodeFunc decodes the data of an event with the given name. It returns
// false for an event to skip.
type decodeFunc[T any] func(event string, data []byte) (T, bool, error)

// StreamOrders streams the caller's orders in one market, or in every market
// when symbol is "". The first event is a snapshot of the open orders; then
// an update comes each time an order is placed, filled or closed. Keep the
// orders by OrderID: StatusFilled and StatusCanceled mean it is closed.
// FilledQuoteAmount is the quote amount filled so far.
func (c *Client) StreamOrders(ctx context.Context, symbol string) (*Stream[StreamEvent[Order]], error) {
	q := url.Values{}
	setIf(q, "symbol", symbol)
	return openStream(ctx, c, basePath+"/stream/orders", q, true, decodeEvent[Order])
}

// StreamBalances streams the caller's spot balances. The first event is a
// snapshot of every asset; then an update comes each time a balance changes:
// from trades and transfers, and from placing or closing an order, which
// moves funds between Available and Frozen.
func (c *Client) StreamBalances(ctx context.Context) (*Stream[StreamEvent[SpotBalance]], error) {
	return openStream(ctx, c, basePath+"/stream/balances", nil, true, decodeEvent[SpotBalance])
}

// StreamDepth streams a market's order book. It needs no API key. Every
// event is the whole top of the book, not a change: replace your copy with
// it. The first event is the book as it is when the stream opens; after
// that, at most one comes about every 100 ms while the book changes.
// Asks are lowest first, bids highest first. Compare Sequence only within one
// stream: it can be lower after a reconnect.
//
// limit is the levels per side: 5, 10, 20, 50, 100 or 500. 0 means 50.
func (c *Client) StreamDepth(ctx context.Context, symbol string, limit int) (*Stream[OrderBook], error) {
	if symbol == "" {
		return nil, errNoSymbol
	}
	q := url.Values{"symbol": {symbol}}
	if limit != 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	return openStream(ctx, c, basePath+"/stream/depth", q, false, decodeBook)
}

// decodeEvent decodes a snapshot, {"data": [T, ...]}, or an update, one T.
func decodeEvent[T any](event string, data []byte) (StreamEvent[T], bool, error) {
	switch event {
	case "snapshot":
		var out struct {
			Data []T `json:"data"`
		}
		err := json.Unmarshal(data, &out)
		return StreamEvent[T]{Snapshot: true, Items: out.Data}, true, err
	case "update":
		var item T
		err := json.Unmarshal(data, &item)
		return StreamEvent[T]{Items: []T{item}}, true, err
	}
	return StreamEvent[T]{}, false, nil
}

// decodeBook decodes a depth event. Each one is a snapshot of the book.
func decodeBook(event string, data []byte) (OrderBook, bool, error) {
	var book OrderBook
	if event != "snapshot" {
		return book, false, nil
	}
	err := json.Unmarshal(data, &book)
	return book, true, err
}

func openStream[T any](ctx context.Context, c *Client, path string, q url.Values, signed bool, decode decodeFunc[T]) (*Stream[T], error) {
	resp, err := c.send(ctx, http.MethodGet, path, q, nil, signed)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return nil, newAPIError(resp, body)
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		resp.Body.Close()
		return nil, htmlError(http.MethodGet, path, resp)
	}
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(make([]byte, 0, 64<<10), maxStreamLine)
	return &Stream[T]{body: resp.Body, lines: lines, decode: decode}, nil
}

// Next waits for the next event. It skips comments (": keepalive") and
// events of other types.
func (s *Stream[T]) Next() bool {
	var event, data string
	for s.err == nil && s.lines.Scan() {
		line := s.lines.Text()
		if line != "" {
			// Every event is an "event:" line and one "data:" line.
			name, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch name {
			case "event":
				event = value
			case "data":
				data = value
			}
			continue // a comment has an empty name
		}
		// A blank line ends the event.
		if data != "" {
			ev, ok, err := s.decode(event, []byte(data))
			if err != nil {
				s.err = fmt.Errorf("satsio: bad stream event: %w", err)
				return false
			}
			if ok {
				s.ev = ev
				return true
			}
		}
		event, data = "", ""
	}
	if err := s.lines.Err(); err != nil && s.err == nil && !s.closed.Load() {
		s.err = fmt.Errorf("satsio: stream: %w", err)
	}
	return false
}

// Event returns the event Next read.
func (s *Stream[T]) Event() T { return s.ev }

// Err returns why the stream stopped, or nil if the server ended it or
// Close was called.
func (s *Stream[T]) Err() error { return s.err }

// Close ends the stream. It is safe to call from another goroutine to
// unblock Next.
func (s *Stream[T]) Close() error {
	s.closed.Store(true)
	return s.body.Close()
}
