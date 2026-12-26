package main

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tk "github.com/apteva/app-sdk/testkit"
)

// Regression tests for the 0.22.0 audit.

func addEvent(t *testing.T, db sqlDatabase, topic, props string, ts int64) int64 {
	t.Helper()
	id, err := insertEvent(db, EventInsert{TS: ts, ProjectID: "p1", App: "site", Topic: topic, Source: "web", Props: props})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func addMetric(t *testing.T, db sqlRunner, m MetricDefinition) {
	t.Helper()
	m.ProjectID = "p1"
	if err := validateMetricDefinition(m); err != nil {
		t.Fatal(err)
	}
	if _, err := upsertMetricDefinition(db, m); err != nil {
		t.Fatal(err)
	}
}

func eventSource(topic string, extra map[string]any) map[string]any {
	source := map[string]any{"topic": topic, "aggregation": "count"}
	for k, v := range extra {
		source[k] = v
	}
	return map[string]any{"source": source}
}

func tableValues(t *testing.T, db sqlRunner, cfg map[string]any) map[string]any {
	t.Helper()
	data, err := evaluateWidget(db, "p1", DashboardWidget{Type: "table", Config: cfg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	for _, row := range data["rows"].([]map[string]any) {
		if row["error"] != nil {
			out[row["group"].(string)] = "error"
		} else {
			out[row["group"].(string)] = row["value"]
		}
	}
	return out
}

func operatorRequest(method, target, body string) (*httptest.ResponseRecorder, *http.Request) {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("X-User-ID", "u")
	r.Header.Set(trustedProjectHeader, "p1")
	return httptest.NewRecorder(), r
}

func TestNewProjectCapturesEverythingOnceEnabled(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	globalCtx = ctx
	withCaptureConfig(t, captureConfig{}, map[string]captureConfig{})
	a := &App{}
	w, r := operatorRequest("GET", "/capture", "")
	a.handleCaptureGet(w, r)
	if !strings.Contains(w.Body.String(), `"sample_rate":1`) || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("new project policy: %s", w.Body)
	}
	w, r = operatorRequest("POST", "/capture", `{"enabled":true,"mode":"denylist","sample_rate":0}`)
	if a.handleCaptureSet(w, r); w.Code != http.StatusBadRequest {
		t.Fatalf("capture on at 0%% was accepted: %d %s", w.Code, w.Body)
	}
	w, r = operatorRequest("POST", "/capture", `{"enabled":true}`)
	if a.handleCaptureSet(w, r); w.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	if !captureWanted("any", captureEnvelope{App: "crm", ProjectID: "p1", Topic: "contact.created"}) {
		t.Fatal("event dropped after enabling capture")
	}
}

func TestUnstorableEventDoesNotBlockCapture(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	withCaptureConfig(t, captureConfig{Enabled: true, Mode: "all", SampleRate: 1}, nil)
	spec, err := upsertEventSpec(db, EventSpec{ProjectID: "p1", App: "shop", Topic: "order.paid", IngestMode: "upsert", UpsertPolicy: &EventIngestPolicy{Operation: "replace", Dimensions: []string{"props.id"}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	server := firehose(t,
		`{"seq":1,"app":"shop","project_id":"p1","topic":"order.paid","time":"2026-01-01T00:00:00Z","data":{"order":"7"}}`,
		`{not json`,
		`{"seq":2,"app":"crm","project_id":"p2","topic":"big","data":{"x":"`+strings.Repeat("a", maxFirehoseLine)+`"}}`,
		`{"seq":2,"app":"crm","project_id":"p2","topic":"undated","time":"yesterday","data":{}}`,
		`{"seq":3,"app":"crm","project_id":"p2","topic":"contact.created","time":"2026-01-01T00:00:00Z","data":{}}`,
	)
	var cursor uint64
	_ = streamFirehose(ctx, server.URL, "test", &cursor)
	if n, _ := countEvents(db, Filter{ProjectID: "p2"}); n != 1 || cursor != 3 {
		t.Fatalf("events behind a bad one: recorded=%d cursor=%d", n, cursor)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM event_spec_violations WHERE violation_type='capture_failed'`); n != 2 {
		t.Fatalf("capture failures shown=%d, want 2", n)
	}
	// Correcting the spec brings the set-aside event back.
	spec.UpsertPolicy.Dimensions = []string{"props.order"}
	if _, err := upsertEventSpec(db, *spec, true); err != nil {
		t.Fatal(err)
	}
	if err := replayCaptureInbox(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := countEvents(db, Filter{ProjectID: "p1", Topic: "order.paid"}); n != 1 {
		t.Fatalf("event not recorded after the spec was fixed: %d", n)
	}
}

func TestReplayDrainsMoreThanOneBatch(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	withCaptureConfig(t, captureConfig{Enabled: true, Mode: "all", SampleRate: 1}, nil)
	for i := 0; i < captureReplayBatch+10; i++ {
		if _, err := ctx.AppDB().Exec(`INSERT INTO capture_inbox(identity,payload,received_at) VALUES(?,?,?)`, fmt.Sprint(i), `{"app":"a","project_id":"p1","topic":"t","data":{}}`, 1000+i); err != nil {
			t.Fatal(err)
		}
	}
	if err := replayCaptureInbox(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := countEvents(ctx.AppDB(), Filter{ProjectID: "p1"}); n != captureReplayBatch+10 {
		t.Fatalf("replayed %d", n)
	}
}

func TestMetricKeepsWidgetFilterAndGroups(t *testing.T) {
	db := testDashboardDB(t)
	now := time.Now().UnixMilli() - 1000
	for i := 0; i < 3; i++ {
		addEvent(t, db, "page_view", `{"path":"/a","host":"x","n":1,"ok":true}`, now)
	}
	addEvent(t, db, "page_view", `{"path":"/b","host":"x","n":2,"ok":false}`, now)
	addEvent(t, db, "page_view", `{"host":"x"}`, now)
	addEvent(t, db, "page_view", `{"path":"/a","host":"other"}`, now)
	addMetric(t, db, MetricDefinition{Key: "x_views", Expression: eventSource("page_view", map[string]any{"where": map[string]any{"props.host": "x"}})})
	table := func(by string) string {
		return fmt.Sprint(tableValues(t, db, map[string]any{"metric": "x_views", "by": by, "window": "24h"}))
	}
	for by, want := range map[string]string{
		"props.path": "map[(none):1 /a:3 /b:1]",
		"props.n":    "map[(none):1 1:3 2:1]",
		"props.ok":   "map[(none):1 false:1 true:3]",
		"app":        "map[site:5]",
	} {
		if got := table(by); got != want {
			t.Errorf("by %s: %s, want %s", by, got, want)
		}
	}
	stat := func(where map[string]any) any {
		data, err := evaluateWidget(db, "p1", DashboardWidget{Type: "stat", Config: map[string]any{"metric": "x_views", "window": "24h", "where": where}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return data["value"]
	}
	if got := stat(map[string]any{"props.path": "/b"}); got != 1.0 {
		t.Errorf("filtered to /b = %v, want 1", got)
	}
	// The same field on both sides must satisfy both.
	if got := stat(map[string]any{"props.host": "other"}); got != 0.0 {
		t.Errorf("filtered to another host = %v, want 0", got)
	}
}

// The grouped evaluation must agree with evaluating each group on its own.
func TestMetricGroupsMatchPerGroupEvaluation(t *testing.T) {
	db := testDashboardDB(t)
	now := time.Now().UnixMilli()
	for i := 0; i < 240; i++ {
		props := fmt.Sprintf(`{"path":"/%d","amount":%d,"weight":%d,"currency":"EUR"}`, i%7, i*13%50, i%4)
		if i%7 == 6 {
			props = fmt.Sprintf(`{"path":"/6","note":%d}`, i)
		}
		addEvent(t, db, []string{"sale", "view"}[i%2], props, now-int64(i)*3600_000-1)
	}
	for _, agg := range []string{"count", "sum", "average", "min", "max", "latest", "change", "weighted_sum", "sum_money"} {
		source := map[string]any{"topic": "sale", "aggregation": agg, "value": "props.amount", "weight": "props.weight", "currency_field": "props.currency", "amount_unit": "minor"}
		op := map[string]any{"op": "subtract", "left": map[string]any{"source": source}, "right": map[string]any{"source": source}}
		if agg != "change" {
			op = map[string]any{"op": "safe_divide", "left": map[string]any{"source": source}, "right": eventSource("view", nil)}
		}
		m := MetricDefinition{ProjectID: "p1", Key: "m_" + agg, Expression: op, Currency: "EUR"}
		f := Filter{ProjectID: "p1", Since: now - 9*86400_000, Until: now}
		rows, err := groupedCalculatedMetricRows(db, "p1", m, f, "props.path", 0)
		if err != nil || len(rows) != 7 {
			t.Fatalf("%s: %d rows, %v", agg, len(rows), err)
		}
		for _, row := range rows {
			gf := f
			gf.Where = map[string]any{"props.path": row["group"]}
			want, wantErr := evaluateMetric(db, "p1", m, gf, map[string]bool{})
			if (wantErr != nil) != (row["error"] != nil) || math.Abs(want-row["value"].(float64)) > 1e-9 {
				t.Errorf("%s %v: got %v (%v), want %v (%v)", agg, row["group"], row["value"], row["error"], want, wantErr)
			}
		}
		for _, loc := range []*time.Location{time.UTC, time.FixedZone("x", 2*3600)} {
			series, err := metricSeries(db, "p1", m, f, "day", loc)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range series {
				bf := f
				bf.Since = row["ts"].(int64)
				bf.Until = bf.Since + row["interval_ms"].(int64)
				want, wantErr := evaluateMetric(db, "p1", m, bf, map[string]bool{})
				got, _ := row["value"].(float64)
				if (wantErr != nil) != (row["error"] != nil) || math.Abs(want-got) > 1e-9 {
					t.Errorf("%s %v: got %v (%v), want %v (%v)", agg, row["bucket"], got, row["error"], want, wantErr)
				}
			}
		}
	}
}

func TestMetricGroupErrorStaysWithItsGroup(t *testing.T) {
	db := testDashboardDB(t)
	now := time.Now().UnixMilli() - 1000
	addEvent(t, db, "sale", `{"shop":"a","amount":100,"currency":"EUR"}`, now)
	addEvent(t, db, "sale", `{"shop":"b","amount":100,"currency":"USD"}`, now)
	addMetric(t, db, MetricDefinition{Key: "income", Currency: "EUR", Expression: map[string]any{"source": map[string]any{"topic": "sale", "aggregation": "sum_money", "value": "props.amount", "currency_field": "props.currency", "amount_unit": "minor"}}})
	if got := fmt.Sprint(tableValues(t, db, map[string]any{"metric": "income", "by": "props.shop"})); got != "map[a:1 b:error]" {
		t.Fatalf("one missing rate: %s", got)
	}
}

func TestMetricPeriodContext(t *testing.T) {
	month := metricPeriod{since: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), until: time.Date(2026, 3, 11, 0, 0, 0, 0, time.UTC).UnixMilli()}
	month.end = windowPeriodEnd("this_month", time.UTC, month.until)
	for name, want := range map[string]float64{"elapsed_days": 10, "days_in_period": 31} {
		if got, err := metricContextValue(name, month); err != nil || got != want {
			t.Errorf("%s = %v %v, want %v", name, got, err, want)
		}
	}
	db := testDashboardDB(t)
	addEvent(t, db, "sale", `{"amount":3}`, time.Now().UnixMilli()-1000)
	addMetric(t, db, MetricDefinition{Key: "projected", Expression: map[string]any{"op": "multiply", "left": eventSource("sale", nil), "right": map[string]any{"context": "days_in_period"}}})
	for _, window := range []string{"30d", "last_month"} {
		if _, err := evaluateWidget(db, "p1", DashboardWidget{Type: "stat", Config: map[string]any{"metric": "projected", "window": window}}, nil); err != nil {
			t.Error(err)
		}
	}
	data, err := evaluateWidget(db, "p1", DashboardWidget{Type: "timeseries", Config: map[string]any{"metric": "projected", "window": "2mo", "interval": "month"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows := data["series"].([]map[string]any)
	if days := time.Now().UTC().AddDate(0, 1, -time.Now().UTC().Day()).Day(); rows[len(rows)-1]["value"] != float64(days) {
		t.Errorf("this month's bucket = %v, want %d", rows[len(rows)-1], days)
	}
	if err := validateMetricDefinition(MetricDefinition{Key: "x", Expression: map[string]any{"context": "moon"}}); err == nil {
		t.Error("unknown context accepted")
	}
}

func TestSeriesEntryKeepsDashboardAndWidgetFilters(t *testing.T) {
	db := testDashboardDB(t)
	now := time.Now().UnixMilli() - 1000
	addEvent(t, db, "page_view", `{"host":"x","device":"mobile"}`, now)
	addEvent(t, db, "page_view", `{"host":"x","device":"desktop"}`, now)
	addEvent(t, db, "page_view", `{"host":"y","device":"mobile"}`, now)
	w := DashboardWidget{Type: "timeseries", Config: map[string]any{"window": "7d", "interval": "day", "where": map[string]any{"props.device": "mobile"},
		"series": []any{map[string]any{"topic": "page_view", "aggregation": "count", "where": map[string]any{"props.host": "$filters.site"}}}}}
	for site, want := range map[string]float64{"x": 1, "": 2} {
		data, err := evaluateWidget(db, "p1", w, map[string]any{"site": site})
		if err != nil {
			t.Fatal(err)
		}
		var sum float64
		for _, row := range data["multi"].([]map[string]any)[0]["series"].([]map[string]any) {
			n, _ := numericMapValue(row["count"])
			sum += n
		}
		if sum != want {
			t.Errorf("site %q: %v, want %v", site, sum, want)
		}
	}
}

func TestPreviousPeriodNeverOverlapsCurrent(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, paris) }
	for _, c := range []struct {
		window          string
		now             time.Time
		since, untilDay time.Time
	}{
		{"this_month", day(3, 31).Add(12 * time.Hour), day(2, 1), day(3, 1)},
		{"this_month", day(3, 15), day(2, 1), day(2, 15)},
		{"last_month", day(3, 31), day(1, 1), day(2, 1)},
		{"3mo", day(5, 31).Add(time.Hour), time.Date(2025, 12, 1, 0, 0, 0, 0, paris), day(3, 1)},
	} {
		s, u, _ := windowRange(c.window, paris, c.now)
		ps, pu, ok := previousWindowRange(c.window, paris, s, u)
		if !ok || ps != c.since.UnixMilli() || pu < c.untilDay.UnixMilli() || pu > c.untilDay.UnixMilli()+1 {
			t.Errorf("%s at %s: %s to %s", c.window, c.now, time.UnixMilli(ps).In(paris), time.UnixMilli(pu).In(paris))
		}
	}
}

func TestBadFilterIsAClientError(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	globalCtx = ctx
	a := &App{}
	for path, h := range map[string]http.HandlerFunc{"/summary": a.handleSummary, "/series": a.handleSeries, "/feed": a.handleEvents, "/top": a.handleTop} {
		w, r := operatorRequest("GET", path+`?where={"country":"FR"}`, "")
		if h(w, r); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "props.country") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

func TestRestoredEventStaysRestored(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	globalCtx = ctx
	db := ctx.AppDB()
	id := addEvent(t, db, "page_view", `{}`, time.Now().Add(-100*24*time.Hour).UnixMilli())
	if _, err := db.Exec(`INSERT INTO retention_policy VALUES('p1',30,30,30)`); err != nil {
		t.Fatal(err)
	}
	if n, err := pruneProject(t.Context(), db, "p1", time.Now().UnixMilli()); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	w, r := operatorRequest("POST", "/archive/restore", fmt.Sprintf(`{"id":%d}`, id))
	if (&App{}).handleArchiveRestore(w, r); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if n, err := pruneProject(t.Context(), db, "p1", time.Now().UnixMilli()); n != 0 || err != nil {
		t.Fatalf("archived again: %d %v", n, err)
	}
}

func TestReceiptsExpireOnlyForWebsiteAndBus(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	if _, err := db.Exec(`INSERT INTO write_keys(id,key,project_id,site,created_at) VALUES(1,'k','p1','site',1)`); err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct{ source, delivery string }{{"web", "w1"}, {"bus", "bus:1"}, {"track", "t1"}, {"history", "history:1:a"}, {"web", "recent"}} {
		id, err := insertEvent(db, EventInsert{ProjectID: "p1", App: "site", Topic: "t", Source: e.source, DeliveryID: e.delivery})
		if err != nil {
			t.Fatal(err)
		}
		if err := touchWriteKeyEvent(db, 1, id); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := time.Now().Add(-receiptKeep).UnixMilli()
	if _, err := db.Exec(`UPDATE ingest_receipts SET created_at=? WHERE delivery_id!='recent'`, cutoff-1); err != nil {
		t.Fatal(err)
	}
	if _, err := pruneReceipts(t.Context(), db, cutoff, 1, time.Second); err != nil {
		t.Fatal(err)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM ingest_receipts WHERE delivery_id IN ('t1','history:1:a','recent')`); n != 3 {
		t.Fatalf("kept %d of 3 receipts that callers rely on", n)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM ingest_receipts`); n != 3 {
		t.Fatalf("%d receipts left, want 3", n)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM collected_key_events`); n != 1 {
		t.Fatalf("%d counting marks left, want 1", n)
	}
}

func TestDashboardRenameKeepsFiltersAndTypesAreChecked(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	globalCtx = ctx
	d, err := createDashboard(ctx.AppDB(), "p1", "Old", "About", map[string]any{"filters": []any{map[string]any{"key": "site"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{}
	w, r := operatorRequest("PUT", fmt.Sprintf("/dashboards/%d", d.ID), `{"name":"New"}`)
	a.handleDashboardItem(w, r)
	got, err := getDashboard(ctx.AppDB(), d.ID)
	if err != nil || got.Name != "New" || got.Description != "About" || got.Config["filters"] == nil {
		t.Fatalf("after rename: %+v %v", got, err)
	}
	w, r = operatorRequest("POST", fmt.Sprintf("/dashboards/%d/widgets", d.ID), `{"type":"pie"}`)
	if a.handleDashboardItem(w, r); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown widget type: %d %s", w.Code, w.Body)
	}
}

func TestMetricDelete(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	globalCtx = ctx
	db := ctx.AppDB()
	addMetric(t, db, MetricDefinition{Key: "base", Expression: eventSource("t", nil)})
	addMetric(t, db, MetricDefinition{Key: "user", Label: "User", Expression: map[string]any{"metric": "base"}})
	for _, c := range []struct {
		key  string
		code int
	}{{"base", 409}, {"user", 200}, {"base", 200}, {"base", 404}} {
		w, r := operatorRequest("DELETE", "/metrics?key="+c.key, "")
		if (&App{}).handleMetrics(w, r); w.Code != c.code {
			t.Errorf("delete %s: %d %s, want %d", c.key, w.Code, w.Body, c.code)
		}
	}
}

func TestProjectDimensions(t *testing.T) {
	db := testDashboardDB(t)
	for _, e := range [][3]string{{"p1", "b", "z"}, {"p1", "a", "y"}, {"p1", "a", "x"}, {"p1", "b", "x"}, {"p2", "c", "w"}} {
		if _, err := insertEvent(db, EventInsert{ProjectID: e[0], App: e[1], Topic: e[2]}); err != nil {
			t.Fatal(err)
		}
	}
	apps, topics, err := distinctDimensions(db, "p1")
	if err != nil || fmt.Sprint(apps, topics) != "[a b] [x y z]" {
		t.Fatalf("%v %v %v", apps, topics, err)
	}
}

func TestSlowFilterOptionsAreKept(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	globalCtx = ctx
	addEvent(t, ctx.AppDB(), "t", `{"site":"new"}`, 1)
	filter := map[string]any{"source": map[string]any{"value_field": "props.site"}}
	_, r := operatorRequest("GET", "/dashboard-filter-options", "")
	key := mustJSON([]any{"p1", filter})
	set := func(age time.Duration) {
		filterOptions.Lock()
		filterOptions.entries[key] = &filterOptionsEntry{options: []map[string]any{{"value": "kept"}}, at: time.Now().Add(-age)}
		filterOptions.Unlock()
	}
	t.Cleanup(func() { filterOptions.Lock(); delete(filterOptions.entries, key); filterOptions.Unlock() })
	for age, want := range map[time.Duration]string{time.Second: "kept", time.Hour: "new"} {
		set(age)
		if got, err := cachedFilterOptions(r, "p1", filter); err != nil || got[0]["value"] != want {
			t.Errorf("after %s: %v %v, want %s", age, got, err, want)
		}
	}
	// A quick list is not kept, so new values show at once.
	filterOptions.Lock()
	delete(filterOptions.entries, key)
	filterOptions.Unlock()
	addEvent(t, ctx.AppDB(), "t", `{"site":"newer"}`, 1)
	if got, err := cachedFilterOptions(r, "p1", filter); err != nil || len(got) != 2 {
		t.Errorf("fresh list: %v %v", got, err)
	}
}

func TestTableAggregationsWithoutASavedMetric(t *testing.T) {
	db := testDashboardDB(t)
	now := time.Now().UnixMilli() - 1000
	for i, p := range []string{`{"path":"/a","n":1}`, `{"path":"/a","n":5}`, `{"path":"/b","n":2}`, `{"path":"/b"}`, `{"path":"/b"}`} {
		addEvent(t, db, "page_view", p, now+int64(i))
	}
	for agg, want := range map[string]string{
		"count": "map[/a:2 /b:3]", "sum": "map[/a:6 /b:2]", "average": "map[/a:3 /b:2]", "min": "map[/a:1 /b:2]", "max": "map[/a:5 /b:2]", "latest": "map[/a:5 /b:2]",
	} {
		if got := fmt.Sprint(tableValues(t, db, map[string]any{"topic": "page_view", "by": "props.path", "value": "props.n", "aggregation": agg})); got != want {
			t.Errorf("%s: %s, want %s", agg, got, want)
		}
	}
}

func TestDropToZeroIsCompared(t *testing.T) {
	db := testDashboardDB(t)
	addEvent(t, db, "page_view", `{"n":4}`, time.Now().Add(-10*24*time.Hour).UnixMilli())
	for agg, want := range map[string]any{"count": -100.0, "average": nil} {
		data, err := evaluateWidget(db, "p1", DashboardWidget{Type: "stat", Config: map[string]any{"window": "7d", "aggregation": agg, "value": "props.n", "comparison": "previous_period"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		comparison, _ := data["comparison"].(map[string]any)
		if comparison["change_percent"] != want {
			t.Errorf("%s: %v, want %v", agg, comparison, want)
		}
	}
}

func TestDeletingASpecRetriesItsFailedEvents(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	spec, err := upsertEventSpec(db, EventSpec{ProjectID: "p1", App: "shop", Topic: "paid"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO capture_inbox(identity,payload,received_at,processed_at,error) VALUES('x','{"app":"shop","project_id":"p1","topic":"paid","data":{}}',1,2,'bad')`); err != nil {
		t.Fatal(err)
	}
	if found, err := deleteEventSpec(db, "p2", spec.ID); found || err != nil {
		t.Fatalf("another project deleted it: %v %v", found, err)
	}
	if found, err := deleteEventSpec(db, "p1", spec.ID); !found || err != nil {
		t.Fatal(found, err)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM capture_inbox WHERE processed_at IS NULL AND error=''`); n != 1 {
		t.Fatalf("waiting again: %d", n)
	}
}

func TestReconnectingClearsTheLastCaptureError(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	withCaptureConfig(t, captureConfig{Enabled: true, Mode: "all", SampleRate: 1}, nil)
	if _, err := ctx.AppDB().Exec(`UPDATE capture_state SET last_error='context canceled',gaps=3 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		var gaps int
		var last string
		if err := ctx.AppDB().QueryRow(`SELECT gaps,last_error FROM capture_state WHERE id=1`).Scan(&gaps, &last); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%d %q", gaps, last)
	}
	var cursor uint64
	// A refused connection has not recovered anything.
	refused := httptest.NewServer(http.NotFoundHandler())
	defer refused.Close()
	if err := streamFirehose(ctx, refused.URL, "test", &cursor); err == nil || state() != `3 "context canceled"` {
		t.Fatalf("after a refusal: %v %s", err, state())
	}
	_ = streamFirehose(ctx, firehose(t).URL, "test", &cursor)
	if got := state(); got != `3 ""` {
		t.Fatalf("after reconnecting: %s", got)
	}
	// A problem met on the new connection still shows.
	_ = streamFirehose(ctx, firehose(t, `{not json`).URL, "test", &cursor)
	if got := state(); !strings.Contains(got, "unreadable") {
		t.Fatalf("new problem hidden: %s", got)
	}
}
