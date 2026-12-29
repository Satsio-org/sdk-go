// Command streams keeps a live copy of the key's open orders and spot
// balances, reconnecting whenever a stream ends. The key needs read.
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
	symbol := flag.String("symbol", "", "market whose orders to follow; empty for every market")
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
		open := map[uint64]satsio.Order{}
		follow(ctx, "orders",
			func() (*satsio.Stream[satsio.StreamEvent[satsio.Order]], error) { return c.StreamOrders(ctx, *symbol) },
			func(ev satsio.StreamEvent[satsio.Order]) {
				if ev.Snapshot { // sent on every connect: replaces everything we have
					clear(open)
				}
				for _, o := range ev.Items {
					log.Printf("order %d %s %s: %s of %s filled", o.OrderID, o.Side, o.Status, o.FilledAmount, o.Amount.Decimal)
					if o.Status == satsio.StatusFilled || o.Status == satsio.StatusCanceled {
						delete(open, o.OrderID)
					} else {
						open[o.OrderID] = o
					}
				}
				log.Printf("orders: %d open", len(open))
			})
	})
	wg.Go(func() {
		balances := map[string]satsio.SpotWallet{}
		follow(ctx, "balances",
			func() (*satsio.Stream[satsio.StreamEvent[satsio.SpotBalance]], error) { return c.StreamBalances(ctx) },
			func(ev satsio.StreamEvent[satsio.SpotBalance]) {
				if ev.Snapshot {
					clear(balances)
				}
				for _, b := range ev.Items {
					balances[b.Asset] = b.Spot
					log.Printf("balance %s: available %s, frozen %s", b.Asset, b.Spot.Available, b.Spot.Frozen)
				}
			})
	})
	wg.Wait()
}

// follow keeps one stream open until ctx ends. The server ends streams on
// restarts, when the client falls behind and within 30 s of the key being
// deleted, so ending is normal: wait a little (longer after each failure) and
// open it again. The new stream starts with a snapshot, so nothing is missed.
func follow[T any](ctx context.Context, name string, open func() (*satsio.Stream[T], error), handle func(T)) {
	backoff := time.Second
	for ctx.Err() == nil {
		s, err := open()
		if err != nil {
			log.Printf("%s: %v; retrying in %s", name, err, backoff)
		} else {
			log.Printf("%s: connected", name)
			backoff = time.Second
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
