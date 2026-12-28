package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestDeliveryLabels(t *testing.T) {
	of := func(statuses ...string) []ReleaseData {
		out := []ReleaseData{}
		for _, s := range statuses {
			out = append(out, ReleaseData{Channel: "X", Status: s})
		}
		return out
	}
	for _, c := range []struct {
		in           []ReleaseData
		state, label string
	}{
		{of("planned"), "planned", "Planned"},
		{of("scheduled", "scheduled"), "scheduled", "Scheduled"},
		{of("scheduled", "planned"), "scheduled", "1 of 2 scheduled"},
		{of("published", "published", "scheduled"), "partial", "2 of 3 published"},
		{of("published", "published", "cancelled"), "published", "Published"},
		{of("failed"), "failed", "Failed"},
		{of("failed", "published", "planned"), "failed", "1 of 3 failed, 1 published"},
	} {
		d := deliveryOf(c.in)
		if d == nil || d.State != c.state || d.Label != c.label {
			t.Errorf("%v: got %+v, want %s %q", c.in, d, c.state, c.label)
		}
	}
	if deliveryOf(of("cancelled")) != nil || deliveryOf(nil) != nil {
		t.Error("a post without active channels has no delivery")
	}
}

func TestItemStatusFollowsReleasesBothWays(t *testing.T) {
	a, c, rec := eventApp(t, nil)
	post := create(t, a, c, map[string]any{"title": "Post", "status": "ready"})
	expect := func(want string) {
		t.Helper()
		if got := item(t, a, c, post.ID).Status; got != want {
			t.Fatalf("item is %q, want %q", got, want)
		}
	}
	one := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "Website"})
	two := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "X"})
	patchRelease(t, a, c, one.ID, map[string]any{"status": "scheduled"})
	expect("ready")
	patchRelease(t, a, c, two.ID, map[string]any{"status": "scheduled"})
	expect("scheduled")
	patchRelease(t, a, c, two.ID, map[string]any{"status": "planned"})
	expect("ready")
	patchRelease(t, a, c, two.ID, map[string]any{"status": "scheduled"})
	patchRelease(t, a, c, two.ID, map[string]any{"status": "failed", "error": "refused"})
	expect("ready")
	if r := patchRelease(t, a, c, two.ID, map[string]any{"status": "planned"}); r.Error != "" {
		t.Fatalf("a retry keeps the old error %q", r.Error)
	}
	for _, id := range []int64{one.ID, two.ID} {
		if _, e := a.dispatch(c, "releases_record", map[string]any{"id": id, "status": "published", "url": "https://example.com/p"}); e != nil {
			t.Fatal(e)
		}
	}
	expect("published")
	if n := len(rec.EventsByTopic("content.published")); n != 1 {
		t.Fatalf("content.published sent %d times", n)
	}
	// A follow-up channel reopens the post.
	three := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "Newsletter"})
	expect("ready")
	patchRelease(t, a, c, three.ID, map[string]any{"status": "cancelled"})
	expect("published")
}

func TestAHandPickedStatusIsLeftAlone(t *testing.T) {
	a, c, _ := eventApp(t, nil)
	live := create(t, a, c, map[string]any{"title": "Published elsewhere", "status": "published"})
	r := release(t, a, c, map[string]any{"item_id": live.ID, "channel": "X"})
	patchRelease(t, a, c, r.ID, map[string]any{"notes": "later"})
	if got := item(t, a, c, live.ID).Status; got != "published" {
		t.Fatalf("item moved to %q", got)
	}
	// Archiving the only published channel does not unpublish the post.
	post := create(t, a, c, map[string]any{"title": "Post", "status": "ready"})
	p := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "X", "status": "published"})
	patchRelease(t, a, c, p.ID, map[string]any{"archived": true})
	if got := item(t, a, c, post.ID).Status; got != "published" {
		t.Fatalf("item moved to %q", got)
	}
	// Cancelling the only scheduled channel does step back.
	plan := create(t, a, c, map[string]any{"title": "Plan", "status": "ready"})
	s := release(t, a, c, map[string]any{"item_id": plan.ID, "channel": "X", "status": "scheduled"})
	patchRelease(t, a, c, s.ID, map[string]any{"status": "cancelled"})
	if got := item(t, a, c, plan.ID).Status; got != "ready" {
		t.Fatalf("item stayed %q", got)
	}
}

func TestApprovalGatesTheLastSteps(t *testing.T) {
	a, c, _ := eventApp(t, nil)
	i := create(t, a, c, map[string]any{"title": "Post", "status": "ready", "approval": "pending"})
	move := func(patch map[string]any) error {
		_, e := a.dispatch(c, "items_update", map[string]any{"id": i.ID, "revision": item(t, a, c, i.ID).Revision, "patch": patch})
		return e
	}
	for _, status := range []string{"scheduled", "published"} {
		if e := move(map[string]any{"status": status}); e == nil || !strings.Contains(e.Error(), "approval") {
			t.Fatalf("%s: got %v", status, e)
		}
		if _, e := a.dispatch(c, "items_create", map[string]any{"title": "New", "status": status, "approval": "pending"}); e == nil {
			t.Fatalf("an unapproved post was created as %s", status)
		}
	}
	// What a publisher did is recorded, with a warning.
	r := release(t, a, c, map[string]any{"item_id": i.ID, "channel": "X"})
	v, e := a.dispatch(c, "releases_record", map[string]any{"id": r.ID, "status": "published"})
	if e != nil {
		t.Fatal(e)
	}
	if w := v.(Release).Warnings; len(w) != 1 || !strings.Contains(w[0], "not approved") {
		t.Fatalf("warnings %v", w)
	}
	if e = move(map[string]any{"title": "Live already", "status": "published"}); e != nil {
		t.Fatalf("an unchanged status must not be gated: %v", e)
	}
	other := create(t, a, c, map[string]any{"title": "Approved", "approval": "pending"})
	i = other
	if e = move(map[string]any{"status": "published", "approval": "approved", "reviewer": "Ana"}); e != nil {
		t.Fatalf("approving in the same save: %v", e)
	}
}

func TestReadySignal(t *testing.T) {
	now := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	a, c, rec := dueApp(t, &now)
	scan := func() int {
		t.Helper()
		if e := a.runReadyScanner(t.Context(), c); e != nil {
			t.Fatal(e)
		}
		return len(topics(rec, "release.ready"))
	}
	old := create(t, a, c, map[string]any{"title": "Backlog", "status": "ready", "planned_at": "2026-12-27"})
	release(t, a, c, map[string]any{"item_id": old.ID, "channel": "Website"})
	if scan() != 0 {
		t.Fatal("the first scan must not announce the backlog")
	}
	post := create(t, a, c, map[string]any{"title": "Post", "status": "ready", "approval": "pending", "planned_at": "2026-12-28T09:00:00Z"})
	r := release(t, a, c, map[string]any{"item_id": post.ID, "channel": "Website"})
	draft := create(t, a, c, map[string]any{"title": "Draft", "status": "review", "planned_at": "2026-12-28T09:00:00Z"})
	release(t, a, c, map[string]any{"item_id": draft.ID, "channel": "Website"})
	taken := create(t, a, c, map[string]any{"title": "Taken", "status": "ready", "planned_at": "2026-12-28T09:00:00Z"})
	release(t, a, c, map[string]any{"item_id": taken.ID, "channel": "Website", "status": "scheduled"})
	now = now.Add(2 * time.Hour)
	if scan() != 0 {
		t.Fatal("unapproved, unfinished and taken posts are not ready")
	}
	now = now.Add(24 * time.Hour)
	patchItem(t, a, c, post.ID, map[string]any{"approval": "approved", "reviewer": "Ana"})
	if scan() != 1 || scan() != 1 {
		t.Fatal("a late approval must announce the release once")
	}
	got := topics(rec, "release.ready")[0]
	if got["late"] != true || got["channel"] != "Website" || got["approval"] != "approved" || got["due_at"] != "2026-12-28T09:00:00Z" {
		t.Fatalf("payload %v", got)
	}
	patchRelease(t, a, c, r.ID, map[string]any{"status": "failed", "error": "refused"})
	if scan() != 1 {
		t.Fatal("a failed release is not ready")
	}
	patchRelease(t, a, c, r.ID, map[string]any{"status": "planned"})
	if scan() != 2 || scan() != 2 {
		t.Fatal("a retry must be announced once more")
	}
	// Finished more than a week late: needs a new date.
	now = now.Add(8 * 24 * time.Hour)
	patchItem(t, a, c, draft.ID, map[string]any{"status": "ready"})
	if scan() != 2 {
		t.Fatal("a post a week late was announced")
	}
	patchItem(t, a, c, draft.ID, map[string]any{"planned_at": now.Format(time.RFC3339)})
	if scan() != 3 {
		t.Fatal("a new date must be announced")
	}
}

func TestReadyWithoutAReadyStatusNeedsApproval(t *testing.T) {
	s := Settings{Statuses: []string{"draft", "live"}}
	if cleared(s, ItemData{Status: "live", Approval: "not_required"}) || !cleared(s, ItemData{Status: "draft", Approval: "approved"}) {
		t.Fatal("only an approval clears a post in a workflow without ready")
	}
}

func TestRenameMovesItems(t *testing.T) {
	a, c, _ := eventApp(t, nil)
	settingsFor(t, a, c, map[string]any{"formats": []any{"brief", "article"}})
	brief := create(t, a, c, map[string]any{"title": "One", "format": "brief", "status": "review"})
	kept := create(t, a, c, map[string]any{"title": "Two", "format": "article"})
	change := func(patch map[string]any) error {
		cur, e := getSettings(c.AppDB(), "alpha")
		if e != nil {
			t.Fatal(e)
		}
		patch["revision"] = cur.Revision
		_, e = a.dispatch(c, "settings_update", patch)
		return e
	}
	// A rename alone keeps the other stored values.
	if e := change(map[string]any{"rename": map[string]any{
		"formats": map[string]any{"brief": "outline"}, "statuses": map[string]any{"review": "in_progress"}}}); e != nil {
		t.Fatal(e)
	}
	s, e := getSettings(c.AppDB(), "alpha")
	if e != nil {
		t.Fatal(e)
	}
	if strings.Join(s.Formats, ",") != "outline,article" || strings.Join(s.Statuses, ",") != "idea,brief,in_progress,ready,scheduled,published" {
		t.Fatalf("lists %v %v", s.Formats, s.Statuses)
	}
	got := item(t, a, c, brief.ID)
	if got.Format != "outline" || got.Status != "in_progress" || got.Revision != brief.Revision+2 {
		t.Fatalf("item %+v", got)
	}
	if n := item(t, a, c, kept.ID); n.Revision != kept.Revision {
		t.Fatal("an unrelated item changed")
	}
	// Swapping two names in one save.
	settingsFor(t, a, c, map[string]any{"formats": []any{"article", "outline"}, "rename": map[string]any{
		"formats": map[string]any{"outline": "article", "article": "outline"}}})
	if item(t, a, c, brief.ID).Format != "article" || item(t, a, c, kept.ID).Format != "outline" {
		t.Fatal("names were not swapped")
	}
	for _, bad := range []any{"x", map[string]any{"channels": map[string]any{}}, map[string]any{"formats": map[string]any{"article": ""}}, map[string]any{"formats": map[string]any{"nope": "missing"}}} {
		if e := change(map[string]any{"rename": bad}); e == nil {
			t.Errorf("rename %v was accepted", bad)
		}
	}
}

func TestMigrationAddsScheduledOnlyToDefaultWorkflows(t *testing.T) {
	_, c, _ := eventApp(t, nil)
	db := c.AppDB()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := db.Exec(q, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO editorial_settings(project_id,revision,data) VALUES('old',4,'{"statuses":["idea","brief","in_progress","review","ready","published"],"formats":["idea"],"due_time":"10:00"}')`)
	exec(`INSERT INTO editorial_settings(project_id,revision,data) VALUES('custom',4,'{"statuses":["todo","published"],"formats":["post"]}')`)
	exec(`INSERT INTO editorial_items(project_id,data) VALUES('unsaved','{"title":"x","format":"brief","status":"idea"}')`)
	raw, e := os.ReadFile("migrations/003_scheduled_status.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(raw))
	for pid, want := range map[string][2]string{
		"old":     {"idea,brief,in_progress,review,ready,scheduled,published", "idea"},
		"custom":  {"todo,published", "post"},
		"unsaved": {"idea,brief,in_progress,review,ready,scheduled,published", "idea,brief,article,video,podcast,social_post,newsletter,campaign,refresh"},
	} {
		s, e := getSettings(db, pid)
		if e != nil {
			t.Fatal(e)
		}
		if strings.Join(s.Statuses, ",") != want[0] || strings.Join(s.Formats, ",") != want[1] {
			t.Errorf("%s: %v %v", pid, s.Statuses, s.Formats)
		}
	}
	if s, _ := getSettings(db, "old"); s.Revision != 5 || s.DueTime != "10:00" {
		t.Errorf("old settings %+v", s)
	}
}

// Left linked, the next sync would copy the old failure back over the retry.
func TestRetryDropsTheFailedSocialPost(t *testing.T) {
	a, c, _ := eventApp(t, nil)
	i := create(t, a, c, map[string]any{"title": "Post", "status": "ready"})
	linked := func(app string) Release {
		r := release(t, a, c, map[string]any{"item_id": i.ID, "channel": "X", "status": "failed", "error": "refused", "app": app, "external_id": 21})
		return patchRelease(t, a, c, r.ID, map[string]any{"results": map[string]any{"execution": map[string]any{"a": 1}, "social_delivery": map[string]any{"status": "failed"}}})
	}
	r := patchRelease(t, a, c, linked("social").ID, map[string]any{"status": "planned"})
	if r.App != "" || r.ExternalID != 0 || r.Error != "" || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "#21") {
		t.Fatalf("release %+v warnings %v", r.ReleaseData, r.Warnings)
	}
	if len(r.Results) != 1 || r.Results["execution"] == nil {
		t.Fatalf("a retry must keep the execution log and drop the old delivery: %v", r.Results)
	}
	// Choosing another post in the same save is respected, and so are campaigns.
	r = patchRelease(t, a, c, linked("social").ID, map[string]any{"status": "planned", "app": "social", "external_id": 22})
	if r.ExternalID != 22 {
		t.Fatalf("release %+v", r.ReleaseData)
	}
	if r = patchRelease(t, a, c, linked("campaigns").ID, map[string]any{"status": "planned"}); r.ExternalID != 21 {
		t.Fatalf("release %+v", r.ReleaseData)
	}
}
