package main

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestHedgeTemplateAndDistribution(t *testing.T) {
	spec, err := hedgeTemplate(map[string]any{"symbols": []string{"btcusdt", "ETHUSDT"}, "spec": map[string]any{"capital": 10000, "gross": 1}})
	if err != nil || len(spec["groups"].([]any)) != 2 || spec["policy"] != "funding" {
		t.Fatal(spec, err)
	}
	var x hedgeSeries
	x.State.Name = "example"
	x.State.Mode = "history"
	x.State.Model = "paper-basket/1"
	x.State.Status = "completed"
	x.State.Hash = "example"
	x.State.Spec.Capital = 10000
	x.State.Start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	x.State.Last = x.State.Start.Add(3 * 24 * time.Hour)
	x.Equity = []float64{10000, 10100, 9800, 9900}
	c := pathConfig{Method: "block", Seed: 123, Block: 2, Horizon: 30, Paths: 150}
	a, err := x.paths(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	b, err := x.paths(context.Background(), c)
	if err != nil || !reflect.DeepEqual(a.Results, b.Results) || a.Observations != 3 || a.ID != b.ID {
		t.Fatal(err)
	}
	c.Method = "trades"
	if _, err = x.paths(context.Background(), c); err == nil {
		t.Fatal("unpaired trades accepted")
	}
	c.Method = "block"
	x.Equity[1] = 0
	if _, err = x.paths(context.Background(), c); err == nil {
		t.Fatal("bankrupt path accepted")
	}
}

func TestRankTemplate(t *testing.T) {
	symbols := make([]string, 93)
	for i := range symbols {
		symbols[i] = fmt.Sprintf("asset%dusdt", i)
	}
	args := map[string]any{"symbols": symbols, "spec": map[string]any{"policy": "rank", "ranking": map[string]any{"long_count": 6, "short_count": 6, "funding_weight": -1}}}
	s, e := hedgeTemplate(args)
	if e != nil {
		t.Fatal(e)
	}
	g := s["groups"].([]any)
	legs := g[0].(map[string]any)["legs"].([]any)
	if len(g) != 93 || len(legs) != 1 || legs[0].(map[string]any)["kind"] != "perp" || legs[0].(map[string]any)["symbol"] != "ASSET0USDT" {
		t.Fatal("rank expansion")
	}
	args["symbols"] = make([]string, 101)
	if _, e = hedgeTemplate(args); e == nil {
		t.Fatal("unbounded rank")
	}
	args["symbols"] = symbols
	args["spec"] = map[string]any{"policy": "funding"}
	if _, e = hedgeTemplate(args); e == nil {
		t.Fatal("matched basket limit bypassed")
	}
}

func TestAllocationTemplate(t *testing.T) {
	a := map[string]any{"method": "inverse_vol", "risk_days": float64(30), "min_strategy_return_pct": float64(0), "sleeves": []any{
		map[string]any{"name": "first", "momentum_weight": float64(1)},
		map[string]any{"name": "second", "momentum_weight": float64(-1)},
	}}
	args := map[string]any{"symbols": []string{"BTCUSDT", "ETHUSDT"}, "spec": map[string]any{"policy": "rank", "allocation": a}}
	spec, err := hedgeTemplate(args)
	if err != nil || !reflect.DeepEqual(spec["allocation"], a) || len(spec["groups"].([]any)) != 2 {
		t.Fatal(err, spec)
	}
}

func TestRotationTemplate(t *testing.T) {
	r := map[string]any{"benchmark": "ETHUSDT", "volume_weight": -.25, "average_days": float64(4), "max_markets": float64(3), "target_vol_pct": 90.5, "squeeze_pct": 8.3}
	args := map[string]any{"symbols": []string{"ETHUSDT", "SOLUSDT", "ADAUSDT"}, "spec": map[string]any{"policy": "rank", "ranking": map[string]any{"rotation": r}}}
	spec, err := hedgeTemplate(args)
	if err != nil || !reflect.DeepEqual(spec["ranking"].(map[string]any)["rotation"], r) || len(spec["groups"].([]any)) != 3 {
		t.Fatal(spec, err)
	}
}
