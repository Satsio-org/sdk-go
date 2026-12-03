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

	"github.com/shopspring/decimal"
)

// BalanceUpdate is a change to one asset's spot balance.
type BalanceUpdate struct {
	Asset     string          `json:"asset"` // ticker, e.g. BTC
	Available decimal.Decimal `json:"available"`
	Frozen    decimal.Decimal `json:"frozen"`
	Total     decimal.Decimal `json:"total"`
}

// Stream reads live events (Server-Sent Events). Use it like bufio.Scanner:
//
//	for s.Next() { ev := s.Event() }
//	if err := s.Err(); err != nil { ... }
//
// Next returns false when the stream ends. Err is nil if the server ended it,
// which it does within 30 s of the key being deleted or changed, and on
// restarts: reconnect, and read the REST API for anything missed meanwhile.
// It is not safe to call Next from more than one goroutine.
type Stream[T any] struct {
	body   io.ReadCloser
	lines  *bufio.Scanner
	key    string // the event's payload field, e.g. "order"; "" if the whole message is the event
	ev     T
	err    error
	closed atomic.Bool
}

// StreamOrders streams updates to the caller's orders in one market: new,
// filled, partly filled and cancelled. Each event is an Order with
// CreatedAt and PostOnly unset; Type is unset if the server did not send it.
// In events, Total is the quote amount filled so far, not the order's value
// as in REST replies.
func (c *Client) StreamOrders(ctx context.Context, symbol string) (*Stream[Order], error) {
	if symbol == "" {
		return nil, errNoSymbol
	}
	return openStream[Order](ctx, c, basePath+"/stream/orders", url.Values{"symbol": {symbol}}, "order", true)
}

// StreamBalances streams changes to the caller's spot balances from trades,
// deposits and withdrawals. Placing or cancelling an order sends no event,
// though it moves funds between available and frozen: read Balances for that.
func (c *Client) StreamBalances(ctx context.Context) (*Stream[BalanceUpdate], error) {
	return openStream[BalanceUpdate](ctx, c, basePath+"/stream/balances", nil, "balance", true)
}

// StreamDepth streams a market's order book. It needs no API key. Every
// event is the whole top of the book, not a change: replace your copy with
// it. The first event is the book as it is when the stream opens; after
// that, at most one comes about every 100 ms while the book changes.
// Asks are lowest first, bids highest first; Sequence is not set.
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
	return openStream[OrderBook](ctx, c, basePath+"/stream/depth", q, "", false)
}

func openStream[T any](ctx context.Context, c *Client, path string, q url.Values, key string, signed bool) (*Stream[T], error) {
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
	lines.Buffer(make([]byte, 0, 64<<10), 1<<20)
	return &Stream[T]{body: resp.Body, lines: lines, key: key}, nil
}

// Next waits for the next event. It skips comments (": keepalive") and
// events of other types.
func (s *Stream[T]) Next() bool {
	for s.err == nil && s.lines.Scan() {
		data, ok := strings.CutPrefix(s.lines.Text(), "data: ")
		if !ok {
			continue // blank line between events, or a comment
		}
		raw := json.RawMessage(data)
		if s.key != "" {
			var env map[string]json.RawMessage
			if err := json.Unmarshal(raw, &env); err != nil {
				s.err = fmt.Errorf("satsio: bad stream event: %w", err)
				return false
			}
			if raw, ok = env[s.key]; !ok {
				continue
			}
		}
		var ev T
		if err := json.Unmarshal(raw, &ev); err != nil {
			s.err = fmt.Errorf("satsio: bad stream event: %w", err)
			return false
		}
		s.ev = ev
		return true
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
