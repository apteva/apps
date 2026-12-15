package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func beginRun(db *sql.DB, pid, did, source string, args M) (M, error) {
	mode := str(args, "mode")
	if mode == "" {
		mode = "full"
	}
	if !oneOf(mode, "full", "recent", "historical", "refresh", "preview") {
		return nil, errors.New("invalid sync mode")
	}
	for _, key := range []string{"from", "to"} {
		if _, e := asUTC(str(args, key)); e != nil {
			return nil, e
		}
	}
	if str(args, "from") != "" || str(args, "to") != "" {
		if mode == "full" {
			mode = "historical"
		}
	}
	if number(args, "expected") < 0 {
		return nil, errors.New("expected must be nonnegative")
	}
	if str(args, "from") != "" && str(args, "to") != "" {
		start, _ := time.Parse(time.RFC3339, str(args, "from"))
		end, _ := time.Parse(time.RFC3339, str(args, "to"))
		if !start.Before(end) {
			return nil, errors.New("from must precede to")
		}
	}
	id := newID()
	opts := M{"expected_declared": args["expected"] != nil, "from": str(args, "from"), "to": str(args, "to"), "drafts": args["drafts"] == true}
	res, e := db.Exec(`INSERT INTO sync_runs(id,project_id,destination_id,source,mode,started_at,expected,options) SELECT ?,project_id,id,?,?,?, ?,? FROM destinations WHERE project_id=? AND id=? AND source=? AND archived=0 AND (?<>'social' OR (brand_id<>'' AND external_id<>''))`, id, source, mode, now(), number(args, "expected"), jsonText(opts), pid, did, source, source)
	if e != nil {
		return nil, fmt.Errorf("cannot start (check for active sync): %w", e)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, errors.New("destination not mapped to source")
	}
	return M{"sync_run_id": id, "mode": mode}, nil
}

func endRun(db *sql.DB, pid, rid, state string, args M, lease string) (any, error) {
	tx, e := db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	r, e := rowOf(tx, "SELECT * FROM sync_runs WHERE project_id=? AND id=? AND status='running'", pid, rid)
	if e != nil {
		return nil, e
	}
	if str(r, "source") == "social" && state != "cancelled" && (lease == "" || str(r, "lease") != lease) {
		return nil, errors.New("Social run owned by worker")
	}
	did := str(r, "destination_id")
	if state == "checkpoint" {
		_, e = tx.Exec("UPDATE sync_runs SET checkpoint=? WHERE project_id=? AND id=?", str(args, "checkpoint"), pid, rid)
		if e != nil {
			return nil, e
		}
		return M{"checkpoint": str(args, "checkpoint")}, tx.Commit()
	}
	coverage, _ := args["coverage"].(M)
	if coverage == nil {
		coverage = M{}
	}
	opts := M{}
	if e = parseInventoryJSON(str(r, "options"), &opts); e != nil {
		return nil, e
	}
	full := str(r, "mode") == "full"
	if state == "completed" && (number(r, "errors") > 0 || (r["source"] != "social" && opts["expected_declared"] == true && number(r, "expected") != number(r, "observed"))) {
		state = "partial"
	}
	if state == "completed" && str(r, "mode") != "preview" {
		until := ""
		if full {
			var seen int64
			if e = tx.QueryRow("SELECT count(*) FROM sync_seen WHERE project_id=? AND run_id=?", pid, rid).Scan(&seen); e != nil {
				return nil, e
			}
			if seen != number(r, "observed") {
				state = "partial"
			}
			// An exhaustive inventory is an explicit, time-limited claim. Social history
			// only covers provider-accessible posts and cannot establish lifetime absence.
			if state == "completed" && coverage["complete"] == true && coverage["scope"] == "all" && str(r, "source") == "external" && opts["expected_declared"] == true && seen == number(r, "expected") {
				until = time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
			}
			if state == "completed" {
				_, e = tx.Exec(`INSERT INTO review_issues(project_id,destination_id,post_id,kind,message,updated_at)
 SELECT p.project_id,p.destination_id,p.id,'missing','Previously imported record absent from full scan',? FROM posts p
 WHERE p.project_id=? AND p.destination_id=? AND json_extract(p.details,'$.source')=? AND p.status<>'removed'
 AND NOT EXISTS(SELECT 1 FROM sync_seen s WHERE s.project_id=p.project_id AND s.run_id=? AND s.post_id=p.id)
 ON CONFLICT(project_id,destination_id,post_id,kind) DO UPDATE SET state='open',revision=revision+1,updated_at=excluded.updated_at WHERE state='resolved'`, now(), pid, did, r["source"], rid)
				if e != nil {
					return nil, e
				}
			}
		}
		if state == "completed" {
			_, e = tx.Exec(`UPDATE destinations SET last_success=?,coverage=CASE WHEN ? OR source='social' THEN ? ELSE coverage END,last_full=CASE WHEN ? THEN ? ELSE last_full END,complete_until=CASE WHEN ? THEN ? ELSE complete_until END,connection='active' WHERE project_id=? AND id=?`, now(), full, jsonText(coverage), full, now(), full, until, pid, did)
			if e != nil {
				return nil, e
			}
		}
	}
	msg := str(args, "message")
	if state == "partial" && msg == "" {
		msg = str(r, "message")
	}
	if state == "completed" && str(r, "source") == "social" {
		// Successful Social pages are internal and will never be replayed after close.
		if _, e = tx.Exec("DELETE FROM sync_batches WHERE project_id=? AND run_id=?", pid, rid); e != nil {
			return nil, e
		}
	}
	if str(r, "mode") != "preview" {
		if state == "partial" || state == "failed" {
			if msg == "" {
				msg = "Incomplete scan. Review batch errors and repeat the import."
			}
			if _, e = tx.Exec("UPDATE destinations SET complete_until='' WHERE project_id=? AND id=?", pid, did); e != nil {
				return nil, e
			}
		}
		if state != "cancelled" {
			if e = issue(tx, pid, did, "", "sync", msg); e != nil {
				return nil, e
			}
		}
	}
	if _, e = tx.Exec("UPDATE sync_runs SET status=?,message=?,coverage=?,finished_at=?,lease='' WHERE project_id=? AND id=?", state, msg, jsonText(coverage), now(), pid, rid); e != nil {
		return nil, e
	}
	return M{"status": state, "sync_run_id": rid}, tx.Commit()
}

func matchLinks(tx *sql.Tx, pid, did, brand string, raw any) ([]MediaLink, []string, error) {
	var refs []M
	if e := decode(raw, &refs); e != nil || len(refs) > 100 {
		return nil, nil, errors.New("expected up to 100 asset references")
	}
	var links []MediaLink
	ids := []string{}
	seen := map[string]bool{}
	for _, ref := range refs {
		link := MediaLink{Role: str(ref, "role"), Status: "unresolved", Evidence: ref}
		if link.Role == "" {
			link.Role = "main"
		}
		var clause string
		args := []any{pid, brand}
		switch {
		case str(ref, "asset_id") != "":
			link.Method = "explicit"
			clause = "a.id=?"
			args = append(args, str(ref, "asset_id"))
		case number(ref, "storage_installation_id") > 0 && str(ref, "storage_file_id") != "":
			link.Method = "storage"
			clause = "a.storage_install_id=? AND a.storage_file_id=?"
			args = append(args, number(ref, "storage_installation_id"), str(ref, "storage_file_id"))
		case str(ref, "provider_media_id") != "":
			link.Method = "provider_media"
			clause = "a.id IN (SELECT asset_id FROM media_mappings WHERE project_id=? AND destination_id=? AND brand_id=? AND media_id=?)"
			args = append(args, pid, did, brand, str(ref, "provider_media_id"))
		case len(str(ref, "sha256")) == 64:
			link.Method = "checksum"
			clause = "a.sha256=?"
			args = append(args, strings.ToLower(str(ref, "sha256")))
		}
		if clause != "" {
			matches, e := rowsOf(tx, `SELECT a.id FROM assets a JOIN sessions s ON a.project_id=s.project_id AND s.id=a.session_id WHERE a.project_id=? AND s.brand_id=? AND `+clause+" LIMIT 2", args...)
			if e != nil {
				return nil, nil, e
			}
			if len(matches) == 0 && link.Method != "explicit" && len(str(ref, "sha256")) == 64 {
				matches, e = rowsOf(tx, `SELECT a.id FROM assets a JOIN sessions s ON a.project_id=s.project_id AND s.id=a.session_id WHERE a.project_id=? AND s.brand_id=? AND a.sha256=? LIMIT 2`, pid, brand, strings.ToLower(str(ref, "sha256")))
				if e != nil {
					return nil, nil, e
				}
				link.Method = "checksum"
			}
			if len(matches) == 1 {
				link.Asset = str(matches[0], "id")
				link.Status = "confirmed"
				if !seen[link.Asset] {
					ids = append(ids, link.Asset)
					seen[link.Asset] = true
				}
			} else if link.Method == "explicit" {
				return nil, nil, errors.New("asset not found in brand")
			}
		}
		links = append(links, link)
	}
	return links, ids, nil
}

func importOne(tx *sql.Tx, pid string, d, r, item M) (M, error) {
	did, source := str(d, "id"), str(r, "source")
	native, key := str(item, "external_post_id"), str(item, "source_key")
	if native == "" && key == "" {
		return nil, errors.New("external_post_id or stable source_key required")
	}
	ids, e := rowsOf(tx, `SELECT id FROM posts WHERE project_id=? AND destination_id=? AND external_post_id=? AND ?<>''
 UNION SELECT post_id FROM import_keys WHERE project_id=? AND destination_id=? AND source_key=? AND ?<>''`, pid, did, native, native, pid, did, key, key)
	if e != nil {
		return nil, e
	}
	// Draft target rows can be recreated. Only adopt a unique, still-provisional
	// target from the same Social post, account and frozen subdestination.
	if source == "social" && len(ids) == 0 {
		meta := object(item["metadata"])
		if post := number(meta, "social_post_id"); post > 0 {
			ids, e = rowsOf(tx, `SELECT id FROM posts WHERE project_id=? AND destination_id=? AND external_post_id='' AND json_extract(details,'$.stage')='draft' AND json_extract(details,'$.metadata.social_post_id')=? AND coalesce(json_extract(details,'$.subdestination_id'),'')=?`, pid, did, post, str(item, "subdestination_id"))
			if e != nil {
				return nil, e
			}
		}
	}
	if len(ids) > 1 {
		return nil, errors.New("conflicting native and provisional identities")
	}
	args := M{"destination_id": did, "brand_id": str(d, "brand_id"), "evidence_source": source}
	if b := str(item, "brand_id"); b != "" {
		args["brand_id"] = b
	}
	if native != "" {
		args["external_post_id"] = native
	}
	details := PostDetails{}
	var old *Publication
	if len(ids) > 0 {
		old, e = postByID(tx, pid, str(ids[0], "id"))
		if e != nil {
			return nil, e
		}
		if native != "" && old.ExternalPostID != "" && native != old.ExternalPostID {
			return nil, errors.New("native identity conflict")
		}
		if str(item, "brand_id") != "" && str(item, "brand_id") != old.BrandID {
			return nil, errors.New("brand conflict")
		}
		if _, ok := item["expected_revision"]; ok && number(item, "expected_revision") != old.Revision {
			return nil, errors.New("post revision conflict")
		}
		args["post_id"], args["brand_id"], args["expected_revision"], args["status"] = old.ID, old.BrandID, old.Revision, old.Status
		details = old.Details
	} else if number(item, "expected_revision") != 0 {
		return nil, errors.New("post not found at expected revision")
	}
	stamp := str(item, "modified_at")
	if stamp == "" {
		stamp = str(item, "observed_at")
	}
	if stamp, e = asUTC(stamp); e != nil {
		return nil, e
	}
	if details.SourceTime != "" {
		before, _ := time.Parse(time.RFC3339Nano, details.SourceTime)
		after, _ := time.Parse(time.RFC3339Nano, stamp)
		if stamp == "" || after.Before(before) {
			return nil, errors.New("older or undated observation")
		}
	}
	protected := old != nil && (old.HistoricallyVerified || details.Manual || details.Source == "")
	if !protected {
		details.Source = source
		if key != "" {
			details.SourceKey = key
		}
		details.SourceTime = stamp
		if str(item, "observed_at") != "" {
			observed, err := asUTC(str(item, "observed_at"))
			if err != nil {
				return nil, err
			}
			args["observed_at"] = observed
		}
		if _, ok := item["modified_at"]; ok {
			details.Modified = stamp
		}
		if meta, ok := item["metadata"]; ok {
			details.Metadata, _ = meta.(M)
		}
		for _, k := range strings.Fields("title body content_type external_url failure_details offers subdestination_id audience_type group_ids group_scope group_labels access_policy") {
			if x, ok := item[k]; ok {
				args[k] = x
			}
		}
		for k, target := range map[string]string{"published_at": "actual_at", "scheduled_at": "planned_at"} {
			if _, ok := item[k]; ok {
				t, err := asUTC(str(item, k))
				if err != nil {
					return nil, err
				}
				args[target] = t
			}
		}
		if aud, ok := item["audience"].(M); ok {
			// A supplied audience is a complete policy. Omission preserves it.
			args["access_policy"], args["group_scope"], args["group_ids"], args["group_labels"] = "", "unknown", []string{}, map[string]string{}
			if policy := str(aud, "access_policy"); policy != "" {
				args["access_policy"] = policy
			}
			if scope := str(aud, "group_scope"); scope != "" {
				args["group_scope"] = scope
			}
			access := str(aud, "visibility")
			if access != "" {
				if !oneOf(access, "public", "private", "unknown", "restricted") {
					args["access_policy"] = access
					access = "restricted"
				}
				args["audience_type"] = access
			}
			if groups, ok := aud["groups"]; ok && len(anyList(groups)) > 0 {
				args["group_scope"] = "selected"
				args["group_ids"] = groups
			}
		}
		if aud, ok := item["audience"]; ok && aud == nil {
			args["audience_type"], args["access_policy"], args["group_scope"], args["group_ids"], args["group_labels"] = "unknown", "", "unknown", []string{}, map[string]string{}
		}
		if stage := str(item, "status"); stage != "" {
			args["status"] = legacyState(stage)
			args["stage"] = stageFor(stage)
		}
		if raw, ok := item["assets"]; ok && !details.ManualLinks {
			links, members, err := matchLinks(tx, pid, did, str(args, "brand_id"), raw)
			if err != nil {
				return nil, err
			}
			details.Links = links
			args["asset_ids"] = members
		}
	} else {
		// Adopt exact legacy references without replacing operator decisions.
		if old.ExternalPostID == "" && native != "" && old.HistoricallyVerified {
			return nil, errors.New("verified post needs manual identity confirmation")
		}
		args["evidence_source"] = old.EvidenceSource
	}
	if source == "social" && old != nil && old.ExternalPostID != "" && native == "" && details.Stage == "published" {
		return nil, errors.New("conflict: delivered target lost native identity")
	}
	if str(args, "status") == "" {
		return nil, errors.New("status required for new publication")
	}
	if str(args, "status") == "verified_published" && !protected {
		return nil, errors.New("verification requires explicit Catalog evidence")
	}
	result, e := writePost(tx, pid, args, &details)
	if e != nil {
		return nil, e
	}
	id := str(result, "post_id")
	if key != "" {
		if _, e = tx.Exec("INSERT OR IGNORE INTO import_keys VALUES(?,?,?,?)", pid, did, key, id); e != nil {
			return nil, e
		}
	}
	for _, l := range result["post"].(Publication).Details.Links {
		if remote := str(l.Evidence, "provider_media_id"); remote != "" && l.Status == "confirmed" {
			if _, e = tx.Exec("INSERT OR IGNORE INTO media_mappings VALUES(?,?,?,?,?)", pid, did, args["brand_id"], remote, l.Asset); e != nil {
				return nil, e
			}
		}
	}
	if _, e = tx.Exec("DELETE FROM sync_seen WHERE project_id=? AND post_id=? AND run_id<>?", pid, id, r["id"]); e != nil {
		return nil, e
	}
	if _, e = tx.Exec("INSERT OR REPLACE INTO sync_seen VALUES(?,?,?,?)", pid, r["id"], id, now()); e != nil {
		return nil, e
	}
	if e = issue(tx, pid, did, id, "missing", ""); e != nil {
		return nil, e
	}
	outcome := "created"
	if old != nil {
		outcome = "updated"
	}
	if result["unchanged"] == true {
		outcome = "unchanged"
	}
	return M{"post_id": id, "outcome": outcome, "unmatched": needsMedia(result["post"].(Publication)), "protected": protected}, nil
}

// The batch receipt, checkpoint and per-item savepoints commit together.
// A lost response can be replayed even after the caller has closed the run.
func batch(db *sql.DB, pid string, args M, lease string) (M, error) {
	rid, did, key := str(args, "sync_run_id"), str(args, "destination_id"), str(args, "idempotency_key")
	if key == "" || rid == "" || did == "" {
		return nil, errors.New("run, destination and idempotency key required")
	}
	var items []M
	if err := decode(args["publications"], &items); err != nil || items == nil || len(items) > 200 {
		return nil, errors.New("send an array of up to 200 publications")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(jsonText(args))))
	tx, e := db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if _, e = tx.Exec("UPDATE sync_runs SET observed=observed WHERE project_id=? AND id=?", pid, rid); e != nil {
		return nil, e
	}
	r, e := rowOf(tx, "SELECT * FROM sync_runs WHERE project_id=? AND id=? AND destination_id=?", pid, rid, did)
	if e != nil {
		return nil, e
	}
	if r["source"] == "social" && (lease == "" || r["lease"] != lease) {
		return nil, errors.New("Social worker lease expired")
	}
	var prev, receipt string
	e = tx.QueryRow("SELECT digest,result FROM sync_batches WHERE project_id=? AND run_id=? AND batch_key=?", pid, rid, key).Scan(&prev, &receipt)
	if e == nil {
		if digest != prev {
			return nil, errors.New("idempotency key reused for different content")
		}
		var out M
		e = json.Unmarshal([]byte(receipt), &out)
		return out, e
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	if r["status"] != "running" {
		return nil, errors.New("run is no longer active")
	}
	d, e := rowOf(tx, "SELECT * FROM destinations WHERE project_id=? AND id=? AND archived=0", pid, did)
	if e != nil {
		return nil, e
	}
	counts := map[string]int{"created": 0, "updated": 0, "errors": 0, "unchanged": 0, "unmatched": 0}
	results := []M{}
	if _, e = tx.Exec("SAVEPOINT contents"); e != nil {
		return nil, e
	}
	for i, item := range items {
		if _, e = tx.Exec("SAVEPOINT item"); e != nil {
			return nil, e
		}
		res, err := importOne(tx, pid, d, r, item)
		if err != nil {
			if _, e = tx.Exec("ROLLBACK TO item"); e != nil {
				return nil, e
			}
			counts["errors"]++
			res = M{"index": i, "code": "invalid_publication", "error": err.Error()}
			if counts["errors"] == 1 {
				if _, e = tx.Exec("UPDATE sync_runs SET message=? WHERE project_id=? AND id=?", fmt.Sprintf("Batch %s, item %d. %s", key, i+1, err.Error()), pid, rid); e != nil {
					return nil, e
				}
			}
			if strings.Contains(err.Error(), "conflict") {
				res["code"] = "conflict"
				if e = issue(tx, pid, did, "", "identity", err.Error()); e != nil {
					return nil, e
				}
			}
		} else {
			counts[str(res, "outcome")]++
			if res["unmatched"] == true {
				counts["unmatched"]++
			}
		}
		if _, e = tx.Exec("RELEASE item"); e != nil {
			return nil, e
		}
		results = append(results, res)
	}
	preview := r["mode"] == "preview"
	if preview {
		if _, e = tx.Exec("ROLLBACK TO contents"); e != nil {
			return nil, e
		}
	}
	out := M{"counts": counts, "results": results, "preview": preview}
	if _, e = tx.Exec("INSERT INTO sync_batches VALUES(?,?,?,?,?)", pid, rid, key, digest, jsonText(out)); e != nil {
		return nil, e
	}
	checkpoint := str(r, "checkpoint")
	if _, ok := args["checkpoint"]; ok {
		checkpoint = str(args, "checkpoint")
	}
	expected := number(r, "expected")
	if lease != "" && number(args, "expected") > 0 {
		expected = number(args, "expected")
	}
	_, e = tx.Exec(`UPDATE sync_runs SET observed=observed+?,created=created+?,updated=updated+?,unchanged=unchanged+?,errors=errors+?,unmatched=unmatched+?,checkpoint=?,expected=? WHERE project_id=? AND id=?`, len(items), counts["created"], counts["updated"], counts["unchanged"], counts["errors"], counts["unmatched"], checkpoint, expected, pid, rid)
	if e != nil {
		return nil, e
	}
	return out, tx.Commit()
}
