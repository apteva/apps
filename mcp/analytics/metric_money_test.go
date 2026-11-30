package main

import (
	"strconv"
	"testing"
)

func moneySource(app, topic string) map[string]any {
	return map[string]any{"source": map[string]any{"app": app, "topic": topic, "aggregation": "sum_money", "value": "props.amount_cents", "currency_field": "props.currency", "amount_unit": "minor", "rate_date_field": "props.paid_on"}}
}

func seedFlowMetrics(t *testing.T, db sqlRunner, project string) {
	t.Helper()
	for _, m := range []MetricDefinition{
		{ProjectID: project, Key: "flow_in", Label: "In", Currency: "EUR", Format: "currency", Expression: map[string]any{"op": "add", "left": moneySource("shop", "sale.settled"), "right": moneySource("shop", "sale.refunded")}},
		{ProjectID: project, Key: "flow_out", Label: "Out", Currency: "EUR", Format: "currency", Expression: moneySource("vendor", "invoice.paid")},
		{ProjectID: project, Key: "flow_net", Label: "Net", Currency: "EUR", Format: "currency", Expression: map[string]any{"op": "subtract", "left": map[string]any{"metric": "flow_in"}, "right": map[string]any{"metric": "flow_out"}}},
	} {
		if err := validateMetricDefinition(m); err != nil {
			t.Fatal(err)
		}
		if err := validateMetricMoney(db, m); err != nil {
			t.Fatalf("%s: %v", m.Key, err)
		}
		if _, err := upsertMetricDefinition(db, m); err != nil {
			t.Fatal(err)
		}
	}
}

func seedMoneyEvent(t *testing.T, db sqlDatabase, project, app, topic, paidOn string, cents int, currency string) {
	t.Helper()
	props := `{"amount_cents":` + strconv.Itoa(cents) + `,"currency":"` + currency + `","paid_on":"` + paidOn + `"}`
	if _, err := insertEvent(db, EventInsert{TS: moneyTestTime(t, paidOn), App: app, Topic: topic, ProjectID: project, Source: "bus", Props: props}); err != nil {
		t.Fatal(err)
	}
}

// In, out and net per month across currencies: each USD amount converts at
// the rate in force on its own date; refunds are negative and simply add.
func TestMoneyMetricsByMonthAcrossCurrencies(t *testing.T) {
	db := testDashboardDB(t)
	if _, err := upsertFXRate(db, "p1", FXRate{BaseCurrency: "USD", QuoteCurrency: "EUR", AsOf: moneyTestTime(t, "2026-01-01"), Rate: 0.9, Source: "test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := upsertFXRate(db, "p1", FXRate{BaseCurrency: "USD", QuoteCurrency: "EUR", AsOf: moneyTestTime(t, "2026-02-01"), Rate: 0.5, Source: "test"}); err != nil {
		t.Fatal(err)
	}
	seedMoneyEvent(t, db, "p1", "shop", "sale.settled", "2026-01-10", 10000, "EUR")   // in 100
	seedMoneyEvent(t, db, "p1", "shop", "sale.settled", "2026-01-20", 10000, "USD")   // in 90
	seedMoneyEvent(t, db, "p1", "shop", "sale.refunded", "2026-01-25", -2000, "EUR")  // in -20
	seedMoneyEvent(t, db, "p1", "vendor", "invoice.paid", "2026-01-28", 5000, "EUR")  // out 50
	seedMoneyEvent(t, db, "p1", "shop", "sale.settled", "2026-03-05", 10000, "USD")   // in 50 (Feb rate)
	seedMoneyEvent(t, db, "p1", "vendor", "invoice.paid", "2026-03-06", 10000, "USD") // out 50
	seedFlowMetrics(t, db, "p1")
	want := map[string]string{
		"flow_in":  "2026-01=170 2026-02=0 2026-03=50 ",
		"flow_out": "2026-01=50 2026-02=0 2026-03=50 ",
		"flow_net": "2026-01=120 2026-02=0 2026-03=0 ",
	}
	for key, expected := range want {
		cfg := map[string]any{"metric": key, "window": "all", "interval": "month"}
		result, err := evaluateWidget(db, "p1", DashboardWidget{Type: "timeseries", Config: cfg}, nil)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if got := seriesLabels(t, result); got != expected {
			t.Fatalf("%s: %s, want %s", key, got, expected)
		}
	}
}

// Across projects each project converts with its own FX rates.
func TestMoneyMetricAcrossProjectsUsesEachProjectsRates(t *testing.T) {
	db := testDashboardDB(t)
	for project, rate := range map[string]float64{"p1": 0.9, "p2": 0.5} {
		if _, err := upsertFXRate(db, project, FXRate{BaseCurrency: "USD", QuoteCurrency: "EUR", AsOf: moneyTestTime(t, "2026-01-01"), Rate: rate, Source: "test"}); err != nil {
			t.Fatal(err)
		}
		seedMoneyEvent(t, db, project, "shop", "sale.settled", "2026-01-10", 10000, "USD")
	}
	seedMoneyEvent(t, db, "hidden", "shop", "sale.settled", "2026-01-10", 999999, "EUR")
	seedFlowMetrics(t, db, globalMetricProject)
	metric, err := getMetricDefinition(db, globalMetricProject, "flow_in")
	if err != nil {
		t.Fatal(err)
	}
	value, err := evaluateMetric(db, globalMetricProject, metric, Filter{ProjectIDs: []string{"p1", "p2"}}, map[string]bool{})
	if err != nil || value != 140 {
		t.Fatalf("global flow_in=%v err=%v, want 90+50", value, err)
	}
	value, err = evaluateMetric(db, globalMetricProject, metric, Filter{ProjectIDs: []string{noVisibleProject}}, map[string]bool{})
	if err != nil || value != 0 {
		t.Fatalf("no visible projects=%v err=%v", value, err)
	}
}

func TestMoneyMetricUnitChecks(t *testing.T) {
	db := testDashboardDB(t)
	seedFlowMetrics(t, db, "p1")
	count := map[string]any{"source": map[string]any{"app": "shop", "topic": "sale.settled", "aggregation": "count"}}
	cases := map[string]MetricDefinition{
		"no currency":      {Key: "a", Expression: moneySource("shop", "sale.settled")},
		"money plus count": {Key: "b", Currency: "EUR", Expression: map[string]any{"op": "add", "left": moneySource("shop", "sale.settled"), "right": count}},
		"money x money":    {Key: "c", Currency: "EUR", Expression: map[string]any{"op": "multiply", "left": moneySource("shop", "sale.settled"), "right": moneySource("vendor", "invoice.paid")}},
		"other currency":   {Key: "d", Currency: "USD", Expression: map[string]any{"op": "subtract", "left": map[string]any{"metric": "flow_in"}, "right": map[string]any{"metric": "flow_out"}}},
		"bad money source": {Key: "e", Currency: "EUR", Expression: map[string]any{"source": map[string]any{"aggregation": "sum_money", "value": "props.amount_cents"}}},
	}
	for name, m := range cases {
		m.ProjectID = "p1"
		if err := validateMetricMoney(db, m); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	ok := map[string]MetricDefinition{
		"money / count": {Key: "f", Currency: "EUR", Expression: map[string]any{"op": "safe_divide", "left": moneySource("shop", "sale.settled"), "right": count}},
		"money x 0.2":   {Key: "g", Currency: "EUR", Expression: map[string]any{"op": "multiply", "left": map[string]any{"metric": "flow_net"}, "right": count}},
		"plain counts":  {Key: "h", Expression: map[string]any{"op": "add", "left": count, "right": count}},
	}
	for name, m := range ok {
		m.ProjectID = "p1"
		if err := validateMetricMoney(db, m); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
