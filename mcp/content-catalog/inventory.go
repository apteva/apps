package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type M = map[string]any
type Offer struct {
	Type     string `json:"offer_type"`
	Price    int64  `json:"price_minor"`
	Currency string `json:"currency"`
	Status   string `json:"status"`
}
type MediaLink struct {
	Asset    string `json:"asset_id,omitempty"`
	Role     string `json:"role"`
	Method   string `json:"method"`
	Status   string `json:"status"`
	Evidence M      `json:"evidence,omitempty"`
}
type PostDetails struct {
	Body           string      `json:"body,omitempty"`
	ContentType    string      `json:"content_type,omitempty"`
	Stage          string      `json:"stage,omitempty"`
	Subdestination string      `json:"subdestination_id,omitempty"`
	Source         string      `json:"source,omitempty"`
	SourceKey      string      `json:"source_key,omitempty"`
	Modified       string      `json:"modified_at,omitempty"`
	SourceTime     string      `json:"source_time,omitempty"`
	First          string      `json:"first_observed,omitempty"`
	Offers         []Offer     `json:"offers,omitempty"`
	Links          []MediaLink `json:"links,omitempty"`
	Metadata       M           `json:"metadata,omitempty"`
	ManualLinks    bool        `json:"manual_links,omitempty"`
	Manual         bool        `json:"manual,omitempty"`
}

var isoCode = regexp.MustCompile("^[A-Z]{3}$")

func decode(v any, to any) error { return json.Unmarshal([]byte(jsonText(v)), to) }
func rowsOf(db publicationDB, q string, args ...any) ([]M, error) {
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []M{}
	for rows.Next() {
		vals := make([]any, len(keys))
		ptr := make([]any, len(keys))
		for i := range vals {
			ptr[i] = &vals[i]
		}
		if err = rows.Scan(ptr...); err != nil {
			return nil, err
		}
		m := M{}
		for i, k := range keys {
			m[k] = vals[i]
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func rowOf(db publicationDB, q string, args ...any) (M, error) {
	rows, err := rowsOf(db, q, args...)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("expected one record, found %d", len(rows))
	}
	return rows[0], nil
}
func audit(tx *sql.Tx, pid, id, action string, data any) error {
	_, err := tx.Exec("INSERT INTO inventory_audit VALUES(?,?,?,?,?)", pid, id, action, jsonText(data), now())
	return err
}
func issue(tx *sql.Tx, pid, did, id, kind, msg string) error {
	if msg == "" {
		_, err := tx.Exec(`UPDATE review_issues SET state='resolved',revision=revision+1,updated_at=? WHERE project_id=? AND destination_id=? AND post_id=? AND kind=? AND state='open'`, now(), pid, did, id, kind)
		return err
	}
	_, err := tx.Exec(`INSERT INTO review_issues(project_id,destination_id,post_id,kind,message,updated_at) VALUES(?,?,?,?,?,?)
 ON CONFLICT(project_id,destination_id,post_id,kind) DO UPDATE SET message=excluded.message,state='open',updated_at=excluded.updated_at,revision=revision+1 WHERE state='resolved' OR message<>excluded.message`, pid, did, id, kind, msg, now())
	return err
}
func needsMedia(p Publication) bool {
	for _, l := range p.Details.Links {
		if l.Status == "suggested" || l.Status == "unresolved" {
			return true
		}
	}
	return len(p.AssetIDs) == 0 && p.Details.ContentType != "text"
}
func postIssues(tx *sql.Tx, pid string, p Publication) error {
	msg := ""
	if needsMedia(p) {
		msg = "Media references need a confirmed Catalog asset"
	}
	if err := issue(tx, pid, p.DestinationID, p.ID, "media", msg); err != nil {
		return err
	}
	msg = ""
	if strings.HasSuffix(p.Status, "_published") && p.ActualAt == "" {
		msg = "Native publication time unknown"
	}
	return issue(tx, pid, p.DestinationID, p.ID, "timestamp", msg)
}
func stageFor(status string) string {
	if strings.HasSuffix(status, "_published") {
		return "published"
	}
	return status
}
func legacyState(stage string) string {
	switch stage {
	case "draft":
		return "planned"
	case "publishing":
		return "submitted"
	case "rejected", "blocked":
		return "failed"
	case "published":
		return "provider_reported_published"
	}
	return stage
}
func prepareDetails(tx *sql.Tx, pid string, p *Publication, args M, in *PostDetails, creating bool) error {
	platform := strings.ToLower(p.Destination)
	if _, err := tx.Exec(`INSERT OR IGNORE INTO destinations(id,project_id,platform,account_ref,name) VALUES(?,?,?,?,?)`, newID(), pid, platform, p.AccountRef, strings.TrimSpace(platform+" "+p.AccountRef)); err != nil {
		return err
	}
	var did string
	if err := tx.QueryRow(`SELECT id FROM destinations WHERE project_id=? AND platform=? AND account_ref=? AND archived=0`, pid, platform, p.AccountRef).Scan(&did); err != nil {
		return errors.New("destination unavailable")
	}
	if p.DestinationID != "" && p.DestinationID != did && p.Details.Source != "" {
		return errors.New("cannot move an imported publication")
	}
	p.DestinationID = did
	if in != nil || str(args, "destination_id") != "" {
		var check int
		if tx.QueryRow("SELECT 1 FROM destination_brands WHERE project_id=? AND destination_id=? AND brand_id=?", pid, did, p.BrandID).Scan(&check) != nil {
			return errors.New("brand not mapped to destination")
		}
	} else if _, err := tx.Exec("INSERT OR IGNORE INTO destination_brands VALUES(?,?,?)", pid, did, p.BrandID); err != nil {
		return err
	}
	d := &p.Details
	if in != nil {
		*d = *in
	} else {
		if d.Source != "" {
			if str(args, "evidence_source") == "manual asset review" {
				d.ManualLinks = true
			} else {
				d.Manual = true
			}
		}
		if _, ok := args["asset_ids"]; ok && !sameLinkIDs(d.Links, p.AssetIDs) {
			oldLinks := d.Links
			d.Links = nil
			for i, id := range p.AssetIDs {
				l := MediaLink{Asset: id, Role: "main", Method: "manual", Status: "confirmed"}
				if len(oldLinks) == len(p.AssetIDs) {
					l.Role = oldLinks[i].Role
					l.Evidence = oldLinks[i].Evidence
					if remote := str(l.Evidence, "provider_media_id"); remote != "" {
						if _, err := tx.Exec("INSERT OR IGNORE INTO media_mappings VALUES(?,?,?,?,?)", pid, did, p.BrandID, remote, id); err != nil {
							return err
						}
					}
				}
				d.Links = append(d.Links, l)
			}
		}
	}
	for k, v := range map[string]*string{"content_type": &d.ContentType, "body": &d.Body, "subdestination_id": &d.Subdestination} {
		applyPostField(args, k, v)
	}
	if d.Stage == "" || legacyState(d.Stage) != p.Status {
		d.Stage = stageFor(p.Status)
	}
	applyPostField(args, "stage", &d.Stage)
	if legacyState(d.Stage) != p.Status && !(d.Stage == "published" && p.Status == "verified_published") {
		return errors.New("stage conflicts with status")
	}
	if creating && d.First == "" {
		d.First = now()
	}
	if raw, ok := args["offers"]; ok {
		d.Offers = nil
		if err := decode(raw, &d.Offers); err != nil {
			return errors.New("invalid offers")
		}
		for _, o := range d.Offers {
			if o.Type == "" || o.Price < 0 || !isoCode.MatchString(o.Currency) || !oneOf(o.Status, "active", "inactive", "expired") {
				return errors.New("invalid offer type, price, ISO currency or status")
			}
		}
		if len(d.Offers) == 0 {
			d.Offers = nil
		}
	}
	return nil
}
func sameLinkIDs(links []MediaLink, ids []string) bool {
	if len(links) != len(ids) {
		return false
	}
	for i, l := range links {
		if l.Asset != ids[i] {
			return false
		}
	}
	return true
}

const stageSQL = `coalesce(json_extract(p.details,'$.stage'),CASE WHEN p.status IN ('verified_published','provider_reported_published') THEN 'published' ELSE p.status END)`
const missingSQL = `(EXISTS(SELECT 1 FROM json_each(p.details,'$.links') l WHERE json_extract(l.value,'$.status') IN ('suggested','unresolved')) OR (coalesce(json_extract(p.details,'$.content_type'),'')<>'text' AND NOT EXISTS(SELECT 1 FROM post_assets pa WHERE pa.project_id=p.project_id AND pa.post_id=p.id)))`

func inventoryFilters(q string, v []any, args M) (string, []any) {
	for key, col := range map[string]string{"destination_id": "p.destination_id", "stage": stageSQL, "content_type": "json_extract(p.details,'$.content_type')", "subdestination_id": "json_extract(p.details,'$.subdestination_id')", "source": "coalesce(json_extract(p.details,'$.source'),'manual')", "verification": "CASE p.status WHEN 'verified_published' THEN 'verified' WHEN 'provider_reported_published' THEN 'reported' ELSE 'unknown' END"} {
		if x := str(args, key); x != "" {
			q += " AND " + col + "=?"
			v = append(v, x)
		}
	}
	if x := str(args, "query"); x != "" {
		q += " AND instr(lower(p.title||' '||coalesce(json_extract(p.details,'$.body'),'')||' '||p.external_post_id||' '||p.external_url),lower(?))>0"
		v = append(v, x)
	}
	if x := str(args, "from"); x != "" {
		q += " AND datetime(p.actual_at)>=datetime(?)"
		v = append(v, x)
	}
	if x := str(args, "to"); x != "" {
		q += " AND datetime(p.actual_at)<datetime(?)"
		v = append(v, x)
	}
	if str(args, "association") == "unresolved" {
		q += " AND " + missingSQL
	}
	if str(args, "association") == "linked" {
		q += " AND EXISTS(SELECT 1 FROM post_assets pa WHERE pa.project_id=p.project_id AND pa.post_id=p.id)"
	}
	if str(args, "purchase") == "available" {
		q += ` AND EXISTS(SELECT 1 FROM json_each(p.details,'$.offers') o WHERE json_extract(o.value,'$.offer_type')='individual_purchase' AND json_extract(o.value,'$.status')='active')`
	}
	return q, v
}

func destinationList(db publicationDB, pid string, args M) (any, error) {
	q := `SELECT d.*,coalesce((SELECT json_group_array(brand_id) FROM destination_brands b WHERE b.project_id=d.project_id AND b.destination_id=d.id),'[]') AS brands,
 (SELECT count(*) FROM posts p WHERE p.project_id=d.project_id AND p.destination_id=d.id) AS publications,
 (SELECT id FROM sync_runs r WHERE r.project_id=d.project_id AND r.destination_id=d.id AND r.status='running') AS running
 FROM destinations d WHERE d.project_id=?`
	values := []any{pid}
	if id := str(args, "destination_id"); id != "" {
		q += " AND d.id=?"
		values = append(values, id)
	}
	if str(args, "archived") != "all" {
		q += " AND archived=0"
	}
	rows, err := rowsOf(db, q+" ORDER BY name,id", values...)
	for _, d := range rows {
		for _, k := range []string{"brands", "coverage"} {
			var value any
			if e := parseInventoryJSON(str(d, k), &value); e != nil {
				return nil, e
			}
			d[k] = value
		}
	}
	return M{"destinations": rows}, err
}
func parseInventoryJSON(s string, v any) error { return json.Unmarshal([]byte(s), v) }
func saveDestination(ctx *sdk.AppCtx, pid string, args M, binding M) (any, error) {
	db := ctx.AppDB()
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	did := str(args, "destination_id")
	if binding != nil {
		args["platform"] = str(binding, "platform")
		args["account_ref"] = fmt.Sprintf("social:%d:account:%d", number(args, "install_id"), number(binding, "id"))
		args["name"] = str(binding, "display_name")
		if str(args, "name") == "" {
			args["name"] = str(args, "account_ref")
		}
		err = tx.QueryRow("SELECT id FROM destinations WHERE project_id=? AND platform=? AND account_ref=?", pid, str(args, "platform"), str(args, "account_ref")).Scan(&did)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	creating := did == ""
	if creating {
		if err = required(args, "name", "platform", "account_ref", "brand_id"); err != nil {
			return nil, err
		}
		did = newID()
		if _, err = tx.Exec("INSERT INTO destinations(id,project_id,name,platform,account_ref,revision) VALUES(?,?,?,?,?,0)", did, pid, str(args, "name"), strings.ToLower(str(args, "platform")), str(args, "account_ref")); err != nil {
			return nil, err
		}
	}
	d, err := rowOf(tx, "SELECT * FROM destinations WHERE project_id=? AND id=?", pid, did)
	if err != nil {
		return nil, err
	}
	if !creating && number(args, "expected_revision") != number(d, "revision") {
		return nil, errors.New("destination revision conflict")
	}
	if binding != nil {
		if str(d, "external_id") != "" && str(d, "external_id") != str(binding, "external_account_id") {
			return nil, errors.New("Social identity changed")
		}
		d["source"] = "social"
		d["install_id"] = number(args, "install_id")
		d["account_id"] = number(binding, "id")
		d["profile_id"] = number(binding, "profile_id")
		d["external_id"] = str(binding, "external_account_id")
		d["connection"] = str(binding, "status")
	}
	for _, k := range strings.Fields("name kind handle url brand_id") {
		if _, ok := args[k]; ok {
			d[k] = str(args, k)
		}
	}
	if binding != nil && !creating && number(d, "enabled") != 0 {
		var running int
		if err = tx.QueryRow("SELECT count(*) FROM sync_runs WHERE project_id=? AND destination_id=? AND status='running'", pid, did).Scan(&running); err != nil {
			return nil, err
		}
		if running > 0 {
			return nil, errors.New("cancel active sync before remapping this account")
		}
	}
	if str(d, "source") != "social" && creating {
		d["external_id"] = str(args, "external_id")
		if d["external_id"] == "" {
			d["external_id"] = str(d, "account_ref")
		}
	}
	if raw := str(d, "url"); raw != "" {
		u, e := url.Parse(raw)
		if e != nil || u.Host == "" || !oneOf(u.Scheme, "https", "http") || u.User != nil {
			return nil, errors.New("invalid destination URL")
		}
	}
	for _, k := range strings.Fields("interval_minutes full_minutes storage_install_id") {
		if _, ok := args[k]; ok {
			d[k] = number(args, k)
		}
	}
	for _, k := range []string{"enabled", "archived"} {
		if v, ok := args[k].(bool); ok {
			d[k] = 0
			if v {
				d[k] = 1
			}
		}
	}
	if number(d, "archived") == 1 {
		d["enabled"] = 0
	}
	if number(d, "enabled") == 1 && (str(d, "source") != "social" || str(d, "brand_id") == "" || str(d, "external_id") == "" || number(d, "interval_minutes") < 1 || number(d, "full_minutes") < 1 || number(d, "full_minutes") > 525600 || number(d, "interval_minutes") > 525600) {
		return nil, errors.New("map a stable Social identity and valid sync intervals first")
	}
	ids := []string{}
	if raw, ok := args["brand_ids"]; ok {
		ids, err = assetIDsArg(raw)
		if err != nil {
			return nil, err
		}
	}
	if b := str(d, "brand_id"); b != "" {
		ids = append(ids, b)
	}
	for _, b := range ids {
		if _, err = tx.Exec("INSERT OR IGNORE INTO destination_brands SELECT project_id,?,id FROM brands WHERE project_id=? AND id=?", did, pid, b); err != nil {
			return nil, err
		}
		var one int
		if tx.QueryRow("SELECT 1 FROM destination_brands WHERE project_id=? AND destination_id=? AND brand_id=?", pid, did, b).Scan(&one) != nil {
			return nil, errors.New("unknown brand")
		}
	}
	if number(d, "enabled") == 0 || number(d, "archived") == 1 {
		if _, err = tx.Exec("UPDATE sync_runs SET status='cancelled',finished_at=? WHERE project_id=? AND destination_id=? AND status='running' AND (source='social' OR ?=1)", now(), pid, did, number(d, "archived")); err != nil {
			return nil, err
		}
	}
	res, err := tx.Exec(`UPDATE destinations SET name=?,kind=?,handle=?,url=?,brand_id=?,archived=?,enabled=?,source=?,install_id=?,account_id=?,profile_id=?,external_id=?,connection=?,storage_install_id=?,interval_minutes=?,full_minutes=?,next_at='',complete_until='',revision=revision+1 WHERE project_id=? AND id=? AND revision=?`, d["name"], d["kind"], d["handle"], d["url"], d["brand_id"], d["archived"], d["enabled"], d["source"], d["install_id"], d["account_id"], d["profile_id"], d["external_id"], d["connection"], d["storage_install_id"], d["interval_minutes"], d["full_minutes"], pid, did, d["revision"])
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, errors.New("destination revision conflict")
	}
	if str(d, "brand_id") != "" {
		if err = issue(tx, pid, did, "", "unmapped", ""); err != nil {
			return nil, err
		}
	}
	if err = audit(tx, pid, did, "configure", d); err != nil {
		return nil, err
	}
	return M{"destination_id": did, "revision": number(d, "revision") + 1}, tx.Commit()
}
func asUTC(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	t, e := time.Parse(time.RFC3339, raw)
	if e != nil {
		return "", errors.New("expected RFC3339 timestamp")
	}
	return t.UTC().Format(time.RFC3339Nano), nil
}
