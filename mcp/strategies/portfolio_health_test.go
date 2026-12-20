package main

import (
	"encoding/json"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	"strings"
	"testing"
	"time"
)

func TestPaperHealthStagingAndLag(t *testing.T) {
	spec, err := hedgeTemplate(map[string]any{"symbols": []string{"BTCUSDT", "ETHUSDT"}, "spec": map[string]any{"capital": 10000, "gross": 1}})
	if err != nil {
		t.Fatal(err)
	}
	var b rules.PaperBook
	raw, _ := json.Marshal(spec)
	if err = json.Unmarshal(raw, &b.Spec); err != nil {
		t.Fatal(err)
	}
	b.Book = "example"
	b.Model = "paper-basket/1"
	b.Status = "staged"
	b.Mode = "forward"
	b.Revision = 2
	b.Start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b.Last = b.Start
	b.Hash = strings.Repeat("a", 64)
	now := b.Start.Add(4*time.Hour + 15*time.Minute)
	health, err := portfolioHealth(b, now)
	if err != nil || b.Status != "staged" || health["overdue"] != false || health["missing_marks"] != 4 {
		t.Fatal(health, err)
	}
	if _, err = b.PaperWindow(); err == nil {
		t.Fatal("scheduled a staged strategy")
	}
	b.Status = "active"
	health, err = portfolioHealth(b, now)
	if err != nil || health["overdue"] != true {
		t.Fatal(health, err)
	}
	b.Qty = map[string]float64{"spot:BTCUSDT": 1}
	if _, err = portfolioHealth(b, now); err == nil {
		t.Fatal("accepted unpriced inventory")
	}
}
