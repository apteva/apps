package venuearb

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func book(px, half, size float64, at time.Time) VenueSnap {
	return VenueSnap{Bids: []VenueLevel{{px - half, size}}, Asks: []VenueLevel{{px + half, size}}, At: at}
}
func perp(px, rate, hours float64, at time.Time) VenueSnap {
	s := book(px, 0.01, 1e6, at)
	s.Mark, s.Rate, s.Hours = px, rate, hours
	return s
}
func fx(at time.Time) map[string]VenueRate {
	return map[string]VenueRate{"USDT": {1, at}, "USDC": {1, at}, "JPY": {0.01, at}}
}
func must(t *testing.T, s VenueSpec, mode string) *VenueBook {
	t.Helper()
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	return NewVenueBook("b", mode, s, t0)
}

const A, B = "binance:perp:BTC-USDT", "hyperliquid:perp:BTC-USDC"

func fundingSpec() VenueSpec {
	return VenueSpec{Policy: "funding", Accounts: []VenueAccount{{"binance", "USDT", 1000}, {"hyperliquid", "USDC", 1000}},
		Routes: []VenueRoute{{"btc", A, B}}, Notional: 1000, Fees: map[string]float64{"binance:perp": 5, "hyperliquid:perp": 4.5},
		HorizonHours: 72, HalfLife: 1, MaxAgeMS: 1000, EntryBps: 5}
}

// carryFrames has Hyperliquid longs paying 1 bp an hour and Binance flat.
func carryFrames(n int) []VenueFrame {
	out := []VenueFrame{}
	for i := 1; i <= n; i++ {
		at := t0.Add(time.Duration(i) * time.Hour)
		rate := 0.0001
		if i > n/2 {
			rate = -0.0001
		}
		out = append(out, VenueFrame{Seq: int64(i), At: at, Rates: fx(at), Snaps: map[string]VenueSnap{A: perp(1000, 0, 8, at), B: perp(1000, rate, 1, at)},
			Funding: []VenueFunding{{B, at, rate, 1000}}})
	}
	return out
}

func TestFundingBookEarnsCarryAndReconciles(t *testing.T) {
	b := must(t, fundingSpec(), "history")
	plan, err := Run(context.Background(), b, carryFrames(80))
	if err != nil {
		t.Fatal(err)
	}
	if b.Stats.Trades < 1 || b.Stats.Funding <= 0 {
		t.Fatalf("no funding captured: %+v", b.Stats)
	}
	// Prices never move, so profit must equal funding less every cost.
	want := b.Stats.Funding - b.Stats.Fees - b.Stats.Slippage - b.Stats.Gas - b.Stats.TransferFees - b.Stats.Penalties
	if math.Abs(b.Profit-want) > 1e-6 {
		t.Fatalf("profit %.8f, components %.8f", b.Profit, want)
	}
	if plan.Decisions[0].Dir != 1 {
		t.Fatal("should be long the cheap venue and short the paying one")
	}
}

func TestDecisionsReplayExactlyAcrossBatches(t *testing.T) {
	s := fundingSpec()
	s.FailPct, s.Seed, s.LegDelayMS = 40, 7, 1000
	frames := carryFrames(80)
	whole := must(t, s, "history")
	all, err := Run(context.Background(), whole, frames)
	if err != nil {
		t.Fatal(err)
	}
	if whole.Stats.FailedLegs == 0 || whole.Stats.Repairs == 0 {
		t.Fatalf("failure injection did nothing: %+v", whole.Stats)
	}
	// Trading's side: JSON round trip between batches, decisions only.
	part, next := must(t, s, "history"), 0
	for i, f := range frames {
		from := next
		for next < len(all.Decisions) && all.Decisions[next].Seq == f.Seq {
			next++
		}
		if _, err := part.Step(f, all.Decisions[from:next]); err != nil {
			t.Fatal(err)
		}
		if i%7 == 0 {
			raw, _ := json.Marshal(part)
			part = &VenueBook{}
			if err := json.Unmarshal(raw, part); err != nil {
				t.Fatal(err)
			}
		}
	}
	if VenueDigest(part) != all.Checkpoint {
		t.Fatal("replayed book differs from the forecast")
	}
}

// Changing the future must not change any earlier decision.
func TestNoLookAhead(t *testing.T) {
	frames := carryFrames(80)
	a, err := Run(context.Background(), must(t, fundingSpec(), "history"), frames[:30])
	if err != nil {
		t.Fatal(err)
	}
	changed := carryFrames(80)
	for i := 30; i < 80; i++ {
		s := changed[i].Snaps[B]
		s.Rate = 5
		changed[i].Snaps[B] = s
	}
	b, err := Run(context.Background(), must(t, fundingSpec(), "history"), changed)
	if err != nil {
		t.Fatal(err)
	}
	for i, d := range a.Decisions {
		if b.Decisions[i] != d {
			t.Fatal("a later observation changed an earlier decision")
		}
	}
}

func TestVenueLiquidationIsNotNettedAcrossVenues(t *testing.T) {
	b := must(t, fundingSpec(), "forward")
	frames := carryFrames(10)
	// The market doubles. The long leg wins on one venue, the short leg is
	// wiped out on the other: a hedge does not share collateral.
	for i := 5; i < 10; i++ {
		at := frames[i].At
		frames[i].Snaps[A], frames[i].Snaps[B] = perp(2100, 0, 8, at), perp(2100, 0.0001, 1, at)
		frames[i].Funding = nil
	}
	if _, err := Run(context.Background(), b, frames); err != nil {
		t.Fatal(err)
	}
	if b.Stats.Liquidations != 1 || b.Halt == "" {
		t.Fatalf("expected one venue liquidation: %+v halt=%q", b.Stats, b.Halt)
	}
	if len(b.Holds) != 0 || !b.Flat() {
		t.Fatalf("the surviving leg must be closed: %+v", b.Positions)
	}
}

const S, J = "kraken:spot:BTC-USD", "bitflyer:spot:BTC-JPY"

func gapSpec() VenueSpec {
	return VenueSpec{Policy: "gap", Accounts: []VenueAccount{{"kraken", "USD", 10000}, {"kraken", "BTC", 10}, {"bitflyer", "JPY", 1e6}, {"bitflyer", "BTC", 10}},
		Routes: []VenueRoute{{"japan", S, J}}, Notional: 1000, Fees: map[string]float64{"kraken:spot": 10, "bitflyer:spot": 10}, EntryBps: 10, MaxAgeMS: 1000,
		Lanes: []VenueLane{{From: "bitflyer", To: "kraken", Currency: "JPY", ToCurrency: "USD", FeeFlat: 2000, Minutes: 1440}, {From: "kraken", To: "bitflyer", Currency: "BTC", FeeFlat: 0.0005, Minutes: 60}}}
}
func gapFrames(n int, premium float64) []VenueFrame {
	out := []VenueFrame{}
	for i := 1; i <= n; i++ {
		at := t0.Add(time.Duration(i) * time.Minute)
		px := 1000 + float64(i)
		out = append(out, VenueFrame{Seq: int64(i), At: at, Rates: fx(at), Snaps: map[string]VenueSnap{S: book(px, 0.1, 100, at), J: book(px*100*(1+premium), 10, 100, at)}})
	}
	return out
}

func TestGapBuysCheapSellsDearAndMovesMoneyBack(t *testing.T) {
	b := must(t, gapSpec(), "replay")
	plan, err := Run(context.Background(), b, gapFrames(60, 0.02))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Decisions[0].Dir != 1 || b.Stats.Trades < 5 {
		t.Fatalf("should buy in USD and sell in JPY: %+v", b.Stats)
	}
	if b.Stats.Transfers == 0 || b.Balances["kraken"]["USD"] < 0 || b.Balances["bitflyer"]["BTC"] < 0 {
		t.Fatalf("inventory was not managed: %+v %+v", b.Stats, b.Balances)
	}
	if b.Profit <= 0 || b.Profit > 0.02*b.Stats.Turnover {
		t.Fatalf("implausible profit %.2f on turnover %.2f", b.Profit, b.Stats.Turnover)
	}
}

func TestSmallGapAndStaleRateDoNotTrade(t *testing.T) {
	b := must(t, gapSpec(), "replay")
	if p, err := Run(context.Background(), b, gapFrames(30, 0.0015)); err != nil || len(p.Decisions) != 0 {
		t.Fatalf("15 bps cannot cover 20 bps of fees: %v %v", p.Decisions, err)
	}
	b = must(t, gapSpec(), "replay")
	frames := gapFrames(30, 0.02)
	for i := range frames {
		frames[i].Rates["JPY"] = VenueRate{0.01, t0.Add(-48 * time.Hour)}
	}
	if p, err := Run(context.Background(), b, frames); err != nil || len(p.Decisions) != 0 {
		t.Fatalf("a weekend exchange rate must not create a gap: %v %v", p.Decisions, err)
	}
}

func TestInventoryGainIsNotProfit(t *testing.T) {
	b := must(t, gapSpec(), "replay")
	if _, err := Run(context.Background(), b, gapFrames(60, 0)); err != nil {
		t.Fatal(err)
	}
	if b.Equity <= b.Capital || math.Abs(b.Profit) > 1e-6 {
		t.Fatalf("equity %.2f capital %.2f profit %.6f", b.Equity, b.Capital, b.Profit)
	}
}

func TestFailedSecondLegIsReversed(t *testing.T) {
	b := must(t, gapSpec(), "replay")
	frames := gapFrames(8, 0.02)
	for i := 1; i < 8; i++ {
		// The Japanese venue goes dark right after the decision.
		s := frames[i].Snaps[J]
		s.At = t0
		frames[i].Snaps[J] = s
		frames[i].Snaps[S] = book(1001, 0.1, 100, frames[i].At) // flat, so only costs remain
	}
	if _, err := Run(context.Background(), b, frames); err != nil {
		t.Fatal(err)
	}
	if b.Stats.Repairs != 1 || math.Abs(b.Balances["kraken"]["BTC"]-10) > 1e-6 || b.Profit >= 0 {
		t.Fatalf("naked leg kept: %+v %+v profit %.4f", b.Stats, b.Balances, b.Profit)
	}
}

func TestSharedDepthIsUsedOnce(t *testing.T) {
	s := gapSpec()
	s.Routes = append(s.Routes, VenueRoute{"japan2", S, J})
	s.MaxOpen = 2
	b := must(t, s, "replay")
	frames := gapFrames(2, 0.02)
	for i := range frames {
		x := frames[i].Snaps[S]
		x.Asks = []VenueLevel{{x.Asks[0][0], 0.5}}
		frames[i].Snaps[S] = x
	}
	if _, err := Run(context.Background(), b, frames); err != nil {
		t.Fatal(err)
	}
	if got := b.Balances["kraken"]["BTC"] - 10; got > 0.5+1e-9 {
		t.Fatalf("bought %.4f from 0.5 visible", got)
	}
}

func TestScanAndSpecValidation(t *testing.T) {
	at := t0
	f := VenueFrame{Seq: 1, At: at, Rates: fx(at), Snaps: map[string]VenueSnap{A: perp(1000, 0, 8, at), B: perp(1000, 0.0001, 1, at), S: book(1000, 0.1, 100, at), J: book(102000, 10, 100, at)}}
	got, err := Scan(f, map[string]float64{"binance:perp": 5, "hyperliquid:perp": 4.5, "kraken:spot": 10, "bitflyer:spot": 10}, 1000, 72)
	if err != nil || len(got) != 4 || got[0].Policy != "gap" || got[0].Dir != -1 || got[1].Policy != "funding" || got[2].Policy != "carry" || got[2].A != S || got[2].B != B {
		t.Fatalf("%+v %v", got, err)
	}
	for name, edit := range map[string]func(*VenueSpec){
		"mixed asset": func(s *VenueSpec) { s.Routes[0].B = "bitflyer:spot:ETH-JPY" },
		"no fee":      func(s *VenueSpec) { s.Fees = nil },
		"perp gap":    func(s *VenueSpec) { s.Routes[0].A = A },
		"no account":  func(s *VenueSpec) { s.Accounts = s.Accounts[:1] },
		"nan":         func(s *VenueSpec) { s.Notional = math.NaN() },
	} {
		s := gapSpec()
		edit(&s)
		if s.Normalize() == nil {
			t.Error(name, "accepted")
		}
	}
}
