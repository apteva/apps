package main

import (
	"context"
	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestRiskPathMetrics(t *testing.T) {
	c := pathConfig{Method: "block", Horizon: 4, Paths: 2, Floor: 80, Breach: 15}
	var s pathStats
	for _, y := range [][]float64{{100, 120, 90, 75, 110}, {100, 90, 95, 98, 99}} {
		if err := s.add(c, y); err != nil {
			t.Fatal(err)
		}
	}
	m := s.report()
	if m["loss"] != .5 || m["breach"] != .5 || m["ruin"] != .5 || m["es95_pct"] != 1. || m["ending_underwater"] != 1. || m["first_ruin_step"].(map[string]any)["p50"] != 3. || m["max_drawdown_pct"].(map[string]any)["max"] != 37.5 {
		t.Fatal(m)
	}
	if err := s.add(c, []float64{100, 0, math.NaN(), 0, 1}); err == nil {
		t.Fatal("NaN accepted")
	}
}
func TestSamplingModes(t *testing.T) {
	c := pathConfig{Method: "shuffle"}
	if err := c.defaults(4); err != nil {
		t.Fatal(err)
	}
	if c.Paths != 10000 {
		t.Fatal(c)
	}
	r := rand.New(rand.NewSource(c.Seed))
	for i := 0; i < 100; i++ {
		idx := pathIndices(c, 4, r)
		path := compoundPath(idx, []float64{-.05, .03, .10, -.04}, 1, true)
		if math.Abs(path[4]-104) > 1e-8 {
			t.Fatal(path)
		}
		slices.Sort(idx)
		if !slices.Equal(idx, []int{0, 1, 2, 3}) {
			t.Fatal(idx)
		}
	}
	c = pathConfig{Method: "block", Block: 3, Horizon: 18}
	if err := c.defaults(8); err != nil {
		t.Fatal(err)
	}
	idx := pathIndices(c, 8, r)
	for i, v := range idx {
		if i%3 != 0 && v != (idx[i-1]+1)%8 {
			t.Fatal("block split", idx)
		}
	}
	if !slices.Equal(compoundPath([]int{0, 1}, []float64{-1, 1}, 1, true), []float64{100, 0, 0}) {
		t.Fatal("capital resurrected")
	}
	for _, bad := range []pathConfig{{Paths: 20001}, {Horizon: -1}, {Method: "shuffle", Horizon: 2}, {Block: 10}, {Floor: 100}, {Scale: -1}, {Method: "replay", Paths: 101}} {
		if bad.defaults(4) == nil {
			t.Fatal("accepted", bad)
		}
	}
}
func TestRiskPairedSessionsAndBasket(t *testing.T) {
	s := pathSource{days: []string{"a", "b", "d"}, returns: []float64{1, 2, 4}}
	ref := pathSource{days: []string{"b", "c", "d"}, returns: []float64{20, 30, 40}}
	a, b := alignSessions(&s, &ref)
	if !slices.Equal(a, []float64{2, 4}) || !slices.Equal(b, []float64{20, 40}) {
		t.Fatal(a, b)
	}
	rows := [][]float64{{.1, -.1}, {-.1, .1}}
	if !slices.Equal(basketReturns(rows, []float64{.5, .5}), []float64{0, 0}) {
		t.Fatal("correlation lost")
	}
	c := pathConfig{Horizon: 100, Scale: 1, Block: 1}
	y := independentPath(c, rows, []float64{.5, .5}, rand.New(rand.NewSource(42)))
	if slices.Max(y) == slices.Min(y) {
		t.Fatal("independence stress did not break correlation")
	}
}
func TestPathsReproducible(t *testing.T) {
	src := pathSource{run: &BacktestRun{ID: 5}, rec: &simulationRecord{}, days: []string{"a", "b", "c"}, returns: []float64{.03, -.02, .04}}
	c := pathConfig{Method: "block", Paths: 500, Horizon: 5, Block: 1}
	run := func() *pathReport {
		v, e := src.simulate(context.Background(), nil, "paper", c)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	a, b := run(), run()
	if a.ID != b.ID || !reflect.DeepEqual(a.Results, b.Results) {
		t.Fatal("same seed changed results")
	}
	c.Seed = 123
	if reflect.DeepEqual(a.Results, run().Results) {
		t.Fatal("seed ignored")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := src.simulate(ctx, nil, "paper", c); err == nil {
		t.Fatal("ignored cancellation")
	}
}
func TestRulePathReplay(t *testing.T) {
	def := targetDefinition([]string{"BTC-USD"}, "1h", .5)
	rec := &simulationRecord{Spec: simulationSpec{Strategy: def, Symbols: []string{"BTC-USD"}, Config: sim.Config{Seed: 1, StartingCash: 100000}}}
	for i, sym := range []string{"a", "b", "c", "d"} {
		at := time.Date(2026, 1, i+5, 9, 0, 0, 0, time.UTC)
		price := 100 + float64(i*10)
		rec.Inputs = append(rec.Inputs, ruleQuote(sym+"q", "BTC-USD", at, price), ruleBar(sym+"b", "BTC-USD", "1h", at, price, price+1, price, price+1), sim.Input{ID: sym + "e", Type: "rules.evaluate", AvailableAt: at.Add(time.Hour), EventTime: at.Add(time.Hour), Source: "rules"})
	}
	src := pathSource{run: &BacktestRun{ID: 2}, rec: rec, loc: time.UTC}
	before := sim.Hash(rec.Inputs)
	rep, e := src.simulate(context.Background(), nil, "paper", pathConfig{Method: "replay", Paths: 10})
	if e != nil {
		t.Fatal(e)
	}
	if rep.Results["return_pct"].(map[string]any)["max"].(float64) <= 0 || before != sim.Hash(rec.Inputs) {
		t.Fatal("rules failed or mutated source")
	}
	rec.Inputs[0].Type = "feature"
	if _, e = src.prepareReplay(); e == nil {
		t.Fatal("unrelated feature tape accepted")
	}
}
