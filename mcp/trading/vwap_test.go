package main

import (
	"math"
	"testing"
	"time"
)

func TestVWAPBooking(t *testing.T) {
	ctx := newTestCtx(t)
	db := ctx.AppDB()
	id := mustCreatePortfolio(t, ctx, vwBook, []string{"equity"})
	other := mustCreatePortfolio(t, ctx, "Other", []string{"equity"})
	r := vwRun{Status: "ready", Date: "2026-12-29", Symbol: "AAPL", Reason: "qualified", buy: vwQuote{Bid: 99.98, Ask: 100, AS: 10}, reference: 100, maxQty: 10, sells: []vwQuote{{Bid: 102, Ask: 102.01, BS: 6}, {Bid: 101, Ask: 101.01, BS: 4}}}
	if vwSettle(db, "test-proj", other, 13, 331, &r) == nil {
		t.Fatal("wrong book accepted")
	}
	for i := 0; i < 2; i++ {
		if err := vwSettle(db, "test-proj", id, 13, 331, &r); err != nil {
			t.Fatal(err)
		}
		p, err := dbGetPortfolio(db, "test-proj", id)
		if err != nil || len(r.OrderIDs) != 2 || math.Abs(p.Cash-(100000+16-.0003*2016)) > 1e-6 {
			t.Fatalf("cash %+v %v", p, err)
		}
		p.LiveArmed = true
		if vwAllowed(p, false, false) {
			t.Fatal("live accepted")
		}
		p.LiveArmed = false
		p.BrokerSlug = "alpaca-trading"
		if vwAllowed(p, false, false) {
			t.Fatal("broker accepted")
		}
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM positions WHERE portfolio_id=?", id).Scan(&count); err != nil || count != 0 {
		t.Fatal("position remains", err)
	}
}
func TestVWAPObservation(t *testing.T) {
	at := time.Now()
	var q []vwQuote
	for _, ms := range []int{-5001, 251, 13000} {
		q = append(q, vwQuote{Time: at.Add(time.Duration(ms) * time.Millisecond).Format(time.RFC3339Nano), Bid: 101, Ask: 102, AS: 2, BS: 3})
	}
	r := vwObserve(at, q, 12)
	if len(r) != 1 || r[0].Time != q[1].Time || r[0].step != 1 {
		t.Fatal(r)
	}
	b := vwSeries{}
	for m := 0; m <= 4; m++ {
		b[m] = vwBar{10, 12, 9, 10, 20000}
	}
	b[5] = vwBar{10, 12, 10, 11, 20000}
	if m, ok := vwReclaim(b); !ok || m != 5 {
		t.Fatal(m, ok)
	}
	delete(b, 2)
	if _, ok := vwReclaim(b); ok {
		t.Fatal("crossed gap")
	}
}
func TestVWAPStagedSettlement(t *testing.T) {
	ctx := newTestCtx(t)
	db := ctx.AppDB()
	id := mustCreatePortfolio(t, ctx, vwStagedBook, []string{"equity"})
	other := mustCreatePortfolio(t, ctx, vwBook, []string{"equity"})
	buys := []vwQuote{
		{step: 1, Bid: 99.98, Ask: 100, AS: 10},
		{step: 2, Bid: 99.97, Ask: 100, AS: 10},
		{step: 3, Bid: 99.97, Ask: 100, AS: 12},
		{step: 4, Bid: 99.99, Ask: 100.01, AS: 3},
		{step: 5, Bid: 98, Ask: 99.99, AS: 10},
		{step: 6, Bid: 99.97, Ask: 99.99, AS: 4},
		{step: 7, Bid: 99.96, Ask: 99.98, AS: 10},
	}
	r := vwRun{Staged: true, Status: "ready", Date: "2026-12-30", Symbol: "AAPL", Reason: "qualified", buy: buys[0], buys: buys, reference: 100, maxQty: 25, sells: []vwQuote{{Bid: 102, Ask: 102.01, BS: 20}}}
	if vwSettle(db, "test-proj", other, 14, 331, &r) == nil {
		t.Fatal("staged trade accepted in original account")
	}
	if q, _ := r.legs(1000); q != 9 {
		t.Fatal("cash limit", q)
	}
	if q, _ := r.legs(100000); q != 16 {
		t.Fatal("staged quantity", q)
	}
	for i := 0; i < 2; i++ {
		if err := vwSettle(db, "test-proj", id, 14, 331, &r); err != nil {
			t.Fatal(err)
		}
		p, err := dbGetPortfolio(db, "test-proj", id)
		if err != nil || len(r.OrderIDs) != 2 || math.Abs(p.Cash-(100000+1632*.9997-1599.96*1.0003)) > 1e-6 {
			t.Fatalf("cash %+v %v", p, err)
		}
	}
}
func TestVWAPSPYVol(t *testing.T) {
	d := usEquitySessionAt(time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC))
	var bars []alpacaWireBar
	px := 100.
	for i := 1; len(bars) < 21; i++ {
		day := usEquitySessionAt(d.Open.AddDate(0, 0, -i))
		if !day.OpenDay {
			continue
		}
		bars = append(bars, alpacaWireBar{Time: day.Open.UTC().Format(time.RFC3339), Close: px})
		if len(bars)%2 == 1 {
			px /= 1.01
		} else {
			px /= .99
		}
	}
	bars = append(bars, alpacaWireBar{Time: d.Open.UTC().Format(time.RFC3339), Close: 5000})
	vol, asof, err := vwSPYVol(d.Open, bars)
	if err != nil || asof != "2026-12-29" || math.Abs(vol-math.Sqrt(.0001*20*252/19)) > 1e-10 {
		t.Fatal(vol, asof, err)
	}
	if _, _, err := vwSPYVol(d.Open, bars[1:]); err == nil {
		t.Fatal("missing close")
	}
	if _, _, err := vwSPYVol(d.Open, append(bars, bars[0])); err == nil {
		t.Fatal("duplicate close")
	}
}
func TestVWAPFilterAccount(t *testing.T) {
	ctx := newTestCtx(t)
	db := ctx.AppDB()
	id := mustCreatePortfolio(t, ctx, vwCalmBook, []string{"equity"})
	other := mustCreatePortfolio(t, ctx, vwStagedBook, []string{"equity"})
	r := vwRun{Staged: true, Calm: true, SPYAsOf: "2026-12-29", SPYVol20: .20, Status: "ready", Date: "2026-12-30", Symbol: "AAPL", Reason: "qualified", buy: vwQuote{Bid: 99.98, Ask: 100, AS: 10}, reference: 100, maxQty: 10, sells: []vwQuote{{Bid: 102, Ask: 102.01, BS: 10}}}
	if vwSettle(db, "test-proj", id, 15, 331, &r) == nil {
		t.Fatal("accepted threshold trade")
	}
	r.Reason = "prior SPY volatility at or above 20%"
	if err := vwSettle(db, "test-proj", id, 15, 331, &r); err != nil || len(r.OrderIDs) > 0 {
		t.Fatal("expected cash", err)
	}
	r.Reason = "qualified"
	r.SPYVol20 = .19999
	if vwSettle(db, "test-proj", other, 15, 331, &r) == nil {
		t.Fatal("other book accepted")
	}
	if err := vwSettle(db, "test-proj", id, 15, 331, &r); err != nil || len(r.OrderIDs) != 2 {
		t.Fatal(err)
	}
}
func TestVWAPSPYSpecialClosure(t *testing.T) {
	open := usEquitySessionAt(time.Date(2025, 1, 10, 15, 0, 0, 0, time.UTC)).Open
	var bars []alpacaWireBar
	for i := 1; len(bars) < 21; i++ {
		day := usEquitySessionAt(open.AddDate(0, 0, -i))
		if day.OpenDay && day.Open.Format(time.DateOnly) != "2025-01-09" {
			bars = append(bars, alpacaWireBar{Time: day.Open.UTC().Format(time.RFC3339), Close: 500})
		}
	}
	v, asof, err := vwSPYVol(open, bars)
	if err != nil || asof != "2025-01-08" || v != 0 {
		t.Fatal(v, asof, err)
	}
}
