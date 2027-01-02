package main

import (
	"context"
	"database/sql"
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
	price   map[string]float64 // by venue, 1 if missing
	tokens  map[string]string
}

func (w *autoWorld) rpc(args map[string]any, out any) error {
	name, _ := args["book"].(string)
	b := w.books[name]
	switch args["action"] {
	case "status":
		return remarshal(map[string]any{"recording": true, "config": map[string]any{"markets": w.markets, "interval_seconds": 30, "tokens": w.tokens}}, out)
	case "record":
		if w.broken {
			return errors.New("record refused")
		}
		var c struct {
			Markets []string
			Tokens  map[string]string
		}
		if err := remarshal(args["config"], &c); err != nil {
			return err
		}
		w.markets, w.tokens = c.Markets, c.Tokens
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
	f := arb.VenueFrame{Seq: w.seq, At: w.now, Snaps: map[string]arb.VenueSnap{}, Rates: map[string]arb.VenueRate{"USDT": {USD: 1, At: w.now}, "USDC": {USD: 1, At: w.now}}}
	for _, k := range w.markets {
		m, _ := arb.ParseVenueMarket(k)
		p := w.price[m.Venue]
		if p == 0 {
			p = 1
		}
		s := arb.VenueSnap{Bids: []arb.VenueLevel{{0.9999 * p, 1e6}}, Asks: []arb.VenueLevel{{1.0001 * p, 1e6}}, At: w.now, Hours: 8}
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
		s := wideState{Sweep: w.now, Entries: map[string]wideEntry{}, Checks: map[string]arb.WideCheck{}, Rates: map[string]arb.VenueRate{"USDT": {USD: 1, At: w.now}, "USDC": {USD: 1, At: w.now}}}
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
	for range 60 {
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

const gapTestToken = "0x1111111111111111111111111111111111111111"

func newGapWorld(t *testing.T, db *sql.DB) (*autoWorld, func(float64)) {

	w := &autoWorld{t: t, now: time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC), markets: []string{"binance:perp:BTC-USDT"}, books: map[string]*arb.VenueBook{}, price: map[string]float64{"dex-base": 1.03}}
	leg := func(venue, kind, quote, symbol string, p, size float64) arb.WideCheck {
		return arb.WideCheck{Market: arb.WideMarket{Venue: venue, Kind: kind, Coin: "ABC", Quote: quote, Symbol: symbol, Bid: p, Ask: p},
			Snap:      &arb.VenueSnap{Bids: []arb.VenueLevel{{p, size}}, Asks: []arb.VenueLevel{{p * 1.0001, size}}, At: w.now},
			QuoteCoin: arb.WideCoin{"base": {In: 1, Out: 1, Fee: 0.5}}, Coin: arb.WideCoin{"base": {Address: gapTestToken, In: 1, Out: 1, Fee: 0.5}}}
	}
	search := func(size float64) {
		a, b := leg("gate", "spot", "USDC", "ABC_USDC", 1, size), leg("dex-base", "swap", "USDC", gapTestToken, 1.03, size)
		p := arb.WidePair{Type: "gap", Coin: "ABC", A: a.Market.Key(), B: b.Market.Key()}
		blob, err := rules.SealPacket(wideState{Sweep: w.now, Entries: map[string]wideEntry{p.Key(): {Pair: p, At: w.now, Since: w.now.Add(-time.Hour), Read: w.now, Good: true}},
			Checks: map[string]arb.WideCheck{p.A: a, p.B: b}, Rates: map[string]arb.VenueRate{"EUR": {USD: 1.155, At: w.now}, "USDT": {USD: 1, At: w.now}, "USDC": {USD: 1, At: w.now}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO arbitrage_wide(project,at,data) VALUES('p',1,?) ON CONFLICT(project) DO UPDATE SET data=excluded.data", blob); err != nil {
			t.Fatal(err)
		}
	}
	return w, search
}
func TestAutoTraderMovesCoinsThroughAGap(t *testing.T) {
	db := newTestCtx(t).AppDB()
	w, search := newGapWorld(t, db)
	tick := func() *autoState {
		t.Helper()
		if err := runAuto(db, "p", w.rpc, w.now); err != nil {
			t.Fatal(err)
		}
		s, _, _ := readAuto(db, "p")
		return s
	}
	if _, err := autoSwitch(db, "p", true, nil, w.now); err != nil {
		t.Fatal(err)
	}
	search(60) // $60 fits: not worth the fixed costs
	if s := tick(); len(s.Trades) != 0 {
		t.Fatalf("took a tiny gap: %+v", s.Trades)
	}
	search(1e5)
	s := tick()
	if len(s.Trades) != 1 || w.tokens["dex-base:swap:ABC-USDC"] != gapTestToken {
		t.Fatalf("%+v, tokens %v", s.Trades, w.tokens)
	}
	stages := map[string]bool{}
	for range 60 {
		w.step(30 * time.Second)
		search(1e5)
		s = tick()
		for _, x := range s.Trades {
			stages[x.Stage] = true
		}
		if len(s.Trades) == 0 {
			break
		}
	}
	if len(s.Trades) != 0 || s.Closed != 1 || s.Gaps.Closed != 1 || s.Gaps.Wins != 1 || s.Gaps.Profit < 20 || s.Gaps.Profit > 30 || !stages["moving"] {
		t.Fatalf("%+v %v", s, stages)
	}
	if d := s.Done[0].Ended.Sub(s.Done[0].Opened); d < 20*time.Minute || d > 25*time.Minute {
		t.Errorf("two transfers on base take about 20 minutes, took %s", d)
	}
	if len(w.markets) != 1 {
		t.Errorf("left its markets on the recorder: %v", w.markets)
	}
	// The daily return keeps one base: gaps can be added once, not resized.
	if s.Config.capital() != 14300 {
		t.Errorf("paper money %g", s.Config.capital())
	}
	if _, err := autoSwitch(db, "p", true, map[string]any{"max_gaps": 1}, w.now); err == nil {
		t.Error("changed the number of gap slots after trading")
	}
}

func TestUnverifiedRoundTrips(t *testing.T) {
	db := newTestCtx(t).AppDB()
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	s := &autoState{Closed: 3, Wins: 2, Banked: 60, Gaps: autoTally{Closed: 2, Wins: 1, Profit: 58}, Days: []autoDay{{"2026-01-05", 60}},
		Done:   []autoTrade{{Type: "gap", Profit: 60, Started: now, Ended: now}, {Type: "gap", Profit: -2, Started: now, Ended: now}, {Type: "carry", Profit: 2}},
		Trades: []autoTrade{{Type: "gap", Profit: 20, Started: now.Add(24 * time.Hour)}, {Type: "gap", Profit: 3, VerifiedReturn: true}}}
	for range 2 {
		if err := saveAuto(db, "p", true, s); err != nil {
			t.Fatal(err)
		}
		var err error
		s, _, err = readAuto(db, "p")
		if err != nil || s.Closed != 1 || s.Wins != 1 || s.Gaps != (autoTally{}) || s.profit() != 5 || len(s.Done) != 1 || len(s.Excluded) != 2 || s.Days[0].Profit != 2 || len(s.Trades) != 2 {
			t.Fatalf("%+v %v", s, err)
		}
	}
}

func TestIndependentGapAccount(t *testing.T) {
	db := newTestCtx(t).AppDB()
	w, search := newGapWorld(t, db)
	if _, err := autoSwitch(db, "p", true, nil, w.now); err != nil {
		t.Fatal(err)
	}
	search(1e5)
	if err := runAuto(db, "p", w.rpc, w.now); err != nil {
		t.Fatal(err)
	}
	if _, err := switchAutoAccount(db, "p", true, map[string]any{"max_open": 1}, w.now, usdGap); err == nil {
		t.Fatal("gap account accepted funding")
	}
	if _, err := switchAutoAccount(db, "p", true, nil, w.now, usdGap); err != nil {
		t.Fatal(err)
	}
	s, on, err := readAutoAccount(db, "p", usdGap)
	if err != nil || !on || s.Config.capital() != 3300 || s.profit() != 0 || len(s.Trades) != 0 {
		t.Fatal(err, s)
	}
	if err := runAutoAccount(db, "p", w.rpc, w.now, usdGap); err != nil {
		t.Fatal(err)
	}
	x, _, _ := readAuto(db, "p")
	y, _, _ := readAutoAccount(db, "p", usdGap)
	if len(w.books) != 2 || len(y.Trades) != 1 || len(x.Trades) != 1 || x.Trades[0].Book == y.Trades[0].Book || y.Trades[0].Reserved != 1100 || !y.Trades[0].VerifiedReturn {
		t.Fatal(x, y)
	}
	if y.Diagnostics.Sweeps != 1 || y.Diagnostics.Qualified != 1 || y.Diagnostics.Attempts != 1 {
		t.Fatal(y.Diagnostics)
	}
	// Advance the original first. It owns the subscriptions, which the
	// gap-only controller still needs until it also observes its close.
	for range 60 {
		w.step(30 * time.Second)
		search(1e5)
		if err := runAuto(db, "p", w.rpc, w.now); err != nil {
			t.Fatal(err)
		}
		x, _, _ = readAuto(db, "p")
		if x.Closed == 1 && len(w.markets) != 3 {
			t.Fatal("shared marks released early")
		}
		if err := runAutoAccount(db, "p", w.rpc, w.now, usdGap); err != nil {
			t.Fatal(err)
		}
		y, _, _ = readAutoAccount(db, "p", usdGap)
		if y.Closed == 1 {
			break
		}
	}
	if x.Closed != 1 || y.Closed != 1 || y.Wins != 1 || y.Banked <= 0 || x.Banked != y.Banked || len(y.Done) != 1 {
		t.Fatal(x, y)
	}
	if _, err := switchAutoAccount(db, "p", false, nil, w.now, usdGap); err != nil {
		t.Fatal(err)
	}
	if err := runAuto(db, "p", w.rpc, w.now); err != nil {
		t.Fatal(err)
	}
	_, on, _ = readAuto(db, "p")
	y, gapOn, _ := readAutoAccount(db, "p", usdGap)
	if gapOn || !on || len(w.markets) != 1 || y.Closed != 1 {
		t.Fatal("bad stop or cleanup")
	}
	if other, _, _ := readAutoAccount(db, "other", usdGap); other != nil {
		t.Fatal("project leak")
	}
	y.Banked = -2300
	if y.canFundGap(1000) || !y.canFundGap(500) {
		t.Fatal("cash limit")
	}
}
