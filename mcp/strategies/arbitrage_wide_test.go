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
	at, bid, checked := now, 1.05, 0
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
					if m := market(v); m.Key() == k {
						c[k] = arb.WideCheck{Market: m, Snap: &arb.VenueSnap{Bids: []arb.VenueLevel{{m.Bid, 1e5}}, Asks: []arb.VenueLevel{{m.Ask, 1e5}}, At: at},
							Coin: arb.WideCoin{"base": {Address: "0x1111111111111111111111111111111111111111", In: 1, Out: 1}}}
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
