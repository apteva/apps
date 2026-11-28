package main

import (
	"testing"
	"time"

	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
)

// A cold start trades nothing until every cohort's ranking has data, then
// rebalances on the next month; a symbol listed later is left out until its
// own history is long enough.
func TestMomentumTemplatesWaitForHistory(t *testing.T) {
	symbols := []string{"AAA", "BBB", "CCC", "DDD", "EEE", "FFF", "GGG", "HHH", "III", "JJJ", "LATE"}
	for _, p := range strategyPresets(symbols) {
		if p.ID != "momentum_jt" && p.ID != "momentum_winners" {
			continue
		}
		t.Run(p.ID, func(t *testing.T) {
			program := p.Definition.Program
			need := rules.RequiredBaseBars(program)
			tape := presetTape(symbols, 520)
			start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
			lateFrom := start.AddDate(0, 0, 150)
			kept := tape[:0]
			for _, in := range tape {
				if in.Symbol == "LATE" && in.EventTime.Before(lateFrom) {
					continue
				}
				kept = append(kept, in)
			}
			config := sim.Config{Seed: 1, StartingCash: 1e6, Costs: sim.Costs{QtyStep: 0.0001, FeeBps: 1}, BenchmarkSymbol: "AAA", NotifyFills: true}
			if p.Shorts {
				config.Shorts = sim.DefaultShorts()
			}
			strategy, err := rules.Strategy(program, config)
			if err != nil {
				t.Fatal(err)
			}
			inputs, err := rules.ScheduleInputs(program, kept)
			if err != nil {
				t.Fatal(err)
			}
			e, err := sim.New(config, inputs, nil, strategy)
			if err != nil {
				t.Fatal(err)
			}
			var first, lateFirst time.Time
			for !e.State.Finished {
				if _, err := e.Advance(); err != nil {
					t.Fatalf("at %s: %v", e.State.Now, err)
				}
				for s, pos := range e.State.Positions {
					if pos.Qty != 0 && first.IsZero() {
						first = e.State.Now
					}
					if s == "LATE" && pos.Qty != 0 && lateFirst.IsZero() {
						lateFirst = e.State.Now
					}
				}
			}
			ready := start.AddDate(0, 0, need-1)
			if first.IsZero() || first.Before(ready) || first.After(ready.AddDate(0, 1, 7)) {
				t.Fatalf("first position at %s; history complete %s (%d bars)", first, ready, need)
			}
			if !lateFirst.IsZero() && lateFirst.Before(lateFrom.AddDate(0, 0, need-1)) {
				t.Fatalf("LATE traded at %s before its own history was complete", lateFirst)
			}
			t.Logf("need %d bars; first position %s; LATE first %v", need, first.Format("2006-01-02"), lateFirst)
		})
	}
}
