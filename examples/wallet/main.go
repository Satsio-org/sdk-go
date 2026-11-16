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
	network := flag.String("network", "TRON", "network to deposit or withdraw on")
	to := flag.String("to", "", "address to withdraw to")
	amount := flag.String("amount", "", "amount to withdraw")
	memo := flag.String("memo", "", "memo, for networks that need one")
	send := flag.Bool("send", false, "really withdraw")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	c, err := setup.Client()
	check(err)
	check(c.SyncTime(ctx))

	addr, err := c.DepositAddress(ctx, *network)
	check(err)
	log.Printf("deposit %s on %s to %s", *asset, addr.Network, addr.Address)

	deposits, err := c.DepositHistory(ctx, satsio.WalletFilter{Asset: *asset, From: time.Now().AddDate(0, -1, 0)})
	check(err)
	for _, d := range deposits.Items {
		log.Printf("deposit %s %s %s on %s: %s", d.CreatedAt, d.Amount, d.Asset, d.Network, d.Status)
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

	// Withdrawals take the asset's UUID, which Balances gives next to its ticker.
	assetID := findAssetID(ctx, c, *asset)

	est, err := c.EstimateWithdraw(ctx, satsio.WithdrawEstimateRequest{
		AssetID: assetID, Network: *network, Amount: amt, ToAddress: *to,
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
		AssetID: assetID, Network: *network, ToAddress: *to, Amount: amt, Memo: *memo,
		ExpectedFee: est.Fee,
	})
	check(err)
	log.Printf("withdrawal %s: %s", res.ID, res.Status)
}

// withdraw sends a withdrawal and handles the cases a bot must get right:
//   - no reply (timeout): resend with the SAME ID. If the first one went
//     through, the server refuses the second (IsDuplicateWithdraw) instead of
//     paying twice.
//   - fee changed since the estimate: the server has used up the ID, so
//     estimate again and send with a NEW ID.
func withdraw(ctx context.Context, c *satsio.Client, r satsio.WithdrawRequest) (satsio.WithdrawResult, error) {
	r.ClientWithdrawID = newID()
	for attempt := 1; ; attempt++ {
		res, err := c.Withdraw(ctx, r)
		var apiErr *satsio.APIError
		switch {
		case err == nil:
			return res, nil
		case satsio.IsDuplicateWithdraw(err):
			// An earlier attempt with this ID went through: find it by status.
			return res, fmt.Errorf("withdrawal %s was already sent; see WithdrawHistory", r.ClientWithdrawID)
		case attempt == 3:
			return res, err
		case errors.As(err, &apiErr) && apiErr.Code == satsio.CodeWithdrawFeeChanged:
			log.Printf("fee changed (%s); estimating again", apiErr.Details)
			est, err := c.EstimateWithdraw(ctx, satsio.WithdrawEstimateRequest{
				AssetID: r.AssetID, Network: r.Network, Amount: r.Amount, ToAddress: r.ToAddress,
			})
			if err != nil {
				return res, err
			}
			r.ExpectedFee = est.Fee
			r.ClientWithdrawID = newID()
		case errors.As(err, &apiErr):
			return res, err // refused: retrying won't help
		default:
			log.Printf("no reply (%v); resending with the same ID", err)
		}
	}
}

func findAssetID(ctx context.Context, c *satsio.Client, ticker string) string {
	balances, err := c.Balances(ctx)
	check(err)
	for _, b := range balances {
		if b.Asset == ticker {
			return b.AssetID
		}
	}
	log.Fatalf("no %s balance to withdraw", ticker)
	return ""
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
