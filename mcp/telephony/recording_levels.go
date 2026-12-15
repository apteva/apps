package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func balanceWindow(now time.Time) bool {
	hour := now.UTC().Hour()
	return hour >= 1 && hour < 5
}

func (a *App) runRecordingBalance(c context.Context, app *sdk.AppCtx) error {
	now := time.Now()
	if !balanceWindow(now) || app.Config()["recording_balance_history"] != "true" {
		return nil
	}
	return a.balanceOneRecording(c, app, now)
}

func (a *App) balanceIdle(c context.Context) bool {
	if a.recordingWriters.Load() != 0 {
		return false
	}
	var busy bool
	err := a.db().db.QueryRowContext(c, `SELECT EXISTS(SELECT 1 FROM calls INDEXED BY idx_calls_live_lifecycle
 WHERE status NOT IN ('completed','failed','no-answer','busy','canceled'))
 OR EXISTS(SELECT 1 FROM recordings INDEXED BY idx_recordings_importing WHERE storage_status='importing')`).Scan(&busy)
	return err == nil && !busy
}

// A lease doubles as the retry delay. A crashed worker leaves the original
// playable and the next night resumes from the remaining rows.
func (a *App) balanceOneRecording(c context.Context, app *sdk.AppCtx, now time.Time) error {
	if len(playbackCache.slots) > 0 || !a.balanceIdle(c) {
		return nil
	}
	select {
	case playbackCache.slots <- struct{}{}:
	default:
		return nil
	}
	defer func() { <-playbackCache.slots }()
	project := currentProject(app)
	settings, err := a.db().recordingSettings(project)
	if err != nil {
		return err
	}
	lease := now.Add(time.Hour).Unix()
	row, err := scanRecording(app.AppDB().QueryRowContext(c, `UPDATE recordings SET level_retry_at=?
 WHERE id=(SELECT id FROM recordings INDEXED BY idx_recordings_level_queue
 WHERE project_id=? AND deleted_at='' AND storage_status='stored' AND storage_file_id>0
 AND format='wav' AND storage_format='mp3' AND channels=2 AND level_version=0
 AND level_retry_at<=? ORDER BY level_retry_at,id LIMIT 1) RETURNING `+recordingSelectColumns, lease, project, now.Unix()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.WithValue(c, playbackDownloadContextKey{}, settings.MaxFileBytes), 12*time.Minute)
	defer cancel()
	// Stop expensive decode/encode work if traffic returns. Let a Storage
	// commit finish so its returned file ID can always be accounted for.
	work, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-tick.C:
				if !a.balanceIdle(work) {
					stop()
					return
				}
			}
		}
	}()
	defer func() { stop(); <-done }()
	storage := newRecordingStorageClient()
	compressed, _, err := storage.download(work, project, row.StorageFileID, "mp3")
	if err != nil {
		return err
	}
	defer os.Remove(compressed)
	pcm, err := decodeRecordingMP3(work, compressed, 2)
	if err != nil {
		return err
	}
	defer os.Remove(pcm)
	encoded, err := encodeRecordingMP3(work, pcm, 2)
	if err != nil {
		return err
	}
	defer os.Remove(encoded)
	if work.Err() != nil || !a.balanceIdle(ctx) {
		return work.Err()
	}
	stop()
	row.Format = "mp3"
	row.ProviderRecordingID += "-balanced-v1"
	file, err := storage.upload(ctx, project, row, encoded)
	if err != nil {
		return err
	}
	result, err := app.AppDB().Exec(`UPDATE recordings SET balanced_file_id=?,level_version=1,level_retry_at=0
 WHERE project_id=? AND id=? AND deleted_at='' AND storage_status='stored' AND storage_file_id=? AND level_version=0 AND level_retry_at=?`,
		file.ID, project, row.ID, row.StorageFileID, lease)
	if err == nil {
		if n, _ := result.RowsAffected(); n == 1 {
			return nil
		}
		err = errors.New("historical recording changed during balancing")
	}
	if file.ID != row.StorageFileID {
		a.queueOrphanRecordingFile(app, file.ID)
	}
	return err
}
