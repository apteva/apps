package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"

	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
	"github.com/apteva/apps/mcp/strategies/internal/pairs"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
)

// seedLargePairsRun stores a distance-method pairs backtest over a synthetic
// universe: the shape of a real research run, small enough for a unit test.
func seedLargePairsRun(t testing.TB, symbols, tradeDays int) (*sdk.AppCtx, *BacktestRun) {
	t.Helper()
	ctx := newHardeningCtx(t.(*testing.T), &eventAgentPlatform{t: t.(*testing.T)})
	nyc, _ := time.LoadLocation("America/New_York")
	var days []time.Time
	for d := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC); len(days) < 260+tradeDays; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			days = append(days, d)
		}
	}
	rng := rand.New(rand.NewSource(11))
	names := make([]string, symbols)
	prices := map[string][]float64{}
	for i := range names {
		names[i] = fmt.Sprintf("S%03d", i)
	}
	// Symbols come in correlated families so selection finds real pairs.
	for i, s := range names {
		family := float64(i % 6)
		p := 100.0
		for d := range days {
			shock := rng.NormFloat64()*0.004 + 0.008*mathSin(float64(d)/(9+family))
			p *= 1 + shock + rng.NormFloat64()*0.006
			prices[s] = append(prices[s], p)
		}
	}
	closes := map[string][]pairs.Close{}
	for s, series := range prices {
		for i, p := range series {
			closes[s] = append(closes[s], pairs.Close{Date: days[i].Year()*10000 + int(days[i].Month())*100 + days[i].Day(), Close: p})
		}
	}
	start := days[260]
	cfg := pairs.Config{Start: time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0), End: days[len(days)-1], Pairs: 20}
	portfolios, err := pairs.Select(cfg, closes)
	if err != nil {
		t.Fatal(err)
	}
	program, err := pairs.Program(cfg, portfolios)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"program": program})
	var def map[string]any
	_ = json.Unmarshal(raw, &def)
	var tape []sim.Input
	for i, day := range days[260:] {
		i += 260
		open := time.Date(day.Year(), day.Month(), day.Day(), 9, 30, 0, 0, nyc)
		closeAt := time.Date(day.Year(), day.Month(), day.Day(), 16, 0, 0, 0, nyc)
		for _, s := range program.Symbols {
			px := prices[s][i]
			tape = append(tape,
				sim.Input{ID: fmt.Sprintf("q/%s/%d", s, i), Type: "market.quote", Symbol: s, Source: "test", EventTime: open, AvailableAt: open, Data: map[string]float64{"price": px, "volume": 1e7}},
				sim.Input{ID: fmt.Sprintf("b/%s/%d", s, i), Type: "market.bar.close", Symbol: s, Source: "test", EventTime: open, AvailableAt: closeAt, Data: map[string]float64{"price": px, "open": px, "high": px, "low": px, "volume": 1e7}, Metadata: map[string]string{"timeframe": "1d", rules.SessionCloseKey: closeAt.Format(time.RFC3339)}})
		}
	}
	pid := mustCreatePortfolio(t.(*testing.T), ctx, "large pairs", []string{"equity"})
	run := &BacktestRun{ProjectID: "test-proj", PortfolioID: pid, Name: "large pairs", RunKind: "strategy", StartingCash: 1e6, Symbols: program.Symbols, Interval: "1d", Status: "queued", Summary: map[string]any{}}
	id, err := dbCreateBacktestRun(ctx.AppDB(), run)
	if err != nil {
		t.Fatal(err)
	}
	run.ID = id
	config := sim.Config{Seed: 1, StartingCash: 1e6, Costs: sim.Costs{FeeBps: 1, SlippageBps: 1, QtyStep: 1}, Shorts: sim.DefaultShorts(), BenchmarkSymbol: program.Symbols[0], NotifyFills: true, PruneResolved: true}
	spec := simulationSpec{Version: sim.Version, SourceHash: simulationSourceHash(), Config: config, Strategy: def, StrategyVersion: 1, Symbols: run.Symbols, Interval: "1d"}
	inputs, err := rules.ScheduleInputs(program, tape)
	if err != nil {
		t.Fatal(err)
	}
	if err := storeSimulation(ctx.AppDB(), run, spec, inputs); err != nil {
		t.Fatal(err)
	}
	run, err = dbGetBacktestRun(ctx.AppDB(), "test-proj", id)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, run
}

func mathSin(x float64) float64 { return math.Sin(x) }

func finishedHash(t *testing.T, run *BacktestRun) string {
	t.Helper()
	bundle, err := simulationBundle(globalCtx.AppDB(), run)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.ResultHash == "" {
		t.Fatal("no result hash")
	}
	return bundle.ResultHash
}

// Checkpoints are written to backtest_simulation_state, never to the row that
// holds the input tape, and a run resumed from them (including from a legacy
// state_json column) reproduces an uninterrupted run exactly.
func TestSimulationCheckpointsLeaveTapeRowAndResumeExactly(t *testing.T) {
	_, whole := seedLargePairsRun(t, 24, 40)
	db := globalCtx.AppDB()
	if err := dbSetBacktestStatus(db, whole.ID, "running", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := runEventSimulation(context.Background(), whole, false); err != nil {
		t.Fatal(err)
	}
	want := finishedHash(t, whole)
	var tapeState sql.NullString
	var tapeRevision, commits int
	if err := db.QueryRow(`SELECT s.state_json, s.revision, c.revision FROM backtest_simulations s JOIN backtest_simulation_state c ON c.run_id=s.run_id WHERE s.run_id=?`, whole.ID).Scan(&tapeState, &tapeRevision, &commits); err != nil {
		t.Fatal(err)
	}
	if tapeState.Valid || tapeRevision != 0 || commits < 10 {
		t.Fatalf("tape row state=%v revision=%d, checkpoint revision=%d", tapeState.Valid, tapeRevision, commits)
	}

	// The same run, stepped a few times, stopped, then resumed from the stored checkpoint.
	_, parts := seedLargePairsRun(t, 24, 40)
	db = globalCtx.AppDB()
	if err := dbSetBacktestStatus(db, parts.ID, "running", ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		if _, err := runEventSimulation(context.Background(), parts, true); err != nil {
			t.Fatal(err)
		}
	}
	// Move the checkpoint to the legacy column, as a legacy import leaves it.
	if _, err := db.Exec(`UPDATE backtest_simulations SET state_json=(SELECT state_json FROM backtest_simulation_state WHERE run_id=?), revision=(SELECT revision FROM backtest_simulation_state WHERE run_id=?) WHERE run_id=?`, parts.ID, parts.ID, parts.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM backtest_simulation_state WHERE run_id=?`, parts.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := runEventSimulation(context.Background(), parts, false); err != nil {
		t.Fatal(err)
	}
	if got := finishedHash(t, parts); got != want {
		t.Fatalf("resumed run hash %s, uninterrupted %s", got, want)
	}
}

// A create that died after inserting its run row can still be cancelled.
func TestCancelQueuedRunWithoutSimulation(t *testing.T) {
	ctx := newHardeningCtx(t, &eventAgentPlatform{t: t})
	pid := mustCreatePortfolio(t, ctx, "half created", []string{"equity"})
	id, err := dbCreateBacktestRun(ctx.AppDB(), &BacktestRun{ProjectID: "test-proj", PortfolioID: pid, Name: "half", RunKind: "strategy", StartingCash: 1000, Symbols: []string{"AAPL"}, Interval: "1d", Status: "queued", Summary: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	app := &App{}
	if _, err := app.toolBacktestControl(ctx, map[string]any{"_project_id": "test-proj", "backtest_id": float64(id), "action": "cancel"}); err != nil {
		t.Fatal(err)
	}
	run, _ := dbGetBacktestRun(ctx.AppDB(), "test-proj", id)
	if run.Status != "cancelled" {
		t.Fatalf("status = %s", run.Status)
	}
	if _, err := app.toolBacktestControl(ctx, map[string]any{"_project_id": "test-proj", "backtest_id": float64(id), "action": "run"}); err == nil {
		t.Fatal("ran a backtest that has no simulation")
	}
}
