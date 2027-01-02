package main

import (
	"math"
	"strings"
	"testing"
	"time"

	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
)

func TestEuroGapIndependentForward(t *testing.T) {
	db := newTestCtx(t).AppDB()
	w, search := newGapWorld(t, db)
	since := w.now
	if _, err := switchAutoAccount(db, "p", true, nil, w.now, euroGap); err == nil {
		t.Fatal("missing rate was accepted")
	}
	search(1e5)
	if _, err := switchAutoAccount(db, "p", true, map[string]any{"max_open": 5}, w.now, euroGap); err == nil {
		t.Fatal("accepted custom funding config")
	}
	accounts := []autoAccount{mixedAuto, usdGap, euroGap}
	names := map[string]bool{}
	for _, a := range accounts {
		if _, err := switchAutoAccount(db, "p", true, nil, w.now, a); err != nil {
			t.Fatal(err)
		}
		if err := runAutoAccount(db, "p", w.rpc, w.now, a); err != nil {
			t.Fatal(err)
		}
		s, enabled, err := readAutoAccount(db, "p", a)
		if err != nil || !enabled || len(s.Trades) != 1 {
			t.Fatal(a, s, err)
		}
		x := s.Trades[0]
		if names[x.Book] || !strings.HasPrefix(x.Book, a.prefix()) || !x.VerifiedReturn {
			t.Fatal(x)
		}
		names[x.Book] = true
		if a == euroGap {
			if s.Config.MaxOpen != 0 || math.Abs(s.Config.capital()-1155) > 1e-8 || math.Abs(x.Reserved-385) > 1e-8 || s.gapFloor(20) != 2 || s.canFundGap(701) {
				t.Fatal(s)
			}
			if w.books[x.Book].Spec.Notional > 350.01 || w.books[x.Book].Mode != "forward" {
				t.Fatal(x)
			}
			if s.Euro.Periods[0].Closed != 0 {
				t.Fatal("counted an open trade")
			}
		}
	}
	for range 60 {
		w.step(30 * time.Second)
		search(1e5)
		for _, a := range accounts {
			if err := runAutoAccount(db, "p", w.rpc, w.now, a); err != nil {
				t.Fatal(err)
			}
		}
	}
	s, on, err := readAutoAccount(db, "p", euroGap)
	if err != nil || !on || s.Closed != 1 || s.Wins != 1 || len(s.Trades) != 0 || len(w.markets) != 1 {
		t.Fatal(s, err, w.markets)
	}
	p := s.Euro.Periods[0]
	if p.Closed != 1 || p.Wins != 1 || p.Net <= 0 || p.Costs <= 0 || math.Abs(p.Net*1.155-s.Banked) > 1e-9 || s.Banked >= 15 {
		t.Fatal(s, p)
	}
	if _, err := switchAutoAccount(db, "p", false, nil, w.now, euroGap); err != nil {
		t.Fatal(err)
	}
	for _, a := range accounts {
		x, enabled, err := readAutoAccount(db, "p", a)
		if err != nil || enabled != (a != euroGap) || x.Closed != 1 {
			t.Fatal(a, x, err)
		}
	}
	if _, err := switchAutoAccount(db, "p", true, nil, w.now.Add(time.Hour), euroGap); err != nil {
		t.Fatal(err)
	}
	x, _, _ := readAutoAccount(db, "p", euroGap)
	if x.Closed != 1 || !x.Since.Equal(since) || x.Euro.USD != 1.155 || x.Euro.Periods[0] != p {
		t.Fatal(x)
	}
	if x, _, _ := readAutoAccount(db, "other", euroGap); x != nil {
		t.Fatal("project leak")
	}
}

func TestEuroGapPeriods(t *testing.T) {
	now := time.Now().UTC()
	for _, r := range []arb.VenueRate{{USD: 1, At: now.Add(-wideFresh - time.Second)}, {USD: 1, At: now.Add(time.Hour)}, {USD: 0, At: now}} {
		if _, err := newEuroLedger(r, now); err == nil {
			t.Fatal("invalid price", r)
		}
	}
	e, err := newEuroLedger(arb.VenueRate{USD: 1.25, At: now}, now)
	if err != nil {
		t.Fatal(err)
	}
	s := autoState{Euro: e, Since: now, Trades: []autoTrade{{Profit: 125}}}
	for i := 0; i < 250; i++ {
		e.post(now, autoTrade{Ended: now.Add(euroPeriod - time.Second), Profit: 1, Costs: .25})
	}
	s.Banked = 250
	r := s.euroReport(now.Add(euroPeriod - time.Second))
	if r["remaining_eur"].(float64) > 1e-9 || math.Abs(r["stress_25_eur"].(float64)-187.5) > 1e-8 || r["open_eur"] != 100.0 {
		t.Fatal(r)
	}
	e.post(now, autoTrade{Ended: now.Add(euroPeriod), Profit: -5, Costs: 1})
	r = s.euroReport(now.Add(euroPeriod))
	if r["remaining_eur"] != 204.0 || r["previous"].(euroPeriodResult).Closed != 250 || r["current"].(euroPeriodResult).Closed != 1 {
		t.Fatal(r)
	}
}
