package main

import (
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func release(t *testing.T, a *App, c *sdk.AppCtx, args map[string]any) Release {
	t.Helper()
	v, e := a.dispatch(c, "releases_create", args)
	if e != nil {
		t.Fatal(e)
	}
	return v.(Release)
}

func item(t *testing.T, a *App, c *sdk.AppCtx, id int64) Item {
	t.Helper()
	v, e := a.dispatch(c, "items_get", map[string]any{"id": id, "include_history": false})
	if e != nil {
		t.Fatal(e)
	}
	return v.(map[string]any)["item"].(Item)
}

func TestReleaseFollowsItemDate(t *testing.T) {
	a, c := testApp(t, nil)
	post := create(t, a, c, map[string]any{"title": "Launch", "planned_at": "2026-12-05"})
	follows := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "Facebook"})
	if follows.PlannedAt != "2026-12-05" || follows.PlannedAtSource != "item" {
		t.Fatalf("undated release should show its item's date, got %q from %q", follows.PlannedAt, follows.PlannedAtSource)
	}
	// Writing the item's own date back keeps the release following it.
	copied := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "TikTok", "planned_at": "2026-12-05"})
	if copied.PlannedAtSource != "item" {
		t.Fatalf("a copied item date should become follows-the-item, got %q", copied.PlannedAtSource)
	}
	own := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "LinkedIn", "planned_at": "2026-12-07"})
	if own.PlannedAtSource != "release" {
		t.Fatalf("own date should stay the release's, got %q", own.PlannedAtSource)
	}
	// Moving the item moves the followers and leaves the own date alone.
	current := item(t, a, c, post.ID)
	if _, e := a.dispatch(c, "items_update", map[string]any{"id": post.ID, "revision": current.Revision, "patch": map[string]any{"planned_at": "2026-12-10"}}); e != nil {
		t.Fatal(e)
	}
	events := calendar(t, a, c, map[string]any{"from": "2026-12-01", "to": "2026-12-31"})
	dates := map[string]string{}
	for _, ev := range events {
		if ev.Kind == "release" {
			dates[ev.Channel] = ev.Date
		}
	}
	if dates["Facebook"] != "2026-12-10" || dates["TikTok"] != "2026-12-10" || dates["LinkedIn"] != "2026-12-07" {
		t.Fatalf("unexpected release dates after moving the item: %v", dates)
	}
}

func TestUndatedItemUsesEarliestActiveRelease(t *testing.T) {
	a, c := testApp(t, nil)
	post := create(t, a, c, map[string]any{"title": "Rolling"})
	release(t, a, c, map[string]any{"item_id": post.ID, "channel": "Facebook", "planned_at": "2026-12-09"})
	release(t, a, c, map[string]any{"item_id": post.ID, "channel": "TikTok", "planned_at": "2026-12-03", "status": "cancelled"})
	release(t, a, c, map[string]any{"item_id": post.ID, "channel": "LinkedIn", "planned_at": "2026-12-06"})
	if got := item(t, a, c, post.ID).EffectivePlannedAt; got != "2026-12-06" {
		t.Fatalf("expected earliest active release date, got %q", got)
	}
	v, e := a.dispatch(c, "items_list", map[string]any{"unscheduled": true})
	if e != nil {
		t.Fatal(e)
	}
	if n := len(v.(map[string]any)["items"].([]Item)); n != 0 {
		t.Fatalf("a post dated by its releases is not unscheduled, got %d", n)
	}
	create(t, a, c, map[string]any{"title": "Backlog"})
	v, _ = a.dispatch(c, "items_list", map[string]any{"unscheduled": "true"})
	items := v.(map[string]any)["items"].([]Item)
	if len(items) != 1 || items[0].Title != "Backlog" {
		t.Fatalf("expected only the backlog post, got %+v", items)
	}
}

func TestItemsCreateWithReleasesAndCollapsedCalendar(t *testing.T) {
	a, c := testApp(t, nil)
	v, e := a.dispatch(c, "items_create", map[string]any{"title": "Promo", "planned_at": "2026-12-05",
		"releases": []any{map[string]any{"channel": "Facebook"}, map[string]any{"channel": "TikTok"}}})
	if e != nil {
		t.Fatal(e)
	}
	post := v.(Item)
	if len(post.Releases) != 2 || post.Releases[0].PlannedAtSource != "item" {
		t.Fatalf("expected two following releases, got %+v", post.Releases)
	}
	if _, e = a.dispatch(c, "items_create", map[string]any{"title": "Bad", "releases": []any{map[string]any{"status": "nope", "channel": "X"}}}); e == nil {
		t.Fatal("an invalid inline release must reject the whole create")
	}
	if v, _ := a.dispatch(c, "items_list", map[string]any{"q": "Bad"}); len(v.(map[string]any)["items"].([]Item)) != 0 {
		t.Fatal("a rejected create must not leave an item behind")
	}
	events := calendar(t, a, c, map[string]any{"from": "2026-12-01", "to": "2026-12-31", "collapse": true})
	if len(events) != 1 || events[0].Kind != "post" || len(events[0].Channels) != 2 {
		t.Fatalf("expected one post with two channels, got %+v", events)
	}
}

func TestRecordReleaseSettlesItem(t *testing.T) {
	a, c := testApp(t, nil)
	post := create(t, a, c, map[string]any{"title": "Promo", "planned_at": "2026-12-05", "status": "ready"})
	fb := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "Facebook"})
	tt := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "TikTok"})
	dropped := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "LinkedIn"})
	if _, e := a.dispatch(c, "releases_update", map[string]any{"id": dropped.ID, "revision": dropped.Revision, "patch": map[string]any{"status": "cancelled"}}); e != nil {
		t.Fatal(e)
	}
	v, e := a.dispatch(c, "releases_record", map[string]any{"id": fb.ID, "status": "published", "url": "https://fb.example/1"})
	if e != nil {
		t.Fatal(e)
	}
	recorded := v.(Release)
	if recorded.PublishedAt == "" || recorded.URL != "https://fb.example/1" {
		t.Fatalf("record did not stamp the release: %+v", recorded)
	}
	again, _ := a.dispatch(c, "releases_record", map[string]any{"id": fb.ID, "status": "published", "url": "https://fb.example/1"})
	if again.(Release).Revision != recorded.Revision {
		t.Fatal("recording the same outcome twice must not write again")
	}
	if got := item(t, a, c, post.ID).Status; got != "ready" {
		t.Fatalf("one of two channels published must not settle the item, got %q", got)
	}
	if _, e = a.dispatch(c, "releases_record", map[string]any{"id": tt.ID, "status": "failed", "error": "token expired"}); e != nil {
		t.Fatal(e)
	}
	att, _ := attention(c.AppDB(), "alpha", map[string]any{}, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	entries := att.(map[string]any)["entries"].([]AttentionEntry)
	if len(entries) == 0 || entries[0].Kind != "failed" || !strings.Contains(entries[0].Message, "token expired") {
		t.Fatalf("expected the failure first in attention, got %+v", entries)
	}
	if _, e = a.dispatch(c, "releases_record", map[string]any{"id": tt.ID, "status": "published"}); e != nil {
		t.Fatal(e)
	}
	if got := item(t, a, c, post.ID).Status; got != "published" {
		t.Fatalf("every active channel published should settle the item, got %q", got)
	}
}

func TestUnknownResultsKeysWarn(t *testing.T) {
	a, c := testApp(t, nil)
	post := create(t, a, c, map[string]any{"title": "Notes"})
	r := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "Website", "results": map[string]any{"metrics": map[string]any{"views": 1}}})
	if len(r.Warnings) != 0 {
		t.Fatalf("known keys must not warn: %v", r.Warnings)
	}
	v, e := a.dispatch(c, "releases_update", map[string]any{"id": r.ID, "revision": r.Revision, "patch": map[string]any{"results": map[string]any{"metrics": map[string]any{"views": 1}, "agent_note": "x"}}})
	if e != nil {
		t.Fatal(e)
	}
	if w := v.(Release).Warnings; len(w) != 1 || !strings.Contains(w[0], "agent_note") {
		t.Fatalf("expected one warning for agent_note, got %v", w)
	}
}

func TestCleanupReportsThenApplies(t *testing.T) {
	a, c := testApp(t, nil)
	post := create(t, a, c, map[string]any{"title": "Old", "planned_at": "2026-11-05"})
	// Simulate a pre-0.7.0 row: a release carrying a copy of its item's date.
	r := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "Website", "planned_at": "2026-11-06"})
	if _, e := c.AppDB().Exec("UPDATE editorial_releases SET data=json_set(data,'$.planned_at','2026-11-05','$.status','published') WHERE id=?", r.ID); e != nil {
		t.Fatal(e)
	}
	report, e := a.cleanup(c, "alpha", false)
	if e != nil {
		t.Fatal(e)
	}
	if len(report.ReleasesFollowing) != 1 || report.ItemsSettled["published"] != 1 {
		t.Fatalf("unexpected dry-run report: %+v", report)
	}
	if got := item(t, a, c, post.ID).Status; got == "published" {
		t.Fatal("a dry run must not write")
	}
	if _, e = a.cleanup(c, "alpha", true); e != nil {
		t.Fatal(e)
	}
	got, _ := readRelease(c.AppDB(), "alpha", r.ID)
	if got.PlannedAt != "" || item(t, a, c, post.ID).Status != "published" {
		t.Fatalf("cleanup did not apply: release %q, item %q", got.PlannedAt, item(t, a, c, post.ID).Status)
	}
	report, _ = a.cleanup(c, "alpha", false)
	if len(report.ReleasesFollowing) != 0 || len(report.ItemIDsSettled) != 0 {
		t.Fatalf("a second pass should find nothing: %+v", report)
	}
}

func TestAttentionGapAndApproval(t *testing.T) {
	a, c := testApp(t, nil)
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	create(t, a, c, map[string]any{"title": "Due soon", "planned_at": "2026-12-02", "approval": "pending"})
	att, e := attention(c.AppDB(), "alpha", map[string]any{}, now)
	if e != nil {
		t.Fatal(e)
	}
	counts := att.(map[string]any)["counts"].(map[string]int)
	if counts["needs_approval"] != 1 || counts["gap"] != 0 {
		t.Fatalf("unexpected counts %v", counts)
	}
	att, _ = attention(c.AppDB(), "alpha", map[string]any{}, now.AddDate(0, 0, 3))
	if att.(map[string]any)["counts"].(map[string]int)["gap"] != 1 {
		t.Fatalf("expected a gap once nothing is planned ahead: %+v", att)
	}
}

func TestAttentionNativeSurfaceParses(t *testing.T) {
	document, e := os.ReadFile("ui/surfaces/editorial-attention.json")
	if e != nil {
		t.Fatal(e)
	}
	surface, e := sdk.ParseNativeSurface(document)
	if e != nil {
		t.Fatal(e)
	}
	a, _ := testApp(t, nil)
	found := false
	for _, comp := range a.Manifest().Provides.UIComponents {
		if comp.Name == surface.ID && comp.Native != nil && comp.Native.Entry == "/ui/surfaces/editorial-attention.json" {
			found = true
		}
	}
	if !found || surface.DataSources["attention"].Request.Path != "/attention" {
		t.Fatalf("attention surface is not wired to the manifest: %+v", surface)
	}
}
