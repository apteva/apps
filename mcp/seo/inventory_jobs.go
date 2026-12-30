package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Standard Google Labs prices in millionths of a dollar. Clickstream is off.
const (
	inventoryTask  = 12000
	inventoryItem  = 120
	inventoryBatch = 1000
	inventoryTTL   = 24 * time.Hour
)

func inventoryPrice(n int) float64 {
	if n <= 0 {
		return 0
	}
	return float64(inventoryTask+inventoryItem+((n+inventoryBatch-1)/inventoryBatch)*inventoryTask+n*inventoryItem) / 1e6
}

func inventorySpend(db sqlRunner, d *Domain, now time.Time) (paid, held int64, err error) {
	now = now.UTC()
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	err = db.QueryRow(`SELECT coalesce(sum(actual),0),coalesce(sum(CASE WHEN actual IS NULL THEN reserved ELSE 0 END),0)
 FROM inventory_calls c JOIN inventory_runs r ON r.id=c.run_id
 WHERE r.project_id=? AND r.host_id=? AND c.ts>=? AND c.ts<?`, d.ProjectID, d.HostID, from.Unix(), from.AddDate(0, 1, 0).Unix()).Scan(&paid, &held)
	return
}

func adoptInventory(tx *sql.Tx, d *Domain, snapshot int64) (int64, error) {
	result, err := tx.Exec(`INSERT OR IGNORE INTO keywords(project_id,search_engine,text,location_id,country_iso,language_iso,term_id)
 SELECT ?, 'google',t.text,t.location_id,t.country_iso,t.language_iso,t.id FROM inventory_entries e
 JOIN inventory_runs r ON r.id=e.run_id JOIN seo_terms t ON t.text=e.keyword AND t.location_id=r.location_id WHERE e.run_id=?`, d.ProjectID, snapshot)
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(`UPDATE seo_terms SET private_project_id=NULL WHERE private_project_id<>? AND id IN
 (SELECT term_id FROM keywords WHERE project_id=?)`, d.ProjectID, d.ProjectID)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func reuseInventory(tx *sql.Tx, d *Domain, snapshot int64, limit int, due *int64, now int64) (int64, error) {
	adopted, err := adoptInventory(tx, d, snapshot)
	if err != nil {
		return 0, err
	}
	var id, location int64
	err = tx.QueryRow(`INSERT INTO inventory_runs(domain_id,project_id,host_id,location_id,scheduled_for,started,updated,status,message,keyword_limit,snapshot_id,traffic,organic_keywords,total,fetched,pages,invalid,metrics_id,adopted)
 SELECT ?,?,host_id,location_id,?,?,?,status,message,?,id,traffic,organic_keywords,total,fetched,pages,invalid,metrics_id,?
 FROM inventory_runs WHERE id=? AND snapshot_id=id RETURNING id,location_id`, d.ID, d.ProjectID, due, now, now, limit, adopted, snapshot).Scan(&id, &location)
	if err != nil {
		return 0, err
	}
	logSpend(tx, d.ProjectID, fetchKindDomain, "dataforseo", keyPair(d.HostID, location), 1, true, nil)
	return id, nil
}

func deliverInventory(tx *sql.Tx, runID int64, now int64) error {
	rows, err := tx.Query(`SELECT d.id,d.project_id,d.host_id,w.keyword_limit FROM inventory_waiters w
 JOIN domains d ON d.id=w.domain_id WHERE w.run_id=?`, runID)
	if err != nil {
		return err
	}
	type waiter struct {
		d     Domain
		limit int
	}
	var waiting []waiter
	for rows.Next() {
		var w waiter
		if err = rows.Scan(&w.d.ID, &w.d.ProjectID, &w.d.HostID, &w.limit); err != nil {
			rows.Close()
			return err
		}
		waiting = append(waiting, w)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, w := range waiting {
		if _, err = reuseInventory(tx, &w.d, runID, w.limit, nil, now); err != nil {
			return err
		}
	}
	_, err = tx.Exec("DELETE FROM inventory_waiters WHERE run_id=?", runID)
	return err
}

// Claim a due slot, choose coverage and reserve the shared host/market in
// one writer transaction. A competing schedule stays due until it can reuse
// the result. Paid work never runs inside a DB transaction.
func claimInventory(db *sql.DB, d *Domain, loc int64, now time.Time, scheduled bool, f freshness, resume int64) (inventoryJob, map[string]any, error) {
	var empty inventoryJob
	tx, err := db.Begin()
	if err != nil {
		return empty, nil, err
	}
	defer tx.Rollback()
	s, err := readInventorySettings(tx, d)
	if err != nil {
		return empty, nil, err
	}
	var due *int64
	if scheduled {
		if !s.Enabled {
			return empty, nil, nil
		}
		err = tx.QueryRow("SELECT next_due FROM inventory_markets WHERE domain_id=? AND location_id=? AND next_due<=?", d.ID, loc, now.Unix()).Scan(&due)
		if errors.Is(err, sql.ErrNoRows) {
			return empty, nil, nil
		}
		if err != nil {
			return empty, nil, err
		}
	}
	var uncertain int64
	if err = tx.QueryRow(`SELECT coalesce(max(id),0) FROM inventory_runs WHERE domain_id=? AND location_id=? AND status='uncertain'`, d.ID, loc).Scan(&uncertain); err != nil {
		return empty, nil, err
	}
	if uncertain != 0 && resume != uncertain {
		return empty, nil, invalidInputf("check billing and confirm the interrupted inventory before another purchase")
	}
	var active, owner int64
	err = tx.QueryRow(`SELECT id,domain_id FROM inventory_runs WHERE host_id=? AND location_id=? AND status IN ('queued','running')`, d.HostID, loc).Scan(&active, &owner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return empty, nil, err
	}
	if active != 0 {
		if !scheduled && owner != d.ID {
			if resume != 0 {
				return empty, nil, invalidInputf("another inventory is running, retry when it finishes")
			}
			if _, err = tx.Exec("INSERT OR IGNORE INTO inventory_waiters(run_id,domain_id,keyword_limit) VALUES(?,?,?)", active, d.ID, s.Limit); err != nil {
				return empty, nil, err
			}
		}
		return empty, map[string]any{"joined": true, "status": "running", "charged": false}, tx.Commit()
	}
	// An interrupted partial import must not accidentally purchase its prefix
	// again, including when a duplicate HTTP submission arrives after failure.
	if !scheduled && resume == 0 && !f.Force {
		var blocked bool
		err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM inventory_runs r WHERE domain_id=? AND location_id=? AND started>=?
    AND status IN ('failed','paused','budget') AND overview IS NOT NULL AND id=(
    SELECT max(id) FROM inventory_runs WHERE domain_id=r.domain_id AND location_id=r.location_id))`, d.ID, loc, now.Add(-inventoryTTL).Unix()).Scan(&blocked)
		if err != nil {
			return empty, nil, err
		}
		if blocked {
			return empty, nil, invalidInputf("resume the interrupted inventory in Monitoring")
		}
	}
	if scheduled {
		if _, err = tx.Exec("UPDATE inventory_markets SET next_due=? WHERE domain_id=? AND location_id=?", inventoryDue(s, now, false), d.ID, loc); err != nil {
			return empty, nil, err
		}
		var exists bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM inventory_runs WHERE domain_id=? AND location_id=? AND scheduled_for=?)", d.ID, loc, due).Scan(&exists); err != nil {
			return empty, nil, err
		}
		if exists {
			return empty, nil, tx.Commit()
		}
	}
	nowTS := now.Unix()
	job := inventoryJob{Domain: d, Location: loc, Scheduled: scheduled, Limit: s.Limit}
	// A live offset cannot safely continue against a different day's data.
	// Explicit confirmation starts a new observation when a checkpoint expires.
	if resume != 0 {
		var expired bool
		err = tx.QueryRow(`SELECT started<=? OR EXISTS(SELECT 1 FROM inventory_runs n WHERE n.host_id=r.host_id AND n.location_id=r.location_id AND n.id>r.id AND n.snapshot_id=n.id)
    FROM inventory_runs r WHERE id=? AND domain_id=? AND project_id=? AND location_id=? AND status IN ('budget','failed','uncertain','paused')
    AND id=(SELECT max(id) FROM inventory_runs WHERE domain_id=? AND location_id=?)`, now.Add(-inventoryTTL).Unix(), resume, d.ID, d.ProjectID, loc, d.ID, loc).Scan(&expired)
		if errors.Is(err, sql.ErrNoRows) {
			return empty, nil, invalidInputf("only the latest interrupted inventory can be resumed")
		}
		if err != nil {
			return empty, nil, err
		}
		if _, err = tx.Exec("UPDATE inventory_calls SET state='acknowledged' WHERE run_id=? AND state IN ('uncertain','pending')", resume); err != nil {
			return empty, nil, err
		}
		if expired {
			if _, err = tx.Exec("UPDATE inventory_runs SET status='paused',message='Checkpoint superseded after review' WHERE id=?", resume); err != nil {
				return empty, nil, err
			}
			resume = 0
		}
	}
	if resume != 0 {
		_, err = tx.Exec("UPDATE inventory_runs SET status='running',message='',updated=?,keyword_limit=? WHERE id=?", nowTS, s.Limit, resume)
		if err != nil {
			return empty, nil, err
		}
		job.ID = resume
	} else {
		var prev, at int64
		var prevStatus string
		var fetched int
		if !f.Force {
			if f.MaxAge <= 0 {
				f.MaxAge = inventoryTTL
			}
			err = tx.QueryRow(`SELECT id,status,fetched,started FROM inventory_runs WHERE host_id=? AND location_id=?
        AND snapshot_id=id AND started>? ORDER BY id DESC LIMIT 1`, d.HostID, loc, now.Add(-f.MaxAge).Unix()).Scan(&prev, &prevStatus, &fetched, &at)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return empty, nil, err
			}
		}
		hit := prev != 0 && (prevStatus == "complete" || s.Limit > 0 && fetched >= s.Limit)
		if hit {
			id, e := reuseInventory(tx, d, prev, s.Limit, due, nowTS)
			if e != nil {
				return empty, nil, e
			}
			return empty, map[string]any{"run_id": id, "cache_hit": true, "fetched_at": at, "status": prevStatus, "charged": false, "ranking_rows": fetched, "domain_id": d.ID, "location_id": loc}, tx.Commit()
		}
		err = tx.QueryRow(`INSERT INTO inventory_runs(domain_id,project_id,host_id,location_id,scheduled_for,started,updated,status,keyword_limit)
    VALUES(?,?,?,?,?,?,?,'running',?) RETURNING id`, d.ID, d.ProjectID, d.HostID, loc, due, nowTS, nowTS, s.Limit).Scan(&job.ID)
		if err != nil {
			return empty, nil, err
		}
		// Extend a fresh, smaller inventory without purchasing its prefix again.
		if prev != 0 && prevStatus == "limited" && at > now.Add(-inventoryTTL).Unix() {
			_, err = tx.Exec(`UPDATE inventory_runs SET (overview,traffic,organic_keywords,total,fetched,pages,invalid,started)=
        (SELECT overview,traffic,organic_keywords,total,fetched,pages,invalid,started FROM inventory_runs WHERE id=?) WHERE id=?`, prev, job.ID)
			if err != nil {
				return empty, nil, err
			}
			_, err = tx.Exec(`INSERT INTO inventory_entries SELECT ?,keyword,rank,url,page,title,etv,volume,difficulty,cpc FROM inventory_entries WHERE run_id=?`, job.ID, prev)
			if err != nil {
				return empty, nil, err
			}
		}
	}
	return job, map[string]any{"run_id": job.ID, "domain_id": d.ID, "location_id": loc, "status": "running", "cache_hit": false}, tx.Commit()
}

type inventoryRequest struct {
	ID           int64
	Tool         string
	Offset, Size int
}

func nextInventoryRequest(db *sql.DB, j inventoryJob, now time.Time) (inventoryRequest, string, error) {
	var req inventoryRequest
	tx, err := db.Begin()
	if err != nil {
		return req, "", err
	}
	defer tx.Rollback()
	var enabled, overview bool
	var started int64
	var limit int
	var total *int
	err = tx.QueryRow(`SELECT started,overview IS NOT NULL,fetched,total,keyword_limit,
 EXISTS(SELECT 1 FROM domains d WHERE d.id=r.domain_id AND d.project_id=r.project_id AND
 (?=0 OR EXISTS(SELECT 1 FROM inventory_settings s JOIN inventory_markets m ON m.domain_id=s.domain_id
 WHERE s.domain_id=d.id AND s.enabled=1 AND m.location_id=r.location_id)))
 FROM inventory_runs r WHERE r.id=? AND status='running'`, boolInt(j.Scheduled), j.ID).Scan(&started, &overview, &req.Offset, &total, &limit, &enabled)
	if err != nil {
		return req, "", err
	}
	if started <= now.Add(-inventoryTTL).Unix() {
		return req, "", fmt.Errorf("checkpoint older than 24 hours, confirm a fresh inventory in Monitoring")
	}
	if !enabled {
		return req, "paused", nil
	}
	policy, err := readInventorySettings(tx, j.Domain)
	if err != nil {
		return req, "", err
	}
	if policy.Limit > 0 && (limit == 0 || policy.Limit < limit) {
		limit = policy.Limit
	}
	req.Tool = "domain_rank_overview"
	req.Size = 1
	if overview {
		if total != nil && req.Offset >= *total {
			return req, "complete", nil
		}
		if limit > 0 && req.Offset >= limit {
			return req, "limited", nil
		}
		req.Tool = "ranked_keywords"
		req.Size = inventoryBatch
		if limit > 0 {
			req.Size = min(req.Size, limit-req.Offset)
		}
		if total != nil {
			req.Size = min(req.Size, *total-req.Offset)
		}
	}
	paid, held, err := inventorySpend(tx, j.Domain, now)
	if err != nil {
		return req, "", err
	}
	available := int64(math.Round(policy.Budget*1e6)) - paid - held
	affordable := (available - inventoryTask) / inventoryItem
	if affordable < 1 || !overview && available < 2*(inventoryTask+inventoryItem) {
		return req, "budget", nil
	}
	req.Size = min(req.Size, int(affordable))
	err = tx.QueryRow(`INSERT INTO inventory_calls(run_id,ts,operation,page_offset,reserved,state)
 VALUES(?,?,?,?,?,'pending') RETURNING id`, j.ID, now.Unix(), req.Tool, req.Offset, inventoryTask+req.Size*inventoryItem).Scan(&req.ID)
	if err != nil {
		return req, "", err
	}
	return req, "", tx.Commit()
}

func settleInventory(db *sql.DB, j inventoryJob, req inventoryRequest, raw, task []byte, loc *SEOLocation, callErr error) error {
	var bill struct {
		Cost *float64 `json:"cost"`
	}
	_ = json.Unmarshal(task, &bill)
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var actual *int64
	if bill.Cost != nil && *bill.Cost >= 0 {
		n := int64(math.Round(*bill.Cost * 1e6))
		actual = &n
	}
	if _, err = tx.Exec("UPDATE inventory_calls SET actual=?,state='settled' WHERE id=?", actual, req.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO seo_spend(project_id,kind,provider,data_key,units,cache_hit,charged_usd,ts)
 SELECT ?,'domain','dataforseo',?,1,0,actual/1000000.0,ts FROM inventory_calls WHERE id=?`, j.Domain.ProjectID, keyPair(j.Domain.HostID, loc.ID), req.ID); err != nil {
		return err
	}
	if callErr == nil {
		if _, err = tx.Exec("SAVEPOINT inventory_page"); err != nil {
			return err
		}
		callErr = stageInventoryResponse(tx, j.ID, req, raw, loc)
		if callErr != nil {
			if _, err = tx.Exec("ROLLBACK TO inventory_page"); err != nil {
				return err
			}
		}
	}
	if callErr != nil {
		status := "failed"
		message := fmt.Sprintf("%s: %v", req.Tool, callErr)
		if actual == nil {
			if _, err = tx.Exec("UPDATE inventory_calls SET state='uncertain' WHERE id=?", req.ID); err != nil {
				return err
			}
			status = "uncertain"
			message = "Unknown provider charge. Check billing before confirming a retry."
		}
		if _, err = tx.Exec("UPDATE inventory_runs SET status=?,message=?,updated=unixepoch() WHERE id=?", status, message, j.ID); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return callErr
}

var inventorySlots = make(chan struct{}, 2)

func runInventory(ctx *sdk.AppCtx, j inventoryJob) (err error) {
	db := ctx.AppDB()
	defer func() {
		if err != nil {
			_, e := db.Exec(`UPDATE inventory_runs SET updated=unixepoch(),status=CASE WHEN EXISTS(
          SELECT 1 FROM inventory_calls WHERE run_id=? AND state='pending') THEN 'uncertain' ELSE 'failed' END,message=?
          WHERE id=? AND status='running'`, j.ID, err.Error(), j.ID)
			err = errors.Join(err, e)
		}
	}()
	loc, err := inventoryLocale(db, j.Location)
	if err != nil {
		return err
	}
	provider, err := selectProvider(ctx, "dataforseo")
	if err != nil {
		return err
	}
	select {
	case inventorySlots <- struct{}{}:
		defer func() { <-inventorySlots }()
	case <-ctx.Done():
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		req, stop, e := nextInventoryRequest(db, j, time.Now())
		if e != nil {
			return e
		}
		switch stop {
		case "complete", "limited":
			return publishInventory(db, j, loc, stop)
		case "budget", "paused":
			message := "Monthly inventory budget exhausted"
			if stop == "paused" {
				message = "Monitoring or market removed"
			}
			_, e = db.Exec("UPDATE inventory_runs SET status=?,message=?,updated=unixepoch() WHERE id=?", stop, message, j.ID)
			return e
		}
		input := domainRankOverviewInput(j.Domain, loc)
		input["limit"] = req.Size
		if req.Tool == "ranked_keywords" {
			input["offset"] = req.Offset
			input["item_types"] = []string{"organic"}
			input["historical_serp_mode"] = "live"
			input["order_by"] = []string{"ranked_serp_element.serp_item.rank_group,asc", "keyword_data.keyword,asc"}
		}
		raw, task, e := callDfs(ctx, provider.ConnectionID(), req.Tool, input)
		if e = settleInventory(db, j, req, raw, task, loc, e); e != nil {
			return e
		}
	}
}
