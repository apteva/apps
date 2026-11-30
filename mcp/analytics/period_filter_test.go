package main

import (
	"testing"
	"time"
)

func TestFilterFallbackKeepsEachWidgetsOwnPeriod(t *testing.T) {
	cfg := map[string]any{"window": "$filters.period|this_month", "other": "$filters.period"}
	for name, c := range map[string]struct {
		selected map[string]any
		want     any
	}{
		"nothing selected":     {nil, "this_month"},
		"not in selection":     {map[string]any{"x": "7d"}, "this_month"},
		"default":              {map[string]any{"period": "default"}, "this_month"},
		"empty":                {map[string]any{"period": ""}, "this_month"},
		"wrapped default":      {map[string]any{"period": map[string]any{"value": "default"}}, "this_month"},
		"chosen":               {map[string]any{"period": "7d"}, "7d"},
		"all time is a choice": {map[string]any{"period": "all"}, "all"},
	} {
		got := resolveDashboardFilters(cfg, c.selected)
		if got["window"] != c.want {
			t.Fatalf("%s: window=%v, want %v", name, got["window"], c.want)
		}
	}
	// Without a fallback the old behaviour stands: an unset filter drops the key.
	if got := resolveDashboardFilters(map[string]any{"topic": "$filters.topic"}, nil); got["topic"] != nil {
		t.Fatalf("no fallback: %v", got)
	}
}

func TestAutoIntervalFollowsTheRange(t *testing.T) {
	db := testDashboardDB(t)
	day := int64(24 * time.Hour / time.Millisecond)
	now := time.Now().UnixMilli()
	for span, want := range map[int64]string{7 * day: "day", 45 * day: "day", 90 * day: "week", 365 * day: "month"} {
		got, err := autoInterval(db, Filter{ProjectID: "p1", Since: now - span, Until: now})
		if err != nil || got != want {
			t.Fatalf("span %d days: %q %v, want %q", span/day, got, err, want)
		}
	}
	if got, _ := autoInterval(db, Filter{ProjectID: "empty"}); got != "day" {
		t.Fatalf("no events: %q", got)
	}
	g, err := buildGrid(db, Filter{ProjectID: "p1", Since: now - 365*day, Until: now}, "auto", time.UTC)
	if err != nil || g.Interval != "month" {
		t.Fatalf("grid interval=%q err=%v", g.Interval, err)
	}
}

func TestDaysFollowTheTimezone(t *testing.T) {
	db := testDashboardDB(t)
	paris, _ := time.LoadLocation("Europe/Paris")
	since := time.Date(2026, 10, 1, 0, 0, 0, 0, paris).UnixMilli()
	until := time.Date(2026, 11, 1, 0, 0, 0, 0, paris).UnixMilli()
	g, err := buildGrid(db, Filter{ProjectID: "p1", Since: since, Until: until}, "day", paris)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Starts) != 31 || g.label(g.Starts[0]) != "2026-10-01" || g.label(g.Starts[30]) != "2026-10-31" {
		t.Fatalf("days=%d first=%s last=%s", len(g.Starts), g.label(g.Starts[0]), g.label(g.Starts[len(g.Starts)-1]))
	}
	// 25 October is the 25-hour day when Paris leaves summer time.
	if hours := (g.bucketEnd(24) - g.Starts[24]) / 3600000; hours != 25 {
		t.Fatalf("25 Oct is %d hours", hours)
	}
	utc, _ := buildGrid(db, Filter{ProjectID: "p1", Since: since, Until: until}, "day", time.UTC)
	if utc.calendar() {
		t.Fatal("UTC days should stay fixed steps")
	}
}
