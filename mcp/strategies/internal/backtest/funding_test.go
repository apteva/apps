package backtest

import (
	"testing"
	"time"
)

func TestFundingSettlement(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg := Config{StartingCash: 1000, Contracts: map[string]Contract{"X": {Multiplier: 2, CurrencyRate: 1.5, MarginFraction: .2}}}
	f := Input{ID: "first", Type: "contract.funding", EventTime: start, AvailableAt: start, Symbol: "X", Source: "fixture", Data: map[string]float64{"rate": .01, "mark": 100}}
	dup := f
	dup.ID = "second"
	if _, err := New(cfg, []Input{f, dup}, nil, nil); err == nil {
		t.Fatal("double settlement")
	}
	dup.EventTime = start.Add(-time.Hour)
	if _, err := New(cfg, []Input{dup}, nil, nil); err == nil {
		t.Fatal("late settlement")
	}
	for _, q := range []float64{-2., 0, 2.} {
		e, err := New(cfg, []Input{f}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.State.Positions["X"] = Position{Qty: q, AvgCost: 100}
		e.State.Quotes["X"] = Quote{Price: 100, At: start}
		if _, err = e.Advance(); err != nil {
			t.Fatal(err)
		}
		if e.State.Cash != 1000-3*q || e.Metrics()["funding_pnl"] != -3*q || e.Metrics()["equity"] != 1000-3*q {
			t.Fatal(e.Metrics())
		}
	}
}
