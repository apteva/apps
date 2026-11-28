package pairs

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"

	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
)

var nyc, _ = time.LoadLocation("America/New_York")

// tradingDays lists weekdays from start for n days.
func tradingDays(start time.Time, n int) []time.Time {
	var out []time.Time
	for d := start; len(out) < n; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			out = append(out, d)
		}
	}
	return out
}

func toCloses(days []time.Time, prices map[string][]float64) map[string][]Close {
	out := map[string][]Close{}
	for s, series := range prices {
		for i, p := range series {
			out[s] = append(out[s], Close{Date: ymd(days[i]), Close: p})
		}
	}
	return out
}

// AAA and BBB share one random walk through formation; CCC and DDD walk alone.
// From trade start AAA jumps 6% above BBB for 15 days, then rejoins it.
func universe(n int, tradeStart time.Time, days []time.Time) map[string][]float64 {
	rng := rand.New(rand.NewSource(7))
	prices := map[string][]float64{"AAA": {}, "BBB": {}, "CCC": {}, "DDD": {}}
	common, c, d := 100.0, 100.0, 100.0
	for i := 0; i < n; i++ {
		common *= 1 + rng.NormFloat64()*0.01
		c *= 1 + rng.NormFloat64()*0.02
		d *= 1 + rng.NormFloat64()*0.02
		gap := 1 + rng.NormFloat64()*0.001
		if !days[i].Before(tradeStart) && days[i].Before(tradeStart.AddDate(0, 0, 21)) {
			gap = 1.06
		}
		prices["AAA"] = append(prices["AAA"], common*gap)
		prices["BBB"] = append(prices["BBB"], common)
		prices["CCC"] = append(prices["CCC"], c)
		prices["DDD"] = append(prices["DDD"], d)
	}
	return prices
}

func TestSelectPicksCoMovingPairWithoutLookAhead(t *testing.T) {
	days := tradingDays(time.Date(2023, 1, 2, 0, 0, 0, 0, time.UTC), 400)
	tradeStart := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	prices := universe(len(days), tradeStart, days)
	cfg := Config{Start: tradeStart, End: days[len(days)-1], Pairs: 1, TradingMonths: 1}
	got, err := Select(cfg, toCloses(days, prices))
	if err != nil {
		t.Fatal(err)
	}
	p := got[0]
	if p.Pairs[0].A != "AAA" || p.Pairs[0].B != "BBB" || p.Eligible != 4 {
		t.Fatalf("portfolio 0 = %+v", p)
	}
	if p.TradeStart != 20240101 || p.FormationEnd >= 20240101 || p.FormationStart < 20230101 {
		t.Fatalf("windows = %+v", p)
	}
	// Scrambling everything after the formation window must not change portfolio 0.
	for s := range prices {
		for i, d := range days {
			if !d.Before(tradeStart) {
				prices[s][i] *= 1 + float64(len(s)+i%7)*0.03
			}
		}
	}
	again, err := Select(cfg, toCloses(days, prices))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(again[0]) != fmt.Sprint(p) {
		t.Fatalf("selection used post-formation data:\n%v\n%v", p, again[0])
	}
}

func TestProgramTradesDivergenceAndConvergence(t *testing.T) {
	days := tradingDays(time.Date(2023, 1, 2, 0, 0, 0, 0, time.UTC), 330)
	tradeStart := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	prices := universe(len(days), tradeStart, days)
	cfg := Config{Start: tradeStart, End: days[len(days)-1], Pairs: 1, TradingMonths: 2}
	portfolios, err := Select(cfg, toCloses(days, prices))
	if err != nil {
		t.Fatal(err)
	}
	cfg.End = time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC)
	portfolios = portfolios[:1] // one portfolio keeps the trade count exact
	program, err := Program(cfg, portfolios)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(program)
	var round rules.Program
	if err := json.Unmarshal(raw, &round); err != nil {
		t.Fatal(err)
	}
	if err := rules.Validate(&round); err != nil {
		t.Fatalf("generated program invalid: %v", err)
	}
	var tape []sim.Input
	for i, day := range days {
		if day.Before(tradeStart.AddDate(0, 0, -10)) {
			continue
		}
		open := time.Date(day.Year(), day.Month(), day.Day(), 9, 30, 0, 0, nyc)
		closeAt := time.Date(day.Year(), day.Month(), day.Day(), 16, 0, 0, 0, nyc)
		for _, s := range round.Symbols {
			px := prices[s][i]
			tape = append(tape,
				sim.Input{ID: fmt.Sprintf("q/%s/%d", s, i), Type: "market.quote", Symbol: s, Source: "synthetic", EventTime: open, AvailableAt: open, Data: map[string]float64{"price": px, "volume": 1e6}},
				sim.Input{ID: fmt.Sprintf("b/%s/%d", s, i), Type: "market.bar.close", Symbol: s, Source: "synthetic", EventTime: open, AvailableAt: closeAt, Data: map[string]float64{"price": px, "open": px, "high": px, "low": px, "volume": 1e6}, Metadata: map[string]string{"timeframe": "1d", rules.SessionCloseKey: closeAt.Format(time.RFC3339)}})
		}
	}
	config := sim.Config{Seed: 1, StartingCash: 1e6, Costs: sim.Costs{QtyStep: 1}, Shorts: sim.DefaultShorts()}
	strategy, err := rules.Strategy(&round, config)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := rules.ScheduleInputs(&round, tape)
	if err != nil {
		t.Fatal(err)
	}
	e, err := sim.New(config, inputs, nil, strategy)
	if err != nil {
		t.Fatal(err)
	}
	sawShortA := false
	for !e.State.Finished {
		if _, err := e.Advance(); err != nil {
			t.Fatalf("at %s: %v", e.State.Now, err)
		}
		if e.State.Positions["AAA"].Qty < 0 && e.State.Positions["BBB"].Qty > 0 {
			sawShortA = true
		}
	}
	if !sawShortA {
		t.Fatal("divergence never opened short AAA / long BBB")
	}
	for s, pos := range e.State.Positions {
		if math.Abs(pos.Qty) > 0 {
			t.Fatalf("%s still open (%v) after the prices crossed", s, pos.Qty)
		}
	}
	if m := e.Metrics(); m["return_pct"] <= 0 {
		t.Fatalf("convergence trade lost money: %v", m)
	}
}
