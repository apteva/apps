package main

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func ms(t *testing.T, value string, loc *time.Location) int64 {
	t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04", value, loc)
	if err != nil {
		t.Fatal(err)
	}
	return at.UnixMilli()
}

func goalEvent(t *testing.T, db *sql.DB, topic string, at int64, props string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO events(ts,project_id,app,topic,source,props) VALUES(?,'p1','shop',?,'track',?)`, at, topic, props); err != nil {
		t.Fatal(err)
	}
}

func goalWith(t *testing.T, ctx *sdk.AppCtx, target ObjectiveTarget) *Objective {
	t.Helper()
	o, err := createObjective(ctx.AppDB(), "p1", ObjectiveWrite{Name: "Goal", Targets: []ObjectiveTarget{target}})
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func countTarget(repeat string, value float64) ObjectiveTarget {
	return ObjectiveTarget{Name: "Signups", TargetValue: value, Unit: "count", Direction: "at_least", Repeat: repeat,
		Query: ObjectiveMetricQuery{Aggregation: "count", Topic: "signup"}}
}

func TestRepeatPeriodsFollowTheCalendar(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	for _, c := range []struct{ repeat, at, start, end string }{
		{"week", "2026-12-27 23:30", "2026-12-21 00:00", "2026-12-28 00:00"},
		{"month", "2026-02-28 12:00", "2026-02-01 00:00", "2026-03-01 00:00"},
		{"month", "2026-03-31 23:59", "2026-03-01 00:00", "2026-04-01 00:00"}, // clocks change inside
		{"quarter", "2026-12-31 23:59", "2026-10-01 00:00", "2027-01-01 00:00"},
		{"quarter", "2026-05-10 08:00", "2026-04-01 00:00", "2026-07-01 00:00"},
		{"year", "2026-01-01 00:00", "2026-01-01 00:00", "2027-01-01 00:00"},
	} {
		start, end := repeatPeriod(c.repeat, paris, ms(t, c.at, paris))
		if start != ms(t, c.start, paris) || end != ms(t, c.end, paris) {
			t.Errorf("%s at %s: %s to %s", c.repeat, c.at, time.UnixMilli(start).In(paris), time.UnixMilli(end).In(paris))
		}
	}
}

func TestGoalPeriodCanBeGivenAsDaysInATimezone(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	target := countTarget("", 5)
	target.Timezone, target.FirstDay, target.LastDay = "America/New_York", "2026-12-01", "2026-12-31"
	got := goalWith(t, ctx, target).Targets[0]
	ny, _ := time.LoadLocation("America/New_York")
	if got.PeriodStart != ms(t, "2026-12-01 00:00", ny) || got.PeriodEnd != ms(t, "2027-01-01 00:00", ny) {
		t.Fatalf("period %d to %d", got.PeriodStart, got.PeriodEnd)
	}
	for _, bad := range []func(*ObjectiveTarget){
		func(t *ObjectiveTarget) { t.LastDay = "2026-11-30" },
		func(t *ObjectiveTarget) { t.FirstDay = "1 Dec" },
		func(t *ObjectiveTarget) { t.FirstDay, t.LastDay = "", "" },
		func(t *ObjectiveTarget) { t.Repeat = "daily" },
	} {
		wrong := target
		bad(&wrong)
		if _, err := createObjective(ctx.AppDB(), "p1", ObjectiveWrite{Name: "Bad", Targets: []ObjectiveTarget{wrong}}); err == nil {
			t.Errorf("accepted %+v", wrong)
		}
	}
}

func TestRepeatingGoalKeepsFinishedPeriods(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	now := time.Now().UTC()
	thisMonth := startOfMonth(now)
	month := func(back int) time.Time { return thisMonth.AddDate(0, -back, 0) }
	for back, n := range map[int]int{3: 1, 2: 4, 1: 2} {
		for i := 0; i < n; i++ {
			goalEvent(t, db, "signup", month(back).Add(time.Hour).UnixMilli(), `{}`)
		}
	}
	target := countTarget("month", 2)
	target.FirstDay = month(3).AddDate(0, 0, 9).Format("2006-01-02") // any day of the first month
	o := goalWith(t, ctx, target)
	got := o.Targets[0]
	if got.PeriodStart != thisMonth.UnixMilli() || got.RepeatFrom != month(3).UnixMilli() {
		t.Fatalf("current period %d from %d", got.PeriodStart, got.RepeatFrom)
	}
	record := func(at int64) []TargetPeriod {
		t.Helper()
		if err := recordGoalPeriods(context.Background(), ctx, "p1", at); err != nil {
			t.Fatal(err)
		}
		again, err := getObjective(db, "p1", o.ID)
		if err != nil {
			t.Fatal(err)
		}
		return again.Targets[0].History
	}
	history := record(now.UnixMilli())
	if len(history) != 3 {
		t.Fatalf("history %+v", history)
	}
	for i, want := range []struct {
		actual float64
		met    bool
	}{{1, false}, {4, true}, {2, true}} {
		if history[i].ActualValue == nil || *history[i].ActualValue != want.actual || history[i].Achieved != want.met {
			t.Errorf("period %d: %+v", i, history[i])
		}
	}

	// Raising the target does not rewrite what past periods were judged on.
	edit := *o
	edit.Targets[0].TargetValue = 100
	updated, err := updateObjective(db, "p1", o.ID, ObjectiveWrite{Name: "Goal", Targets: edit.Targets})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Targets[0].RepeatFrom != month(3).UnixMilli() {
		t.Error("editing moved the first period")
	}
	history = record(now.UnixMilli())
	if len(history) != 3 || !history[1].Achieved || history[1].TargetValue != 2 {
		t.Errorf("after raising the target: %+v", history)
	}

	// Measuring something else measures past periods again instead of mixing.
	goalEvent(t, db, "trial", month(1).Add(time.Hour).UnixMilli(), `{}`)
	updated.Targets[0].Query.Topic = "trial"
	if _, err := updateObjective(db, "p1", o.ID, ObjectiveWrite{Name: "Goal", Targets: updated.Targets}); err != nil {
		t.Fatal(err)
	}
	history = record(now.UnixMilli())
	if len(history) != 3 || *history[1].ActualValue != 0 || *history[2].ActualValue != 1 {
		t.Errorf("after changing the measurement: %+v", history)
	}
}

func TestLateEventsUpdateARecentPeriodOnly(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	target := countTarget("week", 1)
	target.Timezone = "UTC"
	target.RepeatFrom = 1
	target.PeriodStart, target.PeriodEnd = repeatPeriod("week", time.UTC, time.Now().UnixMilli())
	closed := target.PeriodStart
	previous, _ := repeatPeriod("week", time.UTC, closed-1)
	hour := time.Hour.Milliseconds()
	target.RepeatFrom = previous
	at := func(measured, now int64, status string) int {
		return len(duePeriods(target, map[int64]TargetPeriod{previous: {PeriodStart: previous, MeasuredAt: measured, Status: status}}, now))
	}
	if n := len(duePeriods(target, nil, closed)); n != 1 {
		t.Errorf("a period that just ended: %d due", n)
	}
	if n := at(closed, closed+hour/2, "ok"); n != 0 {
		t.Errorf("measured half an hour ago: %d due", n)
	}
	if n := at(closed, closed+2*hour, "ok"); n != 1 {
		t.Errorf("late events within three days: %d due", n)
	}
	if n := at(closed+73*hour, closed+100*hour, "ok"); n != 0 {
		t.Errorf("settled: %d due", n)
	}
	if n := at(closed+73*hour, closed+100*hour, "error"); n != 1 {
		t.Errorf("a failed period is tried again: %d due", n)
	}
	_ = ctx
}

func TestGoalHistoryIsHonestAboutDeletedEvents(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	if _, err := db.Exec(`INSERT INTO retention_policy(project_id,event_days,diagnostic_days,archive_days) VALUES('p1',7,30,30)`); err != nil {
		t.Fatal(err)
	}
	target := countTarget("month", 1)
	target.FirstDay = startOfMonth(time.Now().UTC()).AddDate(0, -2, 0).Format("2006-01-02")
	o := goalWith(t, ctx, target)
	if err := recordGoalPeriods(context.Background(), ctx, "p1", time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	o, _ = getObjective(db, "p1", o.ID)
	history := o.Targets[0].History
	if len(history) != 2 || history[0].Status != "error" || history[0].ActualValue != nil || !strings.Contains(history[0].Error, "7 days") {
		t.Fatalf("history %+v", history)
	}
}

func TestGoalHealth(t *testing.T) {
	const day = int64(86400000)
	value := func(v float64) *float64 { return &v }
	check := func(name, direction string, actual *float64, elapsedDays float64, state string, accumulates bool, want string, projected float64) {
		t.Helper()
		at := int64(elapsedDays * float64(day))
		p := TargetProgress{Status: "ok", Direction: direction, TargetValue: 100, ActualValue: actual, PeriodState: state, PeriodStart: 0, PeriodEnd: 30 * day, MeasuredAt: &at}
		if actual != nil {
			_, p.Achieved = objectiveCompletion(*actual, 100, direction)
		}
		setTargetHealth(&p, accumulates)
		if p.Health != want {
			t.Errorf("%s: %s, want %s", name, p.Health, want)
		}
		if projected > 0 && (p.ProjectedValue == nil || *p.ProjectedValue != projected) {
			t.Errorf("%s: projected %v", name, p.ProjectedValue)
		}
		if projected == 0 && p.ProjectedValue != nil {
			t.Errorf("%s: unexpected projection %v", name, *p.ProjectedValue)
		}
	}
	check("half way, half done", "at_least", value(50), 15, "active", true, "on_track", 100)
	check("half way, behind", "at_least", value(40), 15, "active", true, "behind", 80)
	check("already there", "at_least", value(120), 15, "active", true, "reached", 240)
	check("first day", "at_least", value(0), 1, "active", true, "early", 0)
	check("spending too fast", "at_most", value(60), 15, "active", true, "heading_over", 120)
	check("spending fine", "at_most", value(40), 15, "active", true, "on_track", 80)
	check("over the limit", "at_most", value(101), 15, "active", true, "over", 0)
	check("average meets it", "at_least", value(100), 15, "active", false, "met", 0)
	check("average does not", "at_least", value(99), 15, "active", false, "not_met", 0)
	check("ended short", "at_least", value(99), 30, "ended", true, "missed", 0)
	check("ended within limit", "at_most", value(99), 30, "ended", true, "reached", 0)
	check("no value", "at_least", nil, 15, "active", true, "no_data", 0)
	check("not started", "at_least", value(0), 0, "upcoming", true, "upcoming", 0)
}

func TestGoalOnASavedMetric(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	source := func(topic string) map[string]any {
		return map[string]any{"source": map[string]any{"topic": topic, "aggregation": "count"}}
	}
	for _, m := range []MetricDefinition{
		{Key: "conversion", Format: "percent", Expression: map[string]any{"op": "divide", "left": source("signup"), "right": source("visit")}},
		{Key: "net", Expression: map[string]any{"op": "subtract", "left": source("signup"), "right": source("cancel")}},
		{Key: "eur", Currency: "EUR", Expression: map[string]any{"source": map[string]any{"topic": "sale", "aggregation": "sum_money", "value": "props.cents", "currency_field": "props.currency", "amount_unit": "minor"}}},
	} {
		m.ProjectID, m.Label = "p1", m.Key
		if _, err := upsertMetricDefinition(db, m); err != nil {
			t.Fatal(err)
		}
	}
	target := func(metric, unit, currency string) ObjectiveTarget {
		return ObjectiveTarget{Name: metric, TargetValue: 3, Unit: unit, Currency: currency, Direction: "at_least", Repeat: "month", Query: ObjectiveMetricQuery{Metric: metric}}
	}
	measure := func(o *Objective) TargetProgress {
		t.Helper()
		progress, err := evaluateObjectiveWithPools(context.Background(), readPool(ctx), db, "p1", o.ID)
		if err != nil {
			t.Fatal(err)
		}
		return progress[0]
	}
	rate := goalWith(t, ctx, target("conversion", "percent", ""))
	if p := measure(rate); p.Health != "no_data" {
		t.Errorf("no visits yet: %s %s", p.Health, p.Error)
	}
	now := time.Now().UnixMilli()
	for i := 0; i < 25; i++ {
		goalEvent(t, db, "visit", now-1, `{}`)
	}
	goalEvent(t, db, "signup", now-1, `{}`)
	goalEvent(t, db, "sale", now-1, `{"cents":1250,"currency":"EUR"}`)
	if p := measure(rate); p.ActualValue == nil || *p.ActualValue != 4 || p.Health != "met" || p.ProjectedValue != nil {
		t.Errorf("1 of 25 is 4%%: %+v", p)
	}
	if p := measure(goalWith(t, ctx, target("net", "count", ""))); p.ActualValue == nil || *p.ActualValue != 1 || p.Health == "met" || p.Health == "not_met" {
		t.Errorf("a difference of totals has a pace: %+v", p)
	}
	if p := measure(goalWith(t, ctx, target("eur", "money", "EUR"))); p.ActualValue == nil || *p.ActualValue != 12.5 {
		t.Errorf("money metric: %+v", p)
	}
	for _, bad := range []ObjectiveTarget{target("eur", "count", ""), target("eur", "money", "USD"), target("conversion", "count", ""), target("missing", "count", "")} {
		if _, err := createObjective(db, "p1", ObjectiveWrite{Name: "Bad", Targets: []ObjectiveTarget{bad}}); err == nil {
			t.Errorf("accepted %s in %s %s", bad.Query.Metric, bad.Unit, bad.Currency)
		}
	}
	if user, err := metricUser(db, "p1", "conversion"); err != nil || !strings.Contains(user, "goal") {
		t.Errorf("a metric used by a goal can be deleted: %q %v", user, err)
	}
}

func TestMoneyMetricGoalAsksForItsExchangeRates(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	if _, err := upsertMetricDefinition(db, MetricDefinition{ProjectID: "p1", Key: "sales", Label: "Sales", Currency: "EUR", Expression: map[string]any{
		"source": map[string]any{"topic": "sale", "aggregation": "sum_money", "value": "props.cents", "currency_field": "props.currency", "amount_unit": "minor"}}}); err != nil {
		t.Fatal(err)
	}
	last := startOfMonth(time.Now().UTC()).AddDate(0, 0, -5)
	goalEvent(t, db, "sale", last.UnixMilli(), `{"cents":100,"currency":"USD"}`)
	target := ObjectiveTarget{Name: "Sales", TargetValue: 3, Unit: "money", Currency: "EUR", Direction: "at_least", Repeat: "month",
		FirstDay: last.Format("2006-01-02"), Query: ObjectiveMetricQuery{Metric: "sales"}}
	got := goalWith(t, ctx, target).Targets[0]
	needs, err := closedPeriodNeeds(db, "p1", got, time.Now().UnixMilli())
	if err != nil || len(needs) != 1 || needs[0].Base != "USD" || needs[0].Day != last.Format("2006-01-02") {
		t.Fatalf("needs %+v %v", needs, err)
	}
	// Without the rate the period is an error to retry, never a zero.
	if err := recordGoalPeriods(context.Background(), ctx, "p1", time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	history, err := targetHistory(db, got, 12)
	if err != nil || len(history) != 1 || history[0].Status != "error" || history[0].ActualValue != nil {
		t.Fatalf("history %+v %v", history, err)
	}
}

func TestRepeatingGoalCannotBeShared(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	target := ObjectiveTarget{Name: "Sales", TargetValue: 3, Unit: "money", Currency: "EUR", Direction: "at_least", Repeat: "month",
		Query: ObjectiveMetricQuery{Aggregation: "sum", Value: "props.eur"}}
	got := goalWith(t, ctx, target).Targets[0]
	if _, err := grantFinancialShare(ctx.AppDB(), "p1", got.ID, "p2", "revenue", "user", "shop"); err == nil || !strings.Contains(err.Error(), "repeating") {
		t.Fatalf("shared: %v", err)
	}
}
