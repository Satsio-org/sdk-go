// Command wallet shows deposits and withdrawals: the deposit address,
// deposit and withdrawal history, a fee estimate and, with -send, a real
// withdrawal.
//
//	SATSIO_URL=https://api.satsio.com/api/v1 SATSIO_KEY=... SATSIO_SECRET=... \
//	  go run ./examples/wallet -asset USDT -network TRON -to T... -amount 10
//
// Reading needs the read permission. -send needs the withdraw permission,
// which only works for a key with an IP allowlist, and moves real funds.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/shopspring/decimal"

	satsio "github.com/Satsio-org/sdk-go"
	"github.com/Satsio-org/sdk-go/examples/internal/setup"
)

func main() {
	asset := flag.String("asset", "USDT", "asset ticker")
	network := flag.String("network", "ETH", "network to deposit or withdraw on")
	to := flag.String("to", "", "address to withdraw to")
	amount := flag.String("amount", "3", "amount to withdraw")
	memo := flag.String("memo", "", "memo, for networks that need one")
	send := flag.Bool("send", false, "really withdraw")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	c, err := setup.Client()
	check(err)
	check(c.SyncTime(ctx))

	addr, err := c.DepositAddress(ctx, *asset, *network)
	check(err)
	log.Printf("deposit %s on %s to %s", addr.Asset, addr.Network, addr.Address)
	if addr.Memo != nil {
		log.Printf("the deposit must include the memo %s", *addr.Memo)
	}

	deposits, err := c.DepositHistory(ctx, satsio.WalletFilter{Asset: *asset, From: time.Now().AddDate(0, -1, 0)})
	check(err)
	for _, d := range deposits.Items {
		log.Printf("deposit %s %s %s on %s: %s", d.CreatedAt.Format(time.DateTime), d.Amount, d.Asset, d.Network, d.Status)
	}

	withdrawals, err := c.WithdrawHistory(ctx, satsio.WalletFilter{Asset: *asset})
	check(err)
	for _, w := range withdrawals.Items {
		log.Printf("withdrawal %s %s %s to %s: %s (fee %s)", w.ID, w.Amount, w.Asset, w.ToAddress, w.Status, w.Fee)
	}

	if *amount == "" {
		return
	}
	amt, err := decimal.NewFromString(*amount)
	check(err)

	est, err := c.EstimateWithdraw(ctx, satsio.WithdrawEstimateRequest{
		Asset: *asset, Network: *network, Amount: amt, ToAddress: *to,
	})
	check(err)
	log.Printf("withdrawing %s %s costs %s; %s arrives", est.Amount, est.Asset, est.Fee, est.NetAmount)

	if !*send {
		log.Print("dry run; add -send to withdraw")
		return
	}
	if *to == "" {
		log.Fatal("-to is required")
	}
	res, err := withdraw(ctx, c, satsio.WithdrawRequest{
		Asset: *asset, Network: *network, ToAddress: *to, Amount: amt, Memo: *memo,
		ExpectedFee: est.Fee,
	})
	check(err)
	log.Printf("withdrawal %s: %s", res.ID, res.Status)
}

// withdraw sends a withdrawal and handles the cases a bot must get right:
//   - no clear reply (timeout, 5xx or CodeWithdrawUnconfirmed): look for it in WithdrawHistory. If it isn't there,
//     resend with the SAME ID: if the first one did reach the server, it
//     refuses the second (IsDuplicateWithdraw) instead of paying twice.
//   - fee changed since the estimate: the server has used up the ID, so
//     estimate again and send with a NEW ID.
func withdraw(ctx context.Context, c *satsio.Client, r satsio.WithdrawRequest) (satsio.WithdrawResult, error) {
	r.ClientWithdrawID = newID()
	started := time.Now()
	for attempt := 1; ; attempt++ {
		res, err := c.Withdraw(ctx, r)
		var apiErr *satsio.APIError
		switch {
		case err == nil:
			return res, nil
		case satsio.IsDuplicateWithdraw(err):
			// An earlier attempt used the ID. It may have gone through or been
			// refused, so don't send again with a new ID before checking.
			return res, fmt.Errorf("ID %s was already used; check WithdrawHistory: %w", r.ClientWithdrawID, err)
		case errors.As(err, &apiErr) && apiErr.Code == satsio.CodeWithdrawFeeChanged && attempt < 3:
			log.Printf("fee changed (%s); estimating again", apiErr.Details)
			est, err := c.EstimateWithdraw(ctx, satsio.WithdrawEstimateRequest{
				Asset: r.Asset, Network: r.Network, Amount: r.Amount, ToAddress: r.ToAddress,
			})
			if err != nil {
				return res, err
			}
			r.ExpectedFee = est.Fee
			r.ClientWithdrawID = newID()
		case errors.As(err, &apiErr) && apiErr.StatusCode < 500 && apiErr.Code != satsio.CodeWithdrawUnconfirmed:
			return res, err // refused; see the error code
		default:
			log.Printf("no clear reply (%v); checking the history", err)
			w, found, histErr := findWithdrawal(ctx, c, r, started)
			if found {
				return satsio.WithdrawResult{ID: w.ID, Status: w.Status}, nil
			}
			if histErr != nil || attempt == 3 {
				return res, fmt.Errorf("withdrawal %s may have gone through; check WithdrawHistory: %w", r.ClientWithdrawID, errors.Join(err, histErr))
			}
			log.Print("not in the history; resending with the same ID")
		}
	}
}

// findWithdrawal looks for a withdrawal like r made since started. The history
// does not have the ClientWithdrawID, so it compares the address and amount:
// if you send equal amounts to one address, tell them apart yourself.
func findWithdrawal(ctx context.Context, c *satsio.Client, r satsio.WithdrawRequest, started time.Time) (satsio.Withdrawal, bool, error) {
	p, err := c.WithdrawHistory(ctx, satsio.WalletFilter{
		Asset: r.Asset, Network: r.Network, Limit: 100,
		From: started.Add(-time.Minute), // allow for a clock difference
	})
	if err != nil {
		return satsio.Withdrawal{}, false, err
	}
	for _, w := range p.Items {
		if w.ToAddress == r.ToAddress && w.Amount.Equal(r.Amount) {
			return w, true, nil
		}
	}
	return satsio.Withdrawal{}, false, nil
}

// newID makes a ClientWithdrawID: 1 to 64 characters, unique per withdrawal.
// Keep it (e.g. in your database) before sending, so a restarted bot can
// resend with the same one.
func newID() string { return fmt.Sprintf("example-%d", time.Now().UnixNano()) }

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
