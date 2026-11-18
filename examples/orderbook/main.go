// Command orderbook keeps a live copy of a market's order book from the depth
// stream and prints the best prices as they change. It needs no API key.
//
//	go run ./examples/orderbook -symbol BTC_USDT -limit 10 -book
//
// Ctrl-C to stop.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	satsio "github.com/Satsio-org/sdk-go"
	"github.com/Satsio-org/sdk-go/examples/internal/setup"
)

// Book is the latest order book, safe to read from other goroutines (for
// example, a strategy deciding where to quote).
type Book struct {
	mu      sync.RWMutex
	book    satsio.OrderBook
	updated time.Time
}

func (b *Book) Set(ob satsio.OrderBook) {
	b.mu.Lock()
	b.book, b.updated = ob, time.Now()
	b.mu.Unlock()
}

// Best returns the best bid and ask, and false while either side is empty.
func (b *Book) Best() (bid, ask satsio.PriceLevel, ok bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.book.Bids) == 0 || len(b.book.Asks) == 0 {
		return bid, ask, false
	}
	return b.book.Bids[0], b.book.Asks[0], true
}

func main() {
	symbol := flag.String("symbol", "BTC_USDT", "market to follow")
	limit := flag.Int("limit", 10, "levels per side: 5, 10, 20, 50, 100 or 500")
	showBook := flag.Bool("book", false, "print every level on each update, not just the best prices")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	c, err := setup.Client() // public stream: no key needed
	if err != nil {
		log.Fatal(err)
	}

	var book Book
	backoff := time.Second
	for ctx.Err() == nil {
		s, err := c.StreamDepth(ctx, *symbol, *limit)
		if err != nil {
			log.Printf("connect: %v; retrying in %s", err, backoff)
		} else {
			backoff = time.Second
			// Every event is the whole book, so there is nothing to merge and
			// nothing to resync after a reconnect: the first event is the
			// current book.
			for s.Next() {
				ob := s.Event()
				book.Set(ob)
				printBook(ob, *showBook)
			}
			if err := s.Err(); err != nil && ctx.Err() == nil {
				log.Printf("stream: %v", err)
			}
			_ = s.Close()
			if ctx.Err() == nil {
				log.Print("stream ended; reconnecting")
			}
		}
		select {
		case <-time.After(backoff):
			backoff = min(backoff*2, time.Minute)
		case <-ctx.Done():
		}
	}

	if bid, ask, ok := book.Best(); ok {
		log.Printf("last book: bid %s, ask %s", bid.Price, ask.Price)
	}
}

func printBook(ob satsio.OrderBook, all bool) {
	if len(ob.Bids) == 0 || len(ob.Asks) == 0 {
		log.Printf("%s: %d bids, %d asks (one side empty)", ob.Symbol, len(ob.Bids), len(ob.Asks))
	} else {
		bid, ask := ob.Bids[0], ob.Asks[0]
		spread := ask.Price.Sub(bid.Price)
		mid := ask.Price.Add(bid.Price).Div(decimal.NewFromInt(2))
		log.Printf("%s: bid %s × %s | ask %s × %s | spread %s (%s%%)",
			ob.Symbol, bid.Price, bid.Amount, ask.Price, ask.Amount, spread, spread.Div(mid).Shift(2).Round(3))
	}
	if !all {
		return
	}
	var b strings.Builder
	for i := len(ob.Asks) - 1; i >= 0; i-- { // highest ask at the top
		fmt.Fprintf(&b, "  ask %14s  %s\n", ob.Asks[i].Price, ob.Asks[i].Amount)
	}
	b.WriteString("  ----\n")
	for _, l := range ob.Bids {
		fmt.Fprintf(&b, "  bid %14s  %s\n", l.Price, l.Amount)
	}
	fmt.Print(b.String())
}
