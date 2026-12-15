package main

import (
	"context"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
	"os"
	"testing"
)

func invoke(t *testing.T, c *sdk.AppCtx, name string, in M) M {
	t.Helper()
	result, e := toolMap(&App{})["content_catalog_"+name](c, in)
	if e != nil {
		t.Fatalf("%s: %v", name, e)
	}
	var m M
	if e = decode(result, &m); e != nil {
		t.Fatal(e)
	}
	return m
}
func external(t *testing.T, c *sdk.AppCtx, brand string) string {
	return str(invoke(t, c, "destinations_create", M{"platform": "website", "brand_id": brand, "name": "Site", "account_ref": "site-1"}), "destination_id")
}
func TestInventoryBatch(t *testing.T) {
	a, c, _, b, session := setupCatalog(t)
	asset := attach(t, a, c, session, 1)
	did := external(t, c, b)
	start := func(mode string) any {
		return invoke(t, c, "sync_start", M{"destination_id": did, "mode": mode, "expected": 2})["sync_run_id"]
	}
	rows := []M{{"external_post_id": "p1", "status": "published", "content_type": "text", "title": "A text post", "observed_at": "2026-01-01T10:00:00Z"}, {"external_post_id": "p2", "status": "published", "assets": []M{{"storage_installation_id": 11, "storage_file_id": 1}}, "offers": []M{{"offer_type": "individual_purchase", "price_minor": 1299, "currency": "USD", "status": "active"}}, "audience": M{"visibility": "restricted", "groups": []string{"premium"}}}}
	input := M{"sync_run_id": start("preview"), "destination_id": did, "publications": rows, "idempotency_key": "one", "checkpoint": "cursor"}
	run := func() M { return invoke(t, c, "posts_bulk_upsert", input) }
	finish := func() {
		invoke(t, c, "sync_complete", M{"sync_run_id": input["sync_run_id"], "coverage": M{"complete": true, "scope": "all"}})
	}
	if got := run(); number(object(got["counts"]), "created") != 2 {
		t.Fatal(got)
	}
	finish()
	if len(maps(invoke(t, c, "posts_list", M{})["posts"])) != 0 {
		t.Fatal("preview changed inventory")
	}
	input["sync_run_id"] = start("full")
	if _, e := batch(c.AppDB(), "project-b", input, ""); e == nil {
		t.Fatal("cross-project batch")
	}
	if _, e := beginRun(c.AppDB(), "project-a", did, "external", M{}); e == nil {
		t.Fatal("overlap")
	}
	got := run()
	if jsonText(run()) != jsonText(got) {
		t.Fatal("batch replay changed")
	}
	finish()
	if jsonText(run()) != jsonText(got) {
		t.Fatal("closed receipt changed")
	}
	stored := maps(invoke(t, c, "posts_list", M{"purchase": "available", "asset_id": asset})["posts"])
	if len(stored) != 1 || str(stored[0], "group_scope") != "selected" {
		t.Fatal(stored, got)
	}
	t.Log("matrix")
	matrix := invoke(t, c, "distribution_matrix", M{"published_on": []string{did}, "require_complete_coverage": true})
	if len(maps(matrix["assets"])) != 1 {
		t.Fatal(matrix)
	}
	input["sync_run_id"] = start("full")
	if got := run(); number(object(got["counts"]), "unchanged") != 2 {
		t.Fatal("not idempotent", got)
	}
	finish()
	input["sync_run_id"] = start("full")
	rows[0]["observed_at"] = "2025-01-01T00:00:00Z"
	rows[0]["title"] = "stale"
	rows[1]["title"] = "fresh"
	if got := run(); number(object(got["counts"]), "errors") != 1 || number(object(got["counts"]), "updated") != 1 {
		t.Fatal(got)
	}
	finish()
	if len(maps(invoke(t, c, "posts_list", M{"query": "stale"})["posts"])) != 0 {
		t.Fatal("stale edit")
	}
	if len(maps(invoke(t, c, "distribution_matrix", M{"unpublished_on": []string{did}})["assets"])) != 0 {
		t.Fatal("unsafe absence")
	}
}

type socialFixture struct {
	catalogPlatform
	sdk.AppContextClient
	posts   []M
	calls   []string
	offline bool
}

func (s *socialFixture) WhoAmI() (*sdk.InstallIdentity, error) {
	return &sdk.InstallIdentity{Bindings: M{"social": float64(8), "storage": float64(11)}}, nil
}
func (s *socialFixture) CallAppResultContext(_ context.Context, app, tool string, input M, out any) error {
	if app != "social" || s.offline {
		return errors.New("offline")
	}
	s.calls = append(s.calls, tool)
	switch tool {
	case "account_list":
		accounts := []M{}
		if input["status"] == nil {
			accounts = append(accounts, M{"id": 10, "platform": "youtube", "external_account_id": "channel", "display_name": "Channel", "status": "active", "profile_id": 2})
		}
		return decode(M{"accounts": accounts}, out)
	case "profile_list":
		return decode(M{"profiles": []M{{"id": 2, "name": "Brand"}}}, out)
	case "account_history_status":
		return decode(M{"history": M{"complete": false, "current": false}}, out)
	case "post_list":
		idx := int(number(input, "offset"))
		return decode(M{"posts": s.posts[idx : idx+1], "total": len(s.posts), "has_more": idx+1 < len(s.posts), "next_offset": idx + 1}, out)
	default:
		panic("unexpected tool " + tool)
	}
}
func TestSocialInventory(t *testing.T) {
	f := &socialFixture{}
	c := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("project-a"), tk.WithPlatform(f))
	a := &App{}
	b := object(invoke(t, c, "brands_create", M{"slug": "brand", "name": "Brand", "storage_root": "/brand/"})["brand"])["id"]
	session := str(object(invoke(t, c, "sessions_create", M{"brand_id": b, "title": "Shoot"})["session"]), "id")
	asset := attach(t, a, c, session, 1)
	if len(maps(invoke(t, c, "integrations_discover", M{})["installations"])) != 1 {
		t.Fatal("discovery")
	}
	dest := invoke(t, c, "integrations_map", M{"install_id": 8, "account_id": 10, "brand_id": b, "enabled": true, "storage_install_id": 11})
	did := str(dest, "destination_id")
	target := M{"social_account_id": 10, "platform": "youtube", "id": 11, "status": "pending"}
	f.posts = []M{{"id": 3, "status": "scheduled", "body": "Clip", "media_storage_ids": []int{1}, "targets": []M{target}}, {"id": 4, "status": "partial", "body": "second", "targets": []M{{"social_account_id": 10, "platform": "youtube", "id": 12, "status": "failed", "last_error": "failed"}}}}
	tick := func() {
		t.Helper()
		if e := a.syncTick(context.Background(), c); e != nil {
			t.Fatal(e)
		}
	}
	tick()
	load := func() []M { return maps(invoke(t, c, "posts_list", M{"asset_id": asset})["posts"]) }
	before := load()
	if len(before) != 1 || before[0]["status"] != "scheduled" {
		t.Fatal(before, invoke(t, c, "sync_list", M{}), f.calls)
	}
	target["status"] = "published"
	target["platform_post_id"] = "native"
	target["publication_facts"] = M{"native_uploaded_at": "2026-01-01T00:00:00Z"}
	for i := 0; i < 2; i++ {
		invoke(t, c, "integrations_sync", M{"destination_id": did})
		tick()
	}
	after := load()
	if len(after) != 1 || after[0]["id"] != before[0]["id"] || after[0]["status"] != "provider_reported_published" || after[0]["actual_at"] != "" || number(after[0], "revision") != 2 {
		t.Fatal(after)
	}
	rows := maps(invoke(t, c, "posts_list", M{})["posts"])
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	f.offline = true
	invoke(t, c, "integrations_sync", M{"destination_id": did})
	tick()
	if len(load()) != 1 {
		t.Fatal("lost previous data")
	}
	invoke(t, c, "destinations_update", M{"destination_id": did, "expected_revision": 1, "enabled": false})
}
func TestLargeImport(t *testing.T) {
	if os.Getenv("CATALOG_SCALE") == "" {
		t.Skip("set CATALOG_SCALE=1")
	}
	_, c, _, b, _ := setupCatalog(t)
	did := external(t, c, b)
	run := invoke(t, c, "sync_start", M{"destination_id": did, "expected": 10000})
	for i := 0; i < 100; i++ {
		rows := []M{}
		for j := 0; j < 100; j++ {
			rows = append(rows, M{"external_post_id": fmt.Sprint(i*100 + j), "status": "published", "content_type": "text", "published_at": "2026-01-01T00:00:00Z"})
		}
		got := invoke(t, c, "posts_bulk_upsert", M{"destination_id": did, "sync_run_id": run["sync_run_id"], "idempotency_key": fmt.Sprint(i), "publications": rows})
		if number(object(got["counts"]), "created") != 100 {
			t.Fatal(got)
		}
	}
	invoke(t, c, "sync_complete", run)
	t.Log("summary")
	if number(maps(invoke(t, c, "distribution_summary", M{})["groups"])[0], "publications") != 10000 {
		t.Fatal("count")
	}
}

func TestCatalogAtScale(t *testing.T) {
	if os.Getenv("CATALOG_SCALE") == "" {
		t.Skip("set CATALOG_SCALE=1")
	}
	_, c, _, b, sess := setupCatalog(t)
	did := external(t, c, b)
	db := c.AppDB()
	t.Log("seeding")
	seed := "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<100000) "
	if _, e := db.Exec(seed+`INSERT INTO assets(id,project_id,session_id,storage_install_id,storage_file_id,name) SELECT 'a'||i,'project-a',?,11,i,'File '||i FROM n`, sess); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(seed+`INSERT INTO posts(id,project_id,brand_id,destination,account_ref,destination_id,external_post_id,title,status) SELECT 'p'||i,'project-a',?,'website','site-1',?,i,'Publication '||i,'provider_reported_published' FROM n`, b, did); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(seed + `INSERT INTO post_assets(project_id,post_id,asset_id,position) SELECT 'project-a','p'||i,'a'||i,0 FROM n`); e != nil {
		t.Fatal(e)
	}
	t.Log("search")
	page := invoke(t, c, "posts_list", M{"limit": 50, "destination_id": did, "query": "Publication"})
	if len(maps(page["posts"])) != 50 || str(page, "next_cursor") == "" {
		t.Fatal("pagination")
	}
	t.Log("matrix")
	matrix := invoke(t, c, "distribution_matrix", M{"published_on": []string{did}, "limit": 50})
	if len(maps(matrix["assets"])) != 50 {
		t.Fatal("matrix")
	}
	t.Log("summary")
	if number(maps(invoke(t, c, "distribution_summary", M{})["groups"])[0], "publications") != 100000 {
		t.Fatal("summary")
	}
}

func TestManualReviewPreservesLinksAcrossSync(t *testing.T) {
	a, c, _, b, s := setupCatalog(t)
	asset := attach(t, a, c, s, 1)
	d := external(t, c, b)
	apply := func(item M) M {
		run := invoke(t, c, "sync_start", M{"destination_id": d})
		out := invoke(t, c, "posts_bulk_upsert", M{"sync_run_id": run["sync_run_id"], "destination_id": d, "idempotency_key": "batch", "publications": []M{item}})
		invoke(t, c, "sync_complete", run)
		result := maps(out["results"])[0]
		if result["error"] != nil {
			t.Fatal(result)
		}
		return result
	}
	item := M{"source_key": "one", "status": "scheduled", "assets": []M{{"provider_media_id": "media-1"}}}
	before := apply(item)
	if before["unmatched"] != true {
		t.Fatal("unresolved")
	}
	invoke(t, c, "posts_link_assets", M{"post_id": before["post_id"], "asset_ids": []string{asset}, "expected_revision": 1})
	item["status"] = "published"
	item["external_post_id"] = "native"
	after := apply(item)
	if after["unmatched"] != false || after["post_id"] != before["post_id"] {
		t.Fatal(after)
	}
	p, e := postByID(c.AppDB(), "project-a", str(before, "post_id"))
	if e != nil || p.Status != "provider_reported_published" || len(p.AssetIDs) != 1 || p.AssetIDs[0] != asset {
		t.Fatal(p, e)
	}
	item["source_key"] = "two"
	item["external_post_id"] = "another"
	if other := apply(item); other["unmatched"] != false {
		t.Fatal("confirmed provider mapping not reused")
	}
}

func TestCancellationAndConservativeAbsence(t *testing.T) {
	a, c, _, b, sess := setupCatalog(t)
	did := external(t, c, b)
	attach(t, a, c, sess, 1)
	run := invoke(t, c, "sync_start", M{"destination_id": did, "expected": 0})
	invoke(t, c, "sync_cancel", run)
	if _, err := batch(c.AppDB(), "project-a", M{"destination_id": did, "sync_run_id": run["sync_run_id"], "idempotency_key": "late", "publications": []M{}}, ""); err == nil {
		t.Fatal("cancelled run accepted writes")
	}
	gap := func() int {
		return len(maps(invoke(t, c, "distribution_matrix", M{"unpublished_on": []string{did}})["assets"]))
	}
	if gap() != 0 {
		t.Fatal("cancelled inventory claimed absence")
	}
	run = invoke(t, c, "sync_start", M{"destination_id": did, "expected": 0})
	run["coverage"] = M{"complete": true, "scope": "all"}
	invoke(t, c, "sync_complete", run)
	if gap() != 1 {
		t.Fatal("exhaustive empty inventory")
	}
	invoke(t, c, "posts_record", M{"destination_id": did, "brand_id": b, "status": "published", "content_type": "video", "evidence_source": "manual"})
	if gap() != 0 {
		t.Fatal("unlinked media must prevent absence")
	}
}

func TestMatchingAmbiguousStorageAndProjectIsolation(t *testing.T) {
	a, c, _, brand, sess := setupCatalog(t)
	did := external(t, c, brand)
	attach(t, a, c, sess, 1)
	other := str(object(invoke(t, c, "sessions_create", M{"brand_id": brand, "title": "Other"})["session"]), "id")
	attach(t, a, c, other, 1)
	run := invoke(t, c, "sync_start", M{"destination_id": did})
	input := M{"sync_run_id": run["sync_run_id"], "destination_id": did, "idempotency_key": "a", "publications": []M{{"external_post_id": "42", "status": "published", "assets": []M{{"storage_installation_id": 11, "storage_file_id": 1}}}}}
	got := invoke(t, c, "posts_bulk_upsert", input)
	if number(object(got["counts"]), "unmatched") != 1 {
		t.Fatal(got)
	}
	input["checkpoint"] = "changed"
	if _, err := batch(c.AppDB(), "project-a", input, ""); err == nil {
		t.Fatal("reused key changed payload")
	}
	if v := invoke(t, c.WithProject("other"), "destinations_list", M{}); len(maps(v["destinations"])) != 0 {
		t.Fatal(v)
	}
}

func TestSocialDraftReplacement(t *testing.T) {
	f := &socialFixture{}
	c := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("project-a"), tk.WithPlatform(f))
	a := &App{}
	b := object(invoke(t, c, "brands_create", M{"slug": "brand", "name": "Brand", "storage_root": "/brand/"})["brand"])["id"]
	did := invoke(t, c, "integrations_map", M{"install_id": 8, "account_id": 10, "brand_id": b})["destination_id"]
	target := M{"id": 321, "social_account_id": 10, "platform": "youtube", "status": "pending"}
	p := M{"id": 12, "body": "Sample", "status": "draft", "targets": []M{target}}
	f.posts = []M{p}
	sync := func() {
		invoke(t, c, "integrations_sync", M{"destination_id": did, "drafts": true})
		if e := a.syncTick(context.Background(), c.WithProject("other")); e != nil {
			t.Fatal(e)
		}
		if runs := maps(invoke(t, c, "sync_list", M{})["runs"]); runs[0]["status"] != "running" {
			t.Fatal("wrong project executed worker")
		}
		if e := a.syncTick(context.Background(), c); e != nil {
			t.Fatal(e)
		}
	}
	sync()
	target["id"] = 322
	target["status"] = "published"
	target["platform_post_id"] = "new"
	p["status"] = "published"
	sync()
	posts := maps(invoke(t, c, "posts_list", M{})["posts"])
	if len(posts) != 1 || posts[0]["external_post_id"] != "new" {
		t.Fatal(posts)
	}
}
