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

// errNoSymbol is returned before sending when a call needs a market symbol.
var errNoSymbol = errors.New("satsio: symbol is required, e.g. BTC_USDT")

// Market is a trading pair and its order rules.
type Market struct {
	Symbol          string          `json:"symbol"` // e.g. BTC_USDT
	Base            string          `json:"base"`
	Quote           string          `json:"quote"`
	AmountPrecision int             `json:"amount_precision"`
	PricePrecision  int             `json:"price_precision"`
	FeePrecision    int             `json:"fee_precision"`
	MinAmount       decimal.Decimal `json:"min_amount"`
	MinTotal        decimal.Decimal `json:"min_total"`         // smallest price × amount allowed
	MaxAmount       decimal.Decimal `json:"max_amount"`        // limit orders; 0 means no limit
	MaxMarketAmount decimal.Decimal `json:"max_market_amount"` // market orders; 0 means no limit
	// IsActive false means new orders are refused; open ones can still be cancelled.
	IsActive       bool        `json:"is_active"`
	LastPrice      NullDecimal `json:"last_price"`
	Change24h      NullDecimal `json:"change_24h"` // percent: 5.00 means +5%
	BaseVolume24h  NullDecimal `json:"base_volume_24h"`
	QuoteVolume24h NullDecimal `json:"quote_volume_24h"`
}

// Ticker is a market's 24-hour (and 7-day) statistics. Price and volume
// fields are not Valid until the market has traded.
type Ticker struct {
	Symbol         string      `json:"symbol"`
	Base           string      `json:"base"`
	Quote          string      `json:"quote"`
	LastPrice      NullDecimal `json:"last_price"`
	LastAmount     NullDecimal `json:"last_amount"`
	LastSide       Side        `json:"last_side"`  // taker side of the last trade; "" if none
	Change24h      NullDecimal `json:"change_24h"` // percent
	High24h        NullDecimal `json:"high_24h"`
	Low24h         NullDecimal `json:"low_24h"`
	BaseVolume24h  NullDecimal `json:"base_volume_24h"`
	QuoteVolume24h NullDecimal `json:"quote_volume_24h"`
	Change7d       NullDecimal `json:"change_7d"` // percent
	BaseVolume7d   NullDecimal `json:"base_volume_7d"`
	BidCount       int         `json:"bid_count"`
	AskCount       int         `json:"ask_count"`
}

// PriceLevel is one price in the order book and the total amount at it.
type PriceLevel struct {
	Price  decimal.Decimal `json:"price"`
	Amount decimal.Decimal `json:"amount"`
}

// OrderBook is a depth snapshot. Asks are lowest first, bids highest first.
type OrderBook struct {
	Symbol   string       `json:"symbol"`
	Sequence int64        `json:"sequence"`
	Asks     []PriceLevel `json:"asks"`
	Bids     []PriceLevel `json:"bids"`
}

// PublicTrade is a trade in a market.
type PublicTrade struct {
	TradeID     int64           `json:"trade_id"`
	Price       decimal.Decimal `json:"price"`
	Amount      decimal.Decimal `json:"amount"`
	QuoteAmount decimal.Decimal `json:"quote_amount"`
	Symbol      string          `json:"symbol"`
	Side        Side            `json:"side"`      // taker side
	Timestamp   int64           `json:"timestamp"` // Unix microseconds
}

// Time returns Timestamp as a time.Time.
func (t PublicTrade) Time() time.Time { return time.UnixMicro(t.Timestamp) }

// KlinesParams selects candles.
type KlinesParams struct {
	Symbol string
	// Resolution: minutes "1", "5", "15", "30", "60", "240", "720", or
	// "1D" (or "D"), "1W". "1M" is accepted but returns no candles. Anything
	// else is refused with CodeInvalidRequest.
	Resolution string
	From, To   time.Time // From must be before To; second precision
	Limit      int       // optional: keep only the last Limit candles of the window
}

// Kline is one candle. Time is when it opens.
type Kline struct {
	Time                           time.Time
	Open, High, Low, Close, Volume decimal.Decimal
}

// ServerTime returns the server clock (GET /time).
func (c *Client) ServerTime(ctx context.Context) (time.Time, error) {
	var out struct {
		ServerTime int64 `json:"server_time"` // Unix milliseconds
	}
	if err := c.do(ctx, http.MethodGet, "/time", nil, nil, false, &out); err != nil {
		return time.Time{}, err
	}
	return time.UnixMilli(out.ServerTime), nil
}

// Markets lists all trading pairs, including disabled ones (IsActive false).
func (c *Client) Markets(ctx context.Context) ([]Market, error) {
	var out struct {
		Data []Market `json:"data"`
	}
	err := c.do(ctx, http.MethodGet, "/markets", nil, nil, false, &out)
	return out.Data, err
}

// Market returns one trading pair. Unlike in Markets, its price and volume
// fields are never Valid; use Ticker for those. An unknown symbol gives an
// APIError with CodeMarketNotFound.
func (c *Client) Market(ctx context.Context, symbol string) (Market, error) {
	var out Market
	if symbol == "" {
		return out, errNoSymbol
	}
	return out, c.do(ctx, http.MethodGet, "/markets/"+url.PathEscape(symbol), nil, nil, false, &out)
}

// Ticker returns one market's ticker.
func (c *Client) Ticker(ctx context.Context, symbol string) (Ticker, error) {
	var out Ticker
	if symbol == "" {
		return out, errNoSymbol
	}
	return out, c.do(ctx, http.MethodGet, "/ticker", url.Values{"symbol": {symbol}}, nil, false, &out)
}

// Tickers returns the ticker of every listed market, sorted by symbol.
func (c *Client) Tickers(ctx context.Context) ([]Ticker, error) {
	var out struct {
		Data []Ticker `json:"data"`
	}
	err := c.do(ctx, http.MethodGet, "/ticker", nil, nil, false, &out)
	return out.Data, err
}

// Depth returns an order book snapshot with up to limit levels per side
// (1 to 500). limit 0 uses the server default, 50.
func (c *Client) Depth(ctx context.Context, symbol string, limit int) (OrderBook, error) {
	var out OrderBook
	if symbol == "" {
		return out, errNoSymbol
	}
	q := url.Values{"symbol": {symbol}}
	if limit != 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	return out, c.do(ctx, http.MethodGet, "/depth", q, nil, false, &out)
}

// RecentTrades returns the latest trades in a market.
func (c *Client) RecentTrades(ctx context.Context, symbol string) ([]PublicTrade, error) {
	var out struct {
		Data []PublicTrade `json:"data"`
	}
	if symbol == "" {
		return nil, errNoSymbol
	}
	err := c.do(ctx, http.MethodGet, "/trades/recent/"+url.PathEscape(symbol), nil, nil, false, &out)
	return out.Data, err
}

// Klines returns candles, oldest first. No candles in the range gives an
// empty slice, not an error.
func (c *Client) Klines(ctx context.Context, p KlinesParams) ([]Kline, error) {
	if p.Symbol == "" {
		return nil, errNoSymbol
	}
	q := url.Values{
		"symbol":     {p.Symbol},
		"resolution": {p.Resolution},
		"from":       {strconv.FormatInt(p.From.Unix(), 10)},
		"to":         {strconv.FormatInt(p.To.Unix(), 10)},
	}
	if p.Limit > 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	var out struct {
		Data []struct {
			Time   int64           `json:"time"` // Unix seconds
			Open   decimal.Decimal `json:"open"`
			High   decimal.Decimal `json:"high"`
			Low    decimal.Decimal `json:"low"`
			Close  decimal.Decimal `json:"close"`
			Volume decimal.Decimal `json:"volume"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/klines", q, nil, false, &out); err != nil {
		return nil, err
	}
	klines := make([]Kline, len(out.Data))
	for i, k := range out.Data {
		klines[i] = Kline{time.Unix(k.Time, 0), k.Open, k.High, k.Low, k.Close, k.Volume}
	}
	return klines, nil
}
