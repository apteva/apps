package main

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"modernc.org/sqlite"
)

const timingIndexMigration = "014_timing_indexes"

// Performance reports read only timing columns. execution_ms, queue_ms and the
// other timings were added by ALTER TABLE (005), so in each row they sit after
// the event, response, stderr and error payloads. Without a covering index,
// SQLite walks every large row's overflow pages just to reach them. These two
// indexes replace ix_inv_fn and ix_inv_proj with the same leading keys plus the
// timing columns, so the index count, and the write cost, stay the same.
//
// This runs after migrateExecutionIdentity because it needs the 005 columns,
// which is also why it is not an SDK SQL migration: on a new database the SQL
// files run before OnMount adds them.
//
// Building the indexes reads every invocation row while holding the write
// lock. On a large history, upgrade in a maintenance window (see
// HISTORY_PERFORMANCE.md).
var timingIndexStatements = []string{
	`CREATE INDEX IF NOT EXISTS ix_inv_fn_timing ON function_invocations(function_id, project_id, started_at, status, finished_at, duration_ms, execution_ms, queue_ms)`,
	`CREATE INDEX IF NOT EXISTS ix_inv_proj_timing ON function_invocations(project_id, started_at, function_id, status, finished_at, duration_ms, execution_ms, queue_ms)`,
	`DROP INDEX IF EXISTS ix_inv_fn`,
	`DROP INDEX IF EXISTS ix_inv_proj`,
}

func migrateTimingIndexes(ctx context.Context, db *sql.DB, progress func(int, int)) error {
	for {
		err := migrateTimingIndexesOnce(ctx, db, progress)
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code()&255 != 5 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func migrateTimingIndexesOnce(ctx context.Context, db *sql.DB, progress func(int, int)) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Take the write reservation before reading the receipt, so a concurrent
	// startup waits and then sees the finished migration.
	if _, err = tx.ExecContext(ctx, "UPDATE _migrations SET filename=filename WHERE 0"); err != nil {
		return err
	}
	var seen string
	err = tx.QueryRowContext(ctx, "SELECT filename FROM _migrations WHERE filename=?", timingIndexMigration).Scan(&seen)
	if err == nil {
		return nil
	}
	if err != sql.ErrNoRows {
		return err
	}
	total := len(timingIndexStatements)
	for i, stmt := range timingIndexStatements {
		if progress != nil {
			progress(i, total)
		}
		if _, err = tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO _migrations(filename) VALUES(?)", timingIndexMigration); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if progress != nil {
		progress(total, total)
	}
	return nil
}
