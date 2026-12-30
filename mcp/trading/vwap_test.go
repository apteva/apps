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
		if vwAllowed(p) {
			t.Fatal("live accepted")
		}
		p.LiveArmed = false
		p.BrokerSlug = "alpaca-trading"
		if vwAllowed(p) {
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
	if len(r) != 1 || r[0] != q[1] {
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
