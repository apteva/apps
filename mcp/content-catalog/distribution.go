package main

import (
	"database/sql"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"strings"
)

// Only explicit exhaustive coverage can support a negative. Unlinked media,
// missing source records and open runs invalidate the claim for this destination.
func distribution(db *sql.DB, pid string, args M) (any, error) {
	ds, e := rowsOf(db, `SELECT d.id,d.name,d.platform,d.last_success,d.last_full,d.coverage,(SELECT json_group_array(b.brand_id) FROM destination_brands b WHERE b.project_id=d.project_id AND b.destination_id=d.id) AS mapped,
 (d.complete_until>? AND d.connection='active'
 AND NOT EXISTS(SELECT 1 FROM sync_runs r WHERE r.project_id=d.project_id AND r.destination_id=d.id AND r.status='running' AND r.mode<>'preview')
 AND NOT EXISTS(SELECT 1 FROM review_issues i WHERE i.project_id=d.project_id AND i.destination_id=d.id AND i.kind IN ('identity','duplicate','missing','media') AND i.state<>'resolved')
 AND NOT EXISTS(SELECT 1 FROM posts p WHERE p.project_id=d.project_id AND p.destination_id=d.id AND (`+missingSQL+` OR p.status IN ('unknown','removed')))) AS complete
 FROM destinations d WHERE d.project_id=? AND archived=0 ORDER BY name,id`, now(), pid)
	if e != nil {
		return nil, e
	}
	var only, yes, no []string
	for k, to := range map[string]*[]string{"destination_ids": &only, "published_on": &yes, "unpublished_on": &no} {
		if err := decode(args[k], to); err != nil {
			return nil, err
		}
	}
	include := func(list []string, k string) bool {
		for _, id := range list {
			if k == id {
				return true
			}
		}
		return false
	}
	selected := []M{}
	byID := map[string]M{}
	for _, d := range ds {
		did := str(d, "id")
		byID[did] = d
		if len(only) == 0 || include(only, did) {
			selected = append(selected, d)
		}
	}
	if len(selected) > 40 {
		return nil, errors.New("select up to 40 destinations")
	}
	for _, id := range append(append(only, yes...), no...) {
		if byID[id] == nil {
			return nil, errors.New("unknown destination")
		}
	}
	q := `SELECT a.id,coalesce(nullif(a.title,''),a.name) AS name,s.brand_id FROM assets a JOIN sessions s ON a.project_id=s.project_id AND a.session_id=s.id WHERE a.project_id=? AND a.id>? AND a.lifecycle='active' AND s.lifecycle='active'`
	v := []any{pid, str(args, "cursor")}
	if b := str(args, "brand_id"); b != "" {
		q += " AND s.brand_id=?"
		v = append(v, b)
	}
	if x := str(args, "query"); x != "" {
		q += " AND instr(lower(a.title||' '||a.name),lower(?))>0"
		v = append(v, x)
	}
	for _, id := range yes {
		q += ` AND EXISTS(SELECT 1 FROM post_assets pa INDEXED BY ix_post_assets_asset CROSS JOIN posts p ON p.project_id=pa.project_id AND p.id=pa.post_id WHERE pa.project_id=a.project_id AND pa.asset_id=a.id AND p.destination_id=? AND p.status IN ('verified_published','provider_reported_published'))`
		v = append(v, id)
	}
	for _, id := range no {
		if number(byID[id], "complete") != 1 {
			q += " AND 0"
			continue
		}
		q += ` AND EXISTS(SELECT 1 FROM destination_brands db WHERE db.project_id=a.project_id AND db.destination_id=? AND db.brand_id=s.brand_id)`
		v = append(v, id)
		q += ` AND NOT EXISTS(SELECT 1 FROM post_assets pa INDEXED BY ix_post_assets_asset CROSS JOIN posts p ON p.project_id=pa.project_id AND p.id=pa.post_id WHERE pa.project_id=a.project_id AND pa.asset_id IN (SELECT a.id UNION SELECT child_asset_id FROM asset_sources WHERE project_id=a.project_id AND source_asset_id=a.id) AND p.destination_id=?)`
		v = append(v, id)
	}
	if args["require_complete_coverage"] == true {
		check := append(yes, no...)
		if len(check) == 0 {
			for _, d := range selected {
				check = append(check, str(d, "id"))
			}
		}
		for _, id := range check {
			if number(byID[id], "complete") != 1 {
				q += " AND 0"
				break
			}
		}
	}
	n := int(limit(number(args, "limit")))
	assets, e := rowsOf(db, q+" ORDER BY a.id LIMIT ?", append(v, n+1)...)
	if e != nil {
		return nil, e
	}
	next := ""
	if len(assets) > n {
		assets = assets[:n]
		next = str(assets[n-1], "id")
	}
	rank := map[string]int{"unknown": 0, "unpublished": 1, "failed": 2, "pending": 3, "scheduled": 4, "preview": 5, "reported": 6, "published": 7}
	for _, a := range assets {
		cells := M{}
		for _, d := range selected {
			state := "unknown"
			var mapped []string
			if err := parseInventoryJSON(str(d, "mapped"), &mapped); err != nil {
				return nil, err
			}
			if number(d, "complete") == 1 && include(mapped, str(a, "brand_id")) {
				state = "unpublished"
			}
			cells[str(d, "id")] = M{"state": state, "post_ids": []string{}}
		}
		hits, err := rowsOf(db, `SELECT p.id,p.destination_id,p.status,pa.asset_id,p.details
 FROM post_assets pa INDEXED BY ix_post_assets_asset CROSS JOIN posts p ON p.project_id=pa.project_id AND p.id=pa.post_id WHERE pa.project_id=? AND pa.asset_id IN
 (SELECT ? UNION SELECT child_asset_id FROM asset_sources WHERE project_id=? AND source_asset_id=?) ORDER BY p.created_at DESC`, pid, a["id"], pid, a["id"])
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			cell := object(cells[str(h, "destination_id")])
			if cell == nil {
				continue
			}
			state := "unknown"
			switch h["status"] {
			case "verified_published":
				state = "published"
			case "provider_reported_published":
				state = "reported"
			case "scheduled":
				state = "scheduled"
			case "planned", "submitted":
				state = "pending"
			case "failed":
				state = "failed"
			}
			if state == "published" || state == "reported" {
				var d PostDetails
				if e = parseInventoryJSON(str(h, "details"), &d); e != nil {
					return nil, e
				}
				if h["asset_id"] != a["id"] {
					state = "preview"
				}
				for _, l := range d.Links {
					if l.Asset == a["id"] && oneOf(l.Role, "preview", "thumbnail") {
						state = "preview"
					}
				}
			}
			ids := cell["post_ids"].([]string)
			if !include(ids, str(h, "id")) {
				cell["post_ids"] = append(ids, str(h, "id"))
			}
			if len(ids) == 0 || rank[state] > rank[str(cell, "state")] {
				cell["state"] = state
			}
		}
		a["cells"] = cells
	}
	return M{"assets": assets, "destinations": selected, "next_cursor": next}, nil
}

func review(ctx *sdk.AppCtx, pid, op string, input M) (any, error) {
	db := ctx.AppDB()
	did, id, kind := str(input, "destination_id"), str(input, "post_id"), str(input, "kind")
	if op == "reconciliation_list" {
		q := `SELECT i.*,d.name,p.title FROM review_issues i JOIN destinations d ON i.destination_id=d.id AND d.project_id=i.project_id LEFT JOIN posts p ON p.id=i.post_id AND p.project_id=i.project_id WHERE i.project_id=? AND i.state='open' AND i.rowid>?`
		v := []any{pid, number(input, "cursor")}
		if did != "" {
			q += " AND i.destination_id=?"
			v = append(v, did)
		}
		if kind != "" {
			q += " AND i.kind=?"
			v = append(v, kind)
		}
		q = strings.Replace(q, "SELECT i.*", "SELECT i.rowid as seq,i.*", 1)
		rows, e := rowsOf(db, q+" ORDER BY i.rowid LIMIT ?", append(v, limit(number(input, "limit")))...)
		next := ""
		if int64(len(rows)) == limit(number(input, "limit")) {
			next = str(rows[len(rows)-1], "seq")
		}
		return M{"issues": rows, "next_cursor": next}, e
	}
	tx, e := db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	state := "dismissed"
	if op == "reconciliation_resolve" {
		state = "resolved"
	}
	res, e := tx.Exec("UPDATE review_issues SET state=?,revision=revision+1,updated_at=? WHERE project_id=? AND destination_id=? AND post_id=? AND kind=? AND revision=? AND state='open'", state, now(), pid, did, id, kind, number(input, "expected_revision"))
	if e != nil {
		return nil, e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, errors.New("issue revision conflict")
	}
	if e = audit(tx, pid, did, op, input); e != nil {
		return nil, e
	}
	return M{"state": state}, tx.Commit()
}
func linkAssets(ctx *sdk.AppCtx, pid string, input M) (any, error) {
	post, err := postByID(ctx.AppDB(), pid, str(input, "post_id"))
	if err != nil {
		return nil, err
	}
	if _, ok := input["asset_ids"]; !ok {
		return nil, errors.New("asset_ids required")
	}
	return (&App{}).postsRecord(ctx, M{"post_id": post.ID, "status": post.Status, "expected_revision": input["expected_revision"], "asset_ids": input["asset_ids"], "evidence_source": "manual asset review"})
}
func syncHistory(db *sql.DB, pid string, args M) (any, error) {
	q := "SELECT rowid AS seq,* FROM sync_runs WHERE project_id=?"
	v := []any{pid}
	for _, k := range []string{"destination_id", "id"} {
		if x := str(args, k); x != "" {
			q += " AND " + k + "=?"
			v = append(v, x)
		}
	}
	if n := number(args, "cursor"); n > 0 {
		q += " AND rowid<?"
		v = append(v, n)
	}
	n := int(limit(number(args, "limit")))
	runs, e := rowsOf(db, q+" ORDER BY rowid DESC LIMIT ?", append(v, n+1)...)
	next := ""
	if len(runs) > n {
		runs = runs[:n]
		next = fmt.Sprint(runs[n-1]["seq"])
	}
	for _, r := range runs {
		delete(r, "lease")
	}
	return M{"runs": runs, "next_cursor": next}, e
}
func summary(db *sql.DB, pid string, args M) (any, error) {
	group := map[string]string{"brand": "p.brand_id", "platform": "p.destination", "destination": "p.destination_id", "audience": "p.audience_type", "status": "p.status", "": "p.destination_id"}[str(args, "group_by")]
	if group == "" {
		return nil, errors.New("unsupported group_by")
	}
	q := `SELECT ` + group + ` AS dimension,count(*) AS publications,sum(p.status='verified_published') AS verified,sum(p.status='provider_reported_published') AS reported,sum(p.status='scheduled') AS scheduled,sum(` + missingSQL + `) AS unresolved FROM posts p WHERE p.project_id=?`
	q, v := inventoryFilters(q, []any{pid}, args)
	if b := str(args, "brand_id"); b != "" {
		q += " AND p.brand_id=?"
		v = append(v, b)
	}
	rows, err := rowsOf(db, q+" GROUP BY 1 ORDER BY 2 DESC", v...)
	return M{"groups": rows}, err
}
