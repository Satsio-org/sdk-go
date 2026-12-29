// Command bot shows the SDK end to end: market data, balances, a live order
// stream, and (with -trade) placing and cancelling an order.
//
//	SATSIO_URL=https://api.satsio.com/api/v1 SATSIO_KEY=... SATSIO_SECRET=... \
//	  go run ./examples/bot -symbol BTC_USDT
//
// With -trade it places a post-only buy at half the best bid, so it rests in
// the book without trading, then cancels it. It uses real funds on a live
// exchange; try it on a test environment first.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"time"

	"github.com/shopspring/decimal"

	satsio "github.com/Satsio-org/sdk-go"
	"github.com/Satsio-org/sdk-go/examples/internal/setup"
)

func main() {
	symbol := flag.String("symbol", "ETH_USDT", "market to use")
	trade := flag.Bool("trade", false, "place and cancel one post-only order")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	c, err := setup.Client()
	if err != nil {
		log.Fatal(err)
	}
	// Signed requests must reach the server within 5 s of their timestamp.
	if err := c.SyncTime(ctx); err != nil {
		log.Fatal("sync time: ", err)
	}

	m, err := c.Market(ctx, *symbol)
	if err != nil {
		log.Fatal(err)
	}
	book, err := c.Depth(ctx, *symbol, 5)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("%s: active=%v min_total=%s asks=%d bids=%d", m.Symbol, m.IsActive, m.MinTotal, len(book.Asks), len(book.Bids))

	balances, err := c.Balances(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, b := range balances {
		log.Printf("balance %s: spot available %s, funding %s", b.Asset, b.Spot.Available, b.Funding.Balance)
	}

	// Watch our orders in this market while the rest runs.
	stream, err := c.StreamOrders(ctx, *symbol)
	if err != nil {
		log.Fatal(err)
	}
	defer stream.Close()
	go func() {
		for stream.Next() {
			ev := stream.Event()
			if ev.Snapshot { // the orders open when the stream connected
				log.Printf("stream: %d open orders", len(ev.Items))
				continue
			}
			for _, o := range ev.Items {
				log.Printf("stream: order %d %s, filled %s", o.OrderID, o.Status, o.FilledAmount)
			}
		}
		if err := stream.Err(); err != nil {
			log.Print("stream: ", err)
		}
	}()

	if *trade {
		if err := placeAndCancel(ctx, c, m, book); err != nil {
			log.Fatal(err)
		}
	}

	log.Print("watching the order stream; Ctrl-C to stop")
	<-ctx.Done()
}

func placeAndCancel(ctx context.Context, c *satsio.Client, m satsio.Market, book satsio.OrderBook) error {
	if len(book.Bids) == 0 {
		return errors.New("no bids to price the order from")
	}
	price := book.Bids[0].Price.Div(decimal.NewFromInt(2)).Round(int32(m.PricePrecision))
	// Smallest amount that meets both the minimum amount and the minimum order value.
	amount := m.MinTotal.Div(price).RoundUp(int32(m.AmountPrecision))
	amount = decimal.Max(amount, m.MinAmount)

	o, err := c.PlaceOrder(ctx, satsio.PlaceOrderRequest{
		Symbol: m.Symbol, Side: satsio.Buy, Type: satsio.LimitOrder,
		Amount: amount, Price: price, PostOnly: true,
	})
	if err != nil {
		return err
	}
	log.Printf("placed order %d: buy %s at %s", o.OrderID, amount, price)

	time.Sleep(2 * time.Second) // let the stream show it
	if _, err := c.CancelOrder(ctx, m.Symbol, o.OrderID); err != nil {
		var apiErr *satsio.APIError
		if errors.As(err, &apiErr) {
			log.Printf("cancel refused (code %d): %s", apiErr.Code, apiErr.Message)
		}
		return err
	}
	log.Printf("cancelled order %d", o.OrderID)
	return nil
}
