package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// globalMoneyFixture: two visible projects and one hidden, each paid in EUR
// last month and this month (Paris time), with the flow metrics in the global
// catalog. It returns both months' labels, oldest first.
func globalMoneyFixture(t *testing.T) (string, string) {
	t.Helper()
	paris, _ := time.LoadLocation("Europe/Paris")
	now := time.Now().In(paris)
	this := time.Date(now.Year(), now.Month(), 1, 12, 0, 0, 0, paris)
	last := this.AddDate(0, -1, 0)
	day := func(month time.Time, d int) string { return month.AddDate(0, 0, d-1).Format("2006-01-02") }
	globalFixture(t, sdk.PlatformProject{ID: "p1", Name: "Alpha"}, sdk.PlatformProject{ID: "p2", Name: "Beta"})
	db := globalCtx.AppDB()
	seedFlowMetrics(t, db, globalMetricProject)
	for _, e := range []struct {
		project, app, topic, day string
		cents                    int
	}{
		{"p1", "shop", "sale.settled", day(last, 10), 10000},
		{"p1", "shop", "sale.settled", day(this, 1), 20000},
		{"p1", "vendor", "invoice.paid", day(this, 1), 5000},
		{"p2", "shop", "sale.settled", day(last, 11), 4000},
		{"p2", "shop", "sale.settled", day(this, 1), 3000},
		{"p2", "shop", "sale.refunded", day(this, 1), -1000},
		{"hidden", "shop", "sale.settled", day(this, 1), 999900},
	} {
		seedMoneyEvent(t, db, e.project, e.app, e.topic, e.day, e.cents, "EUR")
	}
	return last.Format("2006-01"), this.Format("2006-01")
}

func globalMetricQuery(t *testing.T, body string) (int, map[string]any, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/global-query-widget", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-User-ID", "1")
	rr := httptest.NewRecorder()
	(&App{}).handleGlobalQueryWidget(rr, r)
	var out map[string]any
	if rr.Code == http.StatusOK {
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return rr.Code, out, rr.Body.String()
}

func TestGlobalMetricStatHasWindowAndComparison(t *testing.T) {
	globalMoneyFixture(t)
	code, out, body := globalMetricQuery(t, `{"widget":{"type":"stat","config":{"metric":"flow_in","window":"all"}}}`)
	if code != 200 || out["value"].(float64) != 360 || out["metric_label"] != "In" {
		t.Fatalf("all-time in: %d %s, want 100+200+40+30-10", code, body)
	}
	// This month against last month, in Paris time; the hidden project never counts.
	code, out, body = globalMetricQuery(t, `{"widget":{"type":"stat","config":{"metric":"flow_net","window":"this_month","timezone":"Europe/Paris","comparison":"previous_period"}}}`)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	cmp, _ := out["comparison"].(map[string]any)
	if out["value"].(float64) != 170 || cmp == nil || cmp["previous_value"].(float64) != 140 {
		t.Fatalf("last month net=%v comparison=%v, want 200+30-10-50=170 vs 100+40", out["value"], cmp)
	}
}

func TestGlobalMetricChartHasMonthsAndSeveralSeries(t *testing.T) {
	_, thisMonth := globalMoneyFixture(t)
	code, out, body := globalMetricQuery(t, `{"widget":{"type":"timeseries","config":{"interval":"month","window":"all","timezone":"Europe/Paris","series":[
		{"metric":"flow_in","style":"bar"},{"metric":"flow_out","style":"bar"},{"metric":"flow_net","style":"line"}]}}}`)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	multi, _ := out["multi"].([]any)
	if len(multi) != 3 {
		t.Fatalf("multi=%v", out)
	}
	want := map[string][]float64{"flow_in": {140, 220}, "flow_out": {0, 50}, "flow_net": {140, 170}}
	for _, raw := range multi {
		s := raw.(map[string]any)
		rows := s["series"].([]any)
		var got []float64
		for _, row := range rows {
			got = append(got, row.(map[string]any)["value"].(float64))
		}
		w := want[s["key"].(string)]
		if len(got) != 2 || got[0] != w[0] || got[1] != w[1] {
			t.Fatalf("%s by month=%v, want %v", s["key"], got, w)
		}
		if s["label"] == "" || s["label"] == s["key"] {
			t.Fatalf("series %s has no metric label: %v", s["key"], s["label"])
		}
		if label := rows[1].(map[string]any)["label"]; label != thisMonth {
			t.Fatalf("label=%v", label)
		}
	}
}

func TestGlobalMetricTableByProjectNamesProjects(t *testing.T) {
	globalMoneyFixture(t)
	code, out, body := globalMetricQuery(t, `{"widget":{"type":"table","config":{"metric":"flow_net"}}}`)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	rows, _ := out["rows"].([]any)
	if len(rows) != 2 {
		t.Fatalf("rows=%v, want the two visible projects", out["rows"])
	}
	first, second := rows[0].(map[string]any), rows[1].(map[string]any)
	if first["label"] != "Alpha" || first["value"].(float64) != 250 || second["label"] != "Beta" || second["value"].(float64) != 60 {
		t.Fatalf("rows=%v, want Alpha 250 then Beta 60", rows)
	}
}

func TestGlobalMetricWidgetRefusesRawSources(t *testing.T) {
	globalMoneyFixture(t)
	for name, body := range map[string]string{
		"raw stat":      `{"widget":{"type":"stat","config":{"app":"shop","topic":"sale.settled","aggregation":"count"}}}`,
		"raw series":    `{"widget":{"type":"timeseries","config":{"series":[{"metric":"flow_in"},{"app":"shop","topic":"sale.settled","aggregation":"count"}]}}}`,
		"unknown":       `{"widget":{"type":"stat","config":{"metric":"nope"}}}`,
		"wrong type":    `{"widget":{"type":"top","config":{"metric":"flow_in"}}}`,
		"hidden filter": `{"project_id":"hidden","widget":{"type":"stat","config":{"metric":"flow_in"}}}`,
	} {
		if code, _, _ := globalMetricQuery(t, body); code == 200 {
			t.Fatalf("%s: accepted", name)
		}
	}
}

func TestMetricsWithoutProjectUseTheGlobalCatalogCleanly(t *testing.T) {
	globalMoneyFixture(t)
	r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	r.Header.Set("X-User-ID", "1")
	rr := httptest.NewRecorder()
	(&App{}).handleMetrics(rr, r)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "project context required") || !strings.Contains(rr.Body.String(), `"flow_net"`) {
		t.Fatalf("no project: %d %q", rr.Code, rr.Body.String())
	}
	r = httptest.NewRequest(http.MethodGet, "/metrics?project_id=", nil)
	r.Header.Set("X-User-ID", "1")
	rr = httptest.NewRecorder()
	(&App{}).handleMetrics(rr, r)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("empty project_id: %d, want 400", rr.Code)
	}
}
