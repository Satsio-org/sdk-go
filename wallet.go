package satsio

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/shopspring/decimal"
)

// DepositAddress is the caller's address for deposits of one asset on one
// network.
type DepositAddress struct {
	Asset   string `json:"asset"`
	Network string `json:"network"`
	Address string `json:"address"`
	// Memo must be sent along with the deposit when it is set. It is nil when
	// the network needs none.
	Memo *string `json:"memo"`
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
	Status      string          `json:"status"` // PENDING or CONFIRMED
	Amount      decimal.Decimal `json:"amount"`
	CreatedAt   time.Time       `json:"created_at"`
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
	Status      string          `json:"status"` // PENDING, SUCCESSFUL or FAILED
	Memo        *string         `json:"memo"`
	CreatedAt   time.Time       `json:"created_at"`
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
	Limit    int // 1 to 100; 0 means 50
}

// WithdrawEstimateRequest asks for the fee of a withdrawal.
type WithdrawEstimateRequest struct {
	Asset     string // ticker, e.g. USDT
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
	Asset     string // ticker, e.g. USDT
	Network   string
	ToAddress string
	Amount    decimal.Decimal
	// ExpectedFee is WithdrawEstimate.Fee. If the fee has changed since, the
	// server refuses with CodeWithdrawFeeChanged and the ID is used up:
	// estimate again and send with a new ClientWithdrawID.
	ExpectedFee decimal.Decimal
	Memo        string // for networks that need one
	// ClientWithdrawID is your own ID, 1 to 64 characters. It is used up for
	// 24 hours once the request reaches the withdrawal service, even if that
	// service then refuses it (as with CodeWithdrawFeeChanged) or fails.
	// Using it again is refused (IsDuplicateWithdraw).
	//
	// A request refused before that leaves the ID unused: a bad request, an
	// amount outside the asset's limits, a restricted account, the daily
	// limit, or CodeWithdrawPriceUnavailable.
	//
	// After a timeout or an unclear error, see Withdraw.
	ClientWithdrawID string
}

// WithdrawResult is the new withdrawal's ID and first status.
type WithdrawResult struct {
	ID     string `json:"id"` // Withdrawal.ID in WithdrawHistory
	Status string `json:"status"`
}

// DepositAddress returns the caller's address for depositing asset (a ticker,
// e.g. USDT) on a network. If Memo is set, a deposit must include it.
func (c *Client) DepositAddress(ctx context.Context, asset, network string) (DepositAddress, error) {
	var out DepositAddress
	if asset == "" {
		return out, errors.New("satsio: asset is required, e.g. USDT")
	}
	if network == "" {
		return out, errors.New("satsio: network is required")
	}
	q := url.Values{"asset": {asset}, "network": {network}}
	return out, c.do(ctx, http.MethodGet, "/deposit/address", q, nil, true, &out)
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
		Asset     string `json:"asset"`
		Network   string `json:"network"`
		Amount    string `json:"amount"`
		ToAddress string `json:"to_address,omitempty"`
	}{r.Asset, r.Network, r.Amount.String(), r.ToAddress}
	var out WithdrawEstimate
	return out, c.do(ctx, http.MethodPost, "/withdraw/estimate", nil, body, true, &out)
}

// Withdraw sends funds to an address.
//
// After a timeout, a lost reply, a 5xx APIError or CodeWithdrawUnconfirmed (sent
// with HTTP 400), the withdrawal may have gone through: check WithdrawHistory
// first. If you then resend, use the same
// ClientWithdrawID, so the server refuses a duplicate. A new ID can pay out
// twice.
func (c *Client) Withdraw(ctx context.Context, r WithdrawRequest) (WithdrawResult, error) {
	var out WithdrawResult
	if r.ClientWithdrawID == "" || len(r.ClientWithdrawID) > 64 {
		return out, errors.New("satsio: ClientWithdrawID must be 1 to 64 characters")
	}
	body := struct {
		Asset            string `json:"asset"`
		Network          string `json:"network"`
		ToAddress        string `json:"to_address"`
		Amount           string `json:"amount"`
		ExpectedFee      string `json:"expected_fee"`
		Memo             string `json:"memo,omitempty"`
		ClientWithdrawID string `json:"client_withdraw_id"`
	}{r.Asset, r.Network, r.ToAddress, r.Amount.String(), r.ExpectedFee.String(), r.Memo, r.ClientWithdrawID}
	return out, c.do(ctx, http.MethodPost, "/withdraw", nil, body, true, &out)
}

func (f WalletFilter) query() url.Values {
	q := url.Values{}
	setIf(q, "asset", f.Asset)
	setIf(q, "network", f.Network)
	setIf(q, "status", f.Status)
	setTimes(q, f.From, f.To)
	setPage(q, f.Page, f.Limit)
	return q
}
