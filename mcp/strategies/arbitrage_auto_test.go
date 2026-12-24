package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
)

// autoWorld is Trading in miniature: a recorder and books run by the real engine.
type autoWorld struct {
	t       *testing.T
	now     time.Time
	seq     int64
	rate    float64 // hourly funding on the short side
	markets []string
	books   map[string]*arb.VenueBook
	broken  bool
}

func (w *autoWorld) rpc(args map[string]any, out any) error {
	name, _ := args["book"].(string)
	b := w.books[name]
	switch args["action"] {
	case "status":
		return remarshal(map[string]any{"recording": true, "config": map[string]any{"markets": w.markets, "interval_seconds": 30}}, out)
	case "record":
		if w.broken {
			return errors.New("record refused")
		}
		var c struct{ Markets []string }
		if err := remarshal(args["config"], &c); err != nil {
			return err
		}
		w.markets = c.Markets
		return nil
	case "create":
		spec := args["spec"].(arb.VenueSpec)
		for _, k := range spec.Markets() {
			if !slices.Contains(w.markets, k) {
				w.t.Errorf("%s is not recorded", k)
			}
		}
		w.books[name] = arb.NewVenueBook(name, "forward", spec, w.now)
		return nil
	case "get":
		if b == nil {
			return errors.New(`no arbitrage book named "` + name + `"`)
		}
		return remarshal(map[string]any{"state": b}, out)
	case "pause":
		if b.Status != "active" {
			return errors.New("only an active forward book can pause")
		}
		b.Status = "closing"
		return nil
	}
	w.t.Errorf("unexpected call %v", args["action"])
	return nil
}

// step moves every book one observation on, as the worker does.
func (w *autoWorld) step(d time.Duration) {
	w.now, w.seq = w.now.Add(d), w.seq+1
	f := arb.VenueFrame{Seq: w.seq, At: w.now, Snaps: map[string]arb.VenueSnap{}, Rates: map[string]arb.VenueRate{"USDT": {USD: 1, At: w.now}}}
	for _, k := range w.markets {
		m, _ := arb.ParseVenueMarket(k)
		s := arb.VenueSnap{Bids: []arb.VenueLevel{{0.9999, 1e6}}, Asks: []arb.VenueLevel{{1.0001, 1e6}}, At: w.now, Hours: 8}
		if m.Venue == "mexc" {
			s.Rate = w.rate * 8
			f.Funding = append(f.Funding, arb.VenueFunding{Market: k, At: w.now, Rate: w.rate * d.Hours()})
		}
		f.Snaps[k] = s
	}
	for _, b := range w.books {
		if b.Status == "active" || b.Status == "closing" {
			if _, err := arb.Run(context.Background(), b, []arb.VenueFrame{f}); err != nil {
				w.t.Fatal(err)
			}
			if b.Status == "closing" && b.Flat() {
				b.Status = "paused"
			}
		}
	}
}

func TestAutoTraderOpensClosesAndCounts(t *testing.T) {
	db := newTestCtx(t).AppDB()
	w := &autoWorld{t: t, now: time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC), rate: 0.0002, markets: []string{"binance:perp:BTC-USDT"}, books: map[string]*arb.VenueBook{}}
	// The search: ABC passes on two pairs, XYZ on one, NEW only just appeared.
	search := func(rate float64) {
		s := wideState{Sweep: w.now, Entries: map[string]wideEntry{}, Checks: map[string]arb.WideCheck{}, Rates: map[string]arb.VenueRate{"USDT": {USD: 1, At: w.now}}}
		for coin, since := range map[string]time.Duration{"ABC": time.Hour, "XYZ": time.Hour, "NEW": time.Minute} {
			side := func(venue, kind string, r float64) string {
				c := arb.WideCheck{Market: arb.WideMarket{Venue: venue, Kind: kind, Coin: coin, Quote: "USDT", Symbol: coin, Bid: 0.9999, Ask: 1.0001, Rate: r * 8, Hours: 8},
					Snap: &arb.VenueSnap{Bids: []arb.VenueLevel{{0.9999, 1e6}}, Asks: []arb.VenueLevel{{1.0001, 1e6}}, At: w.now}}
				if kind == "perp" {
					c.History = &arb.WideHistory{Hourly: r, Hours: 168}
				}
				s.Checks[c.Market.Key()] = c
				return c.Market.Key()
			}
			short := side("mexc", "perp", rate)
			for _, p := range []arb.WidePair{{Type: "carry", Coin: coin, A: side("bitget", "spot", 0), B: short}, {Type: "funding", Coin: coin, A: side("gate", "perp", 0), B: short}} {
				if coin == "XYZ" && p.Type == "carry" {
					continue
				}
				s.Entries[p.Key()] = wideEntry{Pair: p, At: w.now, Since: w.now.Add(-since), Read: w.now, Good: true}
			}
		}
		blob, err := rules.SealPacket(s)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO arbitrage_wide(project,at,data) VALUES('p',1,?) ON CONFLICT(project) DO UPDATE SET data=excluded.data", blob); err != nil {
			t.Fatal(err)
		}
	}
	tick := func() *autoState {
		t.Helper()
		if err := runAuto(db, "p", w.rpc, w.now); err != nil {
			t.Fatal(err)
		}
		s, _, err := readAuto(db, "p")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	search(w.rate)
	if err := runAuto(db, "p", w.rpc, w.now); err != nil || len(w.books) != 0 {
		t.Fatal("traded before it was turned on", err)
	}
	if _, err := autoSwitch(db, "p", true, map[string]any{"max_open": 3}, w.now); err != nil {
		t.Fatal(err)
	}
	s := tick()
	if len(s.Trades) != 2 || len(w.books) != 2 || len(w.markets) != 5 {
		t.Fatalf("want one trade per coin that lasted: %+v, recorder %v", s.Trades, w.markets)
	}
	for range 8 {
		w.step(30 * time.Second)
	}
	s = tick()
	for _, x := range s.Trades {
		if x.Opened.IsZero() || x.Profit >= 0 || x.Costs <= 0 {
			t.Fatalf("should be open and down by its costs: %+v", x)
		}
	}
	for range 96 {
		w.step(time.Hour)
	}
	search(w.rate)
	s = tick()
	if s.profit() < 20 || len(s.Trades) != 2 || s.Closed != 0 {
		t.Fatalf("four days of 2 bps an hour on $2,000 less costs: %+v", s)
	}
	if _, err := autoSwitch(db, "p", true, map[string]any{"notional_usd": 5000}, w.now); err == nil {
		t.Error("changed the money under running trades")
	}
	// Funding turns: both close by their own rule and the money is kept.
	w.rate = -0.0002
	for range 40 {
		w.step(time.Hour)
	}
	search(w.rate)
	tick()
	w.step(30 * time.Second)
	before := s.profit()
	s = tick()
	if len(s.Trades) != 0 || s.Closed != 2 || s.Wins != 2 || s.Banked != s.profit() || s.Banked <= 0 || s.Banked > before {
		t.Fatalf("not closed or not counted: %+v", s)
	}
	if !slices.Equal(w.markets, []string{"binance:perp:BTC-USDT"}) || len(s.Added) != 0 {
		t.Fatalf("left its markets on the recorder: %v", w.markets)
	}
	// The same pair rests, then stopping closes what is open.
	w.rate = 0.0002
	search(w.rate)
	if s = tick(); len(s.Trades) != 1 || s.Trades[0].Type != "carry" || s.Trades[0].Coin != "ABC" {
		t.Fatalf("only ABC has a second pair: %+v", s.Trades)
	}
	for range 4 {
		w.step(30 * time.Second)
	}
	if _, err := autoSwitch(db, "p", false, nil, w.now); err != nil {
		t.Fatal(err)
	}
	for range 6 {
		tick()
		w.step(30 * time.Second)
	}
	if s = tick(); len(s.Trades) != 0 || s.Closed != 3 {
		t.Fatalf("stop left a trade open: %+v", s.Trades)
	}
	// A book that was never made is dropped, not counted.
	search(w.rate)
	w.now = w.now.Add(7 * time.Hour)
	search(w.rate)
	w.broken = true
	if _, err := autoSwitch(db, "p", true, map[string]any{"max_open": 3}, w.now); err != nil {
		t.Fatal(err)
	}
	if err := runAuto(db, "p", w.rpc, w.now); err == nil || !strings.Contains(err.Error(), "record refused") {
		t.Fatal(err)
	}
	w.broken = false
	runAuto(db, "p", w.rpc, w.now)
	if s = tick(); s.Closed != 3 {
		t.Fatalf("counted a trade that never began: %+v", s)
	}
	// Old readings must not open anything.
	w.now = w.now.Add(time.Hour)
	n := len(w.books)
	if err := runAuto(db, "p", w.rpc, w.now); err == nil || len(w.books) != n {
		t.Fatal("traded on an old search")
	}
}
