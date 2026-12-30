package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type inventoryStub struct {
	*yepPlatformStub
	offsets  []int
	overview int
	ranks    map[string]int
	size     int
	timeout  bool
}

func (s *inventoryStub) ExecuteIntegrationTool(conn int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	req := input["tasks"].([]map[string]any)[0]
	if req["language_code"] != "en" || conn != 11 || req["location_code"] == nil {
		return nil, fmt.Errorf("bad binding or locale %v", req)
	}
	n := req["limit"].(int)
	total := s.size + len(s.ranks)
	items := []any{}
	switch tool {
	case "domain_rank_overview":
		s.overview++
		if n != 1 {
			return nil, fmt.Errorf("unscoped overview")
		}
		items = append(items, map[string]any{"metrics": map[string]any{"organic": map[string]any{"count": total, "etv": 100 * s.overview}}})
	case "ranked_keywords":
		offset := req["offset"].(int)
		s.offsets = append(s.offsets, offset)
		if s.timeout {
			return nil, fmt.Errorf("timeout")
		}
		if n > 1000 || req["item_types"].([]string)[0] != "organic" {
			return nil, fmt.Errorf("bad page")
		}
		add := func(kw string, rank int) {
			items = append(items, map[string]any{"keyword_data": map[string]any{"keyword": kw, "keyword_info": map[string]int{"search_volume": 900}},
				"ranked_serp_element": map[string]any{"serp_item": map[string]any{"rank_group": rank, "url": "https://" + req["target"].(string) + "/" + kw, "etv": 100 - rank}}})
		}
		for i := offset; i < min(offset+n, s.size); i++ {
			add(fmt.Sprintf("term%d", i), i%90+1)
		}
		for k, r := range s.ranks {
			add(k, r)
		}
	default:
		return nil, fmt.Errorf("unexpected paid tool %s", tool)
	}
	body, _ := json.Marshal(items)
	return &sdk.ExecuteResult{Status: 200, Success: true, Data: json.RawMessage(fmt.Sprintf(`{"status_code":20000,"tasks":[{"status_code":20000,"cost":%.6f,"result":[{"total_count":%d,"items":%s}]}]}`, 0.012+0.00012*float64(len(items)), total, body))}, nil
}

func inventoryFixture(t *testing.T) (*sdk.AppCtx, *Domain, int64, *inventoryStub) {
	t.Helper()
	s := &inventoryStub{yepPlatformStub: &yepPlatformStub{}}
	base, loc := dataForSEOTestCtx(t, s.yepPlatformStub)
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, base.AppDB(), nil, s, nil).WithProject("one")
	id, err := upsertDomainRecord(ctx.AppDB(), "one", "ours.test", "", loc)
	if err != nil {
		t.Fatal(err)
	}
	d, err := getDomain(ctx.AppDB(), "one", id)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, d, loc, s
}

func TestInventoryUpgradeAndCalendar(t *testing.T) {
	db := newSEOTestDBThrough(t, "015")
	d := linkDomain(t, db, "one", "ours.test")
	migrateSEOTestDBAfter(t, db, "015")
	if _, err := getDomain(db, "one", d.ID); err != nil {
		t.Fatal(err)
	}
	s, err := readInventorySettings(db, d)
	if err != nil || s.Enabled || s.Day != 28 || s.Frequency != "monthly" || s.Limit != 1000 || s.Budget != 1 {
		t.Fatal(s, err)
	}
	now := time.Date(2027, 1, 29, 2, 0, 0, 0, time.UTC)
	if inventoryDue(s, now, true) != time.Date(2027, 2, 28, 0, 0, 0, 0, time.UTC).Unix() {
		t.Fatal("month boundary")
	}
	s.Frequency = "weekly"
	s.Day = 7
	if inventoryDue(s, now, true) != time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC).Unix() {
		t.Fatal("Sunday")
	}
}

func TestInventorySchedulerAndCache(t *testing.T) {
	ctx, d, loc, stub := inventoryFixture(t)
	db := ctx.AppDB()
	stub.size = 1003
	tick := func(c *sdk.AppCtx) {
		t.Helper()
		if err := (&App{}).runDomainInventoryScheduler(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	tick(ctx)
	if stub.overview != 0 {
		t.Fatal("schedule defaulted on")
	}
	s, err := readInventorySettings(db, d)
	if err != nil || len(s.Markets) != 1 || s.Markets[0] != loc {
		t.Fatal(s, err)
	}
	uk := insertProviderTestLocation(t, db, "dataforseo", "google", 2826, "United Kingdom", "GB", "en")
	s.Markets = append(s.Markets, uk)
	s.Enabled = true
	s.Limit = 0
	if err = saveInventorySettings(db, d, s, time.Now().AddDate(0, -3, 0)); err != nil {
		t.Fatal(err)
	}
	tick(ctx.WithProject("two"))
	if stub.overview != 0 {
		t.Fatal("wrong project")
	}
	tick(ctx)
	tick(ctx)
	if fmt.Sprint(stub.offsets) != "[0 1000 0 1000]" || stub.overview != 2 {
		t.Fatal(stub.offsets)
	}
	status, err := inventoryStatus(db, d)
	if err != nil {
		t.Fatal(err)
	}
	ag := status["aggregate"].(map[string]any)
	if ag["unique_keywords"] != 1003 || ag["complete_markets"] != 2 || status["spent_usd"] != 0.31296 {
		t.Fatal(status)
	}
	if countRows(t, db, "SELECT count(*) FROM rankings") != 2006 || countRows(t, db, "SELECT count(*) FROM serp_trackers") != 0 {
		t.Fatal("dashboard or tracking")
	}
	other := linkDomain(t, db, "two", d.Host)
	if _, err = refreshDomain(ctx.WithProject("two"), other.ID, map[string]any{"location_id": loc}); err != nil {
		t.Fatal(err)
	}
	if stub.overview != 2 || countRows(t, db, "SELECT count(*) FROM keywords WHERE project_id='two'") != 1003 {
		t.Fatal("cache adoption")
	}
	if paid, held, e := inventorySpend(db, other, time.Now()); paid+held != 0 || e != nil {
		t.Fatal(paid, held, e)
	}
	for _, tool := range inventoryTools() {
		if _, e := tool.Handler(ctx.WithProject("two"), map[string]any{"domain_id": d.ID}); e == nil {
			t.Fatal(tool.Name)
		}
		if _, e := tool.Handler(ctx, map[string]any{"domain_id": d.ID, "location_id": loc}); e != nil {
			t.Fatal(tool.Name, e)
		}
	}
	if stub.overview != 2 {
		t.Fatal("read triggered payment")
	}
}

func TestInventoryBudgetResumeAndCrash(t *testing.T) {
	ctx, d, loc, stub := inventoryFixture(t)
	db := ctx.AppDB()
	stub.size = 5
	s, _ := readInventorySettings(db, d)
	s.Budget = 0.02436
	if err := saveInventorySettings(db, d, s, time.Now()); err != nil {
		t.Fatal(err)
	}
	j, _, err := claimInventory(db, d, loc, time.Now(), false, freshness{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = runInventory(ctx, j); err != nil {
		t.Fatal(err)
	}
	if countRows(t, db, "SELECT count(*) FROM inventory_runs WHERE status='budget' AND fetched=2") != 1 || countRows(t, db, "SELECT count(*) FROM domain_metrics") != 0 {
		t.Fatal("partial publication")
	}
	s.Budget = 1
	if err = saveInventorySettings(db, d, s, time.Now()); err != nil {
		t.Fatal(err)
	}
	j, _, err = claimInventory(db, d, loc, time.Now(), false, freshness{}, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = restoreInventories(db); err != nil {
		t.Fatal(err)
	}
	if err = (&App{}).runDomainInventoryScheduler(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(stub.offsets) != "[0 2]" || stub.overview != 1 {
		t.Fatal(stub.offsets)
	}
	j, _, err = claimInventory(db, d, loc, time.Now(), false, freshness{Force: true}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if req, _, e := nextInventoryRequest(db, j, time.Now()); e != nil || req.ID == 0 {
		t.Fatal(req, e)
	}
	if err = restoreInventories(db); err != nil {
		t.Fatal(err)
	}
	if _, _, err = claimInventory(db, d, loc, time.Now(), false, freshness{Force: true}, 0); err == nil {
		t.Fatal("unsafe retry")
	}
	if _, held, e := inventorySpend(db, d, time.Now()); held != 12120 || e != nil {
		t.Fatal(held, e)
	}
	req := httptest.NewRequest("POST", "/?project_id=two", strings.NewReader(fmt.Sprintf(`{"run_id":%d,"location_id":%d,"confirm_retry":true}`, j.ID, loc)))
	if _, e := inventoryAction(ctx, req, d.ID, "resume"); e == nil {
		t.Fatal("cross-project retry")
	}
}

func TestInventoryChangesAndHistory(t *testing.T) {
	ctx, d, loc, s := inventoryFixture(t)
	db := ctx.AppDB()
	run := func() {
		t.Helper()
		if _, e := refreshDomain(ctx, d.ID, map[string]any{"force": true}); e != nil {
			t.Fatal(e)
		}
	}
	s.ranks = map[string]int{"a": 31, "b": 4, "gone": 9}
	run()
	s.ranks = map[string]int{"a": 2, "b": 8, "new": 1}
	run()
	runReport := func(name string) map[string]any {
		t.Helper()
		r, e := inventoryChanges(db, d, loc, name, 0, 100, 0)
		if e != nil {
			t.Fatal(e)
		}
		return r.(map[string]any)
	}
	changes := runReport("domain_keyword_changes")
	items := changes["items"].([]map[string]any)
	if len(items) != 4 || changes["traffic_change"] != float64(100) {
		t.Fatal(changes)
	}
	kinds := map[any]bool{}
	for _, item := range items {
		kinds[item["change"]] = true
		if item["keyword"] == "a" && (item["entered_top_3"] != int64(1) || item["entered_top_10"] != int64(1) || item["entered_top_20"] != int64(1)) {
			t.Fatal(item)
		}
	}
	for _, k := range []string{"new", "lost", "improved", "declined"} {
		if !kinds[k] {
			t.Fatal(items)
		}
	}
	if len(runReport("domain_page_changes")["items"].([]map[string]any)) != 4 {
		t.Fatal("page deltas")
	}
	if opp := runReport("domain_keyword_opportunities")["items"].([]map[string]any); len(opp) != 1 || opp[0]["keyword"] != "b" {
		t.Fatal(opp)
	}
	for _, tool := range inventoryTools() {
		if tool.Name == "domain_inventory_history" {
			out, e := tool.Handler(ctx, map[string]any{"domain_id": d.ID, "run_id": 1, "limit": 1})
			if e != nil || !out.(map[string]any)["has_more"].(bool) {
				t.Fatal(out, e)
			}
		}
	}
	s.ranks = nil
	s.size = 1001
	run()
	if result := runReport("domain_keyword_changes"); result["comparable"] != false || len(result["items"].([]map[string]any)) != 0 {
		t.Fatal("false losses")
	}
	s.timeout = true
	if _, e := refreshDomain(ctx, d.ID, map[string]any{"force": true}); e == nil {
		t.Fatal("timeout hidden")
	}
	if countRows(t, db, "SELECT count(*) FROM rankings") != 1000 || countRows(t, db, "SELECT count(*) FROM inventory_runs WHERE status='uncertain'") != 1 {
		t.Fatal("last success overwritten")
	}
}

func TestInventoryConcurrentClaims(t *testing.T) {
	ctx, d, loc, _ := inventoryFixture(t)
	db := ctx.AppDB()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, _, err := claimInventory(db, d, loc, time.Now(), false, freshness{}, 0); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if countRows(t, db, "SELECT count(*) FROM inventory_runs") != 1 {
		t.Fatal("duplicate claims")
	}
}

func TestInventoryWaitingProjectAndFreeExtension(t *testing.T) {
	ctx, d, loc, s := inventoryFixture(t)
	db := ctx.AppDB()
	s.size = 7
	cfg, _ := readInventorySettings(db, d)
	cfg.Limit = 3
	if e := saveInventorySettings(db, d, cfg, time.Now()); e != nil {
		t.Fatal(e)
	}
	j, _, e := claimInventory(db, d, loc, time.Now(), false, freshness{}, 0)
	if e != nil {
		t.Fatal(e)
	}
	other := linkDomain(t, db, "two", d.Host)
	if wait, res, e := claimInventory(db, other, loc, time.Now(), false, freshness{}, 0); e != nil || wait.ID != 0 || res["joined"] != true {
		t.Fatal(wait, res, e)
	}
	if e = runInventory(ctx, j); e != nil {
		t.Fatal(e)
	}
	if countRows(t, db, "SELECT count(*) FROM keywords WHERE project_id='two'") != 3 {
		t.Fatal("waiting project missed keywords")
	}
	history, e := inventoryHistory(db, other, loc, false, 5, 0)
	if e != nil || len(history) != 1 || !history[0].Cached || history[0].Cost != 0 || history[0].Status != "limited" {
		t.Fatal(history, e)
	}
	if _, e = refreshDomain(ctx.WithProject("two"), other.ID, map[string]any{"location_id": loc}); e != nil {
		t.Fatal(e)
	}
	if fmt.Sprint(s.offsets) != "[0 3]" || s.overview != 1 {
		t.Fatal("paid twice for cached prefix", s.offsets)
	}
	if paid, held, e := inventorySpend(db, other, time.Now()); paid != 12480 || held != 0 || e != nil {
		t.Fatal(paid, held, e)
	}
	if _, e = refreshDomain(ctx.WithProject("two"), other.ID, map[string]any{"location_id": loc}); e != nil {
		t.Fatal(e)
	}
	if hist, e := inventoryHistory(db, other, loc, true, 5, 0); e != nil || len(hist) != 2 {
		t.Fatal("cache turned into a new snapshot", hist, e)
	}
}

func TestInventoryOpportunityLinkEvidence(t *testing.T) {
	ctx, d, loc, s := inventoryFixture(t)
	db := ctx.AppDB()
	other := linkDomain(t, db, "one", "other.test")
	s.ranks = map[string]int{"guide": 7}
	for _, site := range []*Domain{d, other} {
		if _, e := refreshDomain(ctx, site.ID, map[string]any{"location_id": loc}); e != nil {
			t.Fatal(e)
		}
		insertDetailBacklink(t, db, site.ID, "dataforseo", "https://same.com", "https://"+site.Host+"/guide", "", true, false, 30)
	}
	for _, src := range []string{"ref.com", "blog.ref.com"} {
		insertDetailBacklink(t, db, other.ID, "dataforseo", "https://"+src, "https://other.test/guide", "", true, false, 30)
	}
	if e := indexLegacyLinks(db); e != nil {
		t.Fatal(e)
	}
	out, e := inventoryChanges(db, d, loc, "domain_keyword_opportunities", other.ID, 25, 0)
	if e != nil {
		t.Fatal(e)
	}
	items := out.(map[string]any)["items"].([]map[string]any)
	if len(items) != 1 || items[0]["missing_referring_domains"] != int64(1) {
		t.Fatal(items)
	}
	if s.overview != 2 || len(s.offsets) != 2 {
		t.Fatal("paid to compare links")
	}
}

func TestInventorySettingsRouteAndSharedMarketCap(t *testing.T) {
	ctx, d, loc, s := inventoryFixture(t)
	db := ctx.AppDB()
	uk := insertProviderTestLocation(t, db, "dataforseo", "google", 2826, "United Kingdom", "GB", "en")
	old := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = old })
	save := func(body string) int {
		req := httptest.NewRequest("POST", fmt.Sprintf("/domains/%d/inventory/settings?project_id=one", d.ID), strings.NewReader(body))
		rec := httptest.NewRecorder()
		(&App{}).handleDomainsItem(rec, req)
		return rec.Code
	}
	if save(`{"enabled":true,"frequency":"monthly","refresh_day":31,"location_ids":[99]}`) != 400 {
		t.Fatal("invalid schedule accepted")
	}
	if code := save(fmt.Sprintf(`{"enabled":true,"frequency":"daily","refresh_day":1,"location_ids":[%d,%d],"monthly_budget_usd":0.02424,"keyword_limit":1000}`, loc, uk)); code != 200 {
		t.Fatal(code)
	}
	s.size = 1
	if e := (&App{}).runDomainInventoryScheduler(context.Background(), ctx); e != nil {
		t.Fatal(e)
	}
	if s.overview != 1 || countRows(t, db, "SELECT count(*) FROM inventory_runs WHERE status='budget'") != 1 {
		t.Fatal("budget shared incorrectly")
	}
	if _, e := db.Exec("UPDATE seo_locations SET is_active=0 WHERE id=?", uk); e != nil {
		t.Fatal(e)
	}
	if _, e := inventoryStatus(db, d); e != nil {
		t.Fatal("inactive market hid settings", e)
	}
}

func TestInventoryInvalidPagesRetainPreviousDashboard(t *testing.T) {
	ctx, d, loc, s := inventoryFixture(t)
	db := ctx.AppDB()
	s.size = 1
	if out, e := refreshDomain(ctx, d.ID, map[string]any{}); e != nil || out.(map[string]any)["charged"] != true {
		t.Fatal(out, e)
	}
	locale, e := inventoryLocale(db, loc)
	if e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{`{"total_count":0,"items":[]}`, `{"total_count":1,"items":[{"keyword_data":{"location_code":2826}}]}`} {
		j, _, e := claimInventory(db, d, loc, time.Now(), false, freshness{Force: true}, 0)
		if e != nil {
			t.Fatal(e)
		}
		req, _, e := nextInventoryRequest(db, j, time.Now())
		if e != nil {
			t.Fatal(e)
		}
		if e = settleInventory(db, j, req, []byte(`{"items":[{"metrics":{"organic":{"count":5}}}]}`), []byte(`{"cost":0.01212}`), locale, nil); e != nil {
			t.Fatal(e)
		}
		req, _, e = nextInventoryRequest(db, j, time.Now())
		if e != nil {
			t.Fatal(e)
		}
		if e = settleInventory(db, j, req, []byte(bad), []byte(`{"cost":0.012}`), locale, nil); e == nil {
			t.Fatal("invalid provider page accepted")
		}
		if countRows(t, db, "SELECT count(*) FROM rankings") != 1 || countRows(t, db, "SELECT count(*) FROM domain_metrics") != 1 {
			t.Fatal("lost published data")
		}
	}
	if paid, held, e := inventorySpend(db, d, time.Now()); e != nil || paid != 72480 || held != 0 {
		t.Fatal("failed requests lost cost", paid, held, e)
	}
}
