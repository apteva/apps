package main

import (
	"database/sql"
	"errors"
	"math"
	"slices"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type inventoryReceipt struct {
	ID        int64    `json:"run_id"`
	Location  int64    `json:"location_id"`
	Scheduled *int64   `json:"scheduled_for"`
	Started   int64    `json:"started"`
	Updated   int64    `json:"updated"`
	Snapshot  *int64   `json:"snapshot_id"`
	Observed  *int64   `json:"observed_at"`
	Status    string   `json:"status"`
	Message   string   `json:"message"`
	Fetched   int      `json:"fetched"`
	Count     int      `json:"keywords"`
	Total     *int     `json:"total"`
	Pages     int      `json:"pages"`
	Traffic   *float64 `json:"estimated_traffic"`
	Organic   *int64   `json:"organic_keywords"`
	Cost      float64  `json:"cost_usd"`
	Held      float64  `json:"held_usd"`
	Cached    bool     `json:"cache_hit"`
}

func inventoryHistory(db *sql.DB, d *Domain, loc int64, success bool, limit, offset int) ([]inventoryReceipt, error) {
	query := `SELECT r.id,r.location_id,r.scheduled_for,r.started,r.updated,r.snapshot_id,s.started,
 r.status,r.message,r.fetched,(SELECT count(*) FROM inventory_entries WHERE run_id=coalesce(r.snapshot_id,r.id)),
 r.total,r.pages,r.traffic,r.organic_keywords,
 coalesce((SELECT sum(actual) FROM inventory_calls WHERE run_id=r.id),0)/1e6,
 coalesce((SELECT sum(reserved) FROM inventory_calls WHERE run_id=r.id AND actual IS NULL),0)/1e6
 FROM inventory_runs r LEFT JOIN inventory_runs s ON s.id=r.snapshot_id
 WHERE r.project_id=? AND r.domain_id=? AND (?=0 OR r.location_id=?)`
	if success {
		query += " AND r.snapshot_id IS NOT NULL AND r.id=(SELECT max(x.id) FROM inventory_runs x WHERE x.domain_id=r.domain_id AND x.snapshot_id=r.snapshot_id)"
	}
	rows, err := db.Query(query+" ORDER BY r.id DESC LIMIT ? OFFSET ?", d.ProjectID, d.ID, loc, loc, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := []inventoryReceipt{}
	for rows.Next() {
		var r inventoryReceipt
		if err = rows.Scan(&r.ID, &r.Location, &r.Scheduled, &r.Started, &r.Updated, &r.Snapshot, &r.Observed, &r.Status, &r.Message, &r.Fetched, &r.Count, &r.Total, &r.Pages, &r.Traffic, &r.Organic, &r.Cost, &r.Held); err != nil {
			return nil, err
		}
		r.Cached = r.Snapshot != nil && *r.Snapshot != r.ID
		res = append(res, r)
	}
	return res, rows.Err()
}

func inventoryStatus(db *sql.DB, d *Domain) (map[string]any, error) {
	s, err := readInventorySettings(db, d)
	if err != nil {
		return nil, err
	}
	paid, held, err := inventorySpend(db, d, time.Now())
	if err != nil {
		return nil, err
	}
	ids := slices.Clone(s.Markets)
	rows, err := db.Query("SELECT DISTINCT location_id FROM inventory_runs WHERE domain_id=? AND project_id=? ORDER BY location_id", d.ID, d.ProjectID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	markets := []map[string]any{}
	var traffic float64
	var reporting, complete, unique int
	for _, id := range ids {
		// Retired locales must still expose their last failure and history.
		loc, e := scanLocation(db.QueryRow("SELECT "+locationSelectCols+" FROM seo_locations WHERE id=?", id))
		if e != nil {
			return nil, e
		}
		m := map[string]any{"location": loc}
		selected := slices.Contains(s.Markets, id)
		if s.Enabled && selected {
			var due int64
			if e = db.QueryRow("SELECT next_due FROM inventory_markets WHERE domain_id=? AND location_id=?", d.ID, id).Scan(&due); e != nil && !errors.Is(e, sql.ErrNoRows) {
				return nil, e
			}
			if due > 0 {
				m["next_due"] = due
			}
		}
		recent, e := inventoryHistory(db, d, id, false, 1, 0)
		if e != nil {
			return nil, e
		}
		if len(recent) > 0 {
			m["latest"] = recent[0]
		}
		last, e := inventoryHistory(db, d, id, true, 1, 0)
		if e != nil {
			return nil, e
		}
		if len(last) > 0 {
			r := last[0]
			m["last_success"] = r
			if selected {
				reporting++
				if r.Traffic != nil {
					traffic += *r.Traffic
				}
				if r.Status == "complete" {
					complete++
				}
			}
		}
		markets = append(markets, m)
	}
	// Include the default market before the first settings save.
	err = db.QueryRow(`SELECT count(DISTINCT e.keyword) FROM inventory_entries e JOIN inventory_runs a ON a.snapshot_id=e.run_id JOIN
 (SELECT max(r.id) AS id FROM inventory_runs r WHERE r.domain_id=? AND r.project_id=? AND r.snapshot_id IS NOT NULL
 AND (EXISTS(SELECT 1 FROM inventory_markets m WHERE m.domain_id=r.domain_id AND m.location_id=r.location_id)
 OR (r.location_id=? AND NOT EXISTS(SELECT 1 FROM inventory_settings WHERE domain_id=r.domain_id)))
 GROUP BY r.location_id) latest ON a.id=latest.id`, d.ID, d.ProjectID, d.DefaultLocationID).Scan(&unique)
	if err != nil {
		return nil, err
	}
	estimate := inventoryPrice(s.Limit) * float64(len(s.Markets))
	if s.Limit == 0 && len(s.Markets) > 0 {
		estimate = s.Budget
	}
	return map[string]any{"domain_id": d.ID, "provider": "dataforseo", "search_engine": "google", "settings": s, "markets": markets,
		"pricing":   map[string]any{"task_micros": inventoryTask, "item_micros": inventoryItem, "batch": inventoryBatch},
		"spent_usd": float64(paid) / 1e6, "held_usd": float64(held) / 1e6, "estimated_cost_usd": estimate,
		"aggregate": map[string]any{"unique_keywords": unique, "estimated_traffic": traffic, "markets_reporting": reporting, "complete_markets": complete, "markets": len(s.Markets)}}, nil
}

func inventoryTools() []sdk.Tool {
	var tools []sdk.Tool
	for _, spec := range [][2]string{
		{"domain_inventory_status", "Read monitoring settings, latest executions, coverage and monthly costs by market."},
		{"domain_inventory_history", "Browse market executions, cost and coverage. Supply run_id to page through its published keywords."},
		{"domain_keyword_changes", "Read new, lost and changed organic rankings and entries into top 3, 10 and 20."},
		{"domain_keyword_opportunities", "Prioritize positions 4–20. Optional competitor_domain_id compares cached referring domains for matching keywords."},
		{"domain_page_changes", "Compare page keyword counts and estimated organic traffic."},
	} {
		name := spec[0]
		id := map[string]any{"type": "integer", "minimum": 1}
		props := map[string]any{"domain_id": id}
		if name != "domain_inventory_status" {
			props["location_id"] = id
			props["limit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 100}
			props["offset"] = map[string]any{"type": "integer", "minimum": 0}
		}
		if name == "domain_inventory_history" {
			props["run_id"] = id
		}
		if name == "domain_keyword_opportunities" {
			props["competitor_domain_id"] = id
		}
		tools = append(tools, sdk.Tool{Name: name, Description: spec[1] + " Cached Google data only. Use location_id for a specific market.", InputSchema: schemaObject(props, []string{"domain_id"}), Handler: func(ctx *sdk.AppCtx, args map[string]any) (any, error) {
			db := ctx.AppReadDB()
			pid := projectScopeFromArgs(ctx, args)
			if scoped := projectScope(ctx); scoped != "" && scoped != pid {
				return nil, invalidInputf("project scope mismatch")
			}
			d, err := getDomain(db, pid, toInt64(args["domain_id"]))
			if err != nil {
				return nil, err
			}
			if name == "domain_inventory_status" {
				return inventoryStatus(db, d)
			}
			loc := toInt64(args["location_id"])
			limit := min(100, int(toInt64(args["limit"])))
			if limit < 1 {
				limit = 50
			}
			offset := max(0, int(toInt64(args["offset"])))
			if name == "domain_inventory_history" {
				if run := toInt64(args["run_id"]); run != 0 {
					var snapshot int64
					if err = db.QueryRow(`SELECT snapshot_id FROM inventory_runs WHERE id=? AND domain_id=? AND project_id=? AND snapshot_id IS NOT NULL AND (?=0 OR location_id=?)`, run, d.ID, d.ProjectID, loc, loc).Scan(&snapshot); err != nil {
						return nil, notFoundf("published inventory not found")
					}
					return inventoryRows(db, map[string]any{"run_id": run}, "SELECT keyword,rank,url,volume,difficulty,etv FROM inventory_entries WHERE run_id=? ORDER BY rank,keyword", []any{snapshot}, limit, offset)
				}
				items, e := inventoryHistory(db, d, loc, false, limit+1, offset)
				return map[string]any{"items": items[:min(limit, len(items))], "has_more": len(items) > limit, "offset": offset}, e
			}
			if loc == 0 {
				s, e := readInventorySettings(db, d)
				if e != nil {
					return nil, e
				}
				if len(s.Markets) != 1 {
					return nil, invalidInputf("choose a location_id from domain_inventory_status")
				}
				loc = s.Markets[0]
			}
			return inventoryChanges(db, d, loc, name, toInt64(args["competitor_domain_id"]), limit, offset)
		}})
	}
	return tools
}

// Keep memory bounded even for uncapped inventories. All projections and
// sort keys below are static SQL. Only values come from tool arguments.
func inventoryRows(db *sql.DB, out map[string]any, query string, args []any, limit, offset int) (any, error) {
	rows, err := db.Query(query+" LIMIT ? OFFSET ?", append(args, limit+1, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	for rows.Next() {
		item := map[string]any{}
		values := make([]any, len(cols))
		dest := make([]any, len(cols))
		for i := range dest {
			dest[i] = &values[i]
		}
		if err = rows.Scan(dest...); err != nil {
			return nil, err
		}
		for i, key := range cols {
			item[key] = values[i]
		}
		items = append(items, item)
	}
	out["items"] = items[:min(limit, len(items))]
	out["has_more"] = len(items) > limit
	out["offset"] = offset
	return out, rows.Err()
}

func inventoryChanges(db *sql.DB, d *Domain, loc int64, name string, competitor int64, limit, offset int) (any, error) {
	history, err := inventoryHistory(db, d, loc, true, 2, 0)
	if err != nil {
		return nil, err
	}
	comparable := len(history) == 2 && history[0].Status == "complete" && history[1].Status == "complete"
	out := map[string]any{"location_id": loc, "comparable": comparable, "snapshots": history, "items": []any{}}
	if len(history) == 0 {
		return out, nil
	}
	var prev int64
	if len(history) == 2 {
		prev = *history[1].Snapshot
		if history[0].Traffic != nil && history[1].Traffic != nil {
			out["traffic_change"] = math.Round((*history[0].Traffic-*history[1].Traffic)*100) / 100
		}
	} else if name != "domain_keyword_opportunities" {
		return out, nil
	}
	base := `WITH cur AS (SELECT * FROM inventory_entries WHERE run_id=?), old AS (SELECT * FROM inventory_entries WHERE run_id=?) `
	args := []any{*history[0].Snapshot, prev}
	switch name {
	case "domain_page_changes":
		// Missing rows with limited coverage are not proof of page loss.
		if !comparable {
			return out, nil
		}
		return inventoryRows(db, out, base+`, pages AS (
    SELECT page,1 AS current,etv FROM cur UNION ALL SELECT page,0,etv FROM old),
    totals AS (SELECT page,sum(current) AS keywords,sum(1-current) AS previous_keywords,
      CASE WHEN count(etv)=count(*) THEN sum(current*etv) END AS etv,
      CASE WHEN count(etv)=count(*) THEN sum((1-current)*etv) END AS previous_etv FROM pages GROUP BY page)
    SELECT *,keywords-previous_keywords AS keyword_change,round(etv-previous_etv,2) AS traffic_change FROM totals
    WHERE keywords<>previous_keywords OR etv<>previous_etv ORDER BY abs(etv-previous_etv) DESC,abs(keywords-previous_keywords) DESC,page`, args, limit, offset)
	case "domain_keyword_changes":
		return inventoryRows(db, out, base+`, combined AS (
      SELECT coalesce(c.keyword,p.keyword) AS keyword,c.rank,p.rank AS previous_rank,c.url,p.url AS previous_url,c.etv,p.etv AS previous_etv
      FROM cur c FULL OUTER JOIN old p ON c.keyword=p.keyword
      WHERE (? OR (c.rank IS NOT NULL AND p.rank IS NOT NULL)) AND (c.rank IS NOT p.rank OR c.url IS NOT p.url OR c.etv IS NOT p.etv))
    SELECT *,CASE WHEN previous_rank IS NULL THEN 'new' WHEN rank IS NULL THEN 'lost' WHEN rank<previous_rank THEN 'improved'
      WHEN rank>previous_rank THEN 'declined' ELSE 'changed' END AS change,previous_rank-rank AS improvement,
      round(etv-previous_etv,2) AS traffic_change,
      coalesce(rank<=3 AND coalesce(previous_rank,21)>3,0) AS entered_top_3,
      coalesce(rank<=10 AND coalesce(previous_rank,21)>10,0) AS entered_top_10,
      coalesce(rank<=20 AND coalesce(previous_rank,21)>20,0) AS entered_top_20
    FROM combined ORDER BY abs(coalesce(previous_rank,101)-coalesce(rank,101)) DESC,keyword`, append(args, comparable), limit, offset)
	default:
		var otherHost, otherSnapshot int64
		if competitor > 0 {
			other, e := getDomain(db, d.ProjectID, competitor)
			if e != nil {
				return nil, e
			}
			if d.ID == other.ID {
				return nil, invalidInputf("choose another competitor")
			}
			recent, e := inventoryHistory(db, other, loc, true, 1, 0)
			if e != nil {
				return nil, e
			}
			if len(recent) > 0 {
				otherHost = other.HostID
				otherSnapshot = *recent[0].Snapshot
				out["competitor_snapshot"] = recent[0]
			}
		}
		// A gap is evidence only if both hosts have cached link data.
		return inventoryRows(db, out, base+`, links AS (
        SELECT DISTINCT host_id,target_page,referring_domain FROM backlinks WHERE host_id IN (?,?) AND ?<>0
        AND provider='dataforseo' AND is_lost=0 AND referring_domain<>''),
    candidates AS (
        SELECT c.keyword,c.url,c.rank,p.rank AS previous_rank,c.volume,c.difficulty,c.etv,r.url AS competitor_url,
        CASE WHEN r.page IS NOT NULL AND EXISTS(SELECT 1 FROM links WHERE host_id=?)
          AND EXISTS(SELECT 1 FROM links WHERE host_id=?) THEN
          (SELECT count(*) FROM links b WHERE b.host_id=? AND b.target_page=r.page AND NOT EXISTS(
           SELECT 1 FROM links a WHERE a.host_id=? AND a.target_page=c.page AND a.referring_domain=b.referring_domain)) END AS missing_referring_domains
        FROM cur c LEFT JOIN old p ON p.keyword=c.keyword LEFT JOIN inventory_entries r ON r.run_id=? AND r.keyword=c.keyword
        WHERE c.rank BETWEEN 4 AND 20)
    SELECT *,round((21-rank)*2 + min(25,coalesce(volume,0)/100.0)
       + (100-coalesce(difficulty,50))/5.0 + min(10,max(0,coalesce(volume,0)*0.1-coalesce(etv,0))/10)
       + min(10,max(0,coalesce(previous_rank-rank,0))) + min(10,coalesce(missing_referring_domains,0)),1) AS score
    FROM candidates ORDER BY score DESC,rank,keyword`, append(args, d.HostID, otherHost, otherHost, d.HostID, otherHost, otherHost, d.HostID, otherSnapshot), limit, offset)
	}
}
