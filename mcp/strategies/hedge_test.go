package main

import (
	"context"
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
