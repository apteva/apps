package main

import (
	"context"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"strconv"
	"strings"
	"time"
)

// Only these five reads may cross the Social binding. No caller-supplied tool names.
type socialReader struct {
	ctx     *sdk.AppCtx
	install int64
	run     context.Context
}

func (s socialReader) read(name string, args M) (M, error) {
	if !oneOf(name, "post_list", "profile_list", "account_list", "account_history_status", "post_delivery_inspect") {
		return nil, errors.New("unsupported Social read")
	}
	op, cancel := context.WithTimeout(s.run, 25*time.Second)
	defer cancel()
	var out M
	err := sdk.CallAppResultContext(sdk.WithAppInstallation(op, s.install), s.ctx.PlatformAPI(), "social", name, args, &out)
	if err != nil {
		return nil, fmt.Errorf("Social %s unavailable for this project and installation", name)
	}
	if out == nil {
		return nil, errors.New("empty Social response")
	}
	return out, nil
}
func maps(v any) []M { var out []M; _ = decode(v, &out); return out }
func object(v any) M { x, _ := v.(M); return x }
func (s socialReader) accounts() ([]M, error) {
	var all []M
	for _, filter := range []M{{}, {"status": "disconnected"}} {
		r, e := s.read("account_list", filter)
		if e != nil {
			return nil, e
		}
		for _, a := range maps(r["accounts"]) {
			m := M{"install_id": s.install}
			for _, k := range strings.Fields("id platform profile_id display_name external_account_id status provider_account_id") {
				m[k] = a[k]
			}
			if str(m, "external_account_id") == "" {
				m["external_account_id"] = str(m, "provider_account_id")
			}
			all = append(all, m)
		}
	}
	return all, nil
}
func discover(ctx *sdk.AppCtx) (any, error) {
	out := []M{}
	for _, b := range ctx.IntegrationsFor("social") {
		s := socialReader{ctx, b.InstallID, context.Background()}
		entry := M{"install_id": b.InstallID}
		accounts, e := s.accounts()
		if e != nil {
			entry["error"] = e.Error()
		} else {
			entry["accounts"] = accounts
			if p, err := s.read("profile_list", M{}); err == nil {
				entry["profiles"] = p["profiles"]
			}
		}
		out = append(out, entry)
	}
	var storage int64
	if b := ctx.IntegrationFor("storage"); b != nil {
		storage = b.InstallID
	}
	return M{"installations": out, "storage_install_id": storage}, nil
}
func connectSocial(ctx *sdk.AppCtx, pid string, args M) (any, error) {
	for _, b := range ctx.IntegrationsFor("social") {
		if b.InstallID != number(args, "install_id") {
			continue
		}
		s := socialReader{ctx, b.InstallID, context.Background()}
		accounts, e := s.accounts()
		if e != nil {
			return nil, e
		}
		for _, acct := range accounts {
			if number(acct, "id") == number(args, "account_id") {
				if acct["status"] != "active" {
					return nil, errors.New("inactive Social account")
				}
				if number(args, "storage_install_id") != 0 {
					store := ctx.IntegrationFor("storage")
					if store == nil || store.InstallID != number(args, "storage_install_id") {
						return nil, errors.New("unknown Storage binding")
					}
				}
				return saveDestination(ctx, pid, args, acct)
			}
		}
	}
	return nil, errors.New("bind Social to Catalog and select an available account")
}
func socialItem(d, p, t M) M {
	native := object(t["native_metadata"])
	options := object(t["options"])
	facts := object(t["publication_facts"])
	status := str(t, "status")
	if status == "awaiting_audience_setup" {
		status = "submitted"
	}
	if status == "pending" || status == "" {
		status = str(p, "status")
		if !oneOf(status, "scheduled", "draft", "rejected", "publishing", "planned") {
			status = "submitted"
		}
	}
	if !oneOf(status, "planned", "scheduled", "draft", "rejected", "publishing", "submitted", "published", "failed", "removed", "blocked") {
		status = "unknown"
	}
	meta := M{"social_installation_id": d["install_id"], "social_account_id": d["account_id"], "social_profile_id": p["profile_id"], "social_post_id": p["id"], "social_target_id": t["id"], "platform_post_id": t["platform_post_id"], "delivery_status": t["status"], "audience_status": t["audience_status"], "publication_facts": facts, "visibility": native["visibility"], "audience": native["audience"]}
	item := M{"status": status, "external_post_id": str(t, "platform_post_id"), "source_key": fmt.Sprintf("social:%d:target:%d", number(d, "install_id"), number(t, "id")), "metadata": meta, "failure_details": str(t, "last_error")}
	for _, key := range []string{"destination_id", "board_id", "boardId"} {
		if x := str(options, key); x != "" {
			item["subdestination_id"] = x
			break
		}
	}
	if x := str(t, "platform_url"); x != "" {
		item["external_url"] = x
	}
	if x := str(facts, "native_published_at"); x != "" {
		item["published_at"] = x
	} else if x := str(t, "published_at"); x != "" {
		item["published_at"] = x
	}
	if x := str(p, "schedule_at"); x != "" {
		item["scheduled_at"] = x
	}
	if x := str(native, "visibility"); oneOf(x, "public", "private", "unlisted") {
		item["audience"] = M{"visibility": x}
	}
	if request := object(options["audience"]); request["type"] == "members" {
		meta["requested_audience"] = request
		meta["audience_confirmed_at"] = t["audience_confirmed_at"]
		if t["audience_status"] == "human_confirmed" {
			policy := M{"visibility": "restricted", "access_policy": "membership", "group_scope": "all_eligible"}
			if levels := anyList(request["level_ids"]); len(levels) > 0 {
				policy["groups"] = levels
			}
			item["audience"] = policy
		}
	}
	if p["body"] != nil {
		item["body"] = p["body"]
		if str(options, "body") != "" {
			item["body"] = options["body"]
		}
		if str(native, "body") != "" {
			item["body"] = native["body"]
		}
		for _, m := range []M{options, native} {
			if str(m, "title") != "" {
				item["title"] = m["title"]
			}
		}
		refs := []M{}
		diag := object(t["delivery_diagnostics"])
		for _, raw := range anyList(p["media_storage_ids"]) {
			file := fmt.Sprint(raw)
			ref := M{"storage_file_id": file}
			// A mapping explicitly attests to a shared Storage namespace. Stronger
			// per-delivery provenance always wins, including contradictory evidence.
			if file == str(diag, "source_file_id") && number(diag, "storage_install_id") > 0 {
				if str(diag, "media_project_id") == str(d, "project_id") {
					ref["storage_installation_id"] = diag["storage_install_id"]
					ref["sha256"] = diag["source_sha256"]
				}
			} else if number(d, "storage_install_id") > 0 {
				ref["storage_installation_id"] = d["storage_install_id"]
			}
			refs = append(refs, ref)
		}
		for range anyList(p["external_media_urls"]) {
			refs = append(refs, M{"source": "external"})
		}
		if len(refs) > 0 {
			item["assets"] = refs
			item["content_type"] = "media"
		} else if str(p, "source") == "local" && str(p, "body") != "" && !oneOf(str(t, "platform"), "youtube", "tiktok", "instagram", "pinterest") {
			item["content_type"] = "text"
		}
	}
	return item
}
func anyList(v any) []any { var out []any; _ = decode(v, &out); return out }

func (a *App) syncTick(run context.Context, ctx *sdk.AppCtx) error {
	db := ctx.AppDB()
	scope, err := project(ctx)
	if err != nil {
		return nil
	}
	due, e := rowsOf(db, `SELECT * FROM destinations d WHERE d.project_id=? AND source='social' AND enabled=1 AND archived=0 AND next_at<=? AND NOT EXISTS(SELECT 1 FROM sync_runs r WHERE r.project_id=d.project_id AND r.destination_id=d.id AND r.status='running') ORDER BY next_at LIMIT 50`, scope, now())
	if e != nil {
		return e
	}
	for _, d := range due {
		mode := "recent"
		last, _ := time.Parse(time.RFC3339, str(d, "last_full"))
		if time.Since(last) >= time.Duration(number(d, "full_minutes"))*time.Minute || d["connection"] != "active" {
			mode = "full"
		}
		_, err := beginRun(db, str(d, "project_id"), str(d, "id"), "social", M{"mode": mode})
		if err != nil {
			continue
		}
	}
	jobs, e := rowsOf(db, "SELECT * FROM sync_runs WHERE project_id=? AND source='social' AND status='running' AND lease_until<=? ORDER BY lease_until,started_at LIMIT 20", scope, now())
	if e != nil {
		return e
	}
	for _, r := range jobs {
		if run.Err() != nil {
			return run.Err()
		}
		pid, rid, did := str(r, "project_id"), str(r, "id"), str(r, "destination_id")
		lease := newID()
		res, err := db.Exec("UPDATE sync_runs SET lease=?,lease_until=? WHERE project_id=? AND id=? AND status='running' AND lease_until<=? AND checkpoint=?", lease, time.Now().UTC().Add(4*time.Minute).Format(time.RFC3339), pid, rid, now(), r["checkpoint"])
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			continue
		}
		d, err := rowOf(db, "SELECT * FROM destinations WHERE project_id=? AND id=? AND archived=0", pid, did)
		if err != nil {
			return err
		}
		op, cancel := context.WithTimeout(run, 100*time.Second)
		s := socialReader{ctx.WithProject(pid), number(d, "install_id"), op}
		done, coverage, err := s.scan(d, r, lease)
		cancel()
		if run.Err() != nil {
			return run.Err()
		}
		if err != nil || done {
			state := "completed"
			msg := ""
			if err != nil {
				state = "failed"
				msg = err.Error()
			}
			if _, e = endRun(db, pid, rid, state, M{"coverage": coverage, "message": msg}, lease); e != nil {
				var status string
				if db.QueryRow("SELECT status FROM sync_runs WHERE project_id=? AND id=?", pid, rid).Scan(&status) == nil && status == "cancelled" {
					continue
				}
				return e
			}
			if r["mode"] != "preview" {
				next := time.Now().UTC().Add(time.Duration(number(d, "interval_minutes")) * time.Minute).Format(time.RFC3339)
				if _, e = db.Exec("UPDATE destinations SET next_at=? WHERE project_id=? AND id=?", next, pid, did); e != nil {
					return e
				}
			}
		} else if _, e = db.Exec("UPDATE sync_runs SET lease='',lease_until=? WHERE project_id=? AND id=? AND lease=?", now(), pid, rid, lease); e != nil {
			return e
		}
	}
	return nil
}

func (s socialReader) scan(d, r M, lease string) (bool, M, error) {
	pid, did, rid := str(d, "project_id"), str(d, "id"), str(r, "id")
	acct := number(d, "account_id")
	db := s.ctx.AppDB()
	accounts, e := s.accounts()
	if e != nil {
		return false, nil, e
	}
	valid := false
	if r["mode"] != "preview" && number(r, "checkpoint") == 0 {
		if e := s.trackAccounts(pid, accounts); e != nil {
			return false, nil, e
		}
	}
	for _, a := range accounts {
		if number(a, "id") == acct && a["status"] == "active" && a["external_account_id"] == d["external_id"] && a["platform"] == d["platform"] {
			valid = true
		}
	}
	if !valid {
		if r["mode"] != "preview" {
			if _, e = db.Exec("UPDATE destinations SET connection='disconnected',complete_until='' WHERE project_id=? AND id=?", pid, did); e != nil {
				return false, nil, e
			}
		}
		return false, nil, errors.New("Social identity disconnected or changed. Review the mapping")
	}
	hist, e := s.read("account_history_status", M{"social_account_id": acct})
	coverage := object(hist["history"])
	if e != nil || coverage == nil {
		coverage = M{"complete": false, "current": false, "scope": "stored_only"}
	}
	opts := M{}
	if e = parseInventoryJSON(str(r, "options"), &opts); e != nil {
		return false, nil, e
	}
	offset := number(r, "checkpoint")
	if r["mode"] == "recent" {
		start, _ := time.Parse(time.RFC3339, str(r, "started_at"))
		opts["from"] = start.Add(-time.Duration(number(d, "interval_minutes")*2+1440) * time.Minute).Format(time.RFC3339)
		opts["to"] = start.Add(24 * time.Hour).Format(time.RFC3339)
		if offset == 0 {
			if e = s.recheck(d, r, lease); e != nil {
				return false, nil, e
			}
		}
	}
	for page := 0; page < 8; page++ {
		input := M{"social_account_id": acct, "offset": offset, "limit": 100}
		for _, k := range []string{"from", "to"} {
			if str(opts, k) != "" {
				input[k] = opts[k]
			}
		}
		response, err := s.read("post_list", input)
		if err != nil {
			return false, nil, err
		}
		posts := maps(response["posts"])
		total := number(response, "total")
		more, ok := response["has_more"].(bool)
		if !ok || response["total"] == nil || response["posts"] == nil || offset+int64(len(posts)) > total || (!more && offset+int64(len(posts)) != total) {
			return false, nil, errors.New("inconsistent Social page. Retry full scan")
		}
		if offset > 0 && number(r, "expected") != total {
			return false, nil, errors.New("Social inventory changed during scan. Retry full scan")
		}
		items := []M{}
		for _, p := range posts {
			if oneOf(str(p, "status"), "draft", "approved", "in_review") && opts["drafts"] != true {
				continue
			}
			targets := maps(p["targets"])
			if len(targets) == 0 {
				return false, nil, errors.New("Social post missing account target")
			}
			for _, t := range targets {
				if number(t, "social_account_id") != acct || number(t, "id") <= 0 || number(p, "id") <= 0 || t["platform"] != d["platform"] {
					return false, nil, errors.New("unexpected Social target identity")
				}
				items = append(items, socialItem(d, p, t))
			}
		}
		next := offset + int64(len(posts))
		if more && (next <= offset || next != number(response, "next_offset")) {
			return false, nil, errors.New("invalid Social pagination checkpoint")
		}
		_, err = batch(db, pid, M{"destination_id": did, "sync_run_id": rid, "idempotency_key": "page-" + strconv.FormatInt(offset, 10), "publications": items, "checkpoint": fmt.Sprint(next), "expected": total}, lease)
		if err != nil {
			return false, nil, err
		}
		offset = next
		r["expected"] = total
		if !more {
			return true, coverage, nil
		}
	}
	return false, coverage, nil
}
func (s socialReader) recheck(d, r M, lease string) error {
	pid, did := str(d, "project_id"), str(d, "id")
	rows, e := rowsOf(s.ctx.AppDB(), `SELECT id,details FROM posts p WHERE project_id=? AND destination_id=? AND status IN ('scheduled','submitted') AND json_extract(details,'$.source')='social' ORDER BY coalesce((SELECT last_check FROM social_checks c WHERE c.project_id=p.project_id AND c.post_id=p.id),''),id LIMIT 10`, pid, did)
	if e != nil {
		return e
	}
	items := []M{}
	for _, p := range rows {
		var details PostDetails
		if e = parseInventoryJSON(str(p, "details"), &details); e != nil {
			return e
		}
		m := details.Metadata
		target := number(m, "social_target_id")
		res, err := s.read("post_delivery_inspect", M{"post_id": m["social_post_id"], "target_id": target, "social_account_id": d["account_id"], "history_limit": 1})
		if _, e = s.ctx.AppDB().Exec("INSERT OR REPLACE INTO social_checks VALUES(?,?,?)", pid, p["id"], now()); e != nil {
			return e
		}
		if err != nil {
			continue
		}
		for _, t := range maps(res["targets"]) {
			if number(t, "id") == target && number(t, "social_account_id") == number(d, "account_id") && t["status"] != "pending" {
				items = append(items, socialItem(d, M{"id": m["social_post_id"], "profile_id": m["social_profile_id"]}, t))
			}
		}
	}
	if len(items) > 0 {
		_, e = batch(s.ctx.AppDB(), pid, M{"sync_run_id": r["id"], "destination_id": did, "idempotency_key": "outstanding", "publications": items}, lease)
	}
	return e
}

// Store a review hint for newly discovered accounts. Never opt them in.
func (s socialReader) trackAccounts(pid string, accounts []M) error {
	tx, e := s.ctx.AppDB().Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, a := range accounts {
		if a["status"] != "active" || number(a, "id") <= 0 {
			continue
		}
		ref := fmt.Sprintf("social:%d:account:%d", s.install, number(a, "id"))
		name := str(a, "display_name")
		if name == "" {
			name = ref
		}
		if _, e = tx.Exec(`INSERT OR IGNORE INTO destinations(id,project_id,platform,account_ref,name,source,install_id,account_id,profile_id,connection,external_id) VALUES(?,?,?,?,?,'social',?,?,?,'active',?)`, newID(), pid, str(a, "platform"), ref, name, s.install, number(a, "id"), number(a, "profile_id"), str(a, "external_account_id")); e != nil {
			return e
		}
		d, e := rowOf(tx, "SELECT id,brand_id,archived FROM destinations WHERE project_id=? AND platform=? AND account_ref=?", pid, str(a, "platform"), ref)
		if e != nil {
			return e
		}
		if str(d, "brand_id") == "" && number(d, "archived") == 0 {
			if e = issue(tx, pid, str(d, "id"), "", "unmapped", "Review this Social account in Integrations"); e != nil {
				return e
			}
		}
	}
	return tx.Commit()
}
