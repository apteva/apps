package ruleengine

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestPortfolioUsesRulePrograms(t *testing.T) {
	s := rankSpec(3)
	s.Cross.Funding = 0
	expr := Operation("cs_points", Expr{Metric: "feature", Feature: "portfolio", Field: "momentum"})
	s.Cross.Score, _ = json.Marshal(expr)
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	b := newHedge("test", s, time.Now())
	xs := []crossAsset{{name: "A", key: "A", weight: 1, momentum: .1}, {name: "B", key: "B", weight: 1, momentum: .1}, {name: "C", key: "C", weight: 1, momentum: .2}}
	if err := b.rank(xs, &hedgeEvent{}); err != nil {
		t.Fatal(err)
	}
	if b.Ranks["A"] != -1 || b.Ranks["B"] != -1 || b.Ranks["C"] != 2 || b.Weights["C"] != .5 {
		t.Fatal(b.Ranks, b.Weights)
	}
	s.Cross.Score = json.RawMessage(`{"metric":"equity"}`)
	if err := s.validate(); err == nil {
		t.Fatal("invalid metric accepted")
	}
}
func TestExecutionSourceMatchesTrading(t *testing.T) {
	for _, name := range []string{"hedge.go", "paper_types.go", "paper_protocol.go"} {
		src, err := os.ReadFile("../../../trading/" + name)
		if os.IsNotExist(err) {
			t.Skip("standalone release checkout")
		}
		if err != nil {
			t.Fatal(err)
		}
		expected := append([]byte("// Code generated from Trading by sync-paper.sh. DO NOT EDIT.\n"), bytes.Replace(src, []byte("package main"), []byte("package ruleengine"), 1)...)
		got, err := os.ReadFile("generated_" + name)
		if err != nil || !bytes.Equal(got, expected) {
			t.Fatalf("regenerate %s before release", name)
		}
	}
}
