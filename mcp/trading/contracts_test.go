package main

import (
	"encoding/json"
	"testing"
	"time"
)

func demoContract() contractBook {
	return contractBook{ID: "test", Status: "active", Cash: 10000, Equity: 10000, Spec: contractSpec{Symbol: "F1", Multiplier: 10, CurrencyRate: 1, Margin: .1, Tick: .25, Cash: 10000, Fee: 1, Limit: 10, Source: "stream", Timeframe: "5m", Zone: "UTC", Start: "09:30", Flat: "16:00"}}
}
func TestContractDurablePartialBrackets(t *testing.T) {
	db := newTestCtx(t).AppDB()
	b := demoContract()
	if err := b.intent(&contractIntent{Side: "buy", Qty: 3, Stop: 98, Reward: 2}); err != nil {
		t.Fatal(err)
	}
	f := contractFrame{Bid: 99.75, Ask: 100, Size: 1}
	b.match(f, false)
	if b.pos() != 1 || b.Pending.Qty != 2 || b.Lots[0].Target != 104 {
		t.Fatal(b)
	}
	if err := saveContract(db, "a", 7, &b, "partial"); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		id    string
		owner int64
	}{{"b", 7}, {"a", 8}} {
		if _, err := loadContract(db, x.id, "test", x.owner); err == nil {
			t.Fatal("cross-scope access")
		}
	}
	restored, err := loadContract(db, "a", "test", 7)
	if err != nil {
		t.Fatal(err)
	}
	restored.match(f, false)
	if restored.pos() != 2 {
		t.Fatal(restored)
	}
	f.Bid = 97
	f.Ask = 97.25
	restored.match(f, false)
	if restored.Pending != nil || restored.pos() != 1 || !restored.Closing {
		t.Fatal(restored)
	}
	restored.match(f, false)
	if restored.pos() != 0 || restored.Cash != 9936 || restored.Closing {
		t.Fatal(restored)
	}
	if err = saveContract(db, "a", 7, restored, "closed"); err != nil {
		t.Fatal(err)
	}
	if err = saveContract(db, "a", 7, &b, "duplicate"); err == nil {
		t.Fatal("stale revision succeeded")
	}
}
func TestContractDelayedFirstTouchAndGap(t *testing.T) {
	b := demoContract()
	b.Spec.Source = "yahoo_delayed"
	at := time.Date(2026, 1, 2, 10, 5, 0, 0, time.UTC)
	b.Last = at.Add(-5 * time.Minute)
	b.Session = "2026-01-02"
	if err := b.intent(&contractIntent{Side: "sell", Qty: 1, Stop: 102, Reward: 1}); err != nil {
		t.Fatal(err)
	}
	f := contractFrame{At: at, Open: 100, High: 103, Low: 97, Close: 100, Bid: 100, Ask: 100, Source: "fixture"}
	fills, err := b.observe(f, at)
	if err != nil || len(fills) != 2 || fills[1].Reason != "stop" || b.Cash != 9978 {
		t.Fatal(err, fills, b)
	}
	if _, err = b.observe(f, at); err == nil {
		t.Fatal("duplicate bar")
	}
	b.Pending = &contractIntent{Side: "buy", Qty: 1, Stop: 99, Reward: 1}
	f.At = at.Add(time.Hour)
	fills, err = b.observe(f, f.At)
	if err != nil || len(fills) != 0 || b.Pending != nil {
		t.Fatal("stale fill", err, b)
	}
}
func TestContractExpiryMarginAndRoll(t *testing.T) {
	b := demoContract()
	b.Cash = 10
	if err := b.intent(&contractIntent{Side: "buy", Qty: 2}); err != nil {
		t.Fatal(err)
	}
	f := contractFrame{Bid: 100, Ask: 100, Source: "fixture", At: time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)}
	if len(b.match(f, false)) != 0 || b.Pending != nil {
		t.Fatal("margin failure")
	}
	b.Cash = 10000
	b.Pending = &contractIntent{Side: "sell", Qty: 2}
	b.match(f, false)
	next := b.Spec
	next.Symbol = "F2"
	if b.roll(next) == nil {
		t.Fatal("roll with open lot")
	}
	b.Spec.Expiry = &f.At
	if _, e := b.observe(f, f.At); e != nil || b.pos() != 0 || b.Status != "expired" {
		t.Fatal(e, b)
	}
	if e := b.roll(next); e != nil || b.Status != "paused" || b.Spec.Symbol != "F2" {
		t.Fatal(e, b)
	}
}
func TestContractSignedFlow(t *testing.T) {
	var x flowInput
	if err := json.Unmarshal([]byte(`{"published_at":"2026-06-01T09:00:00Z","max_age_seconds":3600,"basis":1,"net_gamma":5,"levels":[{"strike":99,"gamma":9,"delta":12}],"prints":[{"at":"2026-06-01T09:30:05Z","price":100,"side":"buy","size":10},{"at":"2026-06-01T09:31:00Z","price":99,"side":"sell","size":10}]}`), &x); err != nil {
		t.Fatal(err)
	}
	at := x.Published.Add(35 * time.Minute)
	var s flowState
	out, e := s.add(at, 5*time.Minute, x)
	if e != nil || out["vwap"] != 99.5 || out["sigma"] != .5 || out["high_distance"] != 0 || out["high_aggression"] != 10 || out["high_absorption"] != 10 {
		t.Fatal(e, out)
	}
	x.Published = at
	if _, e = s.add(at, 5*time.Minute, x); e == nil {
		t.Fatal("lookahead accepted")
	}
}
