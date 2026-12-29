package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
)

func TestWideScanKeepsSinceAndRechecks(t *testing.T) {
	db := newTestCtx(t).AppDB()
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	at, bid, checked, down := now, 1.05, 0, false
	market := func(v string) arb.WideMarket {
		m := arb.WideMarket{Venue: v, Kind: "spot", Coin: "ABC", Quote: "USDT", Symbol: "ABC", Bid: 0.999, Ask: 1}
		if v == "gate" {
			m.Bid, m.Ask = bid, bid+0.001
		}
		return m
	}
	rpc := func(args map[string]any, out any) error {
		var data any
		switch args["action"] {
		case "coverage":
			return remarshal(map[string]any{"enabled": true, "at": at}, out)
		case "wide":
			data = arb.WideSweep{At: at, Markets: []arb.WideMarket{market("bitget"), market("gate")}, Rates: map[string]arb.VenueRate{"USDT": {USD: 1, At: at}}}
		case "wide_check":
			checked++
			c := map[string]arb.WideCheck{}
			for _, k := range args["keys"].([]string) {
				for _, v := range []string{"bitget", "gate"} {
					if m := market(v); m.Key() == k && down && v == "gate" {
						c[k] = arb.WideCheck{Market: m, Error: "timeout"}
					} else if m.Key() == k {
						c[k] = arb.WideCheck{Market: m, Snap: &arb.VenueSnap{Bids: []arb.VenueLevel{{m.Bid, 1e5}}, Asks: []arb.VenueLevel{{m.Ask, 1e5}}, At: at},
							QuoteCoin: arb.WideCoin{"base": {In: 1, Out: 1, Fee: 0.5}}, Coin: arb.WideCoin{"base": {Address: "0x1111111111111111111111111111111111111111", In: 1, Out: 1}}}
					}
				}
			}
			data = c
		default:
			return fmt.Errorf("unexpected %v", args["action"])
		}
		blob, err := rules.SealPacket(data)
		if err != nil {
			return err
		}
		return remarshal(map[string]any{"data": blob}, out)
	}
	pass := func(d time.Duration) arb.WideOpportunity {
		t.Helper()
		at = now.Add(d)
		if err := scanWide(context.Background(), db, "p", rpc, at); err != nil {
			t.Fatal(err)
		}
		r, err := wideReport(db, "p", nil, 1000, 168)
		if err != nil {
			t.Fatal(err)
		}
		if l := r["opportunities"].([]arb.WideOpportunity); len(l) > 0 {
			return l[0]
		}
		return arb.WideOpportunity{}
	}
	if o := pass(0); o.Grade != "good" || !o.Since.Equal(now) || o.Coin != "ABC" {
		t.Fatalf("%+v", o)
	}
	if o := pass(time.Minute); !o.Since.Equal(now) || !o.CheckedAt.Equal(at) || checked != 2 {
		t.Fatalf("a good pair is checked on every reading and keeps its start: %+v", o)
	}
	// The same reading twice is not new evidence.
	if pass(time.Minute); checked != 2 {
		t.Fatal("repeated a reading")
	}
	// One failed read hides the pair but is asked again on the next reading.
	down = true
	if o := pass(90 * time.Second); o.Grade != "" {
		t.Fatalf("shown without an order book: %+v", o)
	}
	down = false
	if o := pass(100 * time.Second); o.Grade != "good" || !o.Since.Equal(now) {
		t.Fatalf("not asked again: %+v", o)
	}
	bid = 1.0005
	if o := pass(2 * time.Minute); o.Grade != "" {
		t.Fatalf("the gap closed: %+v", o)
	}
	bid = 1.05
	if o := pass(20 * time.Minute); !o.Since.Equal(at) {
		t.Fatalf("a new gap starts again: %+v", o)
	}
}

func remarshal(v, out any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func TestWideReportRefusesOldBooks(t *testing.T) {
	db := newTestCtx(t).AppDB()
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	leg := func(v string, price float64, at time.Time) arb.WideCheck {
		return arb.WideCheck{Market: arb.WideMarket{Venue: v, Kind: "spot", Coin: "ABC", Quote: "USDT", Symbol: "ABC", Bid: price, Ask: price},
			Snap:      &arb.VenueSnap{Bids: []arb.VenueLevel{{price, 1e5}}, Asks: []arb.VenueLevel{{price * 1.001, 1e5}}, At: at},
			QuoteCoin: arb.WideCoin{"base": {In: 1, Out: 1, Fee: 0.5}}, Coin: arb.WideCoin{"base": {Address: "0x1111111111111111111111111111111111111111", In: 1, Out: 1}}}
	}
	for name, c := range map[string]struct {
		a, b time.Duration
		want int
	}{"fresh": {0, time.Minute, 1}, "one side older": {0, 3 * time.Minute, 0}, "both old": {6 * time.Minute, 6 * time.Minute, 0}} {
		a, b := leg("bitget", 1, now.Add(-c.a)), leg("gate", 1.05, now.Add(-c.b))
		p := arb.WidePair{Type: "gap", A: a.Market.Key(), B: b.Market.Key()}
		blob, err := rules.SealPacket(wideState{Sweep: now, Entries: map[string]wideEntry{p.Key(): {Pair: p, At: now}},
			Checks: map[string]arb.WideCheck{p.A: a, p.B: b}, Rates: map[string]arb.VenueRate{"USDT": {USD: 1, At: now}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO arbitrage_wide(project,at,data) VALUES('p',1,?) ON CONFLICT(project) DO UPDATE SET data=excluded.data", blob); err != nil {
			t.Fatal(err)
		}
		r, err := wideReport(db, "p", nil, 1000, 168)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(r["opportunities"].([]arb.WideOpportunity)); n != c.want {
			t.Errorf("%s: %d shown, want %d", name, n, c.want)
		}
	}
}
