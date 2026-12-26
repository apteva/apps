package main

// Opt-in local fixture server. Never compiled into the released app.
import (
	"encoding/json"
	tk "github.com/apteva/app-sdk/testkit"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBrowserHarness(t *testing.T) {
	if os.Getenv("ANALYTICS_BROWSER_HARNESS") != "1" {
		t.Skip("browser fixture only")
	}
	rec := tk.NewEmitRecorder()
	// A global install, as in production; a test names the viewer's projects
	// through /__test/projects.
	platform := &viewerPlatform{}
	global := tk.NewAppCtx(t, "apteva.yaml", tk.WithPlatform(platform), tk.WithEmitter(rec))
	globalCtx = global
	ctx := global.WithProject("p1")
	loadCaptureProjects(ctx.AppDB())
	a := &App{}
	routes := http.NewServeMux()
	for _, route := range a.HTTPRoutes() {
		pattern := route.Pattern
		if route.Method != "" {
			pattern = route.Method + " " + pattern
		}
		routes.HandleFunc(pattern, route.Handler)
	}
	fixtureDir := os.Getenv("ANALYTICS_BROWSER_DIR")
	if fixtureDir == "" {
		t.Fatal("ANALYTICS_BROWSER_DIR required")
	}
	stop := make(chan struct{})
	var stopOnce sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc("POST /__test/stop", func(w http.ResponseWriter, r *http.Request) { stopOnce.Do(func() { close(stop) }); w.WriteHeader(204) })
	mux.HandleFunc("/api/apps/analytics/", func(w http.ResponseWriter, r *http.Request) {
		project := r.URL.Query().Get("project_id")
		if project == "" {
			project = "p1"
		}
		if r.URL.Query().Get("scope") != "global" {
			r.Header.Set(trustedProjectHeader, project)
		}
		r.Header.Set("X-User-ID", "fixture-user")
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/api/apps/analytics")
		routes.ServeHTTP(w, r)
	})
	mux.HandleFunc("/api/apps", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []any{}) })
	mux.HandleFunc("/__test/reset", func(w http.ResponseWriter, r *http.Request) {
		for _, table := range []string{"financial_mappings", "financial_shares", "financial_targets", "financial_fx_requests", "financial_projects", "dashboard_target_links", "dashboard_widgets", "dashboards", "objective_periods", "objective_progress", "objective_targets", "objectives", "reference_values", "reference_sets", "event_spec_violations", "event_property_specs", "event_specs", "platform_projects", "ingest_receipts", "events", "write_keys", "fx_rates"} {
			if _, err := ctx.AppDB().Exec("DELETE FROM " + table); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
		writeJSON(w, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /__test/projects", func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&platform.projects); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		platformSync.db = nil
		writeJSON(w, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /__test/financial-worker", func(w http.ResponseWriter, r *http.Request) {
		before := len(rec.Events())
		if err := a.financialRefreshWorker(r.Context(), ctx); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, map[string]any{"events": rec.Events()[before:]})
	})
	mux.HandleFunc("POST /__test/goal-periods", func(w http.ResponseWriter, r *http.Request) {
		if err := recordGoalPeriods(r.Context(), ctx, r.URL.Query().Get("project_id"), time.Now().UnixMilli()); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})
	mux.HandleFunc("/__test/track", func(w http.ResponseWriter, r *http.Request) {
		var args map[string]any
		if json.NewDecoder(r.Body).Decode(&args) != nil {
			http.Error(w, "invalid", 400)
			return
		}
		// Tools always write to the platform's current project; a test that
		// wants a project of its own stores the event directly.
		if project := r.URL.Query().Get("project_id"); project != "" {
			id, err := insertEvent(ctx.AppDB(), EventInsert{ProjectID: project, TS: int64Arg(args, "ts"), App: stringArg(args, "app"), Topic: stringArg(args, "event"),
				Source: "web", SessionID: stringArg(args, "session_id"), Props: mustJSON(args["props"])})
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			writeJSON(w, map[string]any{"id": id})
			return
		}
		out, err := a.toolTrack(ctx, args)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		writeJSON(w, out)
	})
	mux.Handle("/assets/", http.StripPrefix("/assets/", http.FileServer(http.Dir(filepath.Join(fixtureDir, "assets")))))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><style>*{box-sizing:border-box}html,body{height:100%}#root{height:100vh}body{font:14px system-ui;margin:0;color:#dae4ef;background:#101722}input,select,button,textarea{font:inherit;color:inherit;background:#1d2939;border:1px solid #506070;border-radius:4px;padding:5px}button{cursor:pointer}table{border-collapse:collapse;width:100%}th,td{padding:6px;text-align:left;border-bottom:1px solid #394452}.relative{position:relative}.absolute{position:absolute}.inset-0{inset:0}.left-0{left:0}.right-0{right:0}.top-0{top:0}.flex{display:flex}.inline-flex{display:inline-flex}.flex-col{flex-direction:column}.flex-wrap{flex-wrap:wrap}.flex-1{flex:1 1 0%}.shrink-0{flex-shrink:0}.items-center{align-items:center}.items-start{align-items:flex-start}.justify-between{justify-content:space-between}.ml-auto{margin-left:auto}.min-w-0{min-width:0}.min-h-0{min-height:0}.w-full{width:100%}.h-full{height:100%}.overflow-auto{overflow:auto}.overflow-x-auto{overflow-x:auto}.overflow-hidden{overflow:hidden}.truncate{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.whitespace-nowrap{white-space:nowrap}.pointer-events-none{pointer-events:none}.grid{display:grid}.gap-1{gap:4px}.gap-2{gap:8px}.gap-3{gap:12px}.gap-4{gap:16px}.border{border:1px solid #394452}.border-b{border-bottom:1px solid #394452}.border-t{border-top:1px solid #394452}.rounded{border-radius:6px}.p-4{padding:16px}.p-3{padding:12px}.px-4{padding-left:16px;padding-right:16px}.px-3{padding-left:12px;padding-right:12px}.py-2{padding-top:8px;padding-bottom:8px}.space-y-3>*+*{margin-top:12px}.text-xs{font-size:12px;line-height:16px}.text-error{color:#ff8491}.text-text-dim{color:#acbace}</style></head><body><div id="root"></div><script type="module" src="/assets/entry.js"></script></body></html>`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	if err := os.WriteFile(filepath.Join(fixtureDir, "url"), []byte(server.URL), 0600); err != nil {
		t.Fatal(err)
	}
	t.Log(server.URL)
	select {
	case <-time.After(30 * time.Minute):
	case <-ctx.Done():
	case <-stop:
	}
}
