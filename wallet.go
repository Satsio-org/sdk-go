package satsio

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/shopspring/decimal"
)

// DepositAddress is the caller's address for deposits on one network.
type DepositAddress struct {
	Address string `json:"address"`
	Network string `json:"network"`
}

// Deposit is one incoming transfer. Pointer fields are nil until known.
type Deposit struct {
	ID          string          `json:"id"`
	Asset       string          `json:"asset"`
	Network     string          `json:"network"`
	BlockNumber *int64          `json:"block_number"`
	FromAddress *string         `json:"from_address"`
	ToAddress   *string         `json:"to_address"`
	TxHash      *string         `json:"tx_hash"`
	Status      string          `json:"status"` // upper case
	Amount      decimal.Decimal `json:"amount"`
	CreatedAt   string          `json:"created_at"` // as the blockchain service sends it
	ExplorerURL *string         `json:"explorer_url"`
}

// Withdrawal is one outgoing transfer.
type Withdrawal struct {
	ID          string          `json:"id"` // the ID Withdraw returned
	Asset       string          `json:"asset"`
	Network     string          `json:"network"`
	ToAddress   string          `json:"to_address"`
	Amount      decimal.Decimal `json:"amount"`
	Fee         decimal.Decimal `json:"fee"`
	NetAmount   decimal.Decimal `json:"net_amount"` // what the address receives
	TxHash      *string         `json:"tx_hash"`
	Status      string          `json:"status"` // upper case
	Memo        *string         `json:"memo"`
	Error       *string         `json:"error"`
	CreatedAt   string          `json:"created_at"`
	ExplorerURL *string         `json:"explorer_url"`
}

// WalletFilter narrows DepositHistory and WithdrawHistory. Zero fields are
// not sent.
type WalletFilter struct {
	Asset    string
	Network  string // WithdrawHistory only
	Status   string
	From, To time.Time
	Page     int // 1-based; 0 means 1
	Limit    int // 1 to 100; 0 means 10
}

// WithdrawEstimateRequest asks for the fee of a withdrawal.
type WithdrawEstimateRequest struct {
	AssetID   string // the asset's UUID, as in Balance.AssetID
	Network   string
	Amount    decimal.Decimal
	ToAddress string // optional
}

// WithdrawEstimate is the fee the withdrawal would cost now.
type WithdrawEstimate struct {
	Asset     string          `json:"asset"`
	Network   string          `json:"network"`
	Amount    decimal.Decimal `json:"amount"`
	Fee       decimal.Decimal `json:"fee"`
	NetAmount decimal.Decimal `json:"net_amount"`
}

// WithdrawRequest sends funds out. It needs a key with the withdraw
// permission and an IP allowlist.
type WithdrawRequest struct {
	AssetID   string // the asset's UUID, as in Balance.AssetID
	Network   string
	ToAddress string
	Amount    decimal.Decimal
	// ExpectedFee is WithdrawEstimate.Fee. If the fee has changed since, the
	// server refuses with CodeWithdrawFeeChanged and the ID is used up:
	// estimate again and send with a new ClientWithdrawID.
	ExpectedFee decimal.Decimal
	Memo        string // for networks that need one
	// ClientWithdrawID is your own ID, 1 to 64 characters. The same ID within
	// 24 hours is refused (IsDuplicateWithdraw), so a resent request cannot
	// pay out twice. Reuse it only when retrying after no reply (a timeout);
	// any refusal from the server needs a new ID.
	ClientWithdrawID string
}

// WithdrawResult is the new withdrawal's ID and first status.
type WithdrawResult struct {
	ID     string `json:"trackId"` // Withdrawal.ID in WithdrawHistory
	Status string `json:"status"`
}

// DepositAddress returns the caller's deposit address on a network.
func (c *Client) DepositAddress(ctx context.Context, network string) (DepositAddress, error) {
	var out DepositAddress
	if network == "" {
		return out, errors.New("satsio: network is required")
	}
	return out, c.do(ctx, http.MethodGet, "/deposit/address/"+url.PathEscape(network), nil, nil, true, &out)
}

// DepositHistory lists deposits, newest first.
func (c *Client) DepositHistory(ctx context.Context, f WalletFilter) (Page[Deposit], error) {
	return list[Deposit](ctx, c, "/deposit/history", f.query())
}

// WithdrawHistory lists withdrawals, newest first.
func (c *Client) WithdrawHistory(ctx context.Context, f WalletFilter) (Page[Withdrawal], error) {
	return list[Withdrawal](ctx, c, "/withdraw/history", f.query())
}

// EstimateWithdraw returns the current fee for a withdrawal.
func (c *Client) EstimateWithdraw(ctx context.Context, r WithdrawEstimateRequest) (WithdrawEstimate, error) {
	body := struct {
		AssetID   string `json:"asset_id"`
		Network   string `json:"network"`
		Amount    string `json:"amount"`
		ToAddress string `json:"to_address,omitempty"`
	}{r.AssetID, r.Network, r.Amount.String(), r.ToAddress}
	var out WithdrawEstimate
	return out, c.do(ctx, http.MethodPost, "/withdraw/estimate", nil, body, true, &out)
}

// Withdraw sends funds to an address. Unlike PlaceOrder it is safe to resend
// with the same ClientWithdrawID: a duplicate is refused, never paid twice.
func (c *Client) Withdraw(ctx context.Context, r WithdrawRequest) (WithdrawResult, error) {
	var out WithdrawResult
	if r.ClientWithdrawID == "" || len(r.ClientWithdrawID) > 64 {
		return out, errors.New("satsio: ClientWithdrawID must be 1 to 64 characters")
	}
	body := struct {
		AssetID          string `json:"asset_id"`
		Network          string `json:"network"`
		ToAddress        string `json:"to_address"`
		Amount           string `json:"amount"`
		ExpectedFee      string `json:"expected_fee"`
		Memo             string `json:"memo,omitempty"`
		ClientWithdrawID string `json:"client_withdraw_id"`
	}{r.AssetID, r.Network, r.ToAddress, r.Amount.String(), r.ExpectedFee.String(), r.Memo, r.ClientWithdrawID}
	return out, c.do(ctx, http.MethodPost, "/withdraw", nil, body, true, &out)
}

func (f WalletFilter) query() url.Values {
	q := url.Values{}
	setIf(q, "asset", f.Asset)
	setIf(q, "network", f.Network)
	setIf(q, "status", f.Status)
	if !f.From.IsZero() {
		q.Set("from", f.From.UTC().Format(time.RFC3339))
	}
	if !f.To.IsZero() {
		q.Set("to", f.To.UTC().Format(time.RFC3339))
	}
	setPage(q, f.Page, f.Limit)
	return q
}
