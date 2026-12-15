//go:build scenario

package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"
)

func TestScenario_Continuous(t *testing.T) {
	o := newOperator(t)
	var apps map[string]int64
	if json.Unmarshal([]byte(os.Getenv("APTEVA_TEST_INSTALLS")), &apps) != nil || apps["campaign"] == 0 {
		t.Fatal("requires the campaign simulator")
	}
	var started struct{ Mission Mission }
	o.must("POST", o.app("/missions"), map[string]any{
		"title": "Bakery oversight", "lead_agent_id": o.lead, "mode": "continuous",
		"outcome":              "Monitor the simulated bakery yourself. Take a baseline now. Check again in about one minute, then every minute. Use the simulator clock and schedule your own wake. No subscriptions, polling, specialists, spend or publication. Record any breach and propose a next step in your assessment.",
		"objectives":           []Objective{{Statement: "At least 200 paid orders per week", Source: "campaign_sales", Window: "7 days", Comparison: "gte", Target: ptrSales(200)}},
		"max_interval_minutes": 2,
	}, &started)
	id := started.Mission.ID
	t.Cleanup(func() { o.cleanUp(id) })
	baseline := o.until(id, 3*time.Minute, "verified baseline", func(b Bundle) bool { return b.Mission.Last != nil })
	m := baseline.Mission
	due, err := time.Parse(time.RFC3339, m.Due)
	if err != nil || time.Until(due) < 15*time.Second || m.Health != "on_track" || m.JudgeAgentID != o.lead || *m.Last.Observations[0].Value != 220 {
		t.Fatal("invalid baseline or review commitment")
	}
	// This driver only mutates the simulated source. No messages or review requests.
	o.must("POST", fmt.Sprintf("/api/apps/campaign/market?project_id=%s&install_id=%d", url.QueryEscape(o.project), apps["campaign"]), map[string]any{}, nil)
	breach := o.until(id, 4*time.Minute, "autonomous review", func(b Bundle) bool { return b.Mission.Last != nil && b.Mission.Last.Request != m.Last.Request })
	n := breach.Mission
	at, err := time.Parse(time.RFC3339, n.Last.At)
	if err != nil || at.Before(due.Add(-10*time.Second)) || n.Health != "off_track" || n.Status != statusRunning || n.Notice != 0 || *n.Last.Observations[0].Value != 140 || n.Due <= m.Due {
		t.Fatal("expected a fresh scheduled breach assessment and a renewed commitment")
	}
}
func ptrSales(n float64) *float64 { return &n }

func TestScenario_BusinessEvents(t *testing.T) {
	o := newOperator(t)
	var apps map[string]int64
	if json.Unmarshal([]byte(os.Getenv("APTEVA_TEST_INSTALLS")), &apps) != nil || apps["campaign"] == 0 {
		t.Fatal("requires simulator")
	}
	var started struct{ Mission Mission }
	o.must("POST", o.app("/missions"), map[string]any{
		"title": "Bakery event monitoring", "mode": continuous, "lead_agent_id": o.lead,
		"outcome":       "Monitor the simulated bakery yourself. Take a baseline now. Schedule a regular check in one hour. Reassess immediately when Missions alerts you to a business event, keeping your original checkpoint. Record a corrective recommendation when sales drop. No polling, direct subscriptions, specialist or external actions.",
		"review_policy": ReviewPolicy{Events: []ReviewEvent{{Source: apps["campaign"], Topic: "sales.changed"}}},
		"objectives":    []Objective{{Statement: "At least 200 paid orders per week", Source: "campaign_sales", Window: "7 days", Comparison: "gte", Target: ptrSales(200)}},
	}, &started)
	id := started.Mission.ID
	t.Cleanup(func() { o.cleanUp(id) })
	baseline := o.until(id, 3*time.Minute, "baseline", func(b Bundle) bool { return b.Mission.Last != nil })
	deadline, err := time.Parse(time.RFC3339, baseline.Mission.Due)
	if err != nil || time.Until(deadline) < 15*time.Minute || baseline.Mission.Health != "on_track" {
		t.Fatal("expected healthy baseline and distant checkpoint")
	}
	publish := func(phase string) {
		o.must("POST", fmt.Sprintf("/api/apps/campaign/market?phase=%s&project_id=%s&install_id=%d", phase, url.QueryEscape(o.project), apps["campaign"]), map[string]any{}, nil)
	}
	for i, phase := range []string{"drop", "restore"} {
		publish(phase)
		publish(phase)
		b := o.until(id, 4*time.Minute, phase, func(b Bundle) bool { return len(b.Reviews) >= i+2 })
		m := b.Mission
		if m.Status != statusRunning || m.Last.Trigger != "sales.changed" || m.Health != []string{"off_track", "on_track"}[i] || m.Due != baseline.Mission.Due && m.Standing != baseline.Mission.Due || eventCount(b.Events, "business_event") != i+1 || !time.Now().Before(deadline) {
			t.Fatal("missed event, repeated review, or lost checkpoint")
		}
	}
}
