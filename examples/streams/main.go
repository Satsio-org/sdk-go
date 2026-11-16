// Command streams follows the key's order updates in one market and its
// balance changes, reconnecting whenever a stream ends. The key needs read.
//
//	SATSIO_URL=https://api.satsio.com/api/v1 SATSIO_KEY=... SATSIO_SECRET=... \
//	  go run ./examples/streams -symbol BTC_USDT
//
// Place or cancel an order on the website to see events. Ctrl-C to stop.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"sync"
	"time"

	satsio "github.com/Satsio-org/sdk-go"
	"github.com/Satsio-org/sdk-go/examples/internal/setup"
)

func main() {
	symbol := flag.String("symbol", "BTC_USDT", "market whose orders to follow")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	c, err := setup.Client()
	if err != nil {
		log.Fatal(err)
	}
	if err := c.SyncTime(ctx); err != nil {
		log.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Go(func() {
		follow(ctx, "orders",
			func() (*satsio.Stream[satsio.Order], error) { return c.StreamOrders(ctx, *symbol) },
			func(o satsio.Order) {
				log.Printf("order %d %s %s: %s of %s filled", o.OrderID, o.Side, o.Status, o.FilledAmount, o.Amount.Decimal)
			},
			func() { // after (re)connecting, read what may have changed while away
				open, err := c.OpenOrders(ctx, satsio.OrderFilter{Symbol: *symbol})
				if err == nil {
					log.Printf("orders: %d open", open.TotalCount)
				}
			})
	})
	wg.Go(func() {
		follow(ctx, "balances",
			func() (*satsio.Stream[satsio.BalanceUpdate], error) { return c.StreamBalances(ctx) },
			func(b satsio.BalanceUpdate) {
				log.Printf("balance %s: available %s, frozen %s", b.Asset, b.Available, b.Frozen)
			},
			func() {
				balances, err := c.Balances(ctx)
				if err == nil {
					log.Printf("balances: %d assets", len(balances))
				}
			})
	})
	wg.Wait()
}

// follow keeps one stream open until ctx ends. The server ends streams on
// restarts and within 30 s of the key changing, so ending is normal: wait a
// little (longer after each failure) and open it again.
func follow[T any](ctx context.Context, name string, open func() (*satsio.Stream[T], error), handle func(T), resync func()) {
	backoff := time.Second
	for ctx.Err() == nil {
		s, err := open()
		if err != nil {
			log.Printf("%s: %v; retrying in %s", name, err, backoff)
		} else {
			log.Printf("%s: connected", name)
			backoff = time.Second
			resync()
			for s.Next() {
				handle(s.Event())
			}
			if err := s.Err(); err != nil && ctx.Err() == nil {
				log.Printf("%s: %v", name, err)
			}
			_ = s.Close()
		}
		select {
		case <-time.After(backoff):
			backoff = min(backoff*2, time.Minute)
		case <-ctx.Done():
		}
	}
}
