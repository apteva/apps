package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	maxHistoryRetentionDays = 3650
	historyCleanupBatch     = 200
)

// cleanupHistory applies the optional history_retention_days setting. It is
// off by default: history is kept until an operator chooses a limit. Finished
// runs older than the limit go with their datasets, crawl pages and stored
// files. Queued and running runs, actor versions, materialized crawl datasets
// and once_key reservations always stay.
func (a *App) cleanupHistory(workerCtx context.Context, ctx *sdk.AppCtx) error {
	days := boundedInt(configInt(ctx, "history_retention_days"), 0, 0, maxHistoryRetentionDays)
	if days <= 0 {
		return nil
	}
	cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	rows, err := ctx.AppDB().Query(`SELECT id,project_id FROM actors_runs WHERE created_at<? AND status NOT IN ('queued','running') AND completed_at IS NOT NULL AND completed_at<? ORDER BY created_at LIMIT ?`, cutoff, cutoff, historyCleanupBatch)
	if err != nil {
		return err
	}
	type oldRun struct {
		id      int64
		project string
	}
	var runs []oldRun
	for rows.Next() {
		var r oldRun
		if err := rows.Scan(&r.id, &r.project); err != nil {
			rows.Close()
			return err
		}
		runs = append(runs, r)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	failed := 0
	var firstErr error
	for _, r := range runs {
		if err := workerCtx.Err(); err != nil {
			return err
		}
		if err := deleteRunHistory(workerCtx, ctx, r.project, r.id); err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if firstErr != nil {
		return fmt.Errorf("history cleanup kept %d of %d old runs: %w", failed, len(runs), firstErr)
	}
	return nil
}

// deleteRunHistory removes the stored files first. If Storage cannot confirm
// one, the run keeps its record and the next pass tries again, so a file is
// never left without anything pointing to it.
func deleteRunHistory(callCtx context.Context, ctx *sdk.AppCtx, project string, runID int64) error {
	rows, err := ctx.AppDB().Query(`SELECT id,COALESCE(storage_id,0) FROM actors_artifacts WHERE run_id=? AND project_id=?`, runID, project)
	if err != nil {
		return err
	}
	files := map[int64]int64{}
	for rows.Next() {
		var id, storageID int64
		if err := rows.Scan(&id, &storageID); err != nil {
			rows.Close()
			return err
		}
		files[id] = storageID
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id, storageID := range files {
		if storageID > 0 {
			var out map[string]any
			err := sdk.CallAppResultContext(callCtx, ctx.PlatformAPI(), "storage", "files_delete", withProjectID(ctx.WithProject(project), map[string]any{"id": storageID}), &out)
			if err != nil && !strings.Contains(strings.ToLower(err.Error()), "not found") {
				return fmt.Errorf("delete stored file %d of run %d: %w", storageID, runID, err)
			}
		}
		if _, err := ctx.AppDB().Exec(`DELETE FROM actors_artifacts WHERE id=?`, id); err != nil {
			return err
		}
	}
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, statement := range []string{
		`DELETE FROM actors_dataset_items WHERE run_id=? AND project_id=?`,
		`DELETE FROM actors_crawl_records WHERE run_id=? AND project_id=?`,
		`DELETE FROM actors_crawl_queue WHERE run_id=? AND project_id=?`,
		`UPDATE actors_crawl_materialized SET last_run_id=NULL WHERE last_run_id=? AND project_id=?`,
		`DELETE FROM actors_runs WHERE id=? AND project_id=? AND status NOT IN ('queued','running')`,
	} {
		if _, err := tx.Exec(statement, runID, project); err != nil {
			return err
		}
	}
	return tx.Commit()
}
