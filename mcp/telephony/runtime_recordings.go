package main

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func (a *App) recordingRoot() (string, error) {
	var file string
	if err := a.db().db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&file); err != nil {
		return "", err
	}
	if file == "" {
		return "", errors.New("persistent recording root unavailable")
	}
	return filepath.Join(filepath.Dir(file), "recordings"), nil
}
func (a *App) resolveRecordingPath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	root, err := a.recordingRoot()
	if err != nil {
		return "", err
	}
	return relativeRecordingPath(root, path)
}
func relativeRecordingPath(root, path string) (string, error) {
	clean := filepath.ToSlash(filepath.Clean(path))
	parts := strings.Split(clean, "/")
	if len(parts) != 2 || parts[0] != "recordings" || parts[1] == "." || parts[1] == ".." {
		return "", errors.New("invalid relative recording path")
	}
	return filepath.Join(root, parts[1]), nil
}

// Verify every retained original before activating migrated state. Never copy,
// delete, or silently substitute an unverified file while rewriting references.
type recordingPathChange struct{ id, path string } // empty path removes only a proven empty failed file reference

func (a *App) managedRecordingPathChanges() ([]recordingPathChange, error) {
	if a.runtime == nil {
		return nil, nil
	}
	var count int
	if err := a.db().db.QueryRow(`SELECT COUNT(*) FROM local_recording_files f JOIN recordings r ON r.id=f.recording_id WHERE r.deleted_at='' AND r.provider_deleted_at=''`).Scan(&count); err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, nil
	}
	root, err := a.recordingRoot()
	if err != nil {
		return nil, err
	}
	rows, err := a.db().db.Query(`SELECT f.recording_id,f.path,COALESCE(NULLIF(r.source_size_bytes,0),r.size_bytes),r.provider_status,r.duration_ms,r.size_bytes,r.source_size_bytes,r.storage_file_id,r.storage_status FROM local_recording_files f JOIN recordings r ON r.id=f.recording_id WHERE r.deleted_at='' AND r.provider_deleted_at=''`)
	if err != nil {
		return nil, err
	}
	var changes []recordingPathChange
	for rows.Next() {
		var id, path, status string
		var size, duration, storedSize, sourceSize, storageID int64
		var storageStatus string
		if err = rows.Scan(&id, &path, &size, &status, &duration, &storedSize, &sourceSize, &storageID, &storageStatus); err != nil {
			rows.Close()
			return nil, err
		}
		if filepath.IsAbs(path) && (filepath.Base(filepath.Dir(path)) != "recordings" || !strings.HasPrefix(filepath.Base(path), "call-") || filepath.Ext(path) != ".wav") {
			rows.Close()
			return nil, errors.New("unmapped local recording blocks managed activation")
		}
		candidate := filepath.Join(root, filepath.Base(path))
		if !filepath.IsAbs(path) {
			candidate, err = relativeRecordingPath(root, path)
			if err != nil {
				rows.Close()
				return nil, err
			}
		}
		info, e := os.Lstat(candidate)
		// A failed recorder deletes its partial file. Header-only (44 bytes)
		// evidence with zero duration contains no recoverable audio. Validate
		// paths first; standby only plans this repair, ownership applies it.
		if os.IsNotExist(e) && status == "failed" && storageStatus == "failed" && duration == 0 && storedSize >= 0 && storedSize <= 44 && sourceSize >= 0 && sourceSize <= 44 && storageID == 0 && a.recordingWriters.Load() == 0 {
			changes = append(changes, recordingPathChange{id, ""})
			continue
		}
		if e != nil || !info.Mode().IsRegular() || status == "completed" && size > 0 && info.Size() != size {
			rows.Close()
			return nil, errors.New("local recording missing or unverified after state transfer")
		}
		if filepath.IsAbs(path) {
			changes = append(changes, recordingPathChange{id, filepath.Join("recordings", filepath.Base(path))})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	return changes, nil
}

func (a *App) relocateRecordingPaths() error {
	changes, err := a.managedRecordingPathChanges()
	if err != nil || len(changes) == 0 {
		return err
	}
	tx, err := a.db().db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range changes {
		if c.path == "" {
			// Preserve the recording row, failure reason, and call history.
			result, deleteErr := tx.Exec(`DELETE FROM local_recording_files WHERE recording_id=? AND EXISTS (SELECT 1 FROM recordings r WHERE r.id=recording_id AND r.provider_status='failed' AND r.storage_status='failed' AND r.duration_ms=0 AND r.size_bytes BETWEEN 0 AND 44 AND r.source_size_bytes BETWEEN 0 AND 44 AND r.storage_file_id=0)`, c.id)
			if deleteErr != nil {
				return deleteErr
			}
			n, countErr := result.RowsAffected()
			if countErr != nil || n != 1 {
				return errors.New("recording changed during startup reconciliation")
			}
			continue
		}
		if _, err = tx.Exec(`UPDATE local_recording_files SET path=? WHERE recording_id=?`, c.path, c.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const (
	interruptedRecordingLimit  = 1000 // far above any number of simultaneous calls
	interruptedRecordingReason = "recording interrupted by an app restart"
)

type interruptedRecording struct {
	id, project, call, path string
	channels                int
	size                    int64  // audio bytes; 0 leaves the recording failed
	reason                  string // empty when the file was finished and only its row was not
}

// recoverInterruptedRecordings finishes the recordings a previous process left
// in progress. The audio is on disk; only the file header and the row are
// missing. It runs once at start-up, before any call, and writes 44 bytes per
// file. Deleted, expired, missing and unusable recordings stay failed.
func (a *App) recoverInterruptedRecordings(ctx *sdk.AppCtx) error {
	if a.recordingWriters.Load() > 0 {
		return nil // a recorder of this process owns its row
	}
	now := time.Now().UTC().Format(time.RFC3339)
	rows, err := ctx.AppDB().Query(`SELECT r.id,r.project_id,r.call_id,f.path FROM recordings r JOIN local_recording_files f ON f.recording_id=r.id
 WHERE r.provider='telephony' AND r.provider_status='in-progress' AND r.deleted_at='' AND r.provider_deleted_at=''
 AND (r.retention_expires_at='' OR r.retention_expires_at>?) ORDER BY r.created_at DESC LIMIT ?`, now, interruptedRecordingLimit)
	if err != nil {
		return err
	}
	var found []interruptedRecording
	for rows.Next() {
		var r interruptedRecording
		if err = rows.Scan(&r.id, &r.project, &r.call, &r.path); err != nil {
			break
		}
		found = append(found, r)
	}
	err = errors.Join(err, rows.Err(), rows.Close())
	if err != nil {
		return err
	}
	for i := range found {
		r := &found[i]
		path, err := a.resolveRecordingPath(r.path)
		if err == nil {
			err = r.repair(path)
		}
		if err != nil {
			r.size = 0
			ctx.Logger().Warn("interrupted recording not recovered", "recording", r.id, "call", r.call, "err", err)
		}
	}
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range found {
		if r.size == 0 {
			continue
		}
		if _, err = tx.Exec(`UPDATE recordings SET provider_status='completed',storage_status='pending',duration_ms=?,size_bytes=?,source_size_bytes=?,channels=?,last_error='',incomplete_reason=?,completed_at=?,next_attempt_at=?
 WHERE id=? AND provider_status='in-progress' AND deleted_at=''`, r.size*1000/int64(24000*2*r.channels), r.size+44, r.size+44, r.channels, r.reason, now, now, r.id); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`UPDATE recordings SET provider_status='failed',storage_status=CASE WHEN deleted_at='' THEN 'failed' ELSE storage_status END,last_error='local recording interrupted by app restart' WHERE provider='telephony' AND provider_status='in-progress'`); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for _, r := range found {
		if r.size > 0 {
			a.saveCallNotification(r.project, r.call, "recording.ready", map[string]any{"id": r.id, "call_id": r.call, "provider": localRecordingProvider, "provider_status": "completed", "incomplete_reason": r.reason})
		}
	}
	return nil
}

func (r *interruptedRecording) repair(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	size := (info.Size() - 44) &^ 3 // whole two-channel samples
	if !info.Mode().IsRegular() || size <= 0 {
		return errors.New("no recorded audio")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	header := make([]byte, 44)
	_, err = io.ReadFull(f, header)
	f.Close()
	if err != nil {
		return err
	}
	r.channels, r.reason = 2, interruptedRecordingReason
	switch string(header[:4]) {
	case "\x00\x00\x00\x00": // the recorder writes the header last
		if err = finishLocalWAV(path, size, false); err == nil {
			r.size = size
		}
		return err
	case "RIFF":
		channels := int(binary.LittleEndian.Uint16(header[22:]))
		if data := int64(binary.LittleEndian.Uint32(header[40:])); data+44 == info.Size() && (channels == 1 || channels == 2) {
			r.size, r.channels, r.reason = data, channels, ""
			return nil
		}
	}
	return errors.New("unexpected recording file contents")
}
