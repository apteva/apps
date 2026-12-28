package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func eventApp(t *testing.T, p sdk.PlatformClient) (*App, *sdk.AppCtx, *tk.EmitRecorder) {
	t.Helper()
	rec := tk.NewEmitRecorder()
	t.Setenv("APTEVA_PROJECT_ID", "")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithEmitter(rec), tk.WithPlatform(p)).WithProject("alpha")
	a := &App{}
	if e := a.OnMount(ctx); e != nil {
		t.Fatal(e)
	}
	return a, ctx, rec
}

func patchItem(t *testing.T, a *App, c *sdk.AppCtx, id int64, patch map[string]any) Item {
	t.Helper()
	current, e := readItem(c.AppDB(), c.CurrentProject(), id)
	if e != nil {
		t.Fatal(e)
	}
	v, e := a.dispatch(c, "items_update", map[string]any{"id": id, "revision": current.Revision, "patch": patch})
	if e != nil {
		t.Fatal(e)
	}
	return v.(Item)
}

func patchRelease(t *testing.T, a *App, c *sdk.AppCtx, id int64, patch map[string]any) Release {
	t.Helper()
	current, e := readRelease(c.AppDB(), c.CurrentProject(), id)
	if e != nil {
		t.Fatal(e)
	}
	v, e := a.dispatch(c, "releases_update", map[string]any{"id": id, "revision": current.Revision, "patch": patch})
	if e != nil {
		t.Fatal(e)
	}
	return v.(Release)
}

// The panel sends archived=false with ordinary edits; only a real change of
// archive state is an archive or a restore.
func TestItemTopicsFollowTheStoredState(t *testing.T) {
	a, c, rec := eventApp(t, nil)
	i := create(t, a, c, map[string]any{"title": "Post"})
	count := func(topic string) int { return len(rec.EventsByTopic(topic)) }
	patchItem(t, a, c, i.ID, map[string]any{"title": "Edited", "archived": false})
	if count("content.updated") != 1 || count("content.restored") != 0 {
		t.Fatalf("an edit must be content.updated, got %d updated and %d restored", count("content.updated"), count("content.restored"))
	}
	patchItem(t, a, c, i.ID, map[string]any{"archived": true})
	patchItem(t, a, c, i.ID, map[string]any{"archived": false})
	if count("content.archived") != 1 || count("content.restored") != 1 {
		t.Fatal("archive and restore keep their own topics")
	}
	patchItem(t, a, c, i.ID, map[string]any{"status": "published"})
	patchItem(t, a, c, i.ID, map[string]any{"body": "Typo fixed"})
	if count("content.published") != 1 {
		t.Fatalf("publishing by hand emits content.published once, got %d", count("content.published"))
	}
}

// The handler knew the route but the server never mounted it.
func TestEveryHandledPathIsMounted(t *testing.T) {
	a, _ := testApp(t, nil)
	mux := http.NewServeMux()
	for _, r := range a.HTTPRoutes() {
		pattern := r.Pattern
		if r.Method != "" {
			pattern = r.Method + " " + pattern
		}
		mux.HandleFunc(pattern, r.Handler)
	}
	r := httptest.NewRequest("PATCH", "/brands/acme", strings.NewReader(`{"name":"Acme"}`))
	r.Header.Set("X-Apteva-Project-Id", "alpha")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Acme") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

func TestAttentionCoversLateAndWaitingWork(t *testing.T) {
	a, c := testApp(t, nil)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	inline := func(status, at string) []any {
		return []any{map[string]any{"channel": "X", "status": status, "planned_at": at}}
	}
	for _, args := range []map[string]any{
		{"title": "late scheduled", "releases": inline("scheduled", "2026-12-26")},
		{"title": "just scheduled", "releases": inline("scheduled", "2026-12-28T11:30:00Z")},
		{"title": "late planned", "releases": inline("planned", "2026-12-26")},
		{"title": "late no channel", "planned_at": "2026-12-26", "status": "ready"},
		{"title": "late unapproved", "approval": "pending", "releases": inline("planned", "2026-12-26")},
		{"title": "undated pending", "approval": "pending"},
		{"title": "far pending", "approval": "pending", "planned_at": "2027-03-01"},
		{"title": "missed deadline", "deadline": "2026-12-20"},
		{"title": "met deadline", "deadline": "2026-12-20", "status": "ready"},
		{"title": "done pending", "planned_at": "2026-12-29", "status": "published"},
	} {
		create(t, a, c, args)
	}
	// A live post whose approval reopened is not waiting work.
	if _, e := c.AppDB().Exec(`UPDATE editorial_items SET data=json_set(data,'$.approval','pending') WHERE json_extract(data,'$.title')='done pending'`); e != nil {
		t.Fatal(e)
	}
	v, e := attention(c.AppDB(), "alpha", map[string]any{}, now)
	if e != nil {
		t.Fatal(e)
	}
	got := map[string][]string{}
	for _, entry := range v.(map[string]any)["entries"].([]AttentionEntry) {
		if entry.Label == "" {
			t.Fatalf("%s has no label", entry.Kind)
		}
		got[entry.Title] = append(got[entry.Title], entry.Kind)
	}
	want := map[string]string{"late scheduled": "overdue", "late planned": "overdue", "late no channel": "overdue",
		"late unapproved": "needs_approval", "undated pending": "needs_approval", "missed deadline": "deadline",
		"just scheduled": "", "far pending": "", "met deadline": "", "done pending": ""}
	for title, kind := range want {
		if strings.Join(got[title], ",") != kind {
			t.Errorf("%s: got %v, want %q", title, got[title], kind)
		}
	}
}

// failingSocial answers the list and, separately, the diagnostics read.
type failingSocial struct {
	platform
	status, reason string
	inspects       int
}

func (p *failingSocial) CallAppResult(app, tool string, args map[string]any, out any) error {
	target := map[string]any{"id": 11, "platform": "linkedin", "social_account_id": 1, "status": p.status}
	page := map[string]any{"posts": []any{map[string]any{"id": 21, "status": p.status, "targets": []any{target}}}}
	if tool == "post_delivery_inspect" {
		p.inspects++
		target["last_error"] = p.reason
		page = map[string]any{"targets": []any{target}}
	}
	raw, _ := json.Marshal(page)
	return json.Unmarshal(raw, out)
}

func TestSocialFailureCarriesItsReasonAndClears(t *testing.T) {
	p := &failingSocial{platform: platform{bindings: map[string]any{"social": float64(7)}}, status: "failed", reason: "token expired"}
	a, c := testApp(t, p)
	i := create(t, a, c, map[string]any{"title": "Post"})
	r := linkedRelease(t, a, c, i.ID, "LinkedIn", 21, nil)
	run := func() Release {
		t.Helper()
		if e := a.runSocialSync(context.Background(), c); e != nil {
			t.Fatal(e)
		}
		got, e := readRelease(c.AppDB(), "alpha", r.ID)
		if e != nil {
			t.Fatal(e)
		}
		return got
	}
	first := run()
	if first.Status != "failed" || first.Error != "token expired" {
		t.Fatalf("status %q error %q", first.Status, first.Error)
	}
	if again := run(); again.Revision != first.Revision || p.inspects != 1 {
		t.Fatalf("an unchanged failure must not write or ask again: revision %d, %d reads", again.Revision, p.inspects)
	}
	p.status = "published"
	if got := run(); got.Status != "published" || got.Error != "" {
		t.Fatalf("a later success keeps no error: %q %q", got.Status, got.Error)
	}
}

func TestSocialSyncSkipsOldDeliveries(t *testing.T) {
	p := &platform{bindings: map[string]any{"social": float64(7)}, result: map[string]any{"posts": []any{map[string]any{"id": 21, "status": "published",
		"targets": []any{map[string]any{"id": 11, "platform": "linkedin", "social_account_id": 1, "status": "published", "published_at": "2026-12-01T10:00:00Z"}}}}}}
	a, c := testApp(t, p)
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	linkedRelease(t, a, c, create(t, a, c, map[string]any{"title": "Post"}).ID, "LinkedIn", 21, nil)
	for n, want := range []int{1, 2, 2} {
		if n == 2 {
			now = now.AddDate(0, 0, 14)
		}
		if e := a.runSocialSync(context.Background(), c); e != nil {
			t.Fatal(e)
		}
		if len(p.calls) != want {
			t.Fatalf("tick %d: %d calls, want %d", n, len(p.calls), want)
		}
	}
}

func TestTruncatedCalendarKeepsTheEarliestDays(t *testing.T) {
	a, c := testApp(t, nil)
	for n := 9; n > 0; n-- {
		create(t, a, c, map[string]any{"title": fmt.Sprintf("Day %d", n), "planned_at": fmt.Sprintf("2027-03-%02d", n),
			"releases": []any{map[string]any{"channel": "X"}, map[string]any{"channel": "Website"}}})
	}
	for _, collapse := range []bool{false, true} {
		v, e := a.dispatch(c, "calendar", map[string]any{"from": "2027-03-01", "to": "2027-03-31", "limit": 4, "collapse": collapse})
		if e != nil {
			t.Fatal(e)
		}
		out := v.(map[string]any)
		events := out["events"].([]CalendarEvent)
		if out["truncated"] != true || len(events) == 0 || events[0].Date != "2027-03-01" {
			t.Fatalf("collapse=%v: %+v", collapse, out)
		}
		if collapse {
			for _, ev := range events {
				if len(ev.Channels) != 2 {
					t.Fatalf("a shown day must be complete: %+v", ev)
				}
			}
		}
	}
}
