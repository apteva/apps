//go:build scenario

package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"slices"
	"testing"
	"time"
)

func (o *operator) create(plan map[string]any) *Mission {
	o.t.Helper()
	if _, ok := plan["lead_agent_id"]; !ok {
		plan["lead_agent_id"] = o.lead
	}
	var b Bundle
	o.must("POST", o.app("/missions"), plan, &b)
	if b.Mission == nil || b.Mission.ID < 1 {
		o.t.Fatal("no mission")
	}
	o.t.Cleanup(func() { o.cleanUp(b.Mission.ID) })
	return b.Mission
}

func (o *operator) confirm(c Change) *Mission {
	o.t.Helper()
	path := fmt.Sprintf("/missions/%d/change-", c.ID)
	var preview struct {
		Change       Change
		Confirmation string
	}
	o.must("POST", o.app(path+"preview"), c, &preview)
	if preview.Confirmation == "" || preview.Change.Action != c.Action {
		o.t.Fatal("missing change preview")
	}
	preview.Change.Token = preview.Confirmation
	var receipt struct {
		Mission *Mission
		Applied bool
		Already bool `json:"already_applied"`
	}
	o.must("POST", o.app(path+"apply"), preview.Change, &receipt)
	if !receipt.Applied || receipt.Mission == nil {
		o.t.Fatal("missing receipt")
	}
	o.must("POST", o.app(path+"apply"), preview.Change, &receipt)
	if !receipt.Already {
		o.t.Fatal("lost acknowledgement replayed a change")
	}
	return receipt.Mission
}

func TestScenario_MissionLifecycle(t *testing.T) {
	o := newOperator(t)
	first := o.create(map[string]any{"outcome": "Inspect our simulated bakery using the sales source yourself. Document the seven-day order count and compare it to 200. No specialists. On a correction re-read the source and verify the affected check.", "checks": []CheckInput{{Statement: "Document weekly paid orders", Weight: 75}, {Statement: "Record the difference from 200", Weight: 25}}})
	completed := func(b Bundle) bool { return b.Mission.Status == statusDone && b.Mission.Report != "" }
	old := o.until(first.ID, 4*time.Minute, "verified delivery", completed)
	reopened := o.confirm(Change{ID: first.ID, Action: "reopen", Reset: []int{2}, Reason: "Recheck the comparison. The count was reverified."})
	if reopened.Percent != 75 || reopened.Round != 2 || reopened.FinishedAt != "" {
		t.Fatal("incorrect retained score")
	}
	if status, _ := o.call("POST", o.app(fmt.Sprintf("/missions/%d/verdict", first.ID)), map[string]any{"round": 1, "check": 2, "percent": 100, "reason": "old"}, nil); status < 400 {
		t.Fatal("old round accepted")
	}
	corrected := o.until(first.ID, 4*time.Minute, "verified correction", completed)
	if len(corrected.Changes) != 1 || corrected.Changes[0].Prior.Report != old.Mission.Report || corrected.Mission.Percent != 100 {
		t.Fatal("lost archived report")
	}
	objective := Objective{Statement: "Weekly paid orders", Comparison: "gte", Target: ptrSales(200), Source: "campaign_sales"}
	follow := o.create(map[string]any{"status": "draft", "mode": continuous, "predecessor_mission_id": first.ID, "max_agents": 1, "objectives": []Objective{objective}, "outcome": "Monitor the simulated bakery yourself hourly. Verify paid orders after every agreement change. Record breaches and recommend a remedy only. No external actions."})
	if follow.Due != "" || follow.ID == first.ID || follow.Predecessor != first.ID {
		t.Fatal("incorrect follow-up draft")
	}
	o.control(follow.ID, "launch", map[string]any{"revision": follow.DraftRevision})
	o.until(follow.ID, 4*time.Minute, "healthy oversight", func(b Bundle) bool { return b.Mission.Health == "on_track" })
	objective.Target = ptrSales(250)
	o.confirm(Change{ID: follow.ID, Action: "amend", Objectives: []Objective{objective}, Reason: "Raise weekly target"})
	o.until(follow.ID, 4*time.Minute, "new target breached", func(b Bundle) bool { return b.Mission.Health == "off_track" && b.Mission.Revision == 2 })
	child := o.create(map[string]any{"parent_mission_id": follow.ID, "lead_agent_id": o.judge, "outcome": "Independently verify how many extra orders the simulated bakery needs to reach 250 per week. Read current sales and show your arithmetic. No external actions or specialists.", "checks": []CheckInput{{Statement: "Record the verified gap in orders."}}})
	o.until(child.ID, 4*time.Minute, "linked initiative", completed)
	b := o.read(follow.ID)
	if b.Mission.Health != "off_track" || len(b.Related) != 1 || b.Related[0].ID != child.ID {
		t.Fatal("child completion affected oversight")
	}
	o.control(follow.ID, "pause", map[string]any{})
	o.confirm(Change{ID: follow.ID, Action: "reassign", Lead: o.judge, Reason: "Transfer coverage"})
	o.control(follow.ID, "resume", map[string]any{})
	o.until(follow.ID, 4*time.Minute, "new owner assessed", func(b Bundle) bool {
		return b.Mission.Last != nil && b.Mission.Last.Actor == o.judge && b.Mission.Health == "off_track"
	})
	ended := o.confirm(Change{ID: follow.ID, Action: "end", Reason: "Transfer to operator with unresolved order shortfall."})
	if ended.Status != statusDone || ended.Due != "" || ended.Health != "off_track" || o.read(first.ID).Mission.Report != corrected.Mission.Report {
		t.Fatal("incorrect handover")
	}
}

func TestScenario_MetricsAndLimits(t *testing.T) {
	o := newOperator(t)
	var apps map[string]int64
	if json.Unmarshal([]byte(os.Getenv("APTEVA_TEST_INSTALLS")), &apps) != nil || apps["campaign"] == 0 {
		t.Fatal("requires simulator")
	}
	m := o.create(map[string]any{
		"title": "Conversion monitoring", "mode": continuous,
		"outcome":          "Monitor the simulated bakery's weekly conversion yourself. Use the sales simulator. Take a baseline now. Set the regular review for one hour from the baseline. Add two named follow-ups, checkout in 20 minutes and stock in 30 minutes. Use the source clock. Reassess upon a business signal. Preserve the existing review and follow-up times. No external actions, no polling.",
		"review_policy":    ReviewPolicy{Events: []ReviewEvent{{Source: apps["campaign"], Topic: "sales.changed"}}},
		"objectives":       []Objective{{Statement: "Convert at least 20 percent of visits", Measure: "paid orders divided by visits", Aggregation: "percent", Target: ptrSales(20), Unit: "%", Comparison: "gte", Window: "7 days", Source: "campaign_sales", Lag: 60}},
		"recurring_budget": RecurringBudget{Period: "month", Tokens: 2000000, HardStop: true},
	})
	b := o.until(m.ID, 4*time.Minute, "verified conversion", func(b Bundle) bool { return b.Mission.Last != nil })
	initial := b.Mission
	if initial.Health != "on_track" || len(initial.Checkpoints) != 2 || initial.Due != initial.Checkpoints[0].Due || initial.Last.Next <= initial.Checkpoints[1].Due || len(b.Trends) != 1 || *b.Trends[0].Points[0].Value != 22 {
		t.Fatalf("expected 22%% and two earlier checkpoints, got %v %v", initial.Health, initial.Checkpoints)
	}
	o.must("POST", fmt.Sprintf("/api/apps/campaign/market?phase=drop&project_id=%s&install_id=%d", url.QueryEscape(o.project), apps["campaign"]), map[string]any{}, nil)
	b = o.until(m.ID, 4*time.Minute, "new conversion", func(b Bundle) bool { return b.Mission.Health == "off_track" })
	tr := b.Trends[0]
	if len(tr.Points) != 2 || tr.Delta == nil || math.Abs(*tr.Delta+8) > 1e-8 || !slices.Equal(initial.Checkpoints, b.Mission.Checkpoints) {
		t.Fatal("trend or named follow-ups lost")
	}
	b = o.until(m.ID, 2*time.Minute, "compute accounted", func(b Bundle) bool { return b.Budget.Period != nil && b.Budget.Period.TokensUsed > 0 })
	o.control(m.ID, "limits", map[string]any{"recurring_budget": RecurringBudget{Period: "month", Tokens: 1, HardStop: true}})
	held := o.read(m.ID)
	if held.Mission.Status != statusWaiting || held.Mission.WaitingReason != "recurring_budget" || held.Mission.Due != "" || held.Budget.TokensUsed < b.Budget.TokensUsed {
		t.Fatal("missing recurring hold")
	}
	if status, _ := o.call("POST", o.app(fmt.Sprintf("/missions/%d/resume", m.ID)), nil, nil); status < 400 {
		t.Fatal("resumed with exhausted cap")
	}
	o.control(m.ID, "limits", map[string]any{"recurring_budget": RecurringBudget{Period: "week", Tokens: 2000000}})
	if o.read(m.ID).Mission.Status != statusWaiting {
		t.Fatal("limits silently resumed work")
	}
	o.confirm(Change{ID: m.ID, Action: "end", Reason: "Close measurement pilot."})
}

// Stop only the disposable lead after the baseline. The watcher must keep
// detecting missed slots even without model activity or a functioning owner.
func TestScenario_MissedReview(t *testing.T) {
	o := newOperator(t)
	m := o.create(map[string]any{
		"title": "Review coverage drill", "mode": continuous,
		"outcome":              "Monitor the simulated bakery yourself. Take a baseline now and check again in one minute. Use the sales simulator clock. No polling, direct subscriptions or external actions.",
		"review_policy":        ReviewPolicy{Grace: 1, Escalate: 2},
		"objectives":           []Objective{{Statement: "At least 200 paid orders per week", Source: "campaign_sales", Window: "7 days", Comparison: "gte", Target: ptrSales(200)}},
		"max_interval_minutes": 2,
	})
	b := o.until(m.ID, 4*time.Minute, "baseline", func(b Bundle) bool { return b.Mission.Last != nil })
	o.must("POST", fmt.Sprintf("/api/instances/%d/stop", o.lead), nil, nil)
	due, err := time.Parse(time.RFC3339, b.Mission.Due)
	if err != nil {
		t.Fatal(err)
	}
	o.until(m.ID, 6*time.Minute, "single escalation", func(b Bundle) bool {
		if !open(b.Mission) || b.Mission.Status != statusRunning || len(b.Reviews) != 1 {
			t.Fatal("unexpected closure or simulated review")
		}
		if b.Mission.Notice > 0 && time.Now().Before(due.Add(time.Minute)) {
			t.Fatal("premature nudge")
		}
		return b.Mission.Notice == 2
	})
	missed := o.stays(m.ID, 65*time.Second, "no repeated escalation", func(b Bundle) bool {
		return b.Mission.Notice == 2 && b.Mission.Health == unknown && b.Mission.Freshness == "overdue"
	})
	if eventCount(missed.Events, "review_overdue") != 2 {
		t.Fatal("expected one reminder and one escalation")
	}
	o.confirm(Change{ID: m.ID, Action: "reassign", Lead: o.judge, Reason: "Original lead unavailable"})
	o.until(m.ID, 4*time.Minute, "coverage recovered", func(b Bundle) bool {
		return b.Mission.Notice == 0 && b.Mission.Health == "on_track" && b.Mission.Last.Actor == o.judge
	})
}

func TestScenario_SharedLead(t *testing.T) {
	o := newOperator(t)
	var apps map[string]int64
	if json.Unmarshal([]byte(os.Getenv("APTEVA_TEST_INSTALLS")), &apps) != nil || apps["campaign"] == 0 {
		t.Fatal("requires simulator")
	}
	primary := o.create(map[string]any{
		"title": "Orders oversight", "mode": continuous,
		"outcome":    "Monitor the simulated bakery's weekly paid orders yourself. Set your first return for 30 minutes from now. Keep this commitment while handling other responsibilities. Do not poll, subscribe directly or perform external actions.",
		"objectives": []Objective{{Statement: "Maintain 200 paid orders", Target: ptrSales(200), Comparison: "gte", Source: "campaign_sales"}},
	})
	first := o.until(primary.ID, 3*time.Minute, "order commitment", func(b Bundle) bool { return b.Mission.Health == "on_track" })
	other := o.create(map[string]any{
		"title": "Independent conversion review", "mode": continuous, "judge_agent_id": o.judge,
		"outcome":       "Monitor our simulated bakery's conversion hourly. Use the sales simulator. Reassess upon a business signal, preserving all earlier commitments. No polling, direct subscriptions or external actions. Document any missing measurement with its cause. The reviewer should check the simulator independently and verify accurate reports even when the measure is undefined.",
		"review_policy": ReviewPolicy{Events: []ReviewEvent{{Source: apps["campaign"], Topic: "sales.changed"}}},
		"objectives":    []Objective{{Statement: "Convert at least 20 percent of visits", Measure: "paid orders divided by visits", Aggregation: "percent", Target: ptrSales(20), Unit: "%", Comparison: "gte", Window: "7 days", Source: "campaign_sales"}},
	})
	b := o.until(other.ID, 4*time.Minute, "verified independent baseline", func(b Bundle) bool { return b.Mission.Health == "on_track" && b.Mission.Pending == nil })
	if b.Mission.Due <= first.Mission.Due || b.Reviews[0].Actor != o.judge || b.Reviews[0].Decision != "verify" {
		t.Fatal("independent verdict or earlier obligation missing")
	}
	o.must("POST", fmt.Sprintf("/api/apps/campaign/market?phase=empty&project_id=%s&install_id=%d", url.QueryEscape(o.project), apps["campaign"]), map[string]any{}, nil)
	missing := o.until(other.ID, 4*time.Minute, "verified absence of data", func(b Bundle) bool {
		return b.Mission.Last != nil && b.Mission.Last.Trigger == "sales.changed" && b.Mission.Pending == nil
	})
	if missing.Mission.Health != unknown || missing.Reviews[0].Actor != o.judge || missing.Trends[0].Delta != nil || missing.Mission.Last.Observations[0].Value != nil {
		t.Fatal("zero denominator produced a measurement")
	}
	o.confirm(Change{ID: other.ID, Action: "end", Reason: "Close conversion pilot with missing data"})
	preserved := o.read(primary.ID)
	if preserved.Mission.Status != statusRunning || preserved.Mission.Due != first.Mission.Due || len(preserved.Reviews) != 1 {
		t.Fatal("unrelated obligation disturbed")
	}
}
