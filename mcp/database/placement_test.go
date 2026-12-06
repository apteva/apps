package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/apps/mcp/database/enginehost/engine"
	"github.com/apteva/apps/mcp/database/enginehost/hosting"
	"gopkg.in/yaml.v3"
)

type testEngines struct {
	apps map[string]*hosting.EngineApp
	// fail makes the named tool fail once when set.
	fail atomic.Value
	// down marks a component unreachable.
	down atomic.Value
}

func (te *testEngines) call(ctx context.Context, component, tool string, input map[string]any, out any) error {
	if down, _ := te.down.Load().(string); down == component {
		return errors.New("connection refused")
	}
	if f, _ := te.fail.Load().(string); f == component+"/"+tool {
		te.fail.Store("")
		return errors.New("injected failure")
	}
	app := te.apps[component]
	if app == nil {
		return fmt.Errorf("component %s is not created", component)
	}
	// Round-trip through JSON like the platform transport.
	raw, _ := json.Marshal(input)
	var args map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e := d.Decode(&args); e != nil {
		return e
	}
	reply := app.Handle(ctx, tool, args, nil)
	raw, _ = json.Marshal(reply)
	return json.Unmarshal(raw, out)
}

func placementApp(t *testing.T) (*App, *testEngines) {
	t.Helper()
	a := testApp(t)
	te := &testEngines{apps: map[string]*hosting.EngineApp{}}
	for _, name := range []string{"engine-1", "engine-2"} {
		app := &hosting.EngineApp{}
		options, e := hosting.ManagerOptions(nil, func(string) string { return "" })
		if e != nil {
			t.Fatal(e)
		}
		if e := app.Mount(filepath.Join(t.TempDir(), name), options, "", ""); e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { app.OnUnmount(nil) })
		te.apps[name] = app
	}
	a.placement = newPlacement([]string{"engine-1", "engine-2"}, te.call)
	t.Cleanup(a.placement.close)
	return a, te
}

const testScopeProject = "p1"

func run(t *testing.T, a *App, op string, args map[string]any) any {
	t.Helper()
	out, e := tryRun(a, op, args)
	if e != nil {
		t.Fatalf("%s: %v", op, e)
	}
	return out
}

func tryRun(a *App, op string, args map[string]any) (any, error) {
	var spec toolSpec
	for _, s := range specs {
		if s.op == op {
			spec = s
		}
	}
	r, e := parseArgs(args, spec)
	if e != nil {
		return nil, e
	}
	r.WatchCaller = "test"
	return a.run(context.Background(), scope(testScopeProject, nil), op, r)
}

func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	var out map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e := d.Decode(&out); e != nil {
		t.Fatal(e)
	}
	return out
}

func waitMove(t *testing.T, a *App, database string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		out := asMap(t, run(t, a, "engines_list", nil))
		for _, m := range out["moves"].([]any) {
			mv := m.(map[string]any)
			if mv["database"] == database && mv["state"] != "moving" {
				return mv
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("move did not finish")
	return nil
}

func move(t *testing.T, a *App, database, target string) {
	t.Helper()
	run(t, a, "database_move", map[string]any{"database": database, "engine": target})
	if mv := waitMove(t, a, database); mv["state"] != "done" {
		t.Fatalf("move to %s: %v", target, mv)
	}
}

func homeOf(t *testing.T, a *App, database string) string {
	t.Helper()
	for _, d := range run(t, a, "databases_list", nil).([]engine.DatabaseInfo) {
		if d.Name == database {
			return homeName(d.Engine)
		}
	}
	t.Fatalf("database %s not listed", database)
	return ""
}

func seed(t *testing.T, a *App, database, adapter string, n int) {
	t.Helper()
	run(t, a, "database_create", map[string]any{"database": database, "adapter": adapter})
	run(t, a, "collection_create", map[string]any{"database": database, "collection": "items", "fields": []any{map[string]any{"name": "id", "type": "text"}, map[string]any{"name": "n", "type": "integer"}}, "primaryKey": []any{"id"}})
	records := []any{}
	for i := 0; i < n; i++ {
		records = append(records, map[string]any{"id": fmt.Sprintf("r%04d", i), "n": fmt.Sprint(i)})
	}
	run(t, a, "insert", map[string]any{"database": database, "collection": "items", "records": records})
}

func count(t *testing.T, a *App, database string) string {
	t.Helper()
	return fmt.Sprint(asMap(t, run(t, a, "count", map[string]any{"database": database, "collection": "items"}))["count"])
}

func TestMoveRoundTripEveryAdapter(t *testing.T) {
	for _, adapter := range []string{"sqlite", "pebble", "aptevadb"} {
		t.Run(adapter, func(t *testing.T) {
			a, te := placementApp(t)
			seed(t, a, "crm", adapter, 300)
			seed(t, a, "other", adapter, 5)
			findPage := func(cursor string) map[string]any {
				t.Helper()
				return asMap(t, run(t, a, "find", map[string]any{
					"database": "crm", "collection": "items",
					"where":   map[string]any{"field": "id", "op": "gte", "value": "r0100"},
					"orderBy": []any{map[string]any{"field": "id"}},
					"limit":   3, "cursor": cursor,
				}))
			}
			want := findPage("")
			cursor, _ := want["nextCursor"].(string)
			if cursor == "" {
				t.Fatal("expected a cursor from the first page")
			}
			wantNext := findPage(cursor)

			move(t, a, "crm", "engine-1")
			if h := homeOf(t, a, "crm"); h != "engine-1" {
				t.Fatal(h)
			}
			id := ""
			for _, d := range run(t, a, "databases_list", nil).([]engine.DatabaseInfo) {
				if d.Name == "crm" {
					id = d.ID
				}
			}
			if _, e := os.Stat(filepath.Join(te.apps["engine-1"].Manager().Root(), "databases", id)); e != nil {
				t.Fatal("engine-1 has no copy:", e)
			}
			if _, e := os.Stat(filepath.Join(a.manager.Root(), "databases", id)); !os.IsNotExist(e) {
				t.Fatal("parent kept its copy")
			}
			for i, pages := range [][2]map[string]any{{findPage(""), want}, {findPage(cursor), wantNext}} {
				// Cursor tokens contain a wall-clock expiry. A cursor issued
				// before the move must still continue the same page afterward.
				for _, page := range pages {
					if token, ok := page["nextCursor"].(string); ok {
						page["nextCursor"] = token != ""
					}
				}
				if !reflect.DeepEqual(pages[0], pages[1]) {
					t.Fatalf("page %d after move: %v, want %v", i+1, pages[0], pages[1])
				}
			}
			// Writes and schema changes go to the engine component.
			run(t, a, "insert", map[string]any{"database": "crm", "collection": "items", "records": []any{map[string]any{"id": "x1", "n": "1"}}})
			run(t, a, "index_create", map[string]any{"database": "crm", "collection": "items", "index": map[string]any{"name": "by_n", "fields": []any{map[string]any{"field": "n"}}}})
			if c := count(t, a, "crm"); c != "301" {
				t.Fatal(c)
			}
			d := asMap(t, run(t, a, "database_describe", map[string]any{"database": "crm"}))
			if d["engine"] != "engine-1" || d["adapter"] != adapter {
				t.Fatal(d)
			}
			// The other database is untouched.
			if c := count(t, a, "other"); c != "5" {
				t.Fatal(c)
			}

			move(t, a, "crm", "engine-2")
			run(t, a, "upsert", map[string]any{"database": "crm", "collection": "items", "records": []any{map[string]any{"id": "x2", "n": "2"}}})
			if s, _ := te.apps["engine-1"].Manager().Stored(context.Background()); len(s) != 0 {
				t.Fatalf("engine-1 kept %v", s)
			}
			move(t, a, "crm", "local")
			if h := homeOf(t, a, "crm"); h != "local" {
				t.Fatal(h)
			}
			if c := count(t, a, "crm"); c != "302" {
				t.Fatal(c)
			}
			if s, _ := te.apps["engine-2"].Manager().Stored(context.Background()); len(s) != 0 {
				t.Fatalf("engine-2 kept %v", s)
			}
			idx := asMap(t, map[string]any{"v": run(t, a, "indexes_list", map[string]any{"database": "crm", "collection": "items"})})
			if !strings.Contains(fmt.Sprint(idx), "by_n") {
				t.Fatal(idx)
			}
		})
	}
}

func TestCreateAndDropInEngine(t *testing.T) {
	a, te := placementApp(t)
	out := asMap(t, run(t, a, "database_create", map[string]any{"database": "events", "adapter": "aptevadb", "engine": "engine-2"}))
	if out["engine"] != "engine-2" || out["adapter"] != "aptevadb" {
		t.Fatal(out)
	}
	// Repeating the same definition is safe; another home is a conflict.
	run(t, a, "database_create", map[string]any{"database": "events", "adapter": "aptevadb", "engine": "engine-2"})
	if _, e := tryRun(a, "database_create", map[string]any{"database": "events", "engine": "engine-1"}); e == nil || !strings.Contains(e.Error(), "db_database_move") {
		t.Fatal(e)
	}
	if _, e := tryRun(a, "database_create", map[string]any{"database": "x", "engine": "engine-9"}); e == nil {
		t.Fatal("unknown engine accepted")
	}
	run(t, a, "collection_create", map[string]any{"database": "events", "collection": "items", "fields": []any{map[string]any{"name": "id", "type": "text"}, map[string]any{"name": "n", "type": "integer"}}, "primaryKey": []any{"id"}})
	run(t, a, "insert", map[string]any{"database": "events", "collection": "items", "records": []any{map[string]any{"id": "a", "n": "9007199254740993"}}})
	got := asMap(t, run(t, a, "get", map[string]any{"database": "events", "collection": "items", "key": map[string]any{"id": "a"}}))
	if !strings.Contains(fmt.Sprint(got), "9007199254740993") {
		t.Fatal("large integer lost precision:", got)
	}
	stats, _ := te.apps["engine-2"].Manager().Stored(context.Background())
	if len(stats) != 1 || stats[0].Name != "events" {
		t.Fatal(stats)
	}
	run(t, a, "access_grant", map[string]any{"database": "events", "app": "graphql", "access": "read"})
	run(t, a, "database_drop", map[string]any{"database": "events", "confirm": true})
	if stats, _ := te.apps["engine-2"].Manager().Stored(context.Background()); len(stats) != 0 {
		t.Fatal(stats)
	}
	if l := run(t, a, "databases_list", nil).([]engine.DatabaseInfo); len(l) != 0 {
		t.Fatal(l)
	}
	if level, _ := a.manager.AppAccessLevel(context.Background(), scope(testScopeProject, nil), "events", "graphql"); level != "" {
		t.Fatal("grant survived the drop")
	}
}

func TestUnreachableEngine(t *testing.T) {
	a, te := placementApp(t)
	seed(t, a, "crm", "sqlite", 3)
	move(t, a, "crm", "engine-1")
	te.down.Store("engine-1")
	_, e := tryRun(a, "count", map[string]any{"database": "crm", "collection": "items"})
	var known *engine.Error
	if !errors.As(e, &known) || known.Code != "database_unavailable" {
		t.Fatal(e)
	}
	// engines_list still answers and reports the component.
	out := asMap(t, run(t, a, "engines_list", nil))
	if !strings.Contains(fmt.Sprint(out["engines"]), "connection refused") {
		t.Fatal(out)
	}
	te.down.Store("")
	if c := count(t, a, "crm"); c != "3" {
		t.Fatal(c)
	}
}

func TestFailedMoveKeepsDatabase(t *testing.T) {
	for _, tool := range []string{"engine-1/receive_chunk", "engine-1/receive_commit", "engine-1/receive_begin"} {
		t.Run(tool, func(t *testing.T) {
			a, te := placementApp(t)
			seed(t, a, "crm", "aptevadb", 50)
			te.fail.Store(tool)
			run(t, a, "database_move", map[string]any{"database": "crm", "engine": "engine-1"})
			if mv := waitMove(t, a, "crm"); mv["state"] != "failed" {
				t.Fatal(mv)
			}
			if h := homeOf(t, a, "crm"); h != "local" {
				t.Fatal(h)
			}
			if c := count(t, a, "crm"); c != "50" {
				t.Fatal(c)
			}
			if s, _ := te.apps["engine-1"].Manager().Stored(context.Background()); len(s) != 0 {
				t.Fatalf("engine-1 kept %v", s)
			}
			// A later move succeeds.
			move(t, a, "crm", "engine-1")
			if c := count(t, a, "crm"); c != "50" {
				t.Fatal(c)
			}
		})
	}
	t.Run("from engine", func(t *testing.T) {
		a, te := placementApp(t)
		seed(t, a, "crm", "pebble", 20)
		move(t, a, "crm", "engine-1")
		te.fail.Store("engine-2/receive_chunk")
		run(t, a, "database_move", map[string]any{"database": "crm", "engine": "engine-2"})
		if mv := waitMove(t, a, "crm"); mv["state"] != "failed" {
			t.Fatal(mv)
		}
		if h := homeOf(t, a, "crm"); h != "engine-1" {
			t.Fatal(h)
		}
		if c := count(t, a, "crm"); c != "20" {
			t.Fatal(c)
		}
	})
}

func TestRealtimeCursorSurvivesMove(t *testing.T) {
	a, _ := placementApp(t)
	seed(t, a, "feed", "aptevadb", 2)
	run(t, a, "realtime_configure", map[string]any{"database": "feed", "enabled": true})
	start := asMap(t, run(t, a, "changes", map[string]any{"database": "feed", "collections": []any{"items"}}))
	cursor := start["cursor"].(string)
	run(t, a, "insert", map[string]any{"database": "feed", "collection": "items", "records": []any{map[string]any{"id": "new", "n": "1"}}})
	move(t, a, "feed", "engine-1")
	got := asMap(t, run(t, a, "changes", map[string]any{"database": "feed", "collections": []any{"items"}, "after": cursor, "waitMs": 2000}))
	if !strings.Contains(fmt.Sprint(got["events"]), "invalidate") {
		t.Fatalf("resumed feed after move: %v", got)
	}
	desc := asMap(t, run(t, a, "realtime_describe", map[string]any{"database": "feed"}))
	if desc["enabled"] != true {
		t.Fatal(desc)
	}
	// And back: the cursor issued by the engine component works here.
	next := got["cursor"].(string)
	run(t, a, "insert", map[string]any{"database": "feed", "collection": "items", "records": []any{map[string]any{"id": "new2", "n": "2"}}})
	move(t, a, "feed", "local")
	got = asMap(t, run(t, a, "changes", map[string]any{"database": "feed", "collections": []any{"items"}, "after": next, "waitMs": 2000}))
	if !strings.Contains(fmt.Sprint(got["events"]), "invalidate") {
		t.Fatalf("resumed feed after moving back: %v", got)
	}
}

func TestMovingDatabaseRefusesCalls(t *testing.T) {
	m, e := engine.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	ctx := context.Background()
	if _, e := m.Execute(ctx, "s", "database_create", engine.Request{Database: "crm"}); e != nil {
		t.Fatal(e)
	}
	manifest, e := m.SendBegin(ctx, "s", "crm")
	if e != nil {
		t.Fatal(e)
	}
	_, e = m.Execute(ctx, "s", "collections_list", engine.Request{Database: "crm"})
	var known *engine.Error
	if !errors.As(e, &known) || known.Code != "database_moving" {
		t.Fatal(e)
	}
	if e := m.SendFinish(ctx, manifest.Info.ID, false, ""); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Execute(ctx, "s", "collections_list", engine.Request{Database: "crm"}); e != nil {
		t.Fatal(e)
	}
}

func TestEngineComponentDeclarations(t *testing.T) {
	m := (&App{}).Manifest()
	if len(m.Components) != 4 {
		t.Fatalf("%d components", len(m.Components))
	}
	if e := sdk.ValidateComponentDeclarations(m.Components); e != nil {
		t.Fatal(e)
	}
	// Calls to owned components go through the app-call API, which the
	// server gates on this permission.
	callsApps := false
	for _, p := range m.Requires.Permissions {
		if p == "platform.apps.call" {
			callsApps = true
		}
	}
	if !callsApps {
		t.Fatal("Database must require platform.apps.call to reach its engine components")
	}
	host, e := os.ReadFile("enginehost/apteva.yaml")
	if e != nil {
		t.Fatal(e)
	}
	own, e := sdk.ParseManifest(host)
	if e != nil {
		t.Fatal(e)
	}
	if own.Version != m.Version {
		t.Fatalf("enginehost version %s, Database %s", own.Version, m.Version)
	}
	normalize := func(v any) map[string]any {
		raw, _ := yaml.Marshal(v)
		var out map[string]any
		_ = yaml.Unmarshal(raw, &out)
		return out
	}
	for name, c := range m.Components {
		if c.Protocol != hosting.Protocol {
			t.Fatal(name, c.Protocol)
		}
		nested := c.Manifest
		if nested.Runtime.Source == nil || nested.Runtime.Source.Entry != "mcp/database/enginehost" {
			t.Fatal(name, "entry")
		}
		ref := *own.Runtime.Source
		ref.Ref = nested.Runtime.Source.Ref
		mine := *own
		mine.Runtime.Source = &ref
		if !reflect.DeepEqual(normalize(nested), normalize(mine)) {
			t.Fatalf("component %s differs from enginehost/apteva.yaml; regenerate the components block", name)
		}
	}
	// The engine component's config matches Database's, so tuning carries over.
	if !reflect.DeepEqual(normalize(own.ConfigSchema), normalize(m.ConfigSchema)) {
		t.Fatal("enginehost config_schema differs from Database's")
	}
}

func TestWatchStreamFromEngine(t *testing.T) {
	a, _ := placementApp(t)
	seed(t, a, "feed", "aptevadb", 2)
	run(t, a, "realtime_configure", map[string]any{"database": "feed", "enabled": true})
	move(t, a, "feed", "engine-1")
	srv := httptest.NewServer(http.HandlerFunc(a.handleWatch))
	defer srv.Close()
	body := `{"database":"feed","collections":["items"],"initial":{"op":"count","args":{"collection":"items"}}}`
	req, _ := http.NewRequest("POST", srv.URL, strings.NewReader(body))
	req.Header.Set("X-Apteva-Project-ID", testScopeProject)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, e := http.DefaultClient.Do(req.WithContext(ctx))
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	lines := bufio.NewScanner(res.Body)
	var events []string
	inserted := false
	for lines.Scan() {
		line := lines.Text()
		if strings.HasPrefix(line, "event: ") {
			events = append(events, strings.TrimPrefix(line, "event: "))
		}
		if strings.HasPrefix(line, "data: ") && events[len(events)-1] == "snapshot" && !strings.Contains(line, `"2"`) {
			t.Fatal("snapshot:", line)
		}
		if len(events) > 0 && events[len(events)-1] == "ready" && !inserted {
			inserted = true
			go tryRun(a, "insert", map[string]any{"database": "feed", "collection": "items", "records": []any{map[string]any{"id": "w", "n": "1"}}})
		}
		if len(events) > 0 && events[len(events)-1] == "invalidate" {
			break
		}
	}
	if strings.Join(events, ",") != "snapshot,ready,invalidate" {
		t.Fatal(events)
	}
}
