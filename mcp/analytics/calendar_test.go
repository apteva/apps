package main

import (
	"fmt"
	"testing"
	"time"
)

func mustTime(t *testing.T, s string) int64 {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v.UnixMilli()
}

func seriesLabels(t *testing.T, result map[string]any) string {
	t.Helper()
	rows, ok := result["series"].([]map[string]any)
	if !ok {
		t.Fatalf("series=%#v", result["series"])
	}
	out := ""
	for _, row := range rows {
		out += fmt.Sprintf("%s=%v ", row["label"], row["value"])
	}
	return out
}

// Month buckets follow the widget timezone's calendar: an event at 00:30 on
// the 1st in Paris belongs to that month even though it is the previous day
// in UTC, across both DST changes, and empty months come back as zero.
func TestMonthBucketsFollowTimezoneAcrossDST(t *testing.T) {
	db := testDashboardDB(t)
	for _, at := range []string{
		"2026-01-15T12:00:00Z",
		"2026-02-28T23:30:00Z", // 2026-03-01 00:30 Paris (CET)
		"2026-03-29T12:00:00Z", // DST starts that night
		"2026-05-31T21:30:00Z", // 2026-05-31 23:30 Paris (CEST)
		"2026-05-31T22:30:00Z", // 2026-06-01 00:30 Paris (CEST)
	} {
		if _, err := insertEvent(db, EventInsert{TS: mustTime(t, at), App: "shop", Topic: "order.placed", ProjectID: "p1", Source: "track", Props: `{"total":10}`}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := map[string]any{"app": "shop", "topic": "order.placed", "window": "all", "interval": "month", "aggregation": "count", "timezone": "Europe/Paris"}
	result, err := evaluateWidget(db, "p1", DashboardWidget{Type: "timeseries", Config: cfg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows := result["series"].([]map[string]any)
	got := ""
	for _, row := range rows {
		got += fmt.Sprintf("%s=%v ", row["label"], row["count"])
	}
	if got != "2026-01=1 2026-02=0 2026-03=2 2026-04=0 2026-05=1 2026-06=1 " {
		t.Fatalf("month counts: %s", got)
	}
	if rows[2]["ts"] != mustTime(t, "2026-02-28T23:00:00Z") || rows[2]["interval_ms"] != int64(31*24*3600*1000-3600*1000) {
		t.Fatalf("March starts at Paris midnight and is one hour short (DST): ts=%v interval=%v", rows[2]["ts"], rows[2]["interval_ms"])
	}
	cfg["aggregation"], cfg["value"] = "sum", "props.total"
	result, err = evaluateWidget(db, "p1", DashboardWidget{Type: "timeseries", Config: cfg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := seriesLabels(t, result); got != "2026-01=10 2026-02=0 2026-03=20 2026-04=0 2026-05=10 2026-06=10 " {
		t.Fatalf("month sums: %s", got)
	}
	cfg["interval"], cfg["aggregation"] = "week", "count"
	result, err = evaluateWidget(db, "p1", DashboardWidget{Type: "timeseries", Config: cfg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	weeks := result["series"].([]map[string]any)
	if weeks[0]["label"] != "2026-W03" || time.UnixMilli(weeks[0]["ts"].(int64)).In(mustLoc(t, "Europe/Paris")).Weekday() != time.Monday {
		t.Fatalf("first week=%v %v, want Monday of 2026-W03", weeks[0]["label"], weeks[0]["ts"])
	}
}

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestCalendarWindows(t *testing.T) {
	paris := mustLoc(t, "Europe/Paris")
	now := time.Date(2026, 3, 18, 10, 0, 0, 0, paris) // a Wednesday
	cases := []struct{ window, since, until string }{
		{"this_month", "2026-03-01T00:00:00+01:00", ""},
		{"last_month", "2026-02-01T00:00:00+01:00", "2026-03-01T00:00:00+01:00"},
		{"12mo", "2025-04-01T00:00:00+02:00", ""},
		{"this_week", "2026-03-16T00:00:00+01:00", ""},
		{"last_week", "2026-03-09T00:00:00+01:00", "2026-03-16T00:00:00+01:00"},
	}
	for _, c := range cases {
		since, until, ok := windowRange(c.window, paris, now)
		wantUntil := now.UnixMilli() + 1
		if c.until != "" {
			wantUntil = mustTime(t, c.until)
		}
		if !ok || since != mustTime(t, c.since) || until != wantUntil {
			t.Fatalf("%s: since=%v until=%v", c.window, time.UnixMilli(since).In(paris), time.UnixMilli(until).In(paris))
		}
	}
	// "30m" is still thirty minutes, not thirty months.
	if since, until, _ := windowRange("30m", time.UTC, now); until-since != 30*60*1000 {
		t.Fatalf("30m=%d ms", until-since)
	}
	if _, _, ok := windowRange("0mo", time.UTC, now); !ok {
		t.Fatal("an unknown window keeps the 24h fallback")
	}
	// this_month compares with the same days of last month.
	since, until, _ := windowRange("this_month", paris, now)
	ps, pu, ok := previousWindowRange("this_month", paris, since, until)
	if !ok || ps != mustTime(t, "2026-02-01T00:00:00+01:00") || time.UnixMilli(pu).In(paris).Day() != 18 {
		t.Fatalf("previous=%v..%v", time.UnixMilli(ps).In(paris), time.UnixMilli(pu).In(paris))
	}
}

func TestMonthStatComparesWithPreviousMonth(t *testing.T) {
	db := testDashboardDB(t)
	now := time.Now().UTC()
	thisMonth := time.Date(now.Year(), now.Month(), 1, 1, 0, 0, 0, time.UTC)
	for _, ev := range []struct {
		at    time.Time
		total int
	}{{thisMonth, 30}, {thisMonth.AddDate(0, -1, 0), 20}, {thisMonth.AddDate(0, -2, 0), 999}} {
		if _, err := insertEvent(db, EventInsert{TS: ev.at.UnixMilli(), App: "shop", Topic: "order.placed", ProjectID: "p1", Source: "track", Props: fmt.Sprintf(`{"total":%d}`, ev.total)}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := map[string]any{"app": "shop", "topic": "order.placed", "window": "last_month", "aggregation": "sum", "value": "props.total", "comparison": "previous_period"}
	result, err := evaluateWidget(db, "p1", DashboardWidget{Type: "stat", Config: cfg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cmp, _ := result["comparison"].(map[string]any)
	if result["value"] != 20.0 || cmp == nil || cmp["previous_value"] != 999.0 {
		t.Fatalf("last_month=%v comparison=%v", result["value"], cmp)
	}
}

func TestInvalidTimezoneIsAnError(t *testing.T) {
	db := testDashboardDB(t)
	_, err := evaluateWidget(db, "p1", DashboardWidget{Type: "timeseries", Config: map[string]any{"interval": "month", "window": "12mo", "timezone": "Mars/Base"}}, nil)
	if err == nil {
		t.Fatal("expected a timezone error")
	}
}

func TestMetricStatComparesWithPreviousPeriod(t *testing.T) {
	db := testDashboardDB(t)
	now := time.Now().UTC()
	thisMonth := time.Date(now.Year(), now.Month(), 1, 0, 30, 0, 0, time.UTC)
	seedMoneyEvent(t, db, "p1", "shop", "sale.settled", thisMonth.Format("2006-01-02"), 3000, "EUR")
	seedMoneyEvent(t, db, "p1", "shop", "sale.settled", thisMonth.AddDate(0, -1, 0).Format("2006-01-02"), 2000, "EUR")
	seedFlowMetrics(t, db, "p1")
	cfg := map[string]any{"metric": "flow_in", "window": "this_month", "comparison": "previous_period"}
	result, err := evaluateWidget(db, "p1", DashboardWidget{Type: "stat", Config: cfg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cmp, _ := result["comparison"].(map[string]any)
	if result["value"] != 30.0 || cmp == nil || cmp["previous_value"] != 20.0 || cmp["change"] != 10.0 {
		t.Fatalf("value=%v comparison=%v", result["value"], cmp)
	}
}
