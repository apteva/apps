package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func TestBudgetCalendarAndLifetime(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(map[string]any{"budget_tokens": 1000, "recurring_budget": RecurringBudget{Period: "month", Tokens: 80, HardStop: true}})
	db := f.app.store.db
	if f.p.sentTo(lead, "Stop at the recurring cap") != 1 || f.p.sentTo(lead, "Nothing stops the mission") != 0 {
		t.Fatal("contradictory budget guidance")
	}
	for _, row := range []struct {
		hour string
		n    int
	}{{"2024-02-29T23", 100}, {"2024-03-01T00", 45}, {"2024-03-31T23", 36}, {"2024-04-01T00", 10}} {
		if _, err := db.Exec("INSERT INTO mission_usage_hours(mission_id,hour,tokens,cost_usd) VALUES(?,?,?,?)", id, row.hour, row.n, float64(row.n)/10); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("UPDATE mission_budgets SET tokens_used=191 WHERE mission_id=?", id); err != nil {
		t.Fatal(err)
	}
	m := f.mission(id)
	march := time.Date(2024, 3, 31, 23, 59, 59, 0, time.UTC)
	before, err := f.app.store.budget(m, march)
	if err != nil || before.Period.TokensUsed != 81 || !before.periodHold() || before.Over {
		t.Fatalf("invalid independent limits %+v %v", before, err)
	}
	after, err := f.app.store.budget(m, march.Add(time.Second))
	if err != nil || after.periodHold() || after.Period.TokensUsed != 10 || after.TokensUsed != 191 || after.BudgetTokens != 1000 {
		t.Fatal("calendar reset changed lifetime totals")
	}
	m.Recurring = &RecurringBudget{Period: "week", USD: 3}
	weekly, err := f.app.store.periodUsage(m, march)
	if err != nil || !weekly.Over || weekly.TokensUsed != 36 || weekly.From != "2024-03-25T00:00:00Z" {
		t.Fatal("incorrect UTC week")
	}
	start, end := periodBounds("day", march.In(time.FixedZone("summer", 7200)))
	if start.Day() != 31 || end.Day() != 1 || end.Sub(start) != 24*time.Hour {
		t.Fatal("wrong UTC day")
	}
}

func TestMetricInputsAndVerifiedTrend(t *testing.T) {
	for agg, want := range map[string]float64{"sum": 14, "mean": 3.5, "min": 1, "max": 7, "ratio": 0.2, "percent": 20} {
		x := Observation{}
		if agg == "ratio" || agg == "percent" {
			n, d := 2.0, 10.0
			x.Numerator = &n
			x.Denominator = &d
		} else {
			x.Samples = []float64{1, 2, 4, 7}
		}
		if err := (Objective{Aggregation: agg}).calculate(&x); err != nil || *x.Value != want {
			t.Fatalf("%s %v", agg, err)
		}
	}
	f := newFixture(t)
	id := f.ongoing(map[string]any{"objectives": []any{map[string]any{"statement": "Conversion", "source": "ledger", "target": 20, "comparison": "gte", "aggregation": "percent"}}, "judge_agent_id": judge})
	due := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	submit := func(key, corrects string, n, d int) {
		r := reading(id, key, 0)
		r["next_review_at"] = due
		r["corrects"] = corrects
		r["observations"] = []any{map[string]any{"objective": 1, "numerator": n, "denominator": d, "evidence": "source report"}}
		f.must(lead, "mission_review", r)
	}
	decide := func(key, decision string) {
		f.must(judge, "mission_review", map[string]any{"mission_id": id, "agreement_revision": 1, "request_id": "judge-" + key, "review_request_id": key, "decision": decision, "summary": "reviewed"})
	}
	submit("bad", "", 75, 100)
	decide("bad", "reject")
	submit("a", "", 22, 100)
	if len(f.review(id).Trends) != 0 {
		t.Fatal("unverified reading in trend")
	}
	decide("a", "verify")
	submit("b", "", 15, 100)
	decide("b", "verify")
	submit("c", "b", 14, 100)
	decide("c", "verify")
	tr := f.review(id).Trends[0]
	if len(tr.Points) != 2 || math.Abs(*tr.Delta+8) > 1e-8 {
		t.Fatal("missing correction or incorrect delta")
	}
	submit("d", "", 0, 0)
	decide("d", "verify")
	b := f.review(id)
	if b.Mission.Health != unknown || b.Trends[0].Delta != nil || len(b.Reviews) != 10 {
		t.Fatal("zero denominator or lost history")
	}
}

func TestSourceDeliveryIdentityAndReplay(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(map[string]any{"review_policy": ReviewPolicy{Events: []ReviewEvent{{Source: 47, Topic: "sales.changed"}}}})
	r := reading(id, "baseline", 221)
	r["trigger"] = "sales.changed"
	f.must(lead, "mission_review", r)
	if f.mission(id).Last.Trigger != "" {
		t.Fatal("agent manufactured a business signal")
	}
	e := sdk.Event{Event: sdk.AppBusDeliveryEvent, ProjectID: testProject, SourceInstallID: 47, DeliveryID: "one", Data: map[string]any{"revision": float64(1), "subscription_key": fmt.Sprintf("mission.%d.0", id), "event_id": "stable", "topic": "sales.changed", "data": "private payload"}}
	deliver := func(event sdk.Event) {
		t.Helper()
		if err := f.app.businessEvent(f.ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	other := e
	other.ProjectID = "different"
	if f.app.businessEvent(f.ctx, other) == nil {
		t.Fatal("cross-project delivery")
	}
	other = e
	other.SourceInstallID++
	deliver(other)
	if f.mission(id).Signal != "" {
		t.Fatal("untrusted source")
	}
	deliver(e)
	e.DeliveryID = "retry"
	deliver(e)
	if f.p.sentTo(lead, "Business event") != 1 || f.p.sentTo(lead, "private payload") != 0 {
		t.Fatal("wrong delivery count or leaked message")
	}
	r["request_id"] = "early"
	f.must(lead, "mission_review", r)
	deliver(e)
	if f.mission(id).Signal != "" || f.mission(id).Last.Trigger != "sales.changed" {
		t.Fatal("replayed after consumption")
	}
	for _, op := range []string{"pause", "resume"} {
		if err := f.app.control(f.ctx, f.mission(id), op, controlBody{}); err != nil {
			t.Fatal(err)
		}
		e.Data["event_id"] = op
		deliver(e)
		if f.mission(id).Signal != "" {
			t.Fatal("retired subscription accepted")
		}
	}
	var revision int
	if err := f.app.store.db.QueryRow("SELECT revision FROM mission_subscriptions WHERE mission_id=?", id).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	e.Data["revision"] = float64(revision)
	deliver(e)
	if f.mission(id).Signal == "" {
		t.Fatal("new subscription ignored")
	}
	f.change(Change{ID: id, Action: "end", Reason: "Close"})
	e.Data["event_id"] = "after"
	deliver(e)
	if f.mission(id).Due != "" || f.mission(id).Signal != "" {
		t.Fatal("closed mission still has a signal")
	}
}

func TestNamedFollowUpsPersistAndRetire(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	t0 := time.Now().UTC()
	r := reading(id, "first", 232)
	early := t0.Add(time.Minute).Format(time.RFC3339)
	later := t0.Add(15 * time.Minute).Format(time.RFC3339)
	r["follow_ups"] = []Checkpoint{{"stock", later}, {"checkout", early}}
	f.must(lead, "mission_review", r)
	commitments := f.must(lead, "mission_commitments", nil)["commitments"].([]any)
	if len(commitments) != 3 || commitments[0].(map[string]any)["name"] != "checkout" || f.mission(id).Due != early {
		t.Fatal("lost earliest obligation")
	}
	r["request_id"] = "slip"
	r["follow_ups"] = []Checkpoint{{"checkout", later}}
	if _, err := f.call(lead, "mission_review", r); err == nil {
		t.Fatal("postponed commitment")
	}
	m := f.mission(id)
	if err := m.mergeCheckpoints(&Assessment{}, t0.Add(2*time.Minute)); err != nil || len(m.Checkpoints) != 1 || m.Checkpoints[0].Name != "stock" {
		t.Fatal("consumed unrelated checkpoint")
	}
	f.change(Change{ID: id, Action: "reassign", Lead: outsider, Reason: "Coverage"})
	if len(f.mission(id).Checkpoints) != 2 {
		t.Fatal("handover lost checkpoints")
	}
	f.change(Change{ID: id, Action: "end", Reason: "Close"})
	if len(f.mission(id).Checkpoints) != 0 {
		t.Fatal("late checks remain")
	}
}

func TestEscalationProjectionAndRetry(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	m := f.mission(id)
	for _, minutes := range []int{31, 31, 121, 121} {
		if err := f.checkOverdue(m, time.Now().Add(time.Duration(minutes)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	var raw string
	if err := f.app.store.db.QueryRowContext(context.Background(), "SELECT group_concat(payload) FROM mission_outbox WHERE topic='mission.review_escalated' AND project_id=?", testProject).Scan(&raw); err != nil || !json.Valid([]byte(raw)) || strings.Contains(raw, "bakery") {
		t.Fatal("duplicate, missing or unsafe notification", raw, err)
	}
}

func TestDailyLocalAgreement(t *testing.T) {
	p := &ReviewPolicy{Timezone: "Europe/Madrid", DailyAt: "02:30"}
	for from, want := range map[string]string{
		"2026-03-28T22:00:00Z": "2026-03-29T01:00:00Z",
		"2026-03-29T01:17:00Z": "2026-03-30T00:30:00Z",
		"2026-10-24T23:59:00Z": "2026-10-25T00:30:00Z",
		"2026-10-25T00:31:00Z": "2026-10-26T01:30:00Z",
	} {
		now, _ := time.Parse(time.RFC3339, from)
		got, err := p.nextDaily(now)
		if err != nil || got.Format(time.RFC3339) != want {
			t.Errorf("%s got %v want %s %v", from, got, want, err)
		}
		m := Mission{Plan: Plan{Policy: p}}
		if m.assess(&Assessment{Next: got.Add(time.Minute).Format(time.RFC3339)}, now) == nil {
			t.Fatal("daily checkpoint postponed")
		}
	}
}

func TestCurrentBreachOutranksMissingSource(t *testing.T) {
	now := time.Now().UTC()
	m := Mission{Mode: continuous, Status: statusRunning, Plan: Plan{Objectives: []Objective{{Lag: 5}, {Lag: 60}}}}
	at := now.Add(-15 * time.Minute).Format(time.RFC3339)
	m.Last = &Assessment{Next: now.Add(time.Hour).Format(time.RFC3339), Health: "off_track", Observations: []Observation{
		{Objective: 1, ObservedAt: at, Health: "on_track"}, {Objective: 2, ObservedAt: at, Health: "off_track"},
	}}
	m.refreshHealth(now)
	if m.Health != "off_track" {
		t.Fatal("missing data hid a verified breach")
	}
	m.refreshHealth(now.Add(50 * time.Minute))
	if m.Health != unknown {
		t.Fatal("expired readings still treated as verified")
	}
}

func TestReviewStateSurvivesRemountAndPause(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(map[string]any{"review_policy": ReviewPolicy{Grace: 30, Escalate: 120}})
	first := reading(id, "baseline", 225)
	f.must(lead, "mission_review", first)
	extra := reading(id, "early", 198)
	extra["next_review_at"] = time.Now().UTC().Add(20 * time.Minute).Format(time.RFC3339)
	extra["follow_ups"] = []Checkpoint{{"stock", time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339)}}
	f.must(lead, "mission_review", extra)
	remount := func() {
		t.Helper()
		if err := f.app.OnUnmount(f.ctx); err != nil {
			t.Fatal(err)
		}
		f.app = &App{}
		if err := f.app.OnMount(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	remount()
	b := f.review(id)
	if b.Mission.Health != "off_track" || len(b.Reviews) != 2 || len(b.Trends) != 1 || *b.Trends[0].Delta != -27 {
		t.Fatal("verified history lost on remount")
	}
	for _, op := range []string{"pause", "resume"} {
		if err := f.app.control(f.ctx, f.mission(id), op, controlBody{}); err != nil {
			t.Fatal(err)
		}
		remount()
		m := f.mission(id)
		if m.Standing != first["next_review_at"] || len(m.Checkpoints) != 1 || m.Checkpoints[0].Name != "stock" {
			t.Fatal("future reviews lost on " + op)
		}
	}
	m := f.mission(id)
	if m.Health != unknown || !m.NeedsBaseline {
		t.Fatal("resume requires a fresh review")
	}
	for _, minutes := range []int{31, 31, 121, 121} {
		if err := f.checkOverdue(f.mission(id), time.Now().Add(time.Duration(minutes)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		remount()
	}
	count := 0
	for _, e := range f.review(id).Events {
		if e.Kind == "review_overdue" {
			count++
		}
	}
	if count != 2 {
		t.Fatal("restart changed overdue reminder count", count)
	}
}
