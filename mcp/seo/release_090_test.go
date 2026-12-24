package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func organicResponse(rank int, url string) *providerSERPResponse {
	return &providerSERPResponse{Raw: json.RawMessage(`{}`),
		ResultRaw: json.RawMessage(`{"items":[{"type":"organic","rank_absolute":` + strconv.Itoa(rank) + `,"url":"` + url + `"}]}`)}
}

func jobForProject(t *testing.T, db *sql.DB, pid string) refreshJob {
	t.Helper()
	jobs, err := loadRefreshJobs(db, `j.created_by_project_id = ?`, pid)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs = %v err=%v", jobs, err)
	}
	return jobs[0]
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFinishedCheckReachesBlockedProjectsAndRetries(t *testing.T) {
	ctx, loc := dataForSEOTestCtx(t, &yepPlatformStub{})
	db := ctx.AppDB()
	for _, pid := range []string{"A", "B", "C"} {
		addTestTracker(t, ctx, pid, "seo tools", loc, "daily")
	}
	now := time.Now().UTC()
	broke := rankTrackingSettings{Enabled: true, MonthlyBudgetUSD: 0}
	funded := rankTrackingSettings{Enabled: true, MonthlyBudgetUSD: 5}
	for _, step := range []struct {
		pid      string
		settings rankTrackingSettings
	}{{"A", broke}, {"B", funded}, {"C", funded}} {
		if err := createDueRefreshJobs(db, step.pid, step.settings, now); err != nil {
			t.Fatal(err)
		}
	}
	// C's delivery fails; A and B must still get the result.
	if _, err := db.Exec(`CREATE TRIGGER fail_c BEFORE INSERT ON serp_rank_observations WHEN NEW.project_id = 'C'
		BEGIN SELECT RAISE(ABORT, 'disk problem'); END`); err != nil {
		t.Fatal(err)
	}
	if err := completeRefreshJob(db, jobForProject(t, db, "B"), organicResponse(3, "https://example.com/"), 0.01); err == nil {
		t.Fatal("expected C's delivery error")
	}
	observed := func(pid string) int {
		return countRows(t, db, `SELECT COUNT(*) FROM serp_rank_observations WHERE project_id = ? AND rank = 3`, pid)
	}
	if observed("A") != 1 || observed("B") != 1 || observed("C") != 0 {
		t.Fatalf("observations A=%d B=%d C=%d", observed("A"), observed("B"), observed("C"))
	}
	if _, err := db.Exec(`DROP TRIGGER fail_c`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := applyUndeliveredChecks(db, "C", now); err != nil {
			t.Fatal(err)
		}
	}
	if observed("C") != 1 {
		t.Fatal("the undelivered result was not retried")
	}
	for pid, want := range map[string]float64{"A": 0, "B": 0.01, "C": 0} {
		var charged float64
		if err := db.QueryRow(`SELECT COALESCE(SUM(charged_usd), 0) FROM seo_spend WHERE project_id = ?`, pid).Scan(&charged); err != nil || charged != want {
			t.Fatalf("%s charged %v want %v err=%v", pid, charged, want, err)
		}
		if n := countRows(t, db, `SELECT COUNT(*) FROM seo_spend WHERE project_id = ?`, pid); n != 1 {
			t.Fatalf("%s has %d spend rows, want 1", pid, n)
		}
	}
}

func TestTurningTrackingOffHandsTheCheckOver(t *testing.T) {
	ctx, loc := dataForSEOTestCtx(t, &yepPlatformStub{})
	db := ctx.AppDB()
	addTestTracker(t, ctx, "A", "seo tools", loc, "daily")
	addTestTracker(t, ctx, "B", "seo tools", loc, "daily")
	now := time.Now().UTC()
	settings := rankTrackingSettings{Enabled: true, MonthlyBudgetUSD: 5}
	for _, pid := range []string{"A", "B"} {
		if err := createDueRefreshJobs(db, pid, settings, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := releaseUnsentRefreshJobs(db, "A"); err != nil {
		t.Fatal(err)
	}
	if err := createDueRefreshJobs(db, "B", settings, now); err != nil {
		t.Fatal(err)
	}
	var owner, status, role string
	if err := db.QueryRow(`SELECT j.created_by_project_id, j.status, jp.role FROM serp_refresh_jobs j
		JOIN serp_refresh_job_projects jp ON jp.job_id = j.id`).Scan(&owner, &status, &role); err != nil || owner != "B" || status != "pending" || role != "payer" {
		t.Fatalf("job owner=%s status=%s role=%s err=%v", owner, status, role, err)
	}
	if spent, err := projectTrackingCommitted(db, "A", now); err != nil || spent != 0 {
		t.Fatalf("A still commits %v err=%v", spent, err)
	}
}

func TestCollectorSeparatesQueuedFromFailedTasks(t *testing.T) {
	stub := &yepPlatformStub{responses: map[string]json.RawMessage{}}
	ctx, loc := dataForSEOTestCtx(t, stub)
	db := ctx.AppDB()
	addTestTracker(t, ctx, "A", "seo tools", loc, "daily")
	now := time.Now().UTC()
	if err := createDueRefreshJobs(db, "A", rankTrackingSettings{Enabled: true, MonthlyBudgetUSD: 5}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE serp_refresh_jobs SET status = 'submitted', provider_task_id = 'x', submitted_at = ?`, now.Unix()); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	for _, step := range []struct{ code, status string }{{"40602", "submitted"}, {"50000", "submitted"}, {"40501", "failed"}} {
		stub.responses["serp_organic_task_get"] = json.RawMessage(`{"status_code":20000,"tasks":[{"status_code":` + step.code + `,"status_message":"note","result":null}]}`)
		if err := a.runRankTrackingCollector(context.Background(), ctx.WithProject("A")); err != nil {
			t.Fatal(err)
		}
		var status string
		if err := db.QueryRow(`SELECT status FROM serp_refresh_jobs`).Scan(&status); err != nil || status != step.status {
			t.Fatalf("code %s left status %s, want %s (err=%v)", step.code, status, step.status, err)
		}
	}
}

func TestErrorStatusCodes(t *testing.T) {
	ctx, _ := dataForSEOTestCtx(t, &yepPlatformStub{})
	_, missing := getKeyword(ctx.AppDB(), "A", 99)
	for _, tc := range []struct {
		err  error
		want int
	}{{missing, 404}, {sql.ErrNoRows, 404}, {invalidInputf("id required"), 400}, {errors.New("boom"), 500}} {
		w := httptest.NewRecorder()
		writeJSONOrErr(w, nil, tc.err)
		if w.Code != tc.want {
			t.Fatalf("%v gave %d, want %d", tc.err, w.Code, tc.want)
		}
	}
}

func TestKeywordListCarriesAndSortsMetrics(t *testing.T) {
	ctx, loc := dataForSEOTestCtx(t, &yepPlatformStub{})
	db := ctx.AppDB()
	for text, m := range map[string][]any{"a": {nil, nil}, "b": {100, 60}, "c": {900, 20}} {
		id, err := insertKeywordRecord(db, "A", "google", text, loc, "US", "en")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE seo_terms SET volume = ?, difficulty = ? WHERE id = ?`, m[0], m[1], termIDForKeyword(t, db, id)); err != nil {
			t.Fatal(err)
		}
	}
	for sort, want := range map[string]string{"": "abc", "volume": "cba", "difficulty": "cba"} {
		out, err := (&App{}).toolKeywordsList(ctx, map[string]any{"_project_id": "A", "sort": sort})
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, k := range out.([]Keyword) {
			got += k.Text
			if k.Text == "c" && (k.Volume == nil || *k.Volume != 900) {
				t.Fatalf("volume missing on %+v", k)
			}
		}
		if got != want {
			t.Fatalf("sort %q = %s want %s", sort, got, want)
		}
	}
	if _, err := (&App{}).toolKeywordsList(ctx, map[string]any{"_project_id": "A", "sort": "nope"}); err == nil {
		t.Fatal("unknown sort accepted")
	}
}

func TestKeywordIdeasShareOneListAcrossLimits(t *testing.T) {
	stub := &yepPlatformStub{responses: map[string]json.RawMessage{
		"keyword_ideas": json.RawMessage(`{"status_code":20000,"tasks":[{"status_code":20000,"result":[{"items":[{"keyword":"one"},{"keyword":"two"},{"keyword":"three"}]}]}]}`),
	}}
	ctx, loc := dataForSEOTestCtx(t, stub)
	ideas := func(limit int, force bool) map[string]any {
		t.Helper()
		out, err := (&App{}).toolKeywordIdeas(ctx, map[string]any{"_project_id": "A", "seed_keywords": []any{"seed"},
			"location_id": float64(loc), "limit": float64(limit), "force": force})
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]any)
	}
	if first := ideas(3, false); first["cache_hit"] != false || len(first["items"].([]map[string]any)) != 3 {
		t.Fatalf("first = %v", first)
	}
	if smaller := ideas(2, false); smaller["cache_hit"] != true || len(smaller["items"].([]map[string]any)) != 2 {
		t.Fatalf("a smaller request was bought again: %v", smaller)
	}
	if forced := ideas(1, true); forced["cache_hit"] != false {
		t.Fatalf("forced = %v", forced)
	}
	if larger := ideas(3, false); larger["cache_hit"] != true || len(larger["items"].([]map[string]any)) != 3 {
		t.Fatalf("a forced smaller request shrank the list: %v", larger)
	}
}

func TestSERPLookupPrefersRequestedDepth(t *testing.T) {
	ctx, loc := dataForSEOTestCtx(t, &yepPlatformStub{})
	db := ctx.AppDB()
	id, err := insertKeywordRecord(db, "A", "google", "x", loc, "US", "en")
	if err != nil {
		t.Fatal(err)
	}
	term := termIDForKeyword(t, db, id)
	deep, _, err := persistSERPSnapshot(db, &term, "google", "x", loc, "dataforseo", "desktop", 100, organicResponse(1, "https://e.com/"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := persistSERPSnapshot(db, &term, "google", "x", loc, "dataforseo", "desktop", 10, organicResponse(1, "https://e.com/")); err != nil {
		t.Fatal(err)
	}
	if got, ok := latestSnapshotForTerm(db, term, "dataforseo", "desktop", 100); !ok || got != deep {
		t.Fatalf("snapshot %d, want %d", got, deep)
	}
	for _, v := range []any{"42", json.Number("42"), 42.0} {
		if toInt64(v) != 42 {
			t.Fatalf("toInt64(%T) = %d", v, toInt64(v))
		}
	}
}
