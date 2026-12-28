package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// release.due says a date arrived, whatever state the post is in. release.ready
// is the signal a publisher can act on: the date arrived, the content is
// finished and approved, and nobody has taken the release yet. When approval or
// the last edit comes after the date, the signal comes then instead of never.
const readyTopic = "release.ready"

// readyLateLimit bounds how long after its date a post may still go out by
// itself. Approving something older needs a new date, which is a decision.
const readyLateLimit = 7 * 24 * time.Hour

// readyStart is when this project began sending release.ready. Posts due earlier
// stay quiet, so an upgrade never publishes a backlog.
func readyStart(db *sql.DB, pid string, now time.Time) (time.Time, error) {
	const topic = readyTopic + ".start"
	var raw string
	e := db.QueryRow("SELECT due_at FROM editorial_due_notices WHERE project_id=? AND topic=? AND ref_id=0", pid, topic).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		_, e = claimNotice(db, pid, topic, 0, now)
		return now, e
	}
	if e != nil {
		return now, e
	}
	return time.Parse(time.RFC3339, raw)
}

// rearmReady lets a failed release be announced again once it is set back to
// planned: that is how a retry is asked for.
func rearmReady(db *sql.DB, pid string, before, after Release) error {
	if before.Status != "failed" || after.Status != "planned" {
		return nil
	}
	_, e := db.Exec("DELETE FROM editorial_due_notices WHERE project_id=? AND topic=? AND ref_id=?", pid, readyTopic, after.ID)
	return e
}

// cleared says a post may be published without asking anyone: no review is open
// and the content is finished. A workflow without a "ready" status has no way to
// say finished, so there only an explicit approval counts.
func cleared(s Settings, i ItemData) bool {
	if !has(s.Statuses, "ready") {
		return i.Approval == "approved"
	}
	return !unapproved(i.Approval) && workComplete(s, i.Status)
}

func (a *App) runReadyScanner(runCtx context.Context, ctx *sdk.AppCtx) error {
	pid, db := strings.TrimSpace(ctx.CurrentProject()), ctx.AppDB()
	if pid == "" || db == nil {
		return nil
	}
	now := a.clock()
	start, e := readyStart(db, pid, now)
	if e != nil {
		return e
	}
	settings, e := getSettings(db, pid)
	if e != nil {
		return e
	}
	loc, e := dueLocation(settings)
	if e != nil {
		loc = time.UTC
	}
	offset, e := dueOffset(settings)
	if e != nil {
		offset = 9 * time.Hour
	}
	floor := now.Add(-readyLateLimit)
	if start.After(floor) {
		floor = start
	}
	date := releaseEffSQL("r", "i")
	rows, e := db.Query("SELECT r.id,r.item_id,r.revision,r.data,i.data,"+date+" FROM editorial_releases r"+
		" JOIN editorial_items i ON i.project_id=r.project_id AND i.id=r.item_id"+
		" WHERE r.project_id=? AND json_extract(r.data,'$.status')='planned'"+
		" AND COALESCE(json_extract(r.data,'$.archived'),0)=0 AND COALESCE(json_extract(i.data,'$.archived'),0)=0"+
		" AND substr("+date+",1,10) BETWEEN ? AND ? ORDER BY r.id",
		pid, floor.Add(-24*time.Hour).UTC().Format("2006-01-02"), now.Add(24*time.Hour).UTC().Format("2006-01-02"))
	if e != nil {
		return e
	}
	found := []dueCandidate{}
	for rows.Next() {
		var id, itemID, revision int64
		var rawRelease, rawItem, plannedAt string
		var r ReleaseData
		var i ItemData
		if e = rows.Scan(&id, &itemID, &revision, &rawRelease, &rawItem, &plannedAt); e == nil {
			if e = json.Unmarshal([]byte(rawRelease), &r); e == nil {
				e = json.Unmarshal([]byte(rawItem), &i)
			}
		}
		if e != nil {
			rows.Close()
			return e
		}
		at, ok := dueInstant(plannedAt, loc, offset)
		if !ok || at.After(now) || at.Before(floor) || !cleared(settings, i) {
			continue
		}
		brandID, brandName := brandFields(settings, i.BrandID)
		found = append(found, dueCandidate{topic: readyTopic, ref: id, due: at, payload: map[string]any{
			"id": id, "item_id": itemID, "revision": revision, "brand_id": brandID, "brand": brandName,
			"title": i.Title, "format": i.Format, "channel": r.Channel, "status": r.Status, "approval": i.Approval,
			"owner": i.Owner, "tags": tagList(i.Tags), "tags_text": tagsText(i.Tags),
			"has_media": len(r.Media) > 0 || len(i.Media) > 0 || len(i.Attachments) > 0,
			"due_at":    at.UTC().Format(time.RFC3339), "late": now.Sub(at) > time.Hour,
		}})
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, c := range found {
		if runCtx.Err() != nil {
			return nil
		}
		fresh, e := claimNotice(db, pid, c.topic, c.ref, c.due)
		if e != nil {
			return e
		}
		if fresh {
			ctx.Emit(c.topic, c.payload)
		}
	}
	return nil
}
