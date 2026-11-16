// Command orders trades: it places a post-only limit buy far below the
// market, reads it back, cancels it, then pages through order history and
// fills. The key needs read and trade.
//
//	SATSIO_URL=https://api.satsio.com/api/v1 SATSIO_KEY=... SATSIO_SECRET=... \
//	  go run ./examples/orders -symbol BTC_USDT -yes
//
// It uses real funds: the order is sized at the market's minimum and priced
// at half the best bid, so it should rest in the book until cancelled. Try it
// on a test environment first. Without -yes it only reads.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"time"

	"github.com/shopspring/decimal"

	satsio "github.com/Satsio-org/sdk-go"
	"github.com/Satsio-org/sdk-go/examples/internal/setup"
)

func main() {
	symbol := flag.String("symbol", "BTC_USDT", "market to trade")
	yes := flag.Bool("yes", false, "place and cancel a real order")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	c, err := setup.Client()
	check(err)
	check(c.SyncTime(ctx))

	if *yes {
		placeReadCancel(ctx, c, *symbol)
	}

	// Open orders, first page.
	open, err := retry(ctx, func() (satsio.Page[satsio.Order], error) {
		return c.OpenOrders(ctx, satsio.OrderFilter{Symbol: *symbol})
	})
	check(err)
	log.Printf("%d open orders in %s", open.TotalCount, *symbol)

	// Orders from the last 24 h (open and closed), every page. History calls have their
	// own, lower rate limit, so retry is used on each.
	for page := 1; ; page++ {
		p, err := retry(ctx, func() (satsio.Page[satsio.Order], error) {
			return c.OrderHistory(ctx, satsio.OrderFilter{
				Symbol: *symbol, From: time.Now().Add(-24 * time.Hour), Page: page, Limit: 100,
			})
		})
		check(err)
		for _, o := range p.Items {
			log.Printf("history %d %s %s %s: %s of %s filled", o.OrderID, o.Side, o.Type, o.Status, o.FilledAmount, o.Amount.Decimal)
		}
		if int64(page) >= p.TotalPages {
			break
		}
	}

	// Fills from the last 7 days, first page.
	trades, err := retry(ctx, func() (satsio.Page[satsio.Trade], error) {
		return c.MyTrades(ctx, satsio.TradeFilter{Symbol: *symbol, From: time.Now().Add(-7 * 24 * time.Hour)})
	})
	check(err)
	for _, t := range trades.Items {
		log.Printf("fill %d (order %d) %s %s at %s, fee %s", t.TradeID, t.OrderID, t.Side, t.FilledAmount, t.Price, t.Fee)
	}
}

func placeReadCancel(ctx context.Context, c *satsio.Client, symbol string) {
	m, err := c.Market(ctx, symbol)
	check(err)
	if !m.IsActive {
		log.Fatalf("%s is disabled; new orders are refused", symbol)
	}
	book, err := c.Depth(ctx, symbol, 1)
	check(err)
	if len(book.Bids) == 0 {
		log.Fatal("no bids to price the order from")
	}

	// Round to the market's steps, or the server refuses the order.
	price := book.Bids[0].Price.Div(decimal.NewFromInt(2)).Round(int32(m.PricePrecision))
	amount := decimal.Max(m.MinAmount, m.MinTotal.Div(price).RoundUp(int32(m.AmountPrecision)))

	// Not retried: the API has no client order ID yet, so a resend after a
	// timeout could place a second order. Check OpenOrders instead.
	o, err := c.PlaceOrder(ctx, satsio.PlaceOrderRequest{
		Symbol: symbol, Side: satsio.Buy, Type: satsio.LimitOrder,
		Amount: amount, Price: price,
		PostOnly: true, // refused rather than trade at once
	})
	check(err)
	log.Printf("placed %d: buy %s at %s, status %s", o.OrderID, o.Amount.Decimal, o.Price.Decimal, o.Status)

	got, err := c.Order(ctx, symbol, o.OrderID)
	check(err)
	log.Printf("read back %d: %s, filled %s", got.OrderID, got.Status, got.FilledAmount)

	cancelled, err := c.CancelOrder(ctx, symbol, o.OrderID)
	check(err)
	log.Printf("cancel %d: %s", cancelled.OrderID, cancelled.Status)

	// To clear a market, or everything:
	//   n, err := c.CancelOpenOrders(ctx, symbol)
	//   n, err := c.CancelAllOrders(ctx)
}

// retry runs a read call again while it is rate limited, waiting as long as
// the server asks. Use it only for calls that are safe to repeat.
func retry[T any](ctx context.Context, call func() (T, error)) (T, error) {
	for attempt := 1; ; attempt++ {
		v, err := call()
		var apiErr *satsio.APIError
		if attempt == 3 || !satsio.IsRateLimited(err) || !errors.As(err, &apiErr) {
			return v, err
		}
		wait := max(apiErr.RetryAfter, time.Second)
		log.Printf("rate limited, waiting %s", wait)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return v, ctx.Err()
		}
	}
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
