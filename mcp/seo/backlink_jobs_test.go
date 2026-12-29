package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type linkStub struct {
	*yepPlatformStub
	mu      sync.Mutex
	tasks   []map[string]any
	replies []string
}

func (s *linkStub) ExecuteIntegrationTool(_ int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	batch, ok := input["tasks"].([]map[string]any)
	if tool != "backlinks_list" || !ok || len(batch) != 1 {
		return nil, fmt.Errorf("unexpected provider request %s", tool)
	}
	s.tasks = append(s.tasks, batch[0])
	if len(s.replies) == 0 {
		return nil, fmt.Errorf("unexpected paid request")
	}
	raw := s.replies[0]
	s.replies = s.replies[1:]
	if raw == "timeout" {
		return nil, fmt.Errorf("timeout")
	}
	return &sdk.ExecuteResult{Status: 200, Success: true, Data: json.RawMessage(raw)}, nil
}

func linkReply(total int, token string, items ...string) string {
	return fmt.Sprintf(`{"status_code":20000,"tasks":[{"status_code":20000,"cost":%.6f,"result":[{"total_count":%d,"search_after_token":%q,"items":[%s]}]}]}`, 0.024+float64(len(items))*0.000036, total, token, strings.Join(items, ","))
}

func linkFixture(t *testing.T, replies ...string) (*sdk.AppCtx, *Domain, *linkStub) {
	t.Helper()
	s := &linkStub{yepPlatformStub: &yepPlatformStub{}, replies: replies}
	base, _ := dataForSEOTestCtx(t, s.yepPlatformStub)
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, base.AppDB(), nil, s, nil)
	d := linkDomain(t, ctx.AppDB(), "one", "ours.test")
	return ctx, d, s
}
func linkDomain(t *testing.T, db *sql.DB, pid, host string) *Domain {
	t.Helper()
	id, err := upsertDomainRecord(db, pid, host, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := getDomain(db, pid, id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

const exampleLink = `{"url_from":"https://news.paper.co.uk/a","url_to":"https://ours.test/post/","anchor":"example","dofollow":true,"first_seen":"2026-01-01 11:00:00 +00:00"}`
const secondLink = `{"url_from":"https://blog.paper.co.uk/b","url_to":"https://www.ours.test/post#example","dofollow":true}`

func runLinkTest(t *testing.T, ctx *sdk.AppCtx, d *Domain, resume bool, want string) linkRun {
	t.Helper()
	db := ctx.AppDB()
	r, start, err := claimLinkRun(db, d, freshness{Force: true}, false, resume, time.Now())
	if err != nil || !start {
		t.Fatalf("claim: %+v %v", r, err)
	}
	if err = processLinkRun(ctx, d, 11, r); (err != nil) != (want == "failed") {
		t.Fatalf("page processing: %v", err)
	}
	r, err = latestLinkRun(db, d)
	if err != nil || r.Status != want {
		t.Fatalf("want %s, got %+v: %v", want, r, err)
	}
	return r
}

func TestBacklinksCursorBudgetReuseAndEvents(t *testing.T) {
	lost := strings.Replace(exampleLink, `"dofollow":true`, `"is_lost":true`, 1)
	ctx, d, s := linkFixture(t, linkReply(2, "next", exampleLink), linkReply(2, "", secondLink),
		linkReply(1, "", lost), linkReply(1, "", lost), linkReply(1, "", exampleLink))
	db := ctx.AppDB()
	if err := setLinkSettings(db, d, linkPolicy{Budget: 1}); err != nil {
		t.Fatal(err)
	}
	r := runLinkTest(t, ctx, d, false, "complete")
	if r.Fetched != 2 || r.Pages != 2 || r.Charged != 0.048072 || r.Held != 0 || s.tasks[1]["search_after_token"] != "next" || s.tasks[1]["limit"] != 1000 {
		t.Fatalf("run %+v calls %v", r, s.tasks)
	}
	other := linkDomain(t, db, "two", d.Host)
	shared, start, err := claimLinkRun(db, other, freshness{MaxAge: time.Hour}, false, false, time.Now())
	if err != nil || start || shared.Own || shared.Charged != 0 {
		t.Fatalf("cache %+v %v", shared, err)
	}
	if _, _, err = claimLinkRun(db, other, freshness{}, false, true, time.Now()); err == nil {
		t.Fatal("cross-project resume")
	}
	status, err := backlinkStatus(db, other)
	if err != nil || status["referring_domains"] != 1 || status["active"] != 2 || status["spent_usd"] != 0.0 {
		t.Fatalf("status %v %v", status, err)
	}
	for range 3 {
		runLinkTest(t, ctx, d, false, "complete")
	}
	if countRows(t, db, "SELECT count(*) FROM backlink_events WHERE event='lost'") != 1 || countRows(t, db, "SELECT count(*) FROM backlink_events WHERE event='recovered'") != 1 || countRows(t, db, "SELECT count(*) FROM backlinks WHERE is_lost=1") != 0 {
		t.Fatal("missing or duplicate transitions")
	}
	if countRows(t, db, "SELECT count(*) FROM seo_spend WHERE kind='backlinks' AND charged_usd>0") != 5 {
		t.Fatal("missing page costs")
	}
}

func TestBacklinksBudgetStopAndResume(t *testing.T) {
	ctx, d, s := linkFixture(t, linkReply(2, "next", exampleLink), linkReply(2, "", secondLink))
	db := ctx.AppDB()
	if err := setLinkSettings(db, d, linkPolicy{Limit: 0, Budget: 0.024036}); err != nil {
		t.Fatal(err)
	}
	r := runLinkTest(t, ctx, d, false, "budget")
	if len(s.tasks) != 1 || s.tasks[0]["limit"] != 1 || r.Fetched != 1 {
		t.Fatal("budget not enforced", s.tasks)
	}
	if err := setLinkSettings(db, d, linkPolicy{Limit: 2, Budget: 0.048072}); err != nil {
		t.Fatal(err)
	}
	r = runLinkTest(t, ctx, d, true, "complete")
	if r.Fetched != 2 || r.Pages != 2 || s.tasks[1]["search_after_token"] != "next" {
		t.Fatal("resume", r, s.tasks)
	}
	runLinkTest(t, ctx, d, false, "budget")
	if len(s.tasks) != 2 {
		t.Fatal("manual refresh exceeded monthly cap")
	}
	paid, held, err := linkSpending(db, d, time.Now().UTC().AddDate(0, 1, 1))
	if err != nil || paid+held != 0 {
		t.Fatal("month rollover", paid, held, err)
	}
}

func TestBacklinksInterruptedPageAndSharedClaim(t *testing.T) {
	ctx, d, s := linkFixture(t, linkReply(2, "cursor", exampleLink), "timeout", linkReply(2, "", secondLink))
	db := ctx.AppDB()
	if err := setLinkSettings(db, d, linkPolicy{Budget: 1}); err != nil {
		t.Fatal(err)
	}
	r := runLinkTest(t, ctx, d, false, "failed")
	if r.Fetched != 1 || r.Held != 0.06 || r.Cursor != "cursor" {
		t.Fatal("checkpoint", r)
	}
	r, start, err := claimLinkRun(db, d, freshness{}, false, true, time.Now())
	if err != nil || !start {
		t.Fatal("resume", err)
	}
	other := linkDomain(t, db, "two", d.Host)
	if joined, start, err := claimLinkRun(db, other, freshness{Force: true}, false, false, time.Now()); err != nil || start || joined.ID != r.ID {
		t.Fatal("concurrent job", joined, start, err)
	}
	if err = recoverBacklinkRuns(db); err != nil {
		t.Fatal(err)
	}
	r = runLinkTest(t, ctx, d, true, "complete")
	if s.tasks[2]["search_after_token"] != "cursor" || r.Pages != 2 || r.Held != 0.06 {
		t.Fatal("restart", r)
	}
}

func TestBacklinksPartialDoesNotInferLoss(t *testing.T) {
	ctx, d, s := linkFixture(t, linkReply(5, "next", exampleLink), linkReply(5, "next2", secondLink))
	db := ctx.AppDB()
	insertDetailBacklink(t, db, d.ID, "dataforseo", "https://third.test/", "https://ours.test/", "", true, false, 23)
	if err := setLinkSettings(db, d, linkPolicy{Limit: 1, Budget: 1}); err != nil {
		t.Fatal(err)
	}
	r := runLinkTest(t, ctx, d, false, "limited")
	if r.Fetched != 1 || countRows(t, db, "SELECT count(*) FROM backlinks WHERE is_lost=0") != 2 {
		t.Fatal("omitted link changed")
	}
	other := linkDomain(t, db, "other", d.Host)
	if err := setLinkSettings(db, other, linkPolicy{Limit: 2, Budget: 1}); err != nil {
		t.Fatal(err)
	}
	r, start, err := claimLinkRun(db, other, freshness{MaxAge: time.Hour}, false, false, time.Now())
	if err != nil || !start || r.Fetched != 1 {
		t.Fatal("reused prefix", r, err)
	}
	if err = processLinkRun(ctx, other, 11, r); err != nil {
		t.Fatal(err)
	}
	if len(s.tasks) != 2 || s.tasks[1]["search_after_token"] != "next" {
		t.Fatal(s.tasks)
	}
}

func TestBacklinksOptInMonthly(t *testing.T) {
	ctx, d, _ := linkFixture(t, linkReply(0, ""))
	db := ctx.AppDB()
	app := &App{}
	scoped := ctx.WithProject(d.ProjectID)
	if err := app.runBacklinkScheduler(context.Background(), scoped); err != nil {
		t.Fatal(err)
	}
	if countRows(t, db, "SELECT count(*) FROM backlink_runs") != 0 {
		t.Fatal("unexpected automatic purchase")
	}
	req := httptest.NewRequest("POST", "/?project_id=two", strings.NewReader(`{"monthly":true}`))
	if _, err := handleBacklinkAction(ctx, req, d.ID, "settings"); err == nil {
		t.Fatal("another project changed the schedule")
	}
	if err := setLinkSettings(db, d, linkPolicy{Budget: 1, Monthly: true}); err != nil {
		t.Fatal(err)
	}
	if err := app.runBacklinkScheduler(context.Background(), scoped); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		r, err := latestLinkRun(db, d)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status == "complete" {
			break
		}
		if time.Now().After(deadline) || r.Status == "failed" {
			t.Fatalf("scheduled run %+v", r)
		}
		time.Sleep(time.Millisecond * 5)
	}
	if err := app.runBacklinkScheduler(context.Background(), scoped); err != nil {
		t.Fatal(err)
	}
	if countRows(t, db, "SELECT count(*) FROM backlink_runs") != 1 {
		t.Fatal("duplicate monthly refresh")
	}
}

func TestBacklinkGapsAndScope(t *testing.T) {
	ctx, d, _ := linkFixture(t)
	db := ctx.AppDB()
	competitor := linkDomain(t, db, "one", "other.test")
	hidden := linkDomain(t, db, "two", "hidden.test")
	for _, row := range []struct {
		id          int64
		src, target string
		lost        bool
	}{
		{d.ID, "news.paper.co.uk", "ours.test/post/", false},
		{competitor.ID, "paper.co.uk", "other.test/guide", false},
		{competitor.ID, "ref.com", "other.test/guide", false},
		{competitor.ID, "www.ref.com", "other.test/guide", false},
		{competitor.ID, "lost.com", "other.test/guide", true},
		{competitor.ID, "irrelevant.com", "other.test/other", false},
	} {
		insertDetailBacklink(t, db, row.id, "dataforseo", "https://"+row.src, "https://"+row.target, "", true, row.lost, 30)
	}
	if err := indexLegacyLinks(db); err != nil {
		t.Fatal(err)
	}
	loc := countRows(t, db, "SELECT id FROM seo_locations LIMIT 1")
	_, err := insertKeywordRecord(db, "one", "google", "blue kite", int64(loc), "US", "en")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO search_serp_snapshots(id,term_id,keyword_text,location_id,provider,ts) SELECT 1,term_id,text,location_id,'dataforseo',unixepoch() FROM keywords;
 INSERT INTO search_serp_results(snapshot_id,rank,url) VALUES(1,2,'https://other.test/guide'),(1,6,'https://ours.test/post')`); err != nil {
		t.Fatal(err)
	}
	var gaps sdk.Tool
	for _, tool := range (&App{}).MCPTools() {
		if tool.Name == "backlink_gaps" {
			gaps = tool
		}
	}
	args := map[string]any{"_project_id": "one", "provider": "dataforseo", "domain_id": d.ID, "competitor_domain_id": competitor.ID}
	value, err := gaps.Handler(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	pairs := value.(map[string]any)["items"].([]gapPair)
	if len(pairs) != 1 || pairs[0].Missing != 1 || pairs[0].Examples[0] != "ref.com" || pairs[0].Keyword != "blue kite" || pairs[0].Sources != 1 || pairs[0].OtherSources != 2 {
		t.Fatalf("pairs %+v", pairs)
	}
	args["page_url"] = "https://ours.test/post"
	args["competitor_page_url"] = "https://other.test/other"
	if _, err = gaps.Handler(ctx, args); err != nil {
		t.Fatal(err)
	}
	args["competitor_domain_id"] = hidden.ID
	if _, err = gaps.Handler(ctx, args); err == nil {
		t.Fatal("cross-project gap read")
	}
}

func TestManualYepAPIRefreshStillIndexesSources(t *testing.T) {
	stub := &yepPlatformStub{responses: map[string]json.RawMessage{"seo_backlinks_list": json.RawMessage(`{"ok":true,"data":{"backlinks":[{"from":"https://blogs.news.co.uk/page","to":"https://ours.test/one/","dofollow":true}]}}`)}}
	ctx, _ := dataForSEOTestCtx(t, stub)
	db := ctx.AppDB()
	d := linkDomain(t, db, "p", "ours.test")
	if _, err := (&yepAPIProvider{connID: 12}).RefreshBacklinks(ctx, d, nil); err != nil {
		t.Fatal(err)
	}
	if countRows(t, db, `SELECT count(*) FROM backlinks WHERE provider='yepapi' AND referring_domain='news.co.uk' AND target_page='https://ours.test/one'`) != 1 {
		t.Fatal("missing source index")
	}
}

func TestBacklinkRowsBeyondOffsetAndInvalidCursor(t *testing.T) {
	ctx, d, s := linkFixture(t, linkReply(30000, "same", exampleLink))
	db := ctx.AppDB()
	if err := setLinkSettings(db, d, linkPolicy{Budget: 5}); err != nil {
		t.Fatal(err)
	}
	r, _, err := claimLinkRun(db, d, freshness{}, false, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r.Fetched = 22000
	r.Cursor = "same"
	r.Size = 1000
	if err = processLinkRun(ctx, d, 11, r); err == nil || !strings.Contains(err.Error(), "repeated") {
		t.Fatal("must halt on repeated token", err)
	}
	if len(s.tasks) != 1 || s.tasks[0]["search_after_token"] != "same" || s.tasks[0]["offset"] != nil {
		t.Fatal(s.tasks)
	}
	if countRows(t, db, "SELECT count(*) FROM backlinks") != 0 {
		t.Fatal("invalid page was committed")
	}
}

func TestBacklinksUpgradeFrom081NoFabricatedEvents(t *testing.T) {
	db := newSEOTestDBThrough(t, "012")
	d := linkDomain(t, db, "p", "ours.test")
	insertDetailBacklink(t, db, d.ID, "dataforseo", "https://www.source.com/", "http://ours.test/article/", "", true, false, 40)
	migrateSEOTestDBAfter(t, db, "012")
	if err := indexLegacyLinks(db); err != nil {
		t.Fatal(err)
	}
	if countRows(t, db, "SELECT count(*) FROM backlink_events") != 0 {
		t.Fatal("backfill created fake events")
	}
	if countRows(t, db, "SELECT count(*) FROM backlinks WHERE target_page='https://ours.test/article' AND referring_domain='source.com'") != 1 {
		t.Fatal("legacy row was not indexed")
	}
}

func TestBacklinkHTTPSettingsAndZeroBudget(t *testing.T) {
	ctx, d, s := linkFixture(t)
	old := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = old })
	handler := (&App{}).handleDomainsItem
	req := httptest.NewRequest("POST", fmt.Sprintf("/domains/%d/backlinks/settings?project_id=one", d.ID), strings.NewReader(`{"row_limit":0,"monthly_budget_usd":0,"monthly":false}`))
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	runLinkTest(t, ctx, d, false, "budget")
	if len(s.tasks) != 0 {
		t.Fatal("paid request at zero budget")
	}
}

func TestBacklinkFailedTaskReportedZero(t *testing.T) {
	ctx, d, _ := linkFixture(t, `{"status_code":20000,"tasks":[{"status_code":40200,"cost":0,"result":null}]}`)
	r := runLinkTest(t, ctx, d, false, "failed")
	if r.Charged != 0 || r.Held != 0 {
		t.Fatal("confirmed no charge should release the hold", r)
	}
}

func TestBacklinkRepeatedPageCannotLoop(t *testing.T) {
	ctx, d, s := linkFixture(t, linkReply(7, "one", exampleLink), linkReply(7, "two", exampleLink))
	if err := setLinkSettings(ctx.AppDB(), d, linkPolicy{Budget: 1}); err != nil {
		t.Fatal(err)
	}
	r := runLinkTest(t, ctx, d, false, "failed")
	if r.Fetched != 1 || r.Pages != 1 || len(s.tasks) != 2 || !strings.Contains(r.Message, "repeated an earlier page") {
		t.Fatalf("loop guard %+v", r)
	}
}

func TestBacklinkGapMatchesLatestDomainObservations(t *testing.T) {
	ctx, d, _ := linkFixture(t)
	db := ctx.AppDB()
	rival := linkDomain(t, db, "one", "other.test")
	loc := countRows(t, db, "SELECT id FROM seo_locations LIMIT 1")
	_, err := insertKeywordRecord(db, "one", "google", "blue kite", int64(loc), "US", "en")
	if err != nil {
		t.Fatal(err)
	}
	for i, site := range []*Domain{d, rival} {
		_, err = db.Exec(`INSERT INTO ranking_observations(host_id,location_id,provider,device,ts,observed_date,result_count) VALUES(?,?,'dataforseo','desktop',100,'2026-01-03',1)`, site.HostID, loc)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`INSERT INTO rankings(host_id,term_id,location_id,provider,device,ts,observed_date,rank,rank_url)
   SELECT ?,term_id,location_id,'dataforseo','desktop',100,'2026-01-03',?,? FROM keywords`, site.HostID, 5-i, "https://"+site.Host+"/test")
		if err != nil {
			t.Fatal(err)
		}
	}
	pairs, err := matchedPages(db, d, rival, "dataforseo")
	if err != nil || len(pairs) != 1 {
		t.Fatalf("domain pairs %+v %v", pairs, err)
	}
	if _, err = db.Exec("UPDATE rankings SET device='mobile' WHERE host_id=?", rival.HostID); err != nil {
		t.Fatal(err)
	}
	pairs, err = matchedPages(db, d, rival, "dataforseo")
	if err != nil || len(pairs) != 0 {
		t.Fatal("mixed devices")
	}
}
