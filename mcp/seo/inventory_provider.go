package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// A market run stages immutable results separately from the dashboard.
// A missing page, an exhausted budget or a failed write cannot replace
// the previous successful ranking observation.
func stageInventoryResponse(tx *sql.Tx, id int64, req inventoryRequest, raw []byte, loc *SEOLocation) error {
	if len(raw) == 0 || string(raw) == "null" {
		return fmt.Errorf("missing result")
	}
	if req.Tool == "domain_rank_overview" {
		var out dfsDomainRankResult
		if err := json.Unmarshal(raw, &out); err != nil {
			return err
		}
		if len(out.Items) != 1 || out.Items[0].Metrics.Organic == nil {
			return fmt.Errorf("expected a single overview for the selected market")
		}
		item := out.Items[0]
		if item.LocationCode != 0 && int64(item.LocationCode) != *loc.LocationCode || item.LanguageCode != "" && !strings.EqualFold(item.LanguageCode, loc.LanguageCode) {
			return fmt.Errorf("overview market mismatch")
		}
		_, err := tx.Exec("UPDATE inventory_runs SET overview=?,traffic=?,organic_keywords=?,updated=unixepoch() WHERE id=?", string(raw), item.Metrics.Organic.ETV, item.Metrics.Organic.Count, id)
		return err
	}
	var page struct {
		Total    *int                   `json:"total_count"`
		Items    []dfsRankedKeywordItem `json:"items"`
		Location int64                  `json:"location_code"`
		Language string                 `json:"language_code"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return err
	}
	if page.Location != 0 && page.Location != *loc.LocationCode || page.Language != "" && !strings.EqualFold(page.Language, loc.LanguageCode) {
		return fmt.Errorf("keyword market mismatch")
	}
	var previous *int
	var expected int64
	if err := tx.QueryRow("SELECT total,organic_keywords FROM inventory_runs WHERE id=?", id).Scan(&previous, &expected); err != nil {
		return err
	}
	n := len(page.Items)
	if n > req.Size || page.Total != nil && *page.Total < req.Offset+n {
		return fmt.Errorf("inconsistent provider count")
	}
	if previous != nil && page.Total != nil && *previous != *page.Total {
		return fmt.Errorf("provider result count changed during import")
	}
	if page.Total == nil {
		page.Total = previous
	}
	if n == 0 && (page.Total == nil || *page.Total != req.Offset || req.Offset == 0 && expected > 0) {
		return fmt.Errorf("incomplete page at offset %d", req.Offset)
	}
	invalid := 0
	for _, item := range page.Items {
		kd := item.KeywordData
		if kd.LocationCode != 0 && kd.LocationCode != *loc.LocationCode || kd.LanguageCode != "" && !strings.EqualFold(kd.LanguageCode, loc.LanguageCode) {
			return fmt.Errorf("nested keyword market mismatch")
		}
		kw := normaliseKeyword(kd.Keyword)
		element := item.RankedSERPElement
		result := element.SerpItem
		rank := firstInt64Ptr(result.Rank, element.RankGroup, element.Position, element.RankAbsolute)
		url := strings.TrimSpace(result.URL)
		if kw == "" || url == "" || rank == nil || *rank < 1 || result.Type != "" && result.Type != "organic" {
			invalid++
			continue
		}
		etv := firstFloat64Ptr(result.ETV, element.ETV)
		res, err := tx.Exec(`INSERT INTO inventory_entries(run_id,keyword,rank,url,page,title,etv,volume,difficulty,cpc)
    VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(run_id,keyword) DO NOTHING`, id, kw, *rank, url, normalizeTrackingURL(url), result.Title, etv,
			firstInt64Ptr(kd.KeywordInfo.SearchVolume, kd.SearchVolume), firstInt64Ptr(kd.KeywordProperties.KeywordDifficulty, kd.KeywordDifficulty),
			firstFloat64Ptr(kd.KeywordInfo.CPC, kd.CPC))
		if err != nil {
			return err
		}
		if inserted, _ := res.RowsAffected(); inserted == 0 {
			invalid++
		}
	}
	if n > 0 && invalid == n {
		return fmt.Errorf("no new valid organic keywords at offset %d", req.Offset)
	}
	// A short legacy response without total_count can be displayed but
	// cannot prove completeness for loss calculations.
	if page.Total == nil && n < req.Size {
		end := req.Offset + n
		page.Total = &end
		invalid++
	}
	_, err := tx.Exec(`UPDATE inventory_runs SET total=?,fetched=fetched+?,pages=pages+1,invalid=invalid+?,updated=unixepoch() WHERE id=?`, page.Total, n, invalid, id)
	return err
}

func publishInventory(db *sql.DB, j inventoryJob, loc *SEOLocation, status string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	d := j.Domain
	var raw string
	var count, invalid int
	if err = tx.QueryRow("SELECT overview,invalid,(SELECT count(*) FROM inventory_entries WHERE run_id=?) FROM inventory_runs WHERE id=? AND status='running'", j.ID, j.ID).Scan(&raw, &invalid, &count); err != nil {
		return err
	}
	var parsed dfsDomainRankResult
	if err = json.Unmarshal([]byte(raw), &parsed); err != nil {
		return err
	}
	if len(parsed.Items) != 1 || parsed.Items[0].Metrics.Organic == nil {
		return fmt.Errorf("missing staged overview")
	}
	m := parsed.Items[0].Metrics
	now := time.Now().UTC()
	ts, day := now.Unix(), now.Format("2006-01-02")
	res, err := tx.Exec(`INSERT INTO domain_metrics(host_id,location_id,provider,ts,country_iso,organic_traffic,organic_keywords,paid_traffic,paid_keywords,raw_json)
 VALUES(?,?,'dataforseo',?,?,?,?,?,?,?)`, d.HostID, loc.ID, ts, loc.CountryISO, int64(m.Organic.ETV), m.Organic.Count, int64(m.Paid.ETV), m.Paid.Count, raw)
	if err != nil {
		return err
	}
	metricsID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if err = replaceRankingObservation(tx, d.HostID, loc.ID, "dataforseo", "desktop", day, ts); err != nil {
		return err
	}
	// Publish in sets to avoid one lookup and several writes per keyword.
	country, lang := locationLocale(loc)
	private := privateScopeFor(tx, d.ProjectID)
	_, err = tx.Exec(`INSERT INTO seo_terms(search_engine,text,location_id,country_iso,language_iso,source,private_project_id,first_seen_at,last_seen_at,volume,difficulty,cpc_usd,metrics_provider,metrics_fetched_at)
 SELECT 'google',keyword,?,?,?,'ranked',nullif(?,''),?,?,volume,difficulty,cpc,CASE WHEN coalesce(volume,difficulty,cpc) IS NOT NULL THEN 'dataforseo' END,CASE WHEN coalesce(volume,difficulty,cpc) IS NOT NULL THEN ? END FROM inventory_entries WHERE run_id=?
 ON CONFLICT(text,location_id) DO UPDATE SET last_seen_at=excluded.last_seen_at,
 private_project_id=CASE WHEN seo_terms.private_project_id=excluded.private_project_id THEN excluded.private_project_id END,
 volume=coalesce(excluded.volume,seo_terms.volume),difficulty=coalesce(excluded.difficulty,seo_terms.difficulty),
 cpc_usd=coalesce(excluded.cpc_usd,seo_terms.cpc_usd),
 metrics_provider=CASE WHEN coalesce(excluded.volume,excluded.difficulty,excluded.cpc_usd) IS NULL THEN seo_terms.metrics_provider ELSE excluded.metrics_provider END,
 metrics_fetched_at=CASE WHEN coalesce(excluded.volume,excluded.difficulty,excluded.cpc_usd) IS NULL THEN seo_terms.metrics_fetched_at ELSE excluded.metrics_fetched_at END`,
		loc.ID, country, lang, private, ts, ts, ts, j.ID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO keyword_metrics(term_id,location_id,provider,ts,volume,difficulty,cpc_usd,raw_json)
 SELECT t.id,?,'dataforseo',?,e.volume,e.difficulty,e.cpc,json_object('inventory_id',e.run_id)
 FROM inventory_entries e JOIN seo_terms t ON t.text=e.keyword AND t.location_id=? WHERE e.run_id=? AND coalesce(e.volume,e.difficulty,e.cpc) IS NOT NULL`, loc.ID, ts, loc.ID, j.ID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO rankings(host_id,term_id,location_id,provider,ts,observed_date,rank,rank_url,device,serp_features_json)
 SELECT ?,t.id,?,'dataforseo',?,?,e.rank,e.url,'desktop',json_object('inventory_id',e.run_id,'etv',e.etv)
 FROM inventory_entries e JOIN seo_terms t ON t.text=e.keyword AND t.location_id=? WHERE e.run_id=?`, d.HostID, loc.ID, ts, day, loc.ID, j.ID)
	if err != nil {
		return err
	}
	rows, err := tx.Query("SELECT url,max(title) FROM inventory_entries WHERE run_id=? GROUP BY url", j.ID)
	if err != nil {
		return err
	}
	var pages [][2]string
	for rows.Next() {
		var p [2]string
		if err = rows.Scan(&p[0], &p[1]); err != nil {
			rows.Close()
			return err
		}
		pages = append(pages, p)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, p := range pages {
		if _, err = upsertPageForRankURL(tx, d.HostID, p[0], p[1]); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE ranking_observations SET result_count=? WHERE host_id=? AND location_id=? AND provider='dataforseo' AND device='desktop' AND observed_date=?`, count, d.HostID, loc.ID, day)
	if err != nil {
		return err
	}
	if err = refreshHostLibraryMetrics(tx, d.HostID); err != nil {
		return err
	}
	var exists bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM domains WHERE id=? AND project_id=?)", d.ID, d.ProjectID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("domain removed during import")
	}
	adopted, err := adoptInventory(tx, d, j.ID)
	if err != nil {
		return err
	}
	msg := ""
	if status == "limited" {
		msg = "Keyword limit reached"
	}
	if invalid > 0 {
		status = "limited"
		msg = "Coverage unverified. Missing total, duplicate or invalid rows."
	}
	_, err = tx.Exec("UPDATE inventory_runs SET status=?,message=?,snapshot_id=id,metrics_id=?,adopted=?,updated=? WHERE id=?", status, msg, metricsID, adopted, ts, j.ID)
	if err != nil {
		return err
	}
	recordCompletedFetch(tx, d.ProjectID, fetchKindDomain, keyPair(d.HostID, loc.ID), "dataforseo", "desktop", count, ts)
	if err = deliverInventory(tx, j.ID, ts); err != nil {
		return err
	}
	return tx.Commit()
}

// Keep the original one-click domain refresh on the same ledger as the
// scheduler. Long inventories return immediately for polling in Monitoring.
func refreshInventory(ctx *sdk.AppCtx, d *Domain, loc *SEOLocation, f freshness) (any, error) {
	db := ctx.AppDB()
	j, result, err := claimInventory(db, d, loc.ID, time.Now(), false, f, 0)
	if err != nil || result["joined"] == true {
		return result, err
	}
	if j.ID != 0 {
		if j.Limit == 0 || j.Limit > inventoryBatch {
			go runInventory(ctx, j)
			return result, nil
		}
		if err = runInventory(ctx, j); err != nil {
			return nil, err
		}
	}
	// Preserve the existing manual refresh response, including the dashboard
	// metrics snapshot_id. Inventory reports use a separate immutable history.
	var status, msg string
	var charged bool
	var n, ts, adopted, pages int64
	var mid, traffic, organic, paid, paidTraffic *int64
	err = db.QueryRow(`SELECT r.status,r.message,r.updated,r.adopted,r.metrics_id,m.organic_traffic,m.organic_keywords,
 m.paid_traffic,m.paid_keywords,count(e.keyword),count(DISTINCT e.page),
 EXISTS(SELECT 1 FROM inventory_calls WHERE run_id=r.id AND coalesce(actual,reserved)>0)
 FROM inventory_runs r LEFT JOIN domain_metrics m ON m.id=r.metrics_id
 LEFT JOIN inventory_entries e ON e.run_id=r.snapshot_id WHERE r.id=? GROUP BY r.id`, result["run_id"]).Scan(&status, &msg, &ts, &adopted, &mid, &traffic, &organic, &paidTraffic, &paid, &n, &pages, &charged)
	if err != nil {
		return nil, err
	}
	if status != "complete" && status != "limited" {
		return nil, invalidInputf("%s", msg)
	}
	if result["cache_hit"] != true {
		result["fetched_at"] = ts
	}
	result["charged"] = charged
	result["snapshot_id"] = mid
	result["status"] = status
	result["ranking_rows"] = n
	result["keyword_rows"] = adopted
	result["page_rows"] = pages
	result["rankings_note"] = msg
	result["organic_kw"] = organic
	result["organic_etv"] = traffic
	result["paid_kw"] = paid
	result["paid_etv"] = paidTraffic
	result["provider"] = "dataforseo"
	return result, nil
}
