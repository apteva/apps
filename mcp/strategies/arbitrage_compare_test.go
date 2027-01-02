package main

import (
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
	"math"
	"strings"
	"testing"
	"time"
)

func TestMatchedPaperComparison(t *testing.T) {
	db := newTestCtx(t).AppDB()
	w, seed := newGapWorld(t, db)
	seed(1e6)
	w.price["bitget"] = 1.04
	if _, err := switchComparison(db, "p", true, w.now); err == nil {
		t.Fatal("missing fees")
	}
	since := w.now
	write := func(size float64) {
		st := wideState{ScanAt: w.now, Sweep: w.now.Add(-4 * time.Second), Checks: map[string]arb.WideCheck{}, Terms: map[string]arb.SpotTerms{}, Rates: map[string]arb.VenueRate{"EUR": {USD: 1.05, At: w.now}, "USDT": {USD: 1, At: w.now}}}
		leg := func(venue string, px, fee float64) string {
			m := arb.WideMarket{Venue: venue, Kind: "spot", Coin: "ABC", Quote: "USDT", Symbol: "ABCUSDT", Bid: px, Ask: px + .0001}
			st.Terms[m.Key()] = arb.SpotTerms{Taker: fee, Step: .01}
			st.Checks[m.Key()] = arb.WideCheck{Market: m, Snap: &arb.VenueSnap{At: w.now, Bids: []arb.VenueLevel{{px, size}}, Asks: []arb.VenueLevel{{px + .0001, size}}}, Coin: arb.WideCoin{"base": {Address: gapTestToken, In: 1, Out: 1, Fee: .2}}, QuoteCoin: arb.WideCoin{"base": {In: 1, Out: 1, Fee: .1}}}
			return m.Key()
		}
		pair := arb.WidePair{Type: "gap", Coin: "ABC", A: leg("kucoin", 1, 30), B: leg("bitget", 1.04, 20)}
		st.Entries = map[string]wideEntry{pair.Key(): {Pair: pair, At: w.now, Read: w.now, Since: since, Good: true}}
		blob, err := rules.SealPacket(st)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("UPDATE arbitrage_wide SET data=? WHERE project='p'", blob); err != nil {
			t.Fatal(err)
		}
	}
	write(10)
	if _, err := switchComparison(db, "p", true, since); err != nil {
		t.Fatal(err)
	}
	tick := func() {
		if err := runComparison(db, "p", w.rpc, w.now); err != nil {
			t.Fatal(err)
		}
	}
	w.step(11 * time.Minute)
	write(10)
	tick()
	if len(w.books) > 0 {
		t.Fatal("accepted thin book")
	}
	w.step(time.Minute)
	write(1e6)
	tick()
	tick()
	if len(w.books) != 2 {
		t.Fatal(w.books)
	}
	for k, b := range w.books {
		want := 30.
		if strings.HasPrefix(k, "auto-con1k-") {
			want += 25
		}
		if b.Mode != "forward" || b.Spec.Fees["kucoin:spot"] != want || b.Spec.Fees["bitget:spot"] != want-10 || b.Spec.Step != .01 || b.Spec.Notional > 240 {
			t.Fatal(k, b.Spec)
		}
	}
	for range 56 {
		w.step(30 * time.Second)
		write(1e6)
		tick()
	}
	if _, err := switchComparison(db, "p", false, w.now); err != nil {
		t.Fatal(err)
	}
	if _, err := switchComparison(db, "p", true, w.now); err != nil {
		t.Fatal(err)
	}
	var last float64
	for _, id := range []autoAccount{standardGap, conservativeGap} {
		b, on, err := readAutoAccount(db, "p", id)
		if err != nil || !on || b.Closed != 1 || b.Banked <= 0 || !b.Since.Equal(since) {
			t.Fatal(id, b, err)
		}
		if id == conservativeGap && b.Banked >= last {
			t.Fatal("penalty missing")
		}
		last = b.Banked
		r := b.comparisonReport(w.now)
		if math.Abs(r["current"].(euroPeriodResult).Net-(b.Banked/1.05*.998-3.996)) > 1e-8 {
			t.Fatal(r)
		}
		if b.comparisonReport(since.Add(euroPeriod))["current"].(euroPeriodResult).Net != 0 {
			t.Fatal("repeated FX charge")
		}
		if math.Abs(b.Comparison.Funds["kucoin"]-1050*.998/4-b.Banked) > 1e-6 {
			t.Fatal("ledger")
		}
	}
}
