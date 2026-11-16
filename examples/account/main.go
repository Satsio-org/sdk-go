// Command account reads the key's account: balances, fee rates and rate-limit
// use. The key needs the read permission.
//
//	SATSIO_URL=https://api.satsio.com/api/v1 SATSIO_KEY=... SATSIO_SECRET=... \
//	  go run ./examples/account
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"time"

	satsio "github.com/Satsio-org/sdk-go"
	"github.com/Satsio-org/sdk-go/examples/internal/setup"
)

func main() {
	asset := flag.String("asset", "USDT", "asset to read on its own")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c, err := setup.Client()
	check(err)
	check(c.SyncTime(ctx))

	// Every asset held in either wallet. Funding holds deposits and
	// withdrawals; spot is what you trade with.
	balances, err := c.Balances(ctx)
	check(err)
	for _, b := range balances {
		log.Printf("%-6s funding %s | spot available %s, frozen %s (in orders), total %s",
			b.Asset, b.Funding.Balance, b.Spot.Available, b.Spot.Frozen, b.Spot.Total)
	}

	// One asset. An asset never held is a 404, not a zero balance.
	b, err := c.Balance(ctx, *asset)
	var apiErr *satsio.APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound:
		log.Printf("no %s balance", *asset)
	case err != nil:
		log.Fatal(err)
	default:
		log.Printf("%s spot available %s (asset ID %s)", b.Asset, b.Spot.Available, b.AssetID)
	}

	// Fee rates are fractions: 0.001 is 0.1%. Negative means a rebate.
	fees, err := c.Fees(ctx, "") // "" = every market
	check(err)
	for _, f := range fees {
		log.Printf("fees %-10s maker %s%%, taker %s%%", f.Symbol, f.MakerFee.Shift(2), f.TakerFee.Shift(2))
	}

	limits, err := c.RateLimits(ctx)
	check(err)
	for _, l := range limits {
		log.Printf("rate limit %-8s %d of %d used per %d s", l.Name, l.Used, l.Limit, l.WindowSeconds)
	}
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
