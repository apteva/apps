package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func overviewMetrics(t *testing.T, a *App, project string, bound bool) map[string]int {
	t.Helper()
	t.Setenv("APTEVA_APP_TOKEN", "test-overview")
	t.Setenv("APTEVA_PROJECT_ID", project)
	var handler http.HandlerFunc
	for _, route := range a.HTTPRoutes() {
		if route.Pattern == "/exports/overview" && route.Method == "GET" && !route.NoAuth {
			handler = route.Handler
		}
	}
	if handler == nil {
		t.Fatal("missing authenticated overview route")
	}
	request := func(modify func(*http.Request), status int) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/exports/overview?project_id="+project, nil)
		r.Header.Set("Authorization", "Bearer test-overview")
		r.Header.Set("X-User-ID", "7")
		r.Header.Set("X-Apteva-Project-ID", project)
		if bound {
			r.Header.Set(sdk.HeaderBoundCallerInstallID, "22")
			r.Header.Set(sdk.HeaderBoundCallerAppName, "reader")
		} else {
			r.Header.Set("X-Apteva-Operator-ID", "7")
		}
		if modify != nil {
			modify(r)
		}
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != status {
			t.Fatalf("status %d expected %d: %s", w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	request(func(r *http.Request) { r.Header.Del("Authorization") }, 401)
	request(func(r *http.Request) { r.Header.Del("X-User-ID") }, 403)
	request(func(r *http.Request) { r.Header.Set("X-Apteva-Caller-Agent", "8") }, 403)
	request(func(r *http.Request) { r.URL.RawQuery = "project_id=other" }, 403)
	request(func(r *http.Request) { r.Header.Set("X-Apteva-Project-ID", "other"); r.URL.RawQuery = "" }, 403)
	request(func(r *http.Request) { r.Header.Set("X-Apteva-Issuer-Install-ID", "12") }, 403)
	request(func(r *http.Request) {
		r.Header.Del("X-Apteva-Operator-ID")
		r.Header.Del(sdk.HeaderBoundCallerInstallID)
	}, 403)
	raw := request(nil, 200)
	if strings.Contains(raw, "sensitive") {
		t.Fatal("private content in overview")
	}
	var data sdk.SummaryExport
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatal(err)
	}
	if err := data.Validate(); err != nil {
		t.Fatal(err)
	}
	result := map[string]int{}
	for _, s := range data.Sections {
		for _, m := range s.Metrics {
			number, ok := m.Value.(json.Number)
			if !ok {
				t.Fatalf("expected numeric metric %s", m.ID)
			}
			n, err := number.Int64()
			if err != nil {
				t.Fatal(err)
			}
			result[m.ID] = int(n)
		}
	}
	return result
}
func TestLiveOverviewExport(t *testing.T) {
	ctx, _ := newTestEnv(t)
	prev := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = prev })
	a := &App{}
	resultMap(t)(a.toolSend(callerCtx(41, ""), ctx, map[string]any{"to": "agent:42", "message": "sensitive"}))
	resultMap(t)(a.toolAsk(callerCtx(41, "th-9"), ctx, map[string]any{"to": "42", "message": "sensitive"}))
	for _, bound := range []bool{false, true} {
		if got := overviewMetrics(t, a, testProject, bound); got["active"] != 1 || got["completed"] != 1 || got["waiting"] != 0 {
			t.Fatal(got)
		}
	}
}
