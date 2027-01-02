package venuearb

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"
)

const cheap, dear = "gate:spot:ABC-USDT", "dex-solana:swap:ABC-USDC"

func moveSpec() VenueSpec {
	return VenueSpec{Policy: "move", Accounts: []VenueAccount{{"gate", "USDT", 1100}, {"dex-solana", "USDC", 0}}, Routes: []VenueRoute{{"abc", cheap, dear}},
		Lanes:    []VenueLane{{From: "gate", To: "dex-solana", Currency: "ABC", FeeFlat: 0.5, Minutes: 5}, {From: "dex-solana", To: "gate", Currency: "USDC", ToCurrency: "USDT", FeeFlat: 1, FeeBps: 10}},
		Notional: 1000, Fees: map[string]float64{"gate:spot": 20, "dex-solana:swap": 0}, EntryBps: 20, Cooldown: 1e6, SlipBps: 60, LatencyMS: 500}
}

// moveFrames are 30 seconds apart. Prices are given per observation.
func moveFrames(n int, a, b func(i int) float64, size float64) []VenueFrame {
	at, out := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), []VenueFrame{}
	for i := range n {
		at = at.Add(30 * time.Second)
		s := func(p, gas float64) VenueSnap {
			return VenueSnap{Bids: []VenueLevel{{p, size}}, Asks: []VenueLevel{{p * 1.0001, size}}, Gas: gas, At: at}
		}
		out = append(out, VenueFrame{Seq: int64(i + 1), At: at, Rates: map[string]VenueRate{"USDT": {1, at}, "USDC": {1, at}}, Snaps: map[string]VenueSnap{cheap: s(a(i), 0), dear: s(b(i), 0.02)}})
	}
	return out
}
func always(p float64) func(int) float64 { return func(int) float64 { return p } }

func sold(t *testing.T, b *VenueBook) {
	t.Helper()
	if !b.Flat() || len(b.Holds) != 0 || b.Balances["gate"]["ABC"] > 1e-3 || b.Balances["dex-solana"]["ABC"] > 1e-3 || b.Balances["dex-solana"]["USDC"] > 1e-6 {
		t.Errorf("round not finished: %+v %+v %+v", b.Balances, b.Holds, b.Orders)
	}
}

func TestMoveBuysSendsAndSells(t *testing.T) {
	b := must(t, moveSpec(), "forward")
	frames := moveFrames(40, always(1), always(1.03), 1e5)
	plan, err := Run(context.Background(), b, frames)
	if err != nil {
		t.Fatal(err)
	}
	sold(t, b)
	// 3% on about $970 less 0.2% fee, half a coin, $1, 0.1% and gas.
	if b.Stats.Trades != 1 || b.Stats.Transfers != 2 || b.Stats.Fills != 2 || b.Profit < 22 || b.Profit > 25 {
		t.Fatalf("profit %.2f, %+v", b.Profit, b.Stats)
	}
	// Trading must reach the same result from the decisions alone.
	c, next := must(t, moveSpec(), "forward"), 0
	for _, f := range frames {
		from := next
		for next < len(plan.Decisions) && plan.Decisions[next].Seq == f.Seq {
			next++
		}
		if _, err := c.Step(f, plan.Decisions[from:next]); err != nil {
			t.Fatal(err)
		}
	}
	if VenueDigest(c) != plan.Checkpoint {
		t.Error("replay differs")
	}
}

func TestMoveTakesThePriceOnArrival(t *testing.T) {
	// The gap closes while the coins travel, and the price falls 10%.
	b := must(t, moveSpec(), "forward")
	drop := func(p float64) func(int) float64 {
		return func(i int) float64 {
			if i > 5 {
				return 0.9
			}
			return p
		}
	}
	if _, err := Run(context.Background(), b, moveFrames(40, drop(1), drop(1.03), 1e5)); err != nil {
		t.Fatal(err)
	}
	sold(t, b)
	if b.Profit > -95 || b.Profit < -110 {
		t.Errorf("a 10%% fall on $970 cost %.2f", b.Profit)
	}
}

func TestMoveWaitsForAnEnoughGap(t *testing.T) {
	b := must(t, moveSpec(), "forward")
	if plan, err := Run(context.Background(), b, moveFrames(20, always(1), always(1.004), 1e5)); err != nil || len(plan.Decisions) != 0 {
		t.Fatal(plan.Decisions, err)
	}
	// Never the other way round: there is nothing to sell on b.
	if plan, _ := Run(context.Background(), must(t, moveSpec(), "forward"), moveFrames(20, always(1), always(0.9), 1e5)); len(plan.Decisions) != 0 {
		t.Error(plan.Decisions)
	}
}

func TestMoveFinishesWhenStoppedThinOrFailing(t *testing.T) {
	for seed := range uint64(30) {
		s := moveSpec()
		s.FailPct, s.Seed = 50, seed
		b := must(t, s, "forward")
		frames := moveFrames(200, always(1), always(1.03), 200) // a fifth of the trade fits at a time
		if _, err := Run(context.Background(), b, frames[:4]); err != nil {
			t.Fatal(err)
		}
		b.Status = "closing"
		if _, err := Run(context.Background(), b, frames[4:]); err != nil {
			t.Fatal(err)
		}
		t.Run(fmt.Sprint(seed), func(t *testing.T) { sold(t, b) })
	}
}

func TestMoveRules(t *testing.T) {
	for name, change := range map[string]func(*VenueSpec){
		"no lane":        func(s *VenueSpec) { s.Lanes = nil },
		"backward lane":  func(s *VenueSpec) { s.Lanes = s.Lanes[1:] },
		"a perpetual":    func(s *VenueSpec) { s.Routes[0].B = "dex-solana:perp:ABC-USDC" },
		"starts w/coins": func(s *VenueSpec) { s.Accounts = append(s.Accounts, VenueAccount{"dex-solana", "ABC", 5}) },
	} {
		s := moveSpec()
		change(&s)
		if s.Normalize() == nil {
			t.Errorf("accepted: %s", name)
		}
	}
	b := must(t, moveSpec(), "forward")
	f := moveFrames(2, always(1), always(1.03), 1e5)
	if _, err := Run(context.Background(), b, f[:1]); err != nil {
		t.Fatal(err)
	}
	b.Orders = nil
	b.Holds["abc"] = VenueHold{Dir: 1, Qty: 100}
	if _, err := b.Accept(f[0], []VenueDecision{{Seq: 1, Action: "close", Route: "abc"}}); err == nil {
		t.Error("sold coins that had not arrived")
	}
	if math.IsNaN(Minutes("x")) || Minutes("x") < Minutes("solana") {
		t.Error("an unknown network must not be the fast one")
	}
}

func TestGuardedMoveChecksBothSidesAgain(t *testing.T) {
	for _, model := range []string{"standard", "conservative"} {
		spec := moveSpec()
		spec.Execution = model
		spec.MinEdgeUSD = 2
		b := must(t, spec, "forward")
		frames := moveFrames(5, always(1), always(1.05), 1e5)
		for i := 1; i < len(frames); i++ {
			snap := frames[i].Snaps[dear]
			snap.Bids = []VenueLevel{{1.05, 1}}
			frames[i].Snaps[dear] = snap
		}
		if _, err := Run(context.Background(), b, frames); err != nil {
			t.Fatal(err)
		}
		if b.OrderID == 0 || b.Stats.Fills != 0 {
			t.Fatal("order did not wait for depth", b.OrderID, b.Stats)
		}
	}
}
