package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWidgetSummaries(t *testing.T) {
	app, ctx := mountTestApp(t)
	db := ctx.AppDB()
	created, err := app.toolAPICreate(ctx, map[string]any{"slug": "orders", "name": "Orders"})
	if err != nil {
		t.Fatal(err)
	}
	api := created.(map[string]any)["api"].(*API)
	routeOut, err := app.toolRouteAdd(ctx, map[string]any{"api_id": api.ID, "method": "GET", "path_pattern": "/orders", "target_kind": "http", "target_ref": "https://origin.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	route := routeOut.(map[string]any)["route"].(*APIRoute)
	if _, err := app.toolStageCreate(ctx, map[string]any{"api_id": api.ID, "name": "prod"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolConfigCreate(ctx, map[string]any{"api_id": api.ID, "name": "next"}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 3, 15, 30, 0, 0, time.UTC)
	if _, err := app.toolKeyCreate(ctx, map[string]any{"api_id": api.ID, "name": "partner", "expires_at": now.Add(3 * 24 * time.Hour).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}

	insert := func(at time.Time, status int, duration int64, errText string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO api_request_logs (project_id, api_id, route_id, hostname, method, path, status_code, duration_ms, error, created_at)
			VALUES (?, ?, ?, 'h', 'GET', '/orders', ?, ?, ?, ?)`, testProject, api.ID, route.ID, status, duration, errText, at.Format(sqlTime)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 80; i++ {
		insert(now.Add(-time.Duration(i)*time.Minute), 200, int64(10+i), "")
	}
	for i := 0; i < 5; i++ {
		insert(now.Add(-2*time.Hour), 502, 40, "upstream")
	}
	for i := 0; i < 15; i++ {
		insert(now.Add(-3*time.Hour), 429, 1, "[rate_limited] too many requests")
	}
	insert(now.Add(-30*time.Hour), 200, 5, "") // previous window
	insert(now.Add(-60*time.Hour), 200, 5, "") // outside both windows

	scope := &widgetScope{ids: []string{testProject}, names: map[string]string{}}
	traffic, err := widgetTraffic(db, scope, now)
	if err != nil {
		t.Fatal(err)
	}
	totals := traffic["totals"].(trafficTotals)
	if totals.Requests != 100 || totals.Errors != 5 || totals.Refused != 15 {
		t.Fatalf("totals = %+v", totals)
	}
	if prev := traffic["previous"].(trafficTotals); prev.Requests != 1 {
		t.Fatalf("previous = %+v", prev)
	}
	hours := traffic["hourly"].([]*trafficHour)
	if len(hours) != 24 || hours[23].Hour != "2026-12-03T15:00:00Z" || hours[23].Requests != 31 {
		t.Fatalf("last hour = %+v (of %d)", hours[23], len(hours))
	}
	apis := traffic["apis"].([]*trafficAPI)
	if len(apis) != 1 || apis[0].Requests != 100 || apis[0].P95MS == 0 {
		t.Fatalf("apis = %+v", apis)
	}

	items, err := widgetAttention(db, scope, now)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]*attentionItem{}
	for _, it := range items {
		kinds[it.Kind] = it
	}
	if it := kinds["server_errors"]; it == nil || !strings.Contains(it.Title, "GET /orders: 5 server errors") || it.Severity != "error" {
		t.Fatalf("server_errors item = %+v", it)
	}
	if it := kinds["refusals"]; it == nil || !strings.Contains(it.Title, "15 requests refused: rate_limited") {
		t.Fatalf("refusals item = %+v", it)
	}
	if it := kinds["stage_behind"]; it == nil || !strings.Contains(it.Title, "Stage prod runs v1; v2 is available") {
		t.Fatalf("stage_behind item = %+v", it)
	}
	if it := kinds["key_expiring"]; it == nil || !strings.Contains(it.Title, "Key partner expires in 3 days") {
		t.Fatalf("key_expiring item = %+v", it)
	}
	if items[0].Severity != "error" {
		t.Fatalf("worst item first, got %+v", items[0])
	}

	recent, err := widgetRecent(db, scope, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 5 || recent[0].APIName != "Orders" || recent[0].ID < recent[1].ID {
		t.Fatalf("recent = %+v", recent)
	}
}

func TestWidgetScopeRules(t *testing.T) {
	app, _ := mountTestApp(t)
	for _, tc := range []struct {
		url  string
		user string
		want int
	}{
		{"/widgets/traffic?scope=bogus", "7", http.StatusBadRequest},
		{"/widgets/traffic?scope=global", "", http.StatusUnauthorized},
		{"/widgets/attention?project_id=" + testProject, "", http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.url, nil)
		if tc.user != "" {
			req.Header.Set("X-User-ID", tc.user)
		}
		rec := httptest.NewRecorder()
		if strings.HasPrefix(tc.url, "/widgets/traffic") {
			app.handleWidgetTraffic(rec, req)
		} else {
			app.handleWidgetAttention(rec, req)
		}
		if rec.Code != tc.want {
			t.Fatalf("%s: status %d, want %d (%s)", tc.url, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestHTTPRoutesAvoidReservedSDKRoutes(t *testing.T) {
	reserved := map[string]bool{"/health": true, "/manifest": true, "/mcp": true, "/events": true, "/ui/": true}
	for _, r := range (&App{}).HTTPRoutes() {
		if reserved[r.Pattern] {
			t.Fatalf("route %s is reserved by the SDK", r.Pattern)
		}
	}
}
