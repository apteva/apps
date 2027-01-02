package main

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
)

func TestDepthForwardAccount(t *testing.T) {
	db := newTestCtx(t).AppDB()
	w, seed := newGapWorld(t, db)
	seed(1e5)
	if _, err := switchAutoAccount(db, "p", true, nil, w.now, depthGap); err == nil {
		t.Fatal("missing reserve prices accepted")
	}
	if _, err := switchAutoAccount(db, "p", true, nil, w.now, euroGap); err != nil {
		t.Fatal(err)
	}
	w.price["bitget"] = 1.03
	a := arb.WideMarket{Venue: "kucoin", Kind: "spot", Coin: "ABC", Quote: "USDT", Symbol: "ABC-USDT", Bid: .9999, Ask: 1}
	b := arb.WideMarket{Venue: "bitget", Kind: "spot", Coin: "ABC", Quote: "USDT", Symbol: "ABCUSDT", Bid: 1.03, Ask: 1.0301}
	write := func() {
		blob, err := rules.SealPacket(wideState{Sweep: w.now, Marks: tokenMarks{12, 4}, DepthMarkets: []arb.WideMarket{a, b}, Rates: map[string]arb.VenueRate{"EUR": {USD: 1.05, At: w.now}, "USDT": {USD: 1, At: w.now}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE arbitrage_wide SET data=? WHERE project='p'", blob); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if _, err := switchAutoAccount(db, "p", true, nil, w.now, depthGap); err != nil {
		t.Fatal(err)
	}
	var stale, wrong bool
	volume := 1000.
	rpc := func(args map[string]any, out any) error {
		if args["action"] != "wide_check" {
			return w.rpc(args, out)
		}
		if args["hour_turnover"] != true {
			t.Fatal(args)
		}
		checks := map[string]arb.WideCheck{}
		for _, m := range []arb.WideMarket{a, b} {
			at := w.now
			if stale {
				at = at.Add(-3 * time.Minute)
			}
			addr := gapTestToken
			if wrong && m.Venue == "bitget" {
				addr = "different"
			}
			checks[m.Key()] = arb.WideCheck{Market: m, Snap: &arb.VenueSnap{Bids: []arb.VenueLevel{{m.Bid, 1e5}}, Asks: []arb.VenueLevel{{m.Ask, 1e5}}, At: at}, Coin: arb.WideCoin{"base": {Address: addr, In: 1, Out: 1, Fee: .2}}, QuoteCoin: arb.WideCoin{"base": {In: 1, Out: 1, Fee: .1}}}
		}
		blob, err := rules.SealPacket(checks)
		if err != nil {
			return err
		}
		return remarshal(map[string]any{"data": blob, "turnover": map[string]float64{a.Key(): volume, b.Key(): 1e5}}, out)
	}
	tick := func() *autoState {
		write()
		if err := runAutoAccount(db, "p", rpc, w.now, depthGap); err != nil {
			t.Fatal(err)
		}
		s, _, err := readAutoAccount(db, "p", depthGap)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	stale = true
	if s := tick(); s.Depth.Complete != 0 {
		t.Fatal(s.Depth)
	}
	w.step(time.Minute)
	stale = false
	wrong = true
	if s := tick(); s.Depth.Matches != 0 {
		t.Fatal(s.Depth)
	}
	w.step(time.Minute)
	wrong = false
	volume = 50
	if s := tick(); s.Depth.Liquid != 0 {
		t.Fatal(s.Depth)
	}
	volume = 1000
	for i := 0; i <= 11; i++ {
		w.step(time.Minute)
		s := tick()
		if i < 11 && len(s.Trades) > 0 {
			t.Fatal("too early", i)
		}
		if i == 11 {
			if len(s.Trades) != 1 {
				t.Fatal(s.Depth, s.Diagnostics)
			}
			tr := s.Trades[0]
			book := w.books[tr.Book]
			if !strings.HasPrefix(tr.Book, "auto-deep1k-") || book.Mode != "forward" || book.Spec.Notional > 200 || book.Spec.Notional < 150 || book.Spec.Fees["kucoin:spot"] != 24.048 || book.Spec.Fees["bitget:spot"] != 8.016 {
				t.Fatal(book.Spec)
			}
			if s.depthCash("kucoin", 320) || !s.depthCash("bitget", 320) {
				t.Fatal(s.Depth.Funds)
			}
		}
	}
	for range 55 {
		w.step(30 * time.Second)
		tick()
	}
	s, _, _ := readAutoAccount(db, "p", depthGap)
	if s.Closed != 1 || s.Banked <= 0 || s.Euro.Periods[0].Closed != 1 {
		t.Fatal(s)
	}
	r := s.depthReport(w.now)
	p := r["current"].(euroPeriodResult)
	if math.Abs(r["equity_eur"].(float64)-1000-p.Net) > 1e-8 || p.Net >= s.Banked/1.05-3.99 {
		t.Fatal(r)
	}
	if _, err := switchAutoAccount(db, "p", false, nil, w.now, depthGap); err != nil {
		t.Fatal(err)
	}
	old, on, err := readAutoAccount(db, "p", euroGap)
	if err != nil || !on || old.Closed != 0 || old.Depth != nil {
		t.Fatal(old, err)
	}
	if _, err := switchAutoAccount(db, "p", true, nil, w.now, depthGap); err != nil {
		t.Fatal(err)
	}
	after, _, _ := readAutoAccount(db, "p", depthGap)
	if after.Closed != 1 || !after.Since.Equal(s.Since) {
		t.Fatal("reset")
	}
}
func TestDepthRotationAndImpact(t *testing.T) {
	d := newDepth(tokenMarks{12, 4}, 1.05)
	var list []arb.WideMarket
	for i := 0; i < 30; i++ {
		for _, venue := range []string{"kucoin", "bitget"} {
			list = append(list, arb.WideMarket{Venue: venue, Coin: fmt.Sprint("NEW", i), Bid: 1, Ask: 1})
		}
	}
	now := time.Now()
	for range 5 {
		for _, p := range d.selectPairs(list, now) {
			d.Seen[p.a.Coin] = now
		}
		now = now.Add(time.Minute)
	}
	if len(d.Seen) != 30 {
		t.Fatal(len(d.Seen))
	}
	levels := []arb.VenueLevel{{1, 50}, {1.03, 100}}
	if !fitsDepth(levels, 50, 1, true) || fitsDepth(levels, 100, 1, true) || fitsDepth(levels, 151, 1, true) {
		t.Fatal("depth")
	}
}
