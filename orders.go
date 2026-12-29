package satsio

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/shopspring/decimal"
)

// OrderType is an order type.
type OrderType string

const (
	LimitOrder  OrderType = "LIMIT"
	MarketOrder OrderType = "MARKET"
)

// OrderStatus is an order's state.
type OrderStatus string

const (
	StatusNew             OrderStatus = "NEW"
	StatusPartiallyFilled OrderStatus = "PARTIALLY_FILLED"
	StatusFilled          OrderStatus = "FILLED"
	StatusCanceled        OrderStatus = "CANCELED"
)

// Groups of statuses, for OrderFilter.Status only. No order has these.
const (
	FilterOpen   OrderStatus = "open"   // StatusNew and StatusPartiallyFilled
	FilterClosed OrderStatus = "closed" // StatusFilled and StatusCanceled
)

var errNoOrderID = errors.New("satsio: order ID is required")

// PlaceOrderRequest is a new order. The server checks the market's rules
// (precision, minimum and maximum amount); see Market.
type PlaceOrderRequest struct {
	Symbol string
	Side   Side
	Type   OrderType // LimitOrder or MarketOrder
	// Amount is in the base asset, e.g. BTC; with ByTotal, in the quote asset.
	Amount decimal.Decimal
	Price  decimal.Decimal // required for LimitOrder, ignored for MarketOrder
	// PostOnly refuses the order if it would trade at once (maker only).
	PostOnly bool
	ByTotal  bool
}

// Order is one of the caller's orders. Every call and stream returns the same
// fields, all set. The NullDecimal ones are not Valid when they don't apply:
// a market order has no QuoteAmount, for example.
type Order struct {
	OrderID      uint64          `json:"order_id"`
	Symbol       string          `json:"symbol"`
	Side         Side            `json:"side"`
	Type         OrderType       `json:"type"`
	Status       OrderStatus     `json:"status"`
	Amount       NullDecimal     `json:"amount"`
	FilledAmount decimal.Decimal `json:"filled_amount"`
	Price        NullDecimal     `json:"price"`
	// QuoteAmount is Price × Amount for a limit order; not Valid for a market order.
	QuoteAmount NullDecimal `json:"quote_amount"`
	// FilledQuoteAmount is the quote amount filled so far, before fees.
	FilledQuoteAmount decimal.Decimal `json:"filled_quote_amount"`
	PostOnly          bool            `json:"post_only"`
	CreatedAt         time.Time       `json:"created_at"`
}

// Trade is one of the caller's fills.
type Trade struct {
	TradeID             int64           `json:"trade_id"`
	OrderID             uint64          `json:"order_id"`
	Symbol              string          `json:"symbol"`
	Side                Side            `json:"side"`
	Price               decimal.Decimal `json:"price"`
	Amount              decimal.Decimal `json:"amount"`
	QuoteAmount         decimal.Decimal `json:"quote_amount"`           // price × amount, before fee
	Fee                 decimal.Decimal `json:"fee"`                    // quote asset
	QuoteAmountAfterFee decimal.Decimal `json:"quote_amount_after_fee"` // buy: quote amount + fee; sell: quote amount − fee
	CreatedAt           time.Time       `json:"created_at"`
}

// Page is one page of a list.
type Page[T any] struct {
	Items      []T
	Page       int // 1-based
	Limit      int
	TotalCount int64
	TotalPages int64
}

// OrderFilter narrows OpenOrders and OrderHistory. Zero fields are not sent.
type OrderFilter struct {
	Symbol string
	Side   Side
	Type   OrderType
	// Status is one status, FilterOpen or FilterClosed. OpenOrders refuses
	// the closed ones.
	Status   OrderStatus
	From, To time.Time // second precision; either may be left out
	Page     int       // 1-based; 0 means 1
	Limit    int       // 1 to 100; 0 means 50
}

// TradeFilter narrows MyTrades. Zero fields are not sent.
type TradeFilter struct {
	Symbol   string
	Side     Side
	OrderID  uint64
	From, To time.Time // second precision; either may be left out
	Page     int       // 1-based; 0 means 1
	Limit    int       // 1 to 100; 0 means 50
}

// PlaceOrder places a limit or market order. It is not safe to resend after
// a timeout: the API has no client order ID yet, so check OpenOrders first.
func (c *Client) PlaceOrder(ctx context.Context, r PlaceOrderRequest) (Order, error) {
	var out Order
	if r.Symbol == "" {
		return out, errNoSymbol
	}
	body := struct {
		Symbol   string    `json:"symbol"`
		Side     Side      `json:"side"`
		Type     OrderType `json:"type"`
		Amount   string    `json:"amount"`
		Price    string    `json:"price,omitempty"`
		PostOnly bool      `json:"post_only,omitempty"`
		ByTotal  bool      `json:"by_total,omitempty"`
	}{r.Symbol, r.Side, r.Type, r.Amount.String(), "", r.PostOnly, r.ByTotal}
	if !r.Price.IsZero() {
		body.Price = r.Price.String()
	}
	return out, c.do(ctx, http.MethodPost, "/orders", nil, body, true, &out)
}

// CancelOrder cancels one order. The engine finds orders by market and ID,
// so symbol is required.
func (c *Client) CancelOrder(ctx context.Context, symbol string, orderID uint64) (Order, error) {
	var out Order
	if symbol == "" {
		return out, errNoSymbol
	}
	if orderID == 0 {
		return out, errNoOrderID
	}
	path := "/orders/" + strconv.FormatUint(orderID, 10)
	return out, c.do(ctx, http.MethodDelete, path, url.Values{"symbol": {symbol}}, nil, true, &out)
}

// CancelOpenOrders cancels all open orders in one market and returns how
// many were cancelled.
func (c *Client) CancelOpenOrders(ctx context.Context, symbol string) (int, error) {
	if symbol == "" {
		return 0, errNoSymbol
	}
	return c.cancelMany(ctx, "/orders/open", url.Values{"symbol": {symbol}})
}

// CancelAllOrders cancels all open orders in every market. If it fails part
// way, calling it again is safe.
func (c *Client) CancelAllOrders(ctx context.Context) (int, error) {
	return c.cancelMany(ctx, "/orders/all", nil)
}

func (c *Client) cancelMany(ctx context.Context, path string, q url.Values) (int, error) {
	var out struct {
		OrdersCancelled int `json:"orders_cancelled"`
	}
	err := c.do(ctx, http.MethodDelete, path, q, nil, true, &out)
	return out.OrdersCancelled, err
}

// Order returns one order by ID, open or closed. If the account has no such
// order, it gives an APIError with CodeOrderNotFound.
func (c *Client) Order(ctx context.Context, symbol string, orderID uint64) (Order, error) {
	var out Order
	if symbol == "" {
		return out, errNoSymbol
	}
	if orderID == 0 {
		return out, errNoOrderID
	}
	path := "/orders/" + strconv.FormatUint(orderID, 10)
	return out, c.do(ctx, http.MethodGet, path, url.Values{"symbol": {symbol}}, nil, true, &out)
}

// OpenOrders lists open orders.
func (c *Client) OpenOrders(ctx context.Context, f OrderFilter) (Page[Order], error) {
	return list[Order](ctx, c, "/orders/open", f.query())
}

// OrderHistory lists the caller's orders, open and closed, newest first. Set
// f.Status to narrow it, e.g. FilterClosed or StatusFilled.
func (c *Client) OrderHistory(ctx context.Context, f OrderFilter) (Page[Order], error) {
	return list[Order](ctx, c, "/orders/history", f.query())
}

// MyTrades lists the caller's fills.
func (c *Client) MyTrades(ctx context.Context, f TradeFilter) (Page[Trade], error) {
	q := url.Values{}
	setIf(q, "symbol", f.Symbol)
	setIf(q, "side", string(f.Side))
	if f.OrderID != 0 {
		q.Set("order_id", strconv.FormatUint(f.OrderID, 10))
	}
	setTimes(q, f.From, f.To)
	setPage(q, f.Page, f.Limit)
	return list[Trade](ctx, c, "/trades/my", q)
}

func (f OrderFilter) query() url.Values {
	q := url.Values{}
	setIf(q, "symbol", f.Symbol)
	setIf(q, "side", string(f.Side))
	setIf(q, "type", string(f.Type))
	setIf(q, "status", string(f.Status))
	setTimes(q, f.From, f.To)
	setPage(q, f.Page, f.Limit)
	return q
}

func setIf(q url.Values, k, v string) {
	if v != "" {
		q.Set(k, v)
	}
}

// setTimes sends from and to in RFC 3339, as every list route takes them.
func setTimes(q url.Values, from, to time.Time) {
	if !from.IsZero() {
		q.Set("from", from.UTC().Format(time.RFC3339))
	}
	if !to.IsZero() {
		q.Set("to", to.UTC().Format(time.RFC3339))
	}
}

// setPage sends the page and limit. Every list route counts pages from 1,
// and reads a missing page as 1.
func setPage(q url.Values, page, limit int) {
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
}

// list reads a {"data": [...], "pagination": {...}} reply. Every route
// reports a 1-based page.
func list[T any](ctx context.Context, c *Client, path string, q url.Values) (Page[T], error) {
	var out struct {
		Data       []T `json:"data"`
		Pagination struct {
			Page       int   `json:"page"`
			Limit      int   `json:"limit"`
			TotalCount int64 `json:"total_count"`
			TotalPages int64 `json:"total_pages"`
		} `json:"pagination"`
	}
	if err := c.do(ctx, http.MethodGet, path, q, nil, true, &out); err != nil {
		return Page[T]{}, err
	}
	p := out.Pagination
	return Page[T]{Items: out.Data, Page: p.Page, Limit: p.Limit, TotalCount: p.TotalCount, TotalPages: p.TotalPages}, nil
}
