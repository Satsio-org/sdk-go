// Command marketdata reads public market data. It needs no API key.
//
//	SATSIO_URL=https://api.satsio.com/api/v1 go run ./examples/marketdata -symbol BTC_USDT
package main

import (
	"context"
	"flag"
	"log"
	"time"

	satsio "github.com/Satsio-org/sdk-go"
	"github.com/Satsio-org/sdk-go/examples/internal/setup"
)

func main() {
	symbol := flag.String("symbol", "BTC_USDT", "market to read")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c, err := setup.Client() // public calls only: no key needed
	if err != nil {
		log.Fatal(err)
	}

	now, err := c.ServerTime(ctx)
	check(err)
	log.Printf("server time %s (local clock is %s off)", now.UTC(), time.Since(now).Round(time.Millisecond))

	// Every market, including disabled ones.
	markets, err := c.Markets(ctx)
	check(err)
	for _, m := range markets {
		log.Printf("market %-10s active=%-5v price step 1e-%d, amount step 1e-%d, min amount %s, min total %s",
			m.Symbol, m.IsActive, m.PricePrecision, m.AmountPrecision, m.MinAmount, m.MinTotal)
	}

	// One market's ticker. Price fields are NullDecimal: not Valid until the market trades.
	t, err := c.Ticker(ctx, *symbol)
	check(err)
	if t.LastPrice.Valid {
		log.Printf("%s last %s (%s%% in 24h), high %s, low %s, volume %s",
			t.Symbol, t.LastPrice.Decimal, t.Change24h.Decimal, t.High24h.Decimal, t.Low24h.Decimal, t.BaseVolume24h.Decimal)
	} else {
		log.Printf("%s has not traded yet", t.Symbol)
	}

	// Every ticker at once, sorted by symbol.
	all, err := c.Tickers(ctx)
	check(err)
	log.Printf("%d tickers", len(all))

	// Order book: asks lowest first, bids highest first.
	book, err := c.Depth(ctx, *symbol, 5)
	check(err)
	for _, a := range book.Asks {
		log.Printf("  ask %s × %s", a.Price, a.Amount)
	}
	for _, b := range book.Bids {
		log.Printf("  bid %s × %s", b.Price, b.Amount)
	}
	if len(book.Asks) > 0 && len(book.Bids) > 0 {
		log.Printf("spread %s (sequence %d)", book.Asks[0].Price.Sub(book.Bids[0].Price), book.Sequence)
	}

	trades, err := c.RecentTrades(ctx, *symbol)
	check(err)
	for i, tr := range trades {
		if i == 5 {
			break
		}
		log.Printf("trade %s %s × %s at %s", tr.Side, tr.Price, tr.Amount, tr.Time().UTC().Format(time.TimeOnly))
	}

	// Hourly candles for the last day.
	klines, err := c.Klines(ctx, satsio.KlinesParams{
		Symbol: *symbol, Resolution: "60",
		From: time.Now().Add(-24 * time.Hour), To: time.Now(),
	})
	check(err)
	log.Printf("%d hourly candles", len(klines))
	if n := len(klines); n > 0 {
		k := klines[n-1]
		log.Printf("latest %s: open %s high %s low %s close %s volume %s",
			k.Time.UTC().Format(time.DateTime), k.Open, k.High, k.Low, k.Close, k.Volume)
	}
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
