package main

import (
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// ─── Migration 012 ───────────────────────────────────────────────

func TestMigration012SharesDataAcrossProjects(t *testing.T) {
	db := newSEOTestDBThrough(t, "011")
	seed := []string{
		`INSERT INTO seo_locations (id, provider, search_engine, location_code, location_name, country_iso, language_code, language_name)
		 VALUES (1, 'dataforseo', 'google', 2840, 'United States', 'US', 'en', 'English')`,
		`INSERT INTO domains (id, project_id, host) VALUES (10, 'A', 'example.com'), (20, 'B', 'example.com')`,
		`INSERT INTO keywords (id, project_id, search_engine, text, location_id, country_iso, language_iso)
		 VALUES (11, 'A', 'google', 'seo tools', 1, 'US', 'en'), (21, 'B', 'google', 'seo tools', 1, 'US', 'en')`,
		// The same provider observation stored once per project: de-duplicated.
		`INSERT INTO keyword_metrics (keyword_id, location_id, provider, ts, volume, difficulty)
		 VALUES (11, 1, 'dataforseo', 100, 500, 40), (21, 1, 'dataforseo', 100, 500, 40), (21, 1, 'dataforseo', 200, 600, 41)`,
		`INSERT INTO domain_metrics (domain_id, location_id, provider, ts, organic_traffic)
		 VALUES (10, 1, 'dataforseo', 100, 1000), (20, 1, 'dataforseo', 100, 1000)`,
		`INSERT INTO rankings (domain_id, keyword_id, location_id, provider, ts, observed_date, rank, rank_url, device)
		 VALUES (10, 11, 1, 'dataforseo', 100, '2026-07-01', 3, 'https://example.com/a', 'desktop'),
		        (20, 21, 1, 'dataforseo', 101, '2026-07-01', 3, 'https://example.com/a', 'desktop')`,
		`INSERT INTO ranking_observations (domain_id, location_id, provider, device, ts, observed_date, result_count)
		 VALUES (10, 1, 'dataforseo', 'desktop', 100, '2026-07-01', 1), (20, 1, 'dataforseo', 'desktop', 101, '2026-07-01', 1)`,
		`INSERT INTO backlinks (domain_id, provider, source_url, dest_url, anchor, first_seen, last_seen)
		 VALUES (10, 'dataforseo', 'https://s.test/', 'https://example.com/', 'x', 50, 90),
		        (20, 'dataforseo', 'https://s.test/', 'https://example.com/', 'x', 40, 95)`,
		`INSERT INTO search_entities (id, project_id, search_engine, entity_type, identifier)
		 VALUES (30, 'A', 'google', 'page', 'https://example.com/a'), (31, 'B', 'google', 'page', 'https://example.com/a')`,
		`INSERT INTO search_serp_snapshots (id, project_id, search_engine, keyword_id, keyword_text, location_id, provider, ts)
		 VALUES (40, 'A', 'google', 11, 'seo tools', 1, 'dataforseo', 100), (41, 'B', 'google', 21, 'seo tools', 1, 'dataforseo', 200)`,
		`INSERT INTO search_serp_results (snapshot_id, entity_id, rank, result_type, url, identifier)
		 VALUES (40, 30, 1, 'organic', 'https://example.com/a', 'https://example.com/a'),
		        (41, 31, 1, 'organic', 'https://example.com/a', 'https://example.com/a')`,
		`INSERT INTO serp_refresh_jobs (id, project_id, keyword_id, location_id, provider, depth, observed_date, status, provider_task_id, estimated_cost_usd, actual_cost_usd)
		 VALUES (50, 'A', 11, 1, 'dataforseo', 20, '2026-07-02', 'complete', 'task-a', 0.0006, 0.0006),
		        (51, 'B', 21, 1, 'dataforseo', 20, '2026-07-02', 'pending', '', 0.0006, 0),
		        (52, 'A', 11, 1, 'dataforseo', 20, '2026-07-03', 'budget_blocked', '', 0.0006, 0)`,
	}
	for _, q := range seed {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("seed %q: %v", q[:40], err)
		}
	}
	migrateSEOTestDBAfter(t, db, "011")

	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM seo_terms`); n != 1 {
		t.Fatalf("seo_terms = %d, want 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM seo_hosts`); n != 1 {
		t.Fatalf("seo_hosts = %d, want 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM keywords WHERE id IN (11, 21) AND term_id = (SELECT id FROM seo_terms)`); n != 2 {
		t.Fatalf("keywords keeping ids with term = %d, want 2", n)
	}
	if n := count(`SELECT COUNT(*) FROM domains WHERE id IN (10, 20) AND host_id = (SELECT id FROM seo_hosts)`); n != 2 {
		t.Fatalf("domains keeping ids with host = %d, want 2", n)
	}
	if n := count(`SELECT COUNT(*) FROM keyword_metrics`); n != 2 {
		t.Fatalf("keyword_metrics = %d, want 2 (one per distinct ts)", n)
	}
	if n := count(`SELECT COUNT(*) FROM domain_metrics`); n != 1 {
		t.Fatalf("domain_metrics = %d, want 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM rankings`); n != 1 {
		t.Fatalf("rankings = %d, want 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM ranking_observations`); n != 1 {
		t.Fatalf("ranking_observations = %d, want 1", n)
	}
	var firstSeen, lastSeen int64
	if err := db.QueryRow(`SELECT first_seen, last_seen FROM backlinks`).Scan(&firstSeen, &lastSeen); err != nil {
		t.Fatal(err)
	}
	if firstSeen != 40 || lastSeen != 95 {
		t.Fatalf("merged backlink first/last = %d/%d, want 40/95", firstSeen, lastSeen)
	}
	if n := count(`SELECT COUNT(*) FROM project_searches WHERE project_id IN ('A', 'B')`); n != 2 {
		t.Fatalf("project_searches = %d, want 2", n)
	}
	if n := count(`SELECT COUNT(*) FROM search_serp_results WHERE entity_type = 'page'`); n != 2 {
		t.Fatalf("results with entity_type = %d, want 2", n)
	}
	for role, want := range map[string]int{"payer": 1, "joined": 1, "budget_blocked": 1} {
		if n := count(`SELECT COUNT(*) FROM serp_refresh_job_projects WHERE role = ?`, role); n != want {
			t.Fatalf("job project role %s = %d, want %d", role, n, want)
		}
	}
	if n := count(`SELECT COUNT(*) FROM serp_refresh_jobs`); n != 2 {
		t.Fatalf("serp_refresh_jobs = %d, want 2 (shared per term and day)", n)
	}
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("foreign_key_check reported violations after 012")
	}
}

// ─── runSharedFetch ──────────────────────────────────────────────

func TestRunSharedFetch_CacheForceMaxAgeAndJoin(t *testing.T) {
	db := newSEOTestDBThrough(t, "999")
	calls := 0
	fn := func() error { calls++; return nil }
	f := freshness{MaxAge: 24 * time.Hour}

	out, err := runSharedFetch(db, "A", fetchKindDomain, "1:1", "dataforseo", "", 0, f, fn)
	if err != nil || out.CacheHit || calls != 1 {
		t.Fatalf("first fetch out=%+v err=%v calls=%d", out, err, calls)
	}
	out, err = runSharedFetch(db, "B", fetchKindDomain, "1:1", "dataforseo", "", 0, f, fn)
	if err != nil || !out.CacheHit || calls != 1 {
		t.Fatalf("fresh fetch was not reused: out=%+v err=%v calls=%d", out, err, calls)
	}
	out, err = runSharedFetch(db, "B", fetchKindDomain, "1:1", "dataforseo", "", 0, freshness{Force: true, MaxAge: 24 * time.Hour}, fn)
	if err != nil || out.CacheHit || calls != 2 {
		t.Fatalf("force did not fetch: out=%+v err=%v calls=%d", out, err, calls)
	}
	// Age the stored fetch to 3 hours: a 1-hour max age fetches again.
	if _, err := db.Exec(`UPDATE seo_fetches SET completed_at = ?`, time.Now().Add(-3*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if out, _ := runSharedFetch(db, "A", fetchKindDomain, "1:1", "dataforseo", "", 0, freshnessFromArgs(fetchKindDomain, map[string]any{"max_age_hours": 1}), fn); out.CacheHit || calls != 3 {
		t.Fatalf("max_age_hours=1 reused 3h old data: out=%+v calls=%d", out, calls)
	}
	if _, err := db.Exec(`UPDATE seo_fetches SET completed_at = ?`, time.Now().Add(-3*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if out, _ := runSharedFetch(db, "A", fetchKindDomain, "1:1", "dataforseo", "", 0, freshnessFromArgs(fetchKindDomain, map[string]any{"max_age_hours": "6"}), fn); !out.CacheHit || calls != 3 {
		t.Fatalf("max_age_hours=6 did not reuse 3h old data: out=%+v calls=%d", out, calls)
	}

	var paid, hits int
	if err := db.QueryRow(`SELECT COALESCE(SUM(cache_hit = 0), 0), COALESCE(SUM(cache_hit = 1), 0) FROM seo_spend WHERE kind = ?`, fetchKindDomain).Scan(&paid, &hits); err != nil {
		t.Fatal(err)
	}
	if paid != 3 || hits != 2 {
		t.Fatalf("spend rows paid=%d hits=%d, want 3 and 2", paid, hits)
	}
}

func TestRunSharedFetch_ConcurrentCallerJoins(t *testing.T) {
	db := newSEOTestDBThrough(t, "999")
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	slow := func() error {
		calls.Add(1)
		close(started)
		<-release
		return nil
	}
	f := freshness{MaxAge: 24 * time.Hour}
	var wg sync.WaitGroup
	var first fetchOutcome
	var firstErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		first, firstErr = runSharedFetch(db, "A", fetchKindSERP, "7", "dataforseo", "desktop", 20, f, slow)
	}()
	<-started
	var second fetchOutcome
	var secondErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		second, secondErr = runSharedFetch(db, "B", fetchKindSERP, "7", "dataforseo", "desktop", 20, f, func() error {
			calls.Add(1)
			return errors.New("second caller must not fetch")
		})
	}()
	time.Sleep(400 * time.Millisecond)
	close(release)
	wg.Wait()
	if firstErr != nil || secondErr != nil {
		t.Fatalf("errors: %v / %v", firstErr, secondErr)
	}
	if calls.Load() != 1 || first.CacheHit || !second.CacheHit || !second.Joined {
		t.Fatalf("calls=%d first=%+v second=%+v", calls.Load(), first, second)
	}
	var hit int
	if err := db.QueryRow(`SELECT cache_hit FROM seo_spend WHERE project_id = 'B'`).Scan(&hit); err != nil || hit != 1 {
		t.Fatalf("joined spend cache_hit=%d err=%v", hit, err)
	}
}

// ─── Cross-project domain refresh ────────────────────────────────

func TestRefreshDomain_SecondProjectReusesSharedData(t *testing.T) {
	db := newSEOTestDBThrough(t, "999")
	locID := insertProviderTestLocation(t, db, "yepapi", "google", 2840, "United States", "US", "en")
	domainA, err := upsertDomainRecord(db, "A", "example.com", "", locID)
	if err != nil {
		t.Fatal(err)
	}
	domainB, err := upsertDomainRecord(db, "B", "example.com", "", locID)
	if err != nil {
		t.Fatal(err)
	}
	stub := &yepPlatformStub{
		responses: map[string]json.RawMessage{
			"seo_domain_overview": json.RawMessage(`{"ok":true,"data":{"domain":"example.com","organicTraffic":900,"organicKeywords":12}}`),
			"seo_domain_keywords": json.RawMessage(`{"ok":true,"data":{"keywords":[{"keyword":"example guide","position":3,"searchVolume":1000,"url":"https://example.com/guide","title":"Guide"}]}}`),
		},
		identity:    &sdk.InstallIdentity{Bindings: map[string]any{providerRole: map[string]any{"ids": []int64{22}, "default_id": int64(22)}}},
		connections: map[int64]*sdk.PlatformConnection{22: {ID: 22, AppSlug: "yepapi"}},
	}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, nil, stub, nil)

	outA, err := refreshDomain(ctx, domainA, map[string]any{"_project_id": "A"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stub.calls) != 2 || outA.(map[string]any)["cache_hit"] != false {
		t.Fatalf("A refresh calls=%v out=%v", stub.calls, outA)
	}
	outB, err := refreshDomain(ctx, domainB, map[string]any{"_project_id": "B"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stub.calls) != 2 {
		t.Fatalf("B refresh called the provider again: %v", stub.calls)
	}
	resB := outB.(map[string]any)
	organicKW, _ := json.Marshal(resB["organic_kw"])
	if resB["cache_hit"] != true || resB["charged"] != false || string(organicKW) != "12" {
		t.Fatalf("B refresh out = %v", resB)
	}
	for _, pid := range []string{"A", "B"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM keywords WHERE project_id = ? AND text = 'example guide'`, pid).Scan(&n); err != nil || n != 1 {
			t.Fatalf("project %s ranked keyword count=%d err=%v", pid, n, err)
		}
	}
	d, err := getDomain(db, "B", domainB)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := currentRankingsForDomain(db, d, 0, 20)
	if err != nil || len(rows) != 1 {
		t.Fatalf("B current rankings = %+v err=%v", rows, err)
	}
	var hitA, hitB int
	_ = db.QueryRow(`SELECT cache_hit FROM seo_spend WHERE project_id = 'A' AND kind = ?`, fetchKindDomain).Scan(&hitA)
	_ = db.QueryRow(`SELECT cache_hit FROM seo_spend WHERE project_id = 'B' AND kind = ?`, fetchKindDomain).Scan(&hitB)
	if hitA != 0 || hitB != 1 {
		t.Fatalf("spend cache_hit A=%d B=%d, want 0 and 1", hitA, hitB)
	}
}

// ─── Shared SERPs ────────────────────────────────────────────────

func TestSharedSERPVisibleAfterProjectSearchWithOwnEntities(t *testing.T) {
	db := newSEOTestDBThrough(t, "999")
	locID := insertProviderTestLocation(t, db, "dataforseo", "google", 2840, "United States", "US", "en")
	termID, err := upsertTerm(db, "google", "seo tools", locID, "US", "en", "serp", "")
	if err != nil {
		t.Fatal(err)
	}
	snapshotID, _, err := persistSERPSnapshot(db, &termID, "google", "seo tools", locID, "dataforseo", "desktop", 10,
		&providerSERPResponse{ResultRaw: json.RawMessage(`{"items":[{"type":"organic","rank_absolute":1,"url":"https://example.com/a","title":"A"}]}`), Raw: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := applySERPToProject(db, "A", snapshotID); err != nil {
		t.Fatal(err)
	}
	visible := func(pid string) int {
		t.Helper()
		got, err := contentOpportunitiesProvider(db, pid, "google", 10, "dataforseo")
		if err != nil {
			t.Fatal(err)
		}
		return len(got.(map[string]any)["items"].([]map[string]any))
	}
	if visible("A") != 1 || visible("B") != 0 {
		t.Fatalf("visibility before B searched: A=%d B=%d, want 1 and 0", visible("A"), visible("B"))
	}
	// B gets the same SERP from the cache: it becomes visible with B's own entity.
	if err := applySERPToProject(db, "B", snapshotID); err != nil {
		t.Fatal(err)
	}
	if visible("B") != 1 {
		t.Fatal("SERP not visible to B after its search")
	}
	var entityB int64
	if err := db.QueryRow(`SELECT id FROM search_entities WHERE project_id = 'B' AND identifier = 'https://example.com/a'`).Scan(&entityB); err != nil {
		t.Fatal(err)
	}
	rows, err := snapshotRankingsForProject(db, "B", snapshotID)
	if err != nil || len(rows) != 1 || rows[0].EntityID == nil || *rows[0].EntityID != entityB {
		t.Fatalf("B rankings = %+v err=%v, want entity %d", rows, err, entityB)
	}
}

// ─── Library ─────────────────────────────────────────────────────

func TestKeywordLibraryPrivacy(t *testing.T) {
	db := newSEOTestDBThrough(t, "999")
	locID := insertProviderTestLocation(t, db, "dataforseo", "google", 2840, "United States", "US", "en")
	if !getProjectSettings(db, "A").ShareToLibrary {
		t.Fatal("share_to_library must default to true")
	}
	if err := saveProjectSettings(db, projectSettings{ProjectID: "B", ShareToLibrary: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := insertKeywordRecord(db, "B", "google", "secret plan", locID, "US", "en"); err != nil {
		t.Fatal(err)
	}
	var private string
	if err := db.QueryRow(`SELECT COALESCE(private_project_id, '') FROM seo_terms WHERE text = 'secret plan'`).Scan(&private); err != nil || private != "B" {
		t.Fatalf("private_project_id = %q err=%v, want B", private, err)
	}
	total := func(pid string) int64 {
		t.Helper()
		res, err := searchKeywordLibrary(db, pid, map[string]any{"query": "secret"})
		if err != nil {
			t.Fatal(err)
		}
		return res.Total
	}
	if total("A") != 0 || total("B") != 1 {
		t.Fatalf("library totals A=%d B=%d, want 0 and 1", total("A"), total("B"))
	}
	if _, err := insertKeywordRecord(db, "A", "google", "secret plan", locID, "US", "en"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COALESCE(private_project_id, '') FROM seo_terms WHERE text = 'secret plan'`).Scan(&private); err != nil || private != "" {
		t.Fatalf("term still private after a sharing project added it: %q err=%v", private, err)
	}
	if total("A") != 1 {
		t.Fatal("public term not visible to A")
	}
}

func TestKeywordLibrarySearchFiltersAndAddFromLibrary(t *testing.T) {
	db := newSEOTestDBThrough(t, "999")
	locID := insertProviderTestLocation(t, db, "dataforseo", "google", 2840, "United States", "US", "en")
	type seed struct {
		text              string
		volume, difficult int64
	}
	termIDs := map[string]int64{}
	for _, s := range []seed{{"alpha", 1000, 50}, {"beta", 50, 5}, {"gamma", 300, 10}} {
		id, err := upsertTerm(db, "google", s.text, locID, "US", "en", "ideas", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO keyword_metrics (term_id, location_id, provider, ts, volume, difficulty) VALUES (?, ?, 'dataforseo', ?, ?, ?)`,
			id, locID, time.Now().Unix(), s.volume, s.difficult); err != nil {
			t.Fatal(err)
		}
		if err := refreshTermLibraryMetrics(db, id); err != nil {
			t.Fatal(err)
		}
		termIDs[s.text] = id
	}
	if _, err := addKeywordsFromLibrary(db, "A", []int64{termIDs["alpha"]}); err != nil {
		t.Fatal(err)
	}
	keywords := func(res *librarySearchResult) []string {
		out := []string{}
		for _, item := range res.Items {
			out = append(out, item.Keyword)
		}
		return out
	}
	res, err := searchKeywordLibrary(db, "A", map[string]any{"min_volume": 100})
	if err != nil {
		t.Fatal(err)
	}
	if got := keywords(res); len(got) != 2 || got[0] != "alpha" || got[1] != "gamma" || !res.Items[0].InProject {
		t.Fatalf("min_volume result = %v %+v", got, res.Items)
	}
	res, err = searchKeywordLibrary(db, "A", map[string]any{"min_volume": 100, "not_in_project": true})
	if err != nil {
		t.Fatal(err)
	}
	if got := keywords(res); len(got) != 1 || got[0] != "gamma" {
		t.Fatalf("not_in_project result = %v", got)
	}
	res, err = searchKeywordLibrary(db, "A", map[string]any{"sort": "difficulty"})
	if err != nil {
		t.Fatal(err)
	}
	if got := keywords(res); len(got) != 3 || got[0] != "beta" || got[2] != "alpha" {
		t.Fatalf("difficulty sort = %v", got)
	}
	added, err := addKeywordsFromLibrary(db, "B", []int64{termIDs["gamma"]})
	if err != nil || len(added) != 1 {
		t.Fatalf("add from library = %+v err=%v", added, err)
	}
	metrics, err := latestKeywordMetrics(db, &added[0], "dataforseo")
	if err != nil || metrics == nil || metrics.Volume == nil || *metrics.Volume != 300 {
		t.Fatalf("added keyword metrics = %+v err=%v", metrics, err)
	}
}

// ─── Shared scheduled tracking ───────────────────────────────────

func TestSharedTracking_PayerJoinerTakeoverAndRefund(t *testing.T) {
	db := newSEOTestDBThrough(t, "999")
	locID := insertProviderTestLocation(t, db, "dataforseo", "google", 2840, "United States", "US", "en")
	for _, pid := range []string{"A", "B"} {
		keywordID, err := insertKeywordRecord(db, pid, "google", "seo tools", locID, "US", "en")
		if err != nil {
			t.Fatal(err)
		}
		domainID, err := upsertDomainRecord(db, pid, "example.com", "", locID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := enableRankTracker(db, pid, keywordID, 0, domainID, "dataforseo", "desktop", "daily", 20, 100); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC) // a Wednesday
	if err := createDueRefreshJobs(db, "A", rankTrackingSettings{Enabled: true, MonthlyBudgetUSD: 5}, now); err != nil {
		t.Fatal(err)
	}
	// B has no budget at all, but joining A's check costs nothing.
	if err := createDueRefreshJobs(db, "B", rankTrackingSettings{Enabled: true, MonthlyBudgetUSD: 0}, now); err != nil {
		t.Fatal(err)
	}
	var jobID int64
	var createdBy, status string
	if err := db.QueryRow(`SELECT id, created_by_project_id, status FROM serp_refresh_jobs`).Scan(&jobID, &createdBy, &status); err != nil {
		t.Fatal(err)
	}
	if createdBy != "A" || status != "pending" {
		t.Fatalf("job created_by=%s status=%s", createdBy, status)
	}
	roles := func(id int64) map[string]string {
		t.Helper()
		rows, err := db.Query(`SELECT project_id, role, charged_usd FROM serp_refresh_job_projects WHERE job_id = ?`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var pid, role string
			var charged float64
			if err := rows.Scan(&pid, &role, &charged); err != nil {
				t.Fatal(err)
			}
			if charged > 0 {
				role += "+charged"
			}
			out[pid] = role
		}
		return out
	}
	if got := roles(jobID); got["A"] != "payer+charged" || got["B"] != "joined" {
		t.Fatalf("roles = %v", got)
	}

	jobs, err := loadRefreshJobs(db, `j.id = ?`, jobID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("load job: %v %v", jobs, err)
	}
	response := &providerSERPResponse{ResultRaw: json.RawMessage(`{"items":[{"type":"organic","rank_absolute":2,"url":"https://example.com/page"}]}`), Raw: json.RawMessage(`{}`)}
	if err := completeRefreshJob(db, jobs[0], response, 0.01); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []string{"A", "B"} {
		var found, rank int64
		if err := db.QueryRow(`SELECT found, rank FROM serp_rank_observations WHERE project_id = ?`, pid).Scan(&found, &rank); err != nil {
			t.Fatalf("project %s observation: %v", pid, err)
		}
		if found != 1 || rank != 2 {
			t.Fatalf("project %s observation found=%d rank=%d", pid, found, rank)
		}
	}
	var chargedA, chargedB float64
	_ = db.QueryRow(`SELECT charged_usd FROM serp_refresh_job_projects WHERE job_id = ? AND project_id = 'A'`, jobID).Scan(&chargedA)
	_ = db.QueryRow(`SELECT charged_usd FROM serp_refresh_job_projects WHERE job_id = ? AND project_id = 'B'`, jobID).Scan(&chargedB)
	if chargedA != 0.01 || chargedB != 0 {
		t.Fatalf("charged A=%v B=%v, want 0.01 and 0", chargedA, chargedB)
	}

	// Next day A has no budget left: the job is blocked; B, with budget,
	// takes it over and pays.
	next := now.Add(24 * time.Hour)
	if _, err := db.Exec(`UPDATE serp_trackers SET next_run_at = 0`); err != nil {
		t.Fatal(err)
	}
	if err := createDueRefreshJobs(db, "A", rankTrackingSettings{Enabled: true, MonthlyBudgetUSD: 0.01}, next); err != nil {
		t.Fatal(err)
	}
	var nextJob int64
	if err := db.QueryRow(`SELECT id, status FROM serp_refresh_jobs WHERE observed_date = '2026-08-13'`).Scan(&nextJob, &status); err != nil {
		t.Fatal(err)
	}
	if status != "budget_blocked" {
		t.Fatalf("over-budget creator status = %s", status)
	}
	if err := createDueRefreshJobs(db, "B", rankTrackingSettings{Enabled: true, MonthlyBudgetUSD: 5}, next); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT created_by_project_id, status FROM serp_refresh_jobs WHERE id = ?`, nextJob).Scan(&createdBy, &status); err != nil {
		t.Fatal(err)
	}
	if createdBy != "B" || status != "pending" {
		t.Fatalf("takeover created_by=%s status=%s", createdBy, status)
	}
	if got := roles(nextJob); got["B"] != "payer+charged" || got["A"] != "budget_blocked" {
		t.Fatalf("takeover roles = %v", got)
	}

	// Never submitted: failing it refunds the payer.
	failPendingRefreshJobs(db, `id = ?`, []any{nextJob}, "gave up", next)
	if got := roles(nextJob); got["B"] != "payer" {
		t.Fatalf("roles after refund = %v", got)
	}
	if err := db.QueryRow(`SELECT status FROM serp_refresh_jobs WHERE id = ?`, nextJob).Scan(&status); err != nil || status != "failed" {
		t.Fatalf("status after failure = %s err=%v", status, err)
	}
}

// ─── Bulk keyword metrics reuse ──────────────────────────────────

func TestReuseFreshKeywordMetrics_SkipsFreshUnlessForced(t *testing.T) {
	db := newSEOTestDBThrough(t, "999")
	locID := insertProviderTestLocation(t, db, "dataforseo", "google", 2840, "United States", "US", "en")
	fresh, err := insertKeywordRecord(db, "A", "google", "fresh term", locID, "US", "en")
	if err != nil {
		t.Fatal(err)
	}
	stale, err := insertKeywordRecord(db, "A", "google", "stale term", locID, "US", "en")
	if err != nil {
		t.Fatal(err)
	}
	for keywordID, age := range map[int64]time.Duration{fresh: time.Hour, stale: 40 * 24 * time.Hour} {
		if _, err := db.Exec(`INSERT INTO keyword_metrics (term_id, location_id, provider, ts, volume, difficulty) VALUES (?, ?, 'dataforseo', ?, 100, 10)`,
			termIDForKeyword(t, db, keywordID), locID, time.Now().Add(-age).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := createKeywordMetricJobs(db, "A", []int64{fresh, stale})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("create job = %+v err=%v", jobs, err)
	}
	remaining, err := reuseFreshKeywordMetrics(db, &jobs[0], locID)
	if err != nil || remaining != 1 {
		t.Fatalf("remaining = %d err=%v, want only the stale keyword", remaining, err)
	}
	var hits int
	if err := db.QueryRow(`SELECT COUNT(*) FROM seo_spend WHERE cache_hit = 1 AND kind = ?`, fetchKindKeywordMetrics).Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("cache-hit spend rows = %d err=%v", hits, err)
	}
	forced, err := createKeywordMetricJobsForce(db, "A", []int64{fresh}, true)
	if err != nil || len(forced) != 1 || forced[0].ID == jobs[0].ID {
		t.Fatalf("forced job = %+v err=%v", forced, err)
	}
	remaining, err = reuseFreshKeywordMetrics(db, &forced[0], locID)
	if err != nil || remaining != 1 {
		t.Fatalf("forced remaining = %d err=%v, want 1", remaining, err)
	}
}
