package venuearb

import (
	"context"
	"math"
	"testing"
)

const coin, short = "binance:spot:BTC-USDT", "binance:perp:BTC-USDT"

func carrySpec(cash float64) VenueSpec {
	return VenueSpec{Policy: "carry", Accounts: []VenueAccount{{"binance", "USDT", cash}}, Routes: []VenueRoute{{"btc", coin, short}},
		Notional: 1000, Fees: map[string]float64{"binance:spot": 10, "binance:perp": 5}, HorizonHours: 72, HalfLife: 1, MaxAgeMS: 1000, EntryBps: 5, Step: 1e-6}
}

// coinFrames pays shorts 1 bp an hour in the first half and charges them after.
func coinFrames(n int, price func(i int) float64) []VenueFrame {
	out := []VenueFrame{}
	for i, f := range carryFrames(n) {
		p, rate := price(i), f.Funding[0].Rate
		f.Snaps = map[string]VenueSnap{coin: book(p, p/1e5, 1e6, f.At), short: perp(p, rate, 1, f.At)}
		f.Funding = []VenueFunding{{short, f.At, rate, p}}
		out = append(out, f)
	}
	return out
}
func flat(int) float64 { return 1000 }

func costs(b *VenueBook) float64 {
	return b.Stats.Fees + b.Stats.Slippage + b.Stats.Gas + b.Stats.TransferFees + b.Stats.Penalties
}
func empty(t *testing.T, b *VenueBook) {
	t.Helper()
	for v := range b.Balances {
		if q := b.Balances[v]["BTC"]; math.Abs(q) > 1e-6 {
			t.Errorf("%g coins left on %s", q, v)
		}
	}
	if !b.Flat() || len(b.Holds) != 0 {
		t.Errorf("not closed: %+v %+v %+v", b.Positions, b.Holds, b.Orders)
	}
}

func TestCarryEarnsFundingAndCloses(t *testing.T) {
	for name, price := range map[string]func(int) float64{"flat": flat, "rising": func(i int) float64 { return 1000 + float64(i)/2 }, "falling": func(i int) float64 { return 1000 - float64(i)/2 }} {
		b := must(t, carrySpec(5000), "history")
		plan, err := Run(context.Background(), b, coinFrames(80, price))
		if err != nil {
			t.Fatal(name, err)
		}
		if b.Stats.Trades != 1 || b.Stats.Funding <= 0 || plan.Decisions[0].Dir != 1 {
			t.Fatalf("%s: %+v", name, b.Stats)
		}
		// The price moves cancel, whichever way they go.
		if want := b.Stats.Funding - costs(b); math.Abs(b.Profit-want) > 0.02 {
			t.Errorf("%s: profit %.4f, want %.4f", name, b.Profit, want)
		}
		empty(t, b)
	}
}

func TestCarryNeverShortsTheCoin(t *testing.T) {
	b := must(t, carrySpec(5000), "history")
	frames := coinFrames(40, flat)
	for i := range frames {
		s := frames[i].Snaps[short]
		s.Rate = -0.001
		frames[i].Snaps[short], frames[i].Funding = s, nil
	}
	if plan, err := Run(context.Background(), b, frames); err != nil || len(plan.Decisions) != 0 {
		t.Fatal(plan.Decisions, err)
	}
	f := frames[39]
	if _, err := b.Accept(f, []VenueDecision{{Seq: f.Seq, Action: "open", Route: "btc", Dir: -1, Qty: 0.1}}); err == nil {
		t.Error("sold a coin the book does not have")
	}
	s := carrySpec(5000)
	s.Routes[0].A, s.Routes[0].B = short, coin
	if s.Normalize() == nil {
		t.Error("the coin must come first")
	}
}

// One account must pay for the coins and still have margin for the short.
func TestCarrySharesOneAccount(t *testing.T) {
	b, held := must(t, carrySpec(600), "history"), 0.0
	for _, f := range coinFrames(30, flat) {
		if _, err := Run(context.Background(), b, []VenueFrame{f}); err != nil {
			t.Fatal(err)
		}
		held = math.Max(held, b.Holds["btc"].Qty)
		equity, notional := b.Collateral("binance", "USDT")
		if cash := b.Balances["binance"]["USDT"]; cash < 0 || equity < notional*b.Spec.Initial-1e-6 {
			t.Fatalf("cash %.2f, equity %.2f for %.2f", cash, equity, notional)
		}
	}
	if held < 0.45 || held > 0.5 {
		t.Errorf("600 dollars should carry just under 500: %g", held)
	}
	if b.Stats.Repairs != 0 {
		t.Error("sized a trade the account could not finish")
	}
}

func TestCarryLiquidationSellsTheCoins(t *testing.T) {
	s := carrySpec(0)
	s.Accounts = []VenueAccount{{"binance", "USDT", 1100}, {"hyperliquid", "USDC", 250}}
	s.Routes[0].B, s.Fees["hyperliquid:perp"] = B, 5
	for _, same := range []bool{false, true} {
		if same {
			s = carrySpec(1300)
		}
		b := must(t, s, "history")
		frames := coinFrames(30, func(i int) float64 {
			if i > 10 {
				return 1300
			}
			return 1000
		})
		for i := range frames {
			frames[i].Snaps[B] = frames[i].Snaps[short]
			for j := range frames[i].Funding {
				frames[i].Funding[j].Market = s.Routes[0].B
			}
		}
		if _, err := Run(context.Background(), b, frames); err != nil {
			t.Fatal(err)
		}
		if b.Stats.Liquidations != 1 || b.Halt == "" {
			t.Fatalf("same account %v: a 30%% rise must close the short: %+v", same, b.Stats)
		}
		empty(t, b)
		// Both sides left near 1,300, so the rise itself cost nothing much.
		if b.Profit > 0 || b.Profit < -30 {
			t.Errorf("same account %v: profit %.2f", same, b.Profit)
		}
	}
}

func TestCarryNeverForgetsCoinsWhenOrdersFail(t *testing.T) {
	repairs := 0
	for seed := uint64(1); seed <= 40; seed++ {
		s := carrySpec(5000)
		s.FailPct, s.Seed, s.Tries, s.LegDelayMS = 60, seed, 1, 1000
		b := must(t, s, "history")
		for _, f := range coinFrames(120, flat) {
			if _, err := Run(context.Background(), b, []VenueFrame{f}); err != nil {
				t.Fatal(err)
			}
			e := b.Exposure["btc"]
			if math.Abs(e[0]-b.Balances["binance"]["BTC"]) > 1e-9 || math.Abs(e[1]-b.Positions[short].Qty) > 1e-9 {
				t.Fatalf("seed %d: tracked %v, holds %g and %g", seed, e, b.Balances["binance"]["BTC"], b.Positions[short].Qty)
			}
			if !b.Busy("btc") && math.Abs(e[0]+e[1]) > 1e-6 {
				t.Fatalf("seed %d: one side open with nothing working on it: %v", seed, e)
			}
		}
		repairs += b.Stats.Repairs
		empty(t, b)
	}
	if repairs < 10 {
		t.Fatalf("only %d repairs tested", repairs)
	}
}

func TestCarryReplaysExactly(t *testing.T) {
	s := carrySpec(5000)
	s.FailPct, s.Seed = 30, 3
	frames := coinFrames(80, flat)
	whole := must(t, s, "history")
	all, err := Run(context.Background(), whole, frames)
	if err != nil {
		t.Fatal(err)
	}
	again, next := must(t, s, "history"), 0
	for _, f := range frames {
		from := next
		for next < len(all.Decisions) && all.Decisions[next].Seq == f.Seq {
			next++
		}
		if _, err := again.Step(f, all.Decisions[from:next]); err != nil {
			t.Fatal(err)
		}
	}
	if VenueDigest(again) != all.Checkpoint {
		t.Fatal("Trading and Strategies disagree")
	}
}

// An hour passes between the decision and the fill, so prices may have moved
// by far more than a real order would allow.
func TestHistoryDoesNotLeaveOneLegOpen(t *testing.T) {
	jumpy := func(i int) float64 { return 1000 * (1 + 0.03*float64(i%2)) }
	b := must(t, carrySpec(5000), "history")
	if _, err := Run(context.Background(), b, coinFrames(80, jumpy)); err != nil {
		t.Fatal(err)
	}
	if b.Stats.Trades != 1 || b.Stats.Repairs != 0 {
		t.Fatalf("%+v", b.Stats)
	}
	if want := b.Stats.Funding - costs(b); math.Abs(b.Profit-want) > 0.02 {
		t.Errorf("profit %.4f, want %.4f", b.Profit, want)
	}
	// A live book does refuse a price that ran away.
	live := must(t, carrySpec(5000), "forward")
	if _, err := Run(context.Background(), live, coinFrames(20, func(i int) float64 { return 1000 * math.Pow(1.03, float64(i)) })); err != nil {
		t.Fatal(err)
	}
	if len(live.Holds) != 0 {
		t.Error("bought far above its limit")
	}
}

func TestStartRatesTradeAtOnce(t *testing.T) {
	s := carrySpec(5000)
	s.HalfLife = 24
	s.StartRates = map[string]float64{s.Routes[0].B: 0.0001}
	if _, err := Run(context.Background(), must(t, s, "forward"), nil); err != nil {
		t.Fatal(err)
	}
	b := must(t, s, "forward")
	if _, err := Run(context.Background(), b, coinFrames(3, func(int) float64 { return 1000 })); err != nil {
		t.Fatal(err)
	}
	if b.Stats.Fills != 2 {
		t.Errorf("waited although the rate was measured: %+v", b.Stats)
	}
	for name, bad := range map[string]map[string]float64{"a coin": {s.Routes[0].A: 0.0001}, "huge": {s.Routes[0].B: 1}} {
		x := s
		x.StartRates = bad
		if x.Normalize() == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
