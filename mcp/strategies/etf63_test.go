package main

import (
	"fmt"
	"testing"
	"time"
)

func TestETFMomentumSchedule(t *testing.T) {
	for i, d := range []string{"2026-12-29", "2026-12-30", "2026-12-31", "2027-01-04", "2027-01-05"} {
		dt, _ := time.Parse(time.DateOnly, d)
		end := blendClose(dt.Add(22 * time.Hour))
		if j, ok := etfPhase(end); !ok || j != i-2 || rotationDue(etfMonthly, end) != (j == 0) {
			t.Fatal(d, j, ok)
		}
		for n := -2; n <= 2; n++ {
			if etfDue(etfStagger, etfName(etfStagger, n), end) != (n == i-2) {
				t.Fatal(d, n)
			}
		}
	}
	now := time.Date(2026, 12, 31, 13, 30, 0, 0, time.UTC)
	for i, d := range []string{"2027-01-28", "2026-12-31", "2027-01-04", "2027-01-05", "2027-01-06"} {
		a := &StrategyAssignment{PortfolioName: etfName(etfStagger, i-2)}
		decorateStrategyAssignmentSchedule(a, &StrategyDefinition{Selector: etfStagger}, now)
		if a.NextEligibleAt != d+"T20:45:00Z" {
			t.Fatal(i, a.NextEligibleAt)
		}
	}
}
func TestETFSimulationOnly(t *testing.T) {
	ctx := newTestCtx(t)
	globalEngine.provider = &recordingStrategyProvider{}
	for _, sel := range []string{etfMonthly, etfStagger} {
		st, err := dbCreateStrategy(ctx.AppDB(), &Strategy{ProjectID: "test-proj", Name: sel, Status: "active", Version: 1, Definition: map[string]any{"selector": sel}})
		if err != nil {
			t.Fatal(err)
		}
		for i := -2; i <= 2; i++ {
			slot := fmt.Sprintf("%+d", i)
			cash := 2000.
			if sel == etfMonthly {
				if i != 0 {
					continue
				}
				slot = "monthly"
				cash = 10000
			}
			db := tradingDB(ctx)
			id, err := dbCreatePortfolio(db, &Portfolio{ProjectID: "test-proj", Name: etfName(sel, i), AllowedClasses: []string{"equity"}, StartingCash: cash})
			if err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"_project_id": "test-proj", "strategy_id": st, "portfolio_id": id}
			if _, err := (&App{}).toolStrategyAssign(ctx, args); err == nil {
				t.Fatal("missing slot accepted")
			}
			if err := dbUpdatePortfolioConfig(db, id, map[string]any{"etf63_slot": slot}); err != nil {
				t.Fatal(err)
			}
			if _, err := (&App{}).toolStrategyAssign(ctx, args); err != nil {
				t.Fatal(err)
			}
		}
	}
	when := time.Date(2027, 1, 4, 20, 46, 0, 0, time.UTC)
	for i, x := range []time.Time{when.Add(-time.Hour), when, when.Add(time.Minute)} {
		got, err := evaluateLiveStrategyAssignments(globalEngine, ctx, x)
		if err != nil || i == 1 && got != 2 || i != 1 && got != 0 {
			t.Fatalf("tick %d, got %d orders, %v", i, got, err)
		}
	}
}
