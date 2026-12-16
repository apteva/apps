package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

func mediaBindings(ctx *sdk.AppCtx) (int64, int64) {
	if ctx.PlatformAPI() == nil {
		return 0, 0
	}
	identity, err := ctx.PlatformAPI().WhoAmI()
	if err != nil || identity == nil {
		return 0, 0
	}
	return int64Cast(identity.Bindings["media"]), int64Cast(identity.Bindings["storage"])
}

// Dashboard only. Never include a transcript or Media credentials in worker payloads.
func (a *App) handleMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		httpErr(w, 405, "GET only")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	ctx := getAppCtx(r).WithProject(pid)
	mid, sid := mediaBindings(ctx)
	w.Header().Set("Cache-Control", "private, no-store")
	if mid <= 0 || sid <= 0 {
		httpJSON(w, map[string]any{"connected": false})
		return
	}
	id := parseQueryInt(r, "file_id")
	out := map[string]any{"connected": true, "storage_install_id": sid}
	if id == 0 {
		httpJSON(w, out)
		return
	}
	file, err := storageGetFile(ctx, pid, id)
	if err != nil || file.ID != id {
		httpErr(w, 404, "Storage file unavailable")
		return
	}
	out["file"] = file
	fid := strconv.FormatInt(id, 10)
	args := map[string]any{"_project_id": pid, "file_id": fid}
	var row struct {
		Found bool           `json:"found"`
		Media map[string]any `json:"media"`
	}
	if err = ctx.PlatformAPI().CallAppResult("media", "media_get", args, &row); err != nil {
		httpErr(w, 502, "Media unavailable. Retry or open the Storage file.")
		return
	}
	if !row.Found {
		httpJSON(w, out)
		return
	}
	m := row.Media
	if strArg(m, "file_id") != fid || strArg(m, "project_id") != pid {
		httpErr(w, 409, "Media file identity mismatch")
		return
	}
	if file.SHA256 == "" || strArg(m, "source_sha256") == "" {
		out["pending"] = true
		httpJSON(w, out)
		return
	}
	if strArg(m, "source_sha256") != file.SHA256 {
		httpErr(w, 409, "Media is out of date or connected to different Storage.")
		return
	}
	// Return only fields used by the dashboard. Play the original through the
	// authenticated Storage endpoint, never cache a signed source URL.
	view := map[string]any{}
	for _, k := range []string{"duration_ms", "title", "description", "alt_text", "width", "height", "video_codec", "audio_codec", "probe_status", "transcript_status", "has_audio", "is_image", "has_video"} {
		view[k] = m[k]
	}
	for _, raw := range sliceArg(m, "derivations") {
		d, _ := raw.(map[string]any)
		kind := strArg(d, "kind")
		if (kind == "thumbnail" || kind == "waveform") && strArg(d, "status") == "ok" {
			view[kind] = int64Arg(d, "storage_file_id")
		}
	}
	out["media"] = view
	if boolArg(m, "has_audio", false) || strArg(m, "transcript_status") != "" || strings.HasPrefix(file.ContentType, "audio/") || strings.HasPrefix(file.ContentType, "video/") {
		var tr struct {
			Found      bool           `json:"found"`
			Transcript map[string]any `json:"transcript"`
		}
		// The player uses the original file. Never seek using offsets from
		// a derived audio stream whose source mapping is unavailable.
		sourceArgs := map[string]any{"_project_id": pid, "file_id": fid, "timebase": "source"}
		err = ctx.PlatformAPI().CallAppResult("media", "media_get_transcript", sourceArgs, &tr)
		if err != nil {
			tr.Transcript = nil
			tr.Found = false
			err = ctx.PlatformAPI().CallAppResult("media", "media_get_transcript", args, &tr)
		}
		if err != nil {
			out["transcript_error"] = "Transcript unavailable"
		} else if tr.Found {
			t := tr.Transcript
			if strArg(t, "file_id") == fid && strArg(t, "project_id") == pid && (strArg(t, "source_sha256") == "" || strArg(t, "source_sha256") == file.SHA256) {
				view := map[string]any{"status": t["status"], "language": t["language"], "text": t["text"]}
				if basis := strArg(t, "timebase"); basis == "" || basis == "source" {
					var segments []map[string]any
					for _, raw := range sliceArg(t, "segments") {
						if seg, ok := raw.(map[string]any); ok {
							segments = append(segments, map[string]any{"start_ms": seg["start_ms"], "text": seg["text"], "speaker": seg["speaker"]})
						}
					}
					view["segments"] = segments
				}
				out["transcript"] = view
			} else {
				out["transcript_error"] = "Transcript does not match this file"
			}
		}
	}
	httpJSON(w, out)
}

type mediaDelivery struct {
	pid      string
	gid, fid int64
}

func sendMediaDelivery(ctx *sdk.AppCtx, d mediaDelivery) error {
	scoped := ctx.WithProject(d.pid)
	f, err := storageGetFile(scoped, d.pid, d.fid)
	if err != nil {
		return err
	}
	folder := "/submissions/" + strconv.FormatInt(d.gid, 10)
	if f.ID != d.fid || f.Source != "gigs-worker" || !strings.HasSuffix(strings.TrimRight(f.Folder, "/"), folder) {
		return nil
	}
	if !strings.HasPrefix(f.ContentType, "audio/") && !strings.HasPrefix(f.ContentType, "video/") && !strings.HasPrefix(f.ContentType, "image/") {
		return nil
	}
	if f.SHA256 == "" {
		return errors.New("Storage checksum pending")
	}
	// A repeated delivery may already be indexed. Reindexing it again would
	// clear the existing probe and briefly hide its metadata.
	fid := strconv.FormatInt(d.fid, 10)
	args := map[string]any{"_project_id": d.pid, "file_id": fid}
	var existing struct {
		Found bool `json:"found"`
		Media struct {
			FileID    string `json:"file_id"`
			ProjectID string `json:"project_id"`
			SHA256    string `json:"source_sha256"`
			Status    string `json:"probe_status"`
		} `json:"media"`
	}
	if err := scoped.PlatformAPI().CallAppResult("media", "media_get", args, &existing); err != nil {
		return err
	}
	if existing.Found {
		m := existing.Media
		if m.FileID != fid || m.ProjectID != d.pid || (m.SHA256 != "" && m.SHA256 != f.SHA256) {
			return errors.New("Media record does not match the Storage upload")
		}
		if m.SHA256 == f.SHA256 && m.Status == "ok" {
			return nil
		}
	}
	// The standard exact-file API accepts a string ID and returns a count.
	// An in-flight job already owns the file, so a second request is unnecessary.
	var result struct {
		FileID   string `json:"file_id"`
		Queued   int    `json:"queued"`
		InFlight bool   `json:"in_flight"`
	}
	if err := scoped.PlatformAPI().CallAppResult("media", "media_reindex", args, &result); err != nil {
		return err
	}
	if result.FileID != fid || (result.Queued != 1 && !result.InFlight) {
		return errors.New("Media did not acknowledge the delivery")
	}
	return nil
}

// Retry independently of review, including when Storage is still hashing a large video.
func syncMediaDeliveries(c context.Context, ctx *sdk.AppCtx) error {
	mid, sid := mediaBindings(ctx)
	if mid <= 0 || sid <= 0 {
		return nil
	}
	rows, err := ctx.AppDB().QueryContext(c, `SELECT d.project_id,d.gig_id,d.file_id FROM gig_media_deliveries d JOIN gigs g ON g.id=d.gig_id AND g.project_id=d.project_id
 WHERE g.status='reviewed' AND g.accepted_submission_id=d.submission_id AND d.media_install_id=? AND d.storage_install_id=?
 AND d.next_attempt<=CURRENT_TIMESTAMP AND (?='' OR d.project_id=?) ORDER BY d.next_attempt LIMIT 20`, mid, sid, ctx.CurrentProject(), ctx.CurrentProject())
	if err != nil {
		return err
	}
	defer rows.Close()
	var items []mediaDelivery
	for rows.Next() {
		d := mediaDelivery{}
		if err := rows.Scan(&d.pid, &d.gid, &d.fid); err != nil {
			return err
		}
		items = append(items, d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range items {
		if c.Err() != nil {
			return c.Err()
		}
		if err := sendMediaDelivery(ctx, d); err != nil {
			ctx.Logger().Warn("Media delivery pending", "file_id", d.fid, "err", err.Error())
			_, err = ctx.AppDB().Exec(`UPDATE gig_media_deliveries SET attempts=attempts+1,next_attempt=datetime('now','+'||min(60,1<<min(attempts,6))||' minutes') WHERE gig_id=? AND file_id=?`, d.gid, d.fid)
			if err != nil {
				return err
			}
		} else if _, err := ctx.AppDB().Exec(`DELETE FROM gig_media_deliveries WHERE gig_id=? AND file_id=?`, d.gid, d.fid); err != nil {
			return err
		}
	}
	return nil
}
