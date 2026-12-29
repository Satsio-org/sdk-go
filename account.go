package satsio

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/shopspring/decimal"
)

// SpotWallet is one asset's balance in the spot wallet (trading).
type SpotWallet struct {
	Available decimal.Decimal `json:"available"`
	Frozen    decimal.Decimal `json:"frozen"` // locked in open orders
	Total     decimal.Decimal `json:"total"`
}

// Balance is one asset's balance in the funding wallet (deposits and
// withdrawals) and the spot wallet (trading).
type Balance struct {
	Asset            string `json:"asset"`    // ticker, e.g. BTC
	AssetID          string `json:"asset_id"` // UUID; no request takes it, they use the ticker
	BalancePrecision int    `json:"balance_precision"`
	Funding          struct {
		Balance decimal.Decimal `json:"balance"`
	} `json:"funding_wallet"`
	Spot SpotWallet `json:"spot_wallet"`
}

// FeeRate is the caller's fee rate in one market. Rates are fractions:
// 0.00099 means 0.099%. A negative rate is a rebate.
type FeeRate struct {
	Symbol   string          `json:"symbol"`
	MakerFee decimal.Decimal `json:"maker_fee"`
	TakerFee decimal.Decimal `json:"taker_fee"`
}

// RateLimit is the key's use of one of its limits in the current window.
type RateLimit struct {
	Name          string `json:"name"` // "requests", "orders" or "history"
	Limit         int    `json:"limit"`
	WindowSeconds int    `json:"window_seconds"`
	Used          int    `json:"used"`
}

// Balances returns every asset the account holds in either wallet.
func (c *Client) Balances(ctx context.Context) ([]Balance, error) {
	var out struct {
		Data []Balance `json:"data"`
	}
	err := c.do(ctx, http.MethodGet, "/account/balances", nil, nil, true, &out)
	return out.Data, err
}

// Balance returns one asset's balance, e.g. "BTC". An unknown asset gives a
// 404 APIError; Balances lists every asset the account holds.
func (c *Client) Balance(ctx context.Context, asset string) (Balance, error) {
	var out Balance
	if asset == "" {
		return out, errors.New("satsio: asset is required, e.g. BTC")
	}
	return out, c.do(ctx, http.MethodGet, "/account/balances/"+url.PathEscape(asset), nil, nil, true, &out)
}

// Fees returns the caller's fee rates for symbol, or for every market when
// symbol is "".
func (c *Client) Fees(ctx context.Context, symbol string) ([]FeeRate, error) {
	var q url.Values
	if symbol != "" {
		q = url.Values{"symbol": {symbol}}
	}
	var out []FeeRate
	return out, c.do(ctx, http.MethodGet, "/account/fees", q, nil, true, &out)
}

// RateLimits returns the key's current use of each of its rate limits.
func (c *Client) RateLimits(ctx context.Context) ([]RateLimit, error) {
	var out []RateLimit
	return out, c.do(ctx, http.MethodGet, "/account/rate-limit", nil, nil, true, &out)
}
