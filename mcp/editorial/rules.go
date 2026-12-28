package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Editorial 0.7.0 keeps items and releases as two tables and changes the rules
// around them so a post reads as one thing:
//
//   - A release with no date of its own follows its item's date.
//   - An item with no date of its own lands on the earliest own date of its
//     active releases.
//   - An item's status follows its releases once they are all scheduled or
//     published, the way the Social sync already did for linked posts.
//
// Dates stay stored exactly as written; the effective values are computed on
// read, in SQL for windowing and in Go for presentation, from the same rules.

// activeRelease is a release that still counts toward its post: archived and
// cancelled releases neither date an item nor hold back its status.
func activeRelease(r ReleaseData) bool { return !r.Archived && r.Status != "cancelled" }

// itemEffSQL is the SQL twin of effectiveItemDate for the items table under
// alias a. MIN over the two stored date shapes (YYYY-MM-DD and RFC3339) orders
// by their shared date prefix, which is all windowing compares.
func itemEffSQL(a string) string {
	return "COALESCE(NULLIF(json_extract(" + a + ".data,'$.planned_at'),'')," +
		"(SELECT MIN(json_extract(er.data,'$.planned_at')) FROM editorial_releases er" +
		" WHERE er.project_id=" + a + ".project_id AND er.item_id=" + a + ".id" +
		" AND COALESCE(json_extract(er.data,'$.archived'),0)=0" +
		" AND COALESCE(json_extract(er.data,'$.status'),'')<>'cancelled'" +
		" AND COALESCE(json_extract(er.data,'$.planned_at'),'')<>''),'')"
}

// releaseEffSQL is the SQL twin of a presented release date: its own date, else
// its item's effective date.
func releaseEffSQL(r, i string) string {
	return "COALESCE(NULLIF(json_extract(" + r + ".data,'$.planned_at'),'')," + itemEffSQL(i) + ")"
}

func effectiveItemDate(i ItemData, releases []ReleaseData) string {
	if i.PlannedAt != "" {
		return i.PlannedAt
	}
	earliest := ""
	for _, r := range releases {
		if activeRelease(r) && r.PlannedAt != "" && (earliest == "" || r.PlannedAt < earliest) {
			earliest = r.PlannedAt
		}
	}
	return earliest
}

// applyEffective presents items and releases with their effective dates. It
// works on copies the caller is about to return; nothing here is written back.
func applyEffective(pid string, items []Item, releases []Release) {
	byItem := map[int64][]ReleaseData{}
	for _, r := range releases {
		byItem[r.ItemID] = append(byItem[r.ItemID], r.ReleaseData)
	}
	dates := map[int64]string{}
	for n := range items {
		items[n].EffectivePlannedAt = effectiveItemDate(items[n].ItemData, byItem[items[n].ID])
		items[n].Media = presentedMedia(items[n].ItemData, pid)
		items[n].Cover = coverOf(items[n].Media)
		dates[items[n].ID] = items[n].EffectivePlannedAt
	}
	for n := range releases {
		presentRelease(&releases[n], dates[releases[n].ItemID])
	}
}

func presentRelease(r *Release, itemDate string) {
	switch {
	case r.PlannedAt != "":
		r.PlannedAtSource = "release"
	case itemDate != "":
		r.PlannedAt = itemDate
		r.PlannedAtSource = "item"
	default:
		r.PlannedAtSource = ""
	}
}

// loadPost reads one item and all of its releases, presented.
func loadPost(db queryer, pid string, itemID int64) (Item, []Release, error) {
	i, e := readItem(db, pid, itemID)
	if e != nil {
		return i, nil, e
	}
	rows, e := db.Query("SELECT id,item_id,revision,data,created_at,updated_at FROM editorial_releases WHERE project_id=? AND item_id=? ORDER BY id", pid, itemID)
	if e != nil {
		return i, nil, e
	}
	defer rows.Close()
	releases := []Release{}
	for rows.Next() {
		var r Release
		var raw string
		if e = rows.Scan(&r.ID, &r.ItemID, &r.Revision, &raw, &r.CreatedAt, &r.UpdatedAt); e != nil {
			return i, nil, e
		}
		if e = json.Unmarshal([]byte(raw), &r.ReleaseData); e != nil {
			return i, nil, e
		}
		releases = append(releases, r)
	}
	if e = rows.Err(); e != nil {
		return i, nil, e
	}
	items := []Item{i}
	applyEffective(pid, items, releases)
	return items[0], releases, nil
}

// presentedRelease returns r as a client should see it: effective date and
// source filled from its post. Warnings from the write survive.
func presentedRelease(db queryer, pid string, r Release) (Release, error) {
	_, releases, e := loadPost(db, pid, r.ItemID)
	if e != nil {
		return r, e
	}
	for _, x := range releases {
		if x.ID == r.ID {
			x.Warnings = r.Warnings
			return x, nil
		}
	}
	return r, nil
}

func presentedItem(db queryer, pid string, i Item) (Item, error) {
	p, releases, e := loadPost(db, pid, i.ID)
	if e != nil {
		return i, e
	}
	if len(i.Releases) > 0 {
		p.Releases = releases
	}
	return p, nil
}

// Results keys Editorial reads or writes itself. Anything else a client writes
// is kept and returned, but flagged so it stops growing unnoticed: on prod the
// results object had collected about 200 distinct keys of agent notes.
var knownResultKeys = map[string]bool{
	"execution": true, "metrics": true, "social": true, "social_delivery": true,
	"social_account_id": true, "account_id": true, "campaigns": true,
}

// unknownResultWrites names top-level results keys a write added or changed
// that Editorial does not know. Keys already stored and left untouched are not
// the writer's doing, so they do not warn.
func unknownResultWrites(before, after map[string]any) []string {
	var out []string
	for k, v := range after {
		if knownResultKeys[k] {
			continue
		}
		if old, ok := before[k]; ok && reflect.DeepEqual(jsonValue(old), jsonValue(v)) {
			continue
		}
		out = append(out, fmt.Sprintf("results key %q is not one Editorial knows; it is stored but hidden in the panel. Keep run logs in the Process run instead", k))
	}
	sort.Strings(out)
	return out
}

func jsonValue(v any) any {
	raw, _ := json.Marshal(v)
	var out any
	json.Unmarshal(raw, &out)
	return out
}

// settleTarget is the status an item's releases imply, or "" for no change.
// Every active release published means published; every one scheduled or
// published means scheduled. A status the project does not use is skipped, and
// an item never moves back from published.
func settleTarget(i ItemData, releases []ReleaseData, s Settings) string {
	active := 0
	allPublished, allScheduled := true, true
	for _, r := range releases {
		if !activeRelease(r) {
			continue
		}
		active++
		allPublished = allPublished && r.Status == "published"
		allScheduled = allScheduled && (r.Status == "scheduled" || r.Status == "published")
	}
	if active == 0 || i.Archived {
		return ""
	}
	target := ""
	switch {
	case allPublished:
		target = "published"
	case allScheduled && i.Status != "published":
		target = "scheduled"
	}
	if target == "" || target == i.Status || !has(s.Statuses, target) {
		return ""
	}
	return target
}

// settleItem moves an item's status to what its releases imply. Callers hold
// a.writes. A status-only save leaves approval alone.
func (a *App) settleItem(ctx *sdk.AppCtx, pid string, itemID int64) (Item, bool, error) {
	db := ctx.AppDB()
	i, releases, e := loadPost(db, pid, itemID)
	if e != nil {
		return i, false, e
	}
	s, e := getSettings(db, pid)
	if e != nil {
		return i, false, e
	}
	data := []ReleaseData{}
	for _, r := range releases {
		data = append(data, r.ReleaseData)
	}
	target := settleTarget(i.ItemData, data, s)
	if target == "" {
		return i, false, nil
	}
	saved, e := saveItem(db, pid, i.ID, i.Revision, map[string]any{"status": target})
	if e != nil {
		return i, false, e
	}
	a.emitItem(ctx, pid, "content.updated", saved)
	if target == "published" {
		a.emitItem(ctx, pid, "content.published", saved)
	}
	return saved, true, nil
}

// recordRelease is the one call a publisher makes after acting. It needs no
// revision and is idempotent: the same record twice changes nothing.
func recordRelease(db *sql.DB, pid string, id int64, args map[string]any, now time.Time) (Release, bool, error) {
	r, e := readRelease(db, pid, id)
	if e != nil {
		return r, false, e
	}
	patch := map[string]any{}
	for _, k := range []string{"status", "url", "app", "published_at", "error"} {
		if v, ok := args[k]; ok {
			patch[k] = v
		}
	}
	if _, ok := args["external_id"]; ok {
		patch["external_id"] = number(args, "external_id")
	}
	if len(patch) == 0 {
		return r, false, invalid("record at least one of status, url, app, external_id, published_at or error")
	}
	if patch["status"] == "published" {
		if _, given := patch["published_at"]; !given && r.PublishedAt == "" {
			patch["published_at"] = now.UTC().Format(time.RFC3339)
		}
		if _, given := patch["error"]; !given {
			patch["error"] = ""
		}
	}
	current := jsonObject(r.ReleaseData)
	for k, v := range patch {
		old, stored := current[k]
		if !stored && (v == "" || v == int64(0)) {
			// omitempty drops zero values, so "" against a missing key is no change.
			delete(patch, k)
			continue
		}
		if reflect.DeepEqual(jsonValue(old), jsonValue(v)) {
			delete(patch, k)
		}
	}
	if len(patch) == 0 {
		return r, false, nil
	}
	saved, e := saveRelease(db, pid, id, 0, r.Revision, patch, false)
	return saved, e == nil, e
}

// releaseInputs validates inline releases for items_create before anything is
// written, so a bad channel cannot leave an item without the releases asked for.
func releaseInputs(raw any) ([]map[string]any, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, invalid("releases must be an array of objects")
	}
	if len(list) > 50 {
		return nil, invalid("at most 50 releases per item")
	}
	out := []map[string]any{}
	for _, v := range list {
		patch, ok := v.(map[string]any)
		if !ok {
			return nil, invalid("releases must be an array of objects")
		}
		probe := ReleaseData{Status: "planned"}
		if e := patchJSON(&probe, patch, releaseFields); e != nil {
			return nil, e
		}
		if e := validateRelease(&probe); e != nil {
			return nil, e
		}
		out = append(out, patch)
	}
	return out, nil
}

// AttentionEntry is one thing an operator should look at.
type AttentionEntry struct {
	Kind      string `json:"kind"`
	Label     string `json:"label"`
	ItemID    int64  `json:"item_id,omitempty"`
	ReleaseID int64  `json:"release_id,omitempty"`
	Title     string `json:"title"`
	BrandID   string `json:"brand_id"`
	Channel   string `json:"channel,omitempty"`
	At        string `json:"at,omitempty"`
	Message   string `json:"message"`
}

var attentionLabels = map[string]string{"failed": "Failed", "needs_approval": "Needs approval", "overdue": "Overdue", "deadline": "Deadline missed", "broken_media": "Broken media", "gap": "Nothing planned", "status_behind": "Status behind"}

var attentionOrder = map[string]int{"failed": 0, "needs_approval": 1, "overdue": 2, "deadline": 3, "broken_media": 4, "gap": 5, "status_behind": 6}

func missingMedia(list []MediaEntry) int {
	n := 0
	for _, m := range list {
		if m.Missing {
			n++
		}
	}
	return n
}

func brokenMediaMessage(n int) string {
	if n == 1 {
		return "A Storage file is gone"
	}
	return fmt.Sprintf("%d Storage files are gone", n)
}

// attentionOverdueDays bounds "past its date and still planned" so a project
// with years of history shows what is recent enough to act on.
const attentionOverdueDays = 30

// scheduledGrace leaves a publisher and the five-minute sync time to report
// back before a scheduled release counts as late.
const scheduledGrace = time.Hour

// doneStatus says an item's workflow is over: published, or the last configured
// status in a project that does not use that name.
func doneStatus(s Settings, status string) bool {
	if has(s.Statuses, "published") {
		return status == "published"
	}
	return len(s.Statuses) > 0 && status == s.Statuses[len(s.Statuses)-1]
}

// workComplete says the content itself is finished: the item reached "ready"
// or anything after it. Projects without that status use the final one.
func workComplete(s Settings, status string) bool {
	ready, at := -1, -1
	for n, v := range s.Statuses {
		if v == "ready" {
			ready = n
		}
		if v == status {
			at = n
		}
	}
	if ready < 0 {
		return doneStatus(s, status)
	}
	return at >= ready
}

func attention(db *sql.DB, pid string, args map[string]any, now time.Time) (any, error) {
	s, e := getSettings(db, pid)
	if e != nil {
		return nil, e
	}
	loc, e := dueLocation(s)
	if e != nil {
		loc = time.UTC
	}
	offset, e := dueOffset(s)
	if e != nil {
		offset = 9 * time.Hour
	}
	approvalHours := number(args, "approval_hours")
	if approvalHours <= 0 {
		approvalHours = 48
	}
	gapDays := number(args, "gap_days")
	if gapDays <= 0 {
		gapDays = 7
	}
	if approvalHours > 24*60 || gapDays > 90 {
		return nil, invalid("approval_hours is at most 1440 and gap_days at most 90")
	}
	brandFilter := str(args, "brand_id")
	if brandFilter == "unassigned" {
		brandFilter = "\x00"
	}

	items := []Item{}
	rows, e := db.Query("SELECT id,revision,data,created_at,updated_at FROM editorial_items WHERE project_id=? AND json_extract(data,'$.archived')=? ORDER BY id", pid, false)
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		var i Item
		var raw string
		if e = rows.Scan(&i.ID, &i.Revision, &raw, &i.CreatedAt, &i.UpdatedAt); e == nil {
			e = json.Unmarshal([]byte(raw), &i.ItemData)
		}
		if e != nil {
			rows.Close()
			return nil, e
		}
		if brandFilter == "" || i.BrandID == brandFilter || (brandFilter == "\x00" && i.BrandID == "") {
			items = append(items, i)
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	releases := []Release{}
	rows, e = db.Query("SELECT id,item_id,revision,data,created_at,updated_at FROM editorial_releases WHERE project_id=? AND COALESCE(json_extract(data,'$.archived'),0)=0 ORDER BY id", pid)
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		var r Release
		var raw string
		if e = rows.Scan(&r.ID, &r.ItemID, &r.Revision, &raw, &r.CreatedAt, &r.UpdatedAt); e == nil {
			e = json.Unmarshal([]byte(raw), &r.ReleaseData)
		}
		if e != nil {
			rows.Close()
			return nil, e
		}
		releases = append(releases, r)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	applyEffective(pid, items, releases)
	byItem := map[int64][]Release{}
	for _, r := range releases {
		byItem[r.ItemID] = append(byItem[r.ItemID], r)
	}

	instant := func(v string) (time.Time, bool) { return dueInstant(v, loc, offset) }
	approvalUntil := now.Add(time.Duration(approvalHours) * time.Hour)
	overdueFloor := now.AddDate(0, 0, -attentionOverdueDays)
	gapUntil := now.AddDate(0, 0, int(gapDays))
	planned := map[string]bool{}
	used := map[string]bool{}
	entries := []AttentionEntry{}
	for _, i := range items {
		used[i.BrandID] = true
		at, dated := instant(i.EffectivePlannedAt)
		if dated && !at.Before(now) && !at.After(gapUntil) {
			planned[i.BrandID] = true
		}
		done := doneStatus(s, i.Status)
		unapproved := !done && (i.Approval == "pending" || i.Approval == "changes_requested")
		past := dated && at.Before(now) && at.After(overdueFloor)
		if unapproved && (!dated || past || !at.Before(now) && !at.After(approvalUntil)) {
			msg := "Not approved"
			if i.Approval == "changes_requested" {
				msg = "Changes requested"
			}
			switch {
			case !dated:
				msg += ", no date yet"
			case past:
				msg += ", past its date"
			}
			entries = append(entries, AttentionEntry{Kind: "needs_approval", ItemID: i.ID, Title: i.Title, BrandID: i.BrandID, At: i.EffectivePlannedAt, Message: msg})
		}
		if n := missingMedia(i.Media); n > 0 {
			entries = append(entries, AttentionEntry{Kind: "broken_media", ItemID: i.ID, Title: i.Title, BrandID: i.BrandID, At: i.EffectivePlannedAt, Message: brokenMediaMessage(n)})
		}
		if by, ok := instant(i.Deadline); ok && by.Before(now) && by.After(overdueFloor) && !workComplete(s, i.Status) {
			entries = append(entries, AttentionEntry{Kind: "deadline", ItemID: i.ID, Title: i.Title, BrandID: i.BrandID, At: i.Deadline, Message: "Past its deadline, still " + strings.ReplaceAll(i.Status, "_", " ")})
		}
		channels := 0
		data := []ReleaseData{}
		for _, r := range byItem[i.ID] {
			data = append(data, r.ReleaseData)
			if !activeRelease(r.ReleaseData) {
				continue
			}
			channels++
			if n := missingMedia(r.Media); n > 0 {
				entries = append(entries, AttentionEntry{Kind: "broken_media", ItemID: i.ID, ReleaseID: r.ID, Title: i.Title, BrandID: i.BrandID, Channel: r.Channel, At: r.PlannedAt, Message: brokenMediaMessage(n)})
			}
			rAt, rDated := instant(r.PlannedAt)
			if rDated && !rAt.Before(now) && !rAt.After(gapUntil) {
				planned[i.BrandID] = true
			}
			switch {
			case r.Status == "failed":
				msg := "Failed"
				if r.Error != "" {
					msg += ": " + r.Error
				}
				entries = append(entries, AttentionEntry{Kind: "failed", ItemID: i.ID, ReleaseID: r.ID, Title: i.Title, BrandID: i.BrandID, Channel: r.Channel, At: r.PlannedAt, Message: msg})
			case r.Status == "scheduled" && rDated && rAt.Before(now.Add(-scheduledGrace)) && rAt.After(overdueFloor):
				entries = append(entries, AttentionEntry{Kind: "overdue", ItemID: i.ID, ReleaseID: r.ID, Title: i.Title, BrandID: i.BrandID, Channel: r.Channel, At: r.PlannedAt, Message: "Past its date, still scheduled"})
			// Waiting for approval already explains a planned release that is late.
			case r.Status == "planned" && !unapproved && rDated && rAt.Before(now) && rAt.After(overdueFloor):
				entries = append(entries, AttentionEntry{Kind: "overdue", ItemID: i.ID, ReleaseID: r.ID, Title: i.Title, BrandID: i.BrandID, Channel: r.Channel, At: r.PlannedAt, Message: "Past its date, still planned"})
			}
		}
		if channels == 0 && past && !done && !unapproved {
			entries = append(entries, AttentionEntry{Kind: "overdue", ItemID: i.ID, Title: i.Title, BrandID: i.BrandID, At: i.EffectivePlannedAt, Message: "Past its date, not published and no channel planned"})
		}
		if target := settleTarget(i.ItemData, data, s); target == "published" {
			entries = append(entries, AttentionEntry{Kind: "status_behind", ItemID: i.ID, Title: i.Title, BrandID: i.BrandID, At: i.EffectivePlannedAt, Message: "Every channel is published; status still " + strings.ReplaceAll(i.Status, "_", " ")})
		}
	}
	// A gap is only news for a brand that has content at all; a brand nobody
	// uses would otherwise sit on the list forever.
	brands := []Brand{}
	if len(s.Brands) == 0 {
		brands = append(brands, Brand{ID: "", Name: ""})
	}
	brands = append(brands, s.Brands...)
	for _, b := range brands {
		if !used[b.ID] || planned[b.ID] {
			continue
		}
		title := b.Name
		if title == "" {
			title = "This project"
		}
		entries = append(entries, AttentionEntry{Kind: "gap", Title: title, BrandID: b.ID, Message: fmt.Sprintf("Nothing planned in the next %d days", gapDays)})
	}
	sort.SliceStable(entries, func(x, y int) bool {
		if attentionOrder[entries[x].Kind] != attentionOrder[entries[y].Kind] {
			return attentionOrder[entries[x].Kind] < attentionOrder[entries[y].Kind]
		}
		if entries[x].At != entries[y].At {
			return entries[x].At < entries[y].At
		}
		return entries[x].ItemID < entries[y].ItemID
	})
	counts := map[string]int{}
	for n := range entries {
		entries[n].Label = attentionLabels[entries[n].Kind]
		counts[entries[n].Kind]++
	}
	return map[string]any{"entries": entries, "counts": counts, "approval_hours": approvalHours, "gap_days": gapDays}, nil
}

// cleanupReport describes the one-time 0.7.0 pass. It never deletes: dates
// equal to their item's become "follows the item", items whose releases are
// all published move to published, and unknown results keys are only counted.
type cleanupReport struct {
	Applied           bool           `json:"applied"`
	ReleasesFollowing []int64        `json:"releases_following"`
	ItemsSettled      map[string]int `json:"items_settled"`
	ItemIDsSettled    []int64        `json:"item_ids_settled"`
	UnknownResultKeys map[string]int `json:"unknown_result_keys"`
	// MediaConverted lists items whose Storage links in attachments become
	// media entries (0.8.0). Other links stay in attachments.
	MediaConverted []int64 `json:"media_converted"`
	MediaLinks     int     `json:"media_links"`
	// MediaNeedsStorage says the conversion waits for Storage to be bound;
	// apply leaves those links in attachments until then.
	MediaNeedsStorage bool `json:"media_needs_storage,omitempty"`
}

func (a *App) cleanup(ctx *sdk.AppCtx, pid string, apply bool) (cleanupReport, error) {
	db := ctx.AppDB()
	report := cleanupReport{Applied: apply, ReleasesFollowing: []int64{}, ItemsSettled: map[string]int{}, ItemIDsSettled: []int64{}, UnknownResultKeys: map[string]int{}, MediaConverted: []int64{}}
	s, e := getSettings(db, pid)
	if e != nil {
		return report, e
	}
	rows, e := db.Query(`SELECT r.id,r.item_id,r.revision,r.data,i.data FROM editorial_releases r
 JOIN editorial_items i ON i.project_id=r.project_id AND i.id=r.item_id
 WHERE r.project_id=? ORDER BY r.id`, pid)
	if e != nil {
		return report, e
	}
	type follow struct{ id, revision int64 }
	follows := []follow{}
	byItem := map[int64][]ReleaseData{}
	for rows.Next() {
		var id, itemID, revision int64
		var rawRelease, rawItem string
		var r ReleaseData
		var i ItemData
		if e = rows.Scan(&id, &itemID, &revision, &rawRelease, &rawItem); e == nil {
			if e = json.Unmarshal([]byte(rawRelease), &r); e == nil {
				e = json.Unmarshal([]byte(rawItem), &i)
			}
		}
		if e != nil {
			rows.Close()
			return report, e
		}
		for k := range r.Results {
			if !knownResultKeys[k] {
				report.UnknownResultKeys[k]++
			}
		}
		if !r.Archived && !i.Archived && r.PlannedAt != "" && r.PlannedAt == i.PlannedAt {
			follows = append(follows, follow{id, revision})
			report.ReleasesFollowing = append(report.ReleasesFollowing, id)
		}
		byItem[itemID] = append(byItem[itemID], r)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return report, e
	}
	rows, e = db.Query("SELECT id,data FROM editorial_items WHERE project_id=? AND json_extract(data,'$.archived')=? ORDER BY id", pid, false)
	if e != nil {
		return report, e
	}
	settle := []int64{}
	for rows.Next() {
		var id int64
		var raw string
		var i ItemData
		if e = rows.Scan(&id, &raw); e == nil {
			e = json.Unmarshal([]byte(raw), &i)
		}
		if e != nil {
			rows.Close()
			return report, e
		}
		n, e := convertibleLinks(ctx, i, pid)
		if e != nil {
			rows.Close()
			return report, e
		}
		if n > 0 {
			report.MediaConverted = append(report.MediaConverted, id)
			report.MediaLinks += n
		}
		if target := settleTarget(i, byItem[id], s); target != "" {
			report.ItemsSettled[target]++
			report.ItemIDsSettled = append(report.ItemIDsSettled, id)
			settle = append(settle, id)
		}
	}
	e = rows.Err()
	rows.Close()
	report.MediaNeedsStorage = len(report.MediaConverted) > 0 && !storageBound(ctx)
	if e != nil || !apply {
		return report, e
	}
	for _, f := range follows {
		r, e := saveRelease(db, pid, f.id, 0, f.revision, map[string]any{"planned_at": ""}, true)
		if e != nil {
			return report, fmt.Errorf("release %d: %w", f.id, e)
		}
		a.emitRelease(ctx, pid, "release.updated", r)
	}
	for _, id := range settle {
		if _, _, e := a.settleItem(ctx, pid, id); e != nil {
			return report, fmt.Errorf("item %d: %w", id, e)
		}
	}
	for _, id := range report.MediaConverted {
		if e := a.convertAttachments(ctx, pid, id); e != nil {
			return report, fmt.Errorf("item %d: %w", id, e)
		}
	}
	return report, nil
}
