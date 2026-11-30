package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestMultiSeriesSharesBucketsAndChecksUnits(t *testing.T) {
	db := testDashboardDB(t)
	seedMoneyEvent(t, db, "p1", "shop", "sale.settled", "2026-01-10", 10000, "EUR")
	seedMoneyEvent(t, db, "p1", "vendor", "invoice.paid", "2026-01-28", 4000, "EUR")
	seedMoneyEvent(t, db, "p1", "vendor", "invoice.paid", "2026-03-06", 1000, "EUR")
	seedFlowMetrics(t, db, "p1")
	cfg := map[string]any{"window": "all", "interval": "month", "series": []any{
		map[string]any{"metric": "flow_in", "style": "bar", "label": "In"},
		map[string]any{"metric": "flow_out", "style": "bar"},
		map[string]any{"metric": "flow_net", "style": "line"},
	}}
	if err := validateWidgetSeries(db, "p1", "timeseries", cfg); err != nil {
		t.Fatal(err)
	}
	result, err := evaluateWidget(db, "p1", DashboardWidget{Type: "timeseries", Config: cfg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	multi := result["multi"].([]map[string]any)
	got := ""
	for _, s := range multi {
		got += fmt.Sprintf("%s/%s/%s:", s["key"], s["style"], s["currency"])
		for _, row := range s["series"].([]map[string]any) {
			got += fmt.Sprintf(" %s=%v", row["label"], row["value"])
		}
		got += "\n"
	}
	want := "flow_in/bar/EUR: 2026-01=100 2026-02=0 2026-03=0\n" +
		"flow_out/bar/EUR: 2026-01=40 2026-02=0 2026-03=10\n" +
		"flow_net/line/EUR: 2026-01=60 2026-02=0 2026-03=-10\n"
	if got != want {
		t.Fatalf("multi series:\n%s\nwant:\n%s", got, want)
	}
	if multi[0]["label"] != "In" {
		t.Fatalf("label=%v", multi[0]["label"])
	}

	// A plain count next to money does not share an axis.
	bad := map[string]any{"window": "all", "interval": "month", "series": []any{
		map[string]any{"metric": "flow_in"},
		map[string]any{"app": "shop", "topic": "sale.settled", "aggregation": "count"},
	}}
	if err := validateWidgetSeries(db, "p1", "timeseries", bad); err == nil || !strings.Contains(err.Error(), "share a unit") {
		t.Fatalf("mixed units err=%v", err)
	}
	for name, c := range map[string]map[string]any{
		"not a list":  {"series": "flow_in"},
		"empty":       {"series": []any{}},
		"bad style":   {"series": []any{map[string]any{"metric": "flow_in", "style": "pie"}}},
		"duplicate":   {"series": []any{map[string]any{"metric": "flow_in"}, map[string]any{"metric": "flow_in"}}},
		"missing ref": {"series": []any{map[string]any{"metric": "nope"}}},
	} {
		if err := validateWidgetSeries(db, "p1", "timeseries", c); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if err := validateWidgetSeries(db, "p1", "stat", cfg); err == nil {
		t.Fatal("series on a stat widget accepted")
	}

	// Plain series count side by side with the same buckets.
	plain := map[string]any{"window": "all", "interval": "month", "series": []any{
		map[string]any{"key": "sales", "app": "shop", "topic": "sale.settled", "aggregation": "count"},
		map[string]any{"key": "bills", "app": "vendor", "topic": "invoice.paid", "aggregation": "count"},
	}}
	result, err = evaluateWidget(db, "p1", DashboardWidget{Type: "timeseries", Config: plain}, nil)
	if err != nil {
		t.Fatal(err)
	}
	multi = result["multi"].([]map[string]any)
	sales, bills := multi[0]["series"].([]map[string]any), multi[1]["series"].([]map[string]any)
	if len(sales) != 3 || len(bills) != 3 || sales[0]["count"] != int64(1) || bills[2]["count"] != int64(1) {
		t.Fatalf("plain series sales=%v bills=%v", sales, bills)
	}
}
