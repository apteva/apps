package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func dataForSEOTestCtx(t *testing.T, stub *yepPlatformStub) (*sdk.AppCtx, int64) {
	t.Helper()
	db := newSEOTestDBThrough(t, "999")
	loc := insertProviderTestLocation(t, db, "dataforseo", "google", 2840, "United States", "US", "en")
	stub.identity = &sdk.InstallIdentity{Bindings: map[string]any{providerRole: map[string]any{"ids": []int64{11}, "default_id": int64(11)}}}
	stub.connections = map[int64]*sdk.PlatformConnection{11: {ID: 11, AppSlug: "dataforseo"}}
	manifest := (&App{}).Manifest()
	return sdk.NewAppCtxForTest(&manifest, db, nil, stub, nil), loc
}

func addTestTracker(t *testing.T, ctx *sdk.AppCtx, pid, text string, loc int64, frequency string) int64 {
	t.Helper()
	db := ctx.AppDB()
	keywordID, err := insertKeywordRecord(db, pid, "google", text, loc, "US", "en")
	if err != nil {
		t.Fatal(err)
	}
	domainID, err := upsertDomainRecord(db, pid, "example.com", "", loc)
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := enableRankTracker(db, pid, keywordID, 0, domainID, "dataforseo", "desktop", frequency, 20, 100)
	if err != nil {
		t.Fatal(err)
	}
	return tracker.ID
}

func TestDataForSEONestedMetricsAreStored(t *testing.T) {
	envelope := func(item string) json.RawMessage {
		return json.RawMessage(`{"status_code":20000,"tasks":[{"status_code":20000,"result":[{"items":[` + item + `]}]}]}`)
	}
	for name, metrics := range map[string]string{
		"nested": `"keyword_info":{"search_volume":900,"cpc":2.5},"keyword_properties":{"keyword_difficulty":33}`,
		"flat":   `"search_volume":900,"cpc":2.5,"keyword_difficulty":33`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, loc := dataForSEOTestCtx(t, &yepPlatformStub{responses: map[string]json.RawMessage{
				"domain_rank_overview": envelope(`{"metrics":{"organic":{"count":5,"etv":10}}}`),
				"ranked_keywords": envelope(`{"keyword_data":{"keyword":"alpha",` + metrics + `},
					"ranked_serp_element":{"serp_item":{"rank_group":4,"url":"https://e.com/a","title":"A"}}}`),
			}})
			id, err := upsertDomainRecord(ctx.AppDB(), "A", "e.com", "", loc)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := refreshDomain(ctx, id, map[string]any{"_project_id": "A"}); err != nil {
				t.Fatal(err)
			}
			var volume, difficulty int64
			var cpc float64
			if err := ctx.AppDB().QueryRow(`SELECT volume, difficulty, cpc_usd FROM seo_terms WHERE text = 'alpha'`).
				Scan(&volume, &difficulty, &cpc); err != nil || volume != 900 || difficulty != 33 || cpc != 2.5 {
				t.Fatalf("metrics = %d/%d/%v err=%v", volume, difficulty, cpc, err)
			}
		})
	}
	for name, raw := range map[string]map[string]any{
		"top level": {"keyword": "beta", "keyword_info": map[string]any{"search_volume": 700.0, "cpc": 1.5}, "keyword_properties": map[string]any{"keyword_difficulty": 22.0}},
		"wrapped":   {"keyword_data": map[string]any{"keyword": "beta", "keyword_info": map[string]any{"search_volume": 700.0, "cpc": 1.5}, "keyword_properties": map[string]any{"keyword_difficulty": 22.0}}},
	} {
		idea := normalizeProviderKeywordIdea(raw, "seed")
		if idea["keyword"] != "beta" || idea["volume"] != 700.0 || idea["difficulty"] != 22.0 || idea["cpc"] != 1.5 {
			t.Fatalf("%s idea = %v", name, idea)
		}
	}
}

func TestListsPageAndClampLimit(t *testing.T) {
	ctx, loc := dataForSEOTestCtx(t, &yepPlatformStub{})
	const total = 1203
	if _, err := ctx.AppDB().Exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO keywords (project_id, search_engine, text, location_id, country_iso, language_iso)
		SELECT 'A', 'google', printf('k%04d', i), ?, 'US', 'en' FROM n`, total-1, loc); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.AppDB().Exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO search_entities (project_id, search_engine, entity_type, identifier)
		SELECT 'A', 'google', 'domain', printf('site%04d.test', i) FROM n`, total-1); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	for _, tc := range []struct{ limit, offset, want int }{{0, 0, 200}, {501, 0, 501}, {5000, 0, 1000}, {1000, 1000, 203}} {
		args := map[string]any{"_project_id": "A", "limit": float64(tc.limit), "offset": float64(tc.offset)}
		keywords, err := a.toolKeywordsList(ctx, args)
		if err != nil || len(keywords.([]Keyword)) != tc.want {
			t.Fatalf("keywords limit=%d offset=%d got %d err=%v", tc.limit, tc.offset, len(keywords.([]Keyword)), err)
		}
		entities, err := a.toolEntitiesList(ctx, args)
		if err != nil || len(entities.([]SearchEntity)) != tc.want {
			t.Fatalf("entities limit=%d offset=%d got %d err=%v", tc.limit, tc.offset, len(entities.([]SearchEntity)), err)
		}
	}
	found, err := a.toolEntitiesList(ctx, map[string]any{"_project_id": "A", "query": "SITE1202"})
	if err != nil || len(found.([]SearchEntity)) != 1 {
		t.Fatalf("entity search = %v err=%v", found, err)
	}
}

func TestSavingBudgetOnlyReschedulesBlockedTrackers(t *testing.T) {
	ctx, loc := dataForSEOTestCtx(t, &yepPlatformStub{})
	db := ctx.AppDB()
	monthly := addTestTracker(t, ctx, "A", "one", loc, "monthly")
	blocked := addTestTracker(t, ctx, "A", "two", loc, "weekly")
	next := time.Now().Add(20 * 24 * time.Hour).Unix()
	if _, err := db.Exec(`UPDATE serp_trackers SET next_run_at = ?`, next); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE serp_trackers SET last_error = ? WHERE id = ?`, budgetBlockedPrefix+" of $5.00 reached", blocked); err != nil {
		t.Fatal(err)
	}
	globalCtx = ctx
	w := httptest.NewRecorder()
	(&App{}).handleRankTrackingSettings(w, httptest.NewRequest(http.MethodPatch, "/rank-tracking/settings?project_id=A", strings.NewReader(`{"monthly_budget_usd":6}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body)
	}
	for id, want := range map[int64]int64{monthly: next, blocked: 0} {
		var got int64
		if err := db.QueryRow(`SELECT next_run_at FROM serp_trackers WHERE id = ?`, id).Scan(&got); err != nil || got != want {
			t.Fatalf("tracker %d next_run_at=%d want %d err=%v", id, got, want, err)
		}
	}
}

func TestFailedChecksShowOnEveryWaitingTracker(t *testing.T) {
	ctx, loc := dataForSEOTestCtx(t, &yepPlatformStub{})
	db := ctx.AppDB()
	trackers := map[string]int64{}
	for _, pid := range []string{"A", "B", "C"} {
		trackers[pid] = addTestTracker(t, ctx, pid, "seo tools", loc, "daily")
	}
	now := time.Now().UTC()
	settings := rankTrackingSettings{Enabled: true, MonthlyBudgetUSD: 5}
	for _, pid := range []string{"A", "B"} {
		if err := createDueRefreshJobs(db, pid, settings, now); err != nil {
			t.Fatal(err)
		}
	}
	failPendingRefreshJobs(db, `created_by_project_id = ?`, []any{"A"}, "provider down", now)
	// C joins after the failure.
	if err := createDueRefreshJobs(db, "C", settings, now); err != nil {
		t.Fatal(err)
	}
	for pid, id := range trackers {
		var lastError string
		if err := db.QueryRow(`SELECT last_error FROM serp_trackers WHERE id = ?`, id).Scan(&lastError); err != nil || !strings.Contains(lastError, "provider down") {
			t.Fatalf("project %s last_error=%q err=%v", pid, lastError, err)
		}
	}
}

func TestUnavailableMetricsAreNotBoughtAgain(t *testing.T) {
	ctx, loc := dataForSEOTestCtx(t, &yepPlatformStub{})
	db := ctx.AppDB()
	keywordID, err := insertKeywordRecord(db, "A", "google", "rare term", loc, "US", "en")
	if err != nil {
		t.Fatal(err)
	}
	volume := int64(100)
	buy := func() {
		t.Helper()
		jobs, err := createKeywordMetricJobsForce(db, "A", []int64{keywordID}, true)
		if err != nil {
			t.Fatal(err)
		}
		items, err := pendingKeywordMetricItems(db, jobs[0].ID, "volume")
		if err != nil {
			t.Fatal(err)
		}
		if err := persistKeywordVolumeBatch(db, loc, items, map[string]dfsKeywordVolumeItem{"rare term": {SearchVolume: &volume, Raw: json.RawMessage(`{}`)}}); err != nil {
			t.Fatal(err)
		}
		items, err = pendingKeywordMetricItems(db, jobs[0].ID, "difficulty")
		if err != nil {
			t.Fatal(err)
		}
		if err := persistKeywordDifficultyBatch(db, loc, items, nil); err != nil {
			t.Fatal(err)
		}
		if err := finalizeKeywordMetricJob(db, jobs[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	remaining := func() int {
		t.Helper()
		jobs, err := createKeywordMetricJobs(db, "A", []int64{keywordID})
		if err != nil {
			t.Fatal(err)
		}
		left, err := reuseFreshKeywordMetrics(db, &jobs[0], loc)
		if err != nil {
			t.Fatal(err)
		}
		if err := finalizeKeywordMetricJob(db, jobs[0].ID); err != nil {
			t.Fatal(err)
		}
		return left
	}
	buy()
	if left := remaining(); left != 0 {
		t.Fatalf("a fresh answer without difficulty was bought again (%d left)", left)
	}
	out, err := refreshKeyword(ctx, keywordID, map[string]any{"_project_id": "A"})
	if err != nil {
		t.Fatal(err)
	}
	result := out.(map[string]any)
	if result["cache_hit"] != true || result["status"] != "partial" {
		t.Fatalf("single refresh = %v", result)
	}
	// Only the real answer ages; the reused one from above does not renew it.
	if _, err := db.Exec(`UPDATE keyword_metric_job_items SET updated_at = ? WHERE reused = 0`, time.Now().Add(-31*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if left := remaining(); left != 1 {
		t.Fatalf("an expired answer was reused (%d left)", left)
	}
}

func TestOlderMetricsStayVisibleBehindNewerGaps(t *testing.T) {
	ctx, loc := dataForSEOTestCtx(t, &yepPlatformStub{})
	db := ctx.AppDB()
	keywordID, err := insertKeywordRecord(db, "A", "google", "x", loc, "US", "en")
	if err != nil {
		t.Fatal(err)
	}
	term := termIDForKeyword(t, db, keywordID)
	for _, row := range [][]any{{100, 500, 40}, {200, 600, nil}, {300, nil, nil}} {
		if _, err := db.Exec(`INSERT INTO keyword_metrics (term_id, location_id, provider, ts, volume, difficulty) VALUES (?, ?, 'dataforseo', ?, ?, ?)`,
			term, loc, row[0], row[1], row[2]); err != nil {
			t.Fatal(err)
		}
	}
	keyword, err := getKeyword(db, "A", keywordID)
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := latestKeywordMetrics(db, keyword, "dataforseo")
	if err != nil || metrics == nil || metrics.TS != 200 || metrics.Volume == nil || *metrics.Volume != 600 || metrics.Difficulty == nil || *metrics.Difficulty != 40 {
		t.Fatalf("metrics = %+v err=%v", metrics, err)
	}
	if _, _, err := persistSERPSnapshot(db, &term, "google", "x", loc, "dataforseo", "desktop", 10,
		&providerSERPResponse{ResultRaw: []byte(`{"items":[{"type":"organic","rank_absolute":1,"url":"https://e.com/","title":"E"}]}`), Raw: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	out, err := contentOpportunities(db, "A", "google", 10)
	if err != nil {
		t.Fatal(err)
	}
	items := out.(map[string]any)["items"].([]map[string]any)
	if len(items) != 1 || items[0]["metrics_status"] != "available" {
		t.Fatalf("opportunities = %v", items)
	}
}
