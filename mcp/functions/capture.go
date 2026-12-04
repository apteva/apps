package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Payload capture (1.31.0): the outer limit on what invocation history keeps
// of each call. The caller always gets its full result; this only decides
// what is written to the app database.
const (
	// captureFull keeps what store_responses allows (the behaviour before
	// 1.31.0) and is the default.
	captureFull = "full"
	// captureMetadata drops the input event and the response body of every
	// call. Console output and error messages are kept for debugging.
	captureMetadata = "metadata"
	// captureNone keeps status, timing, exit code, trigger and error code
	// only: no event, response, console output, error message, caller
	// identity or downstream error details.
	captureNone = "none"
)

func validateCapture(value any) error {
	mode, _ := value.(string)
	switch mode {
	case captureFull, captureMetadata, captureNone:
		return nil
	default:
		return errors.New("capture must be full, metadata, or none")
	}
}

func captureSchema() map[string]any {
	return map[string]any{
		"type": "string", "enum": []string{captureFull, captureMetadata, captureNone},
		"description": "What invocation history captures of each call's data. full (default): what store_responses allows. metadata: no input event or response body; console output and error messages are kept. none: status, timing, exit code, trigger and error code only (no event, response, console output, error message, caller identity or downstream error details); use it for functions that receive personal data. Changing it does not touch earlier calls; use functions_invocations_purge for those.",
	}
}

// captureOmitted is the reason a field was not stored under a capture mode,
// or "" when the mode keeps it.
func captureOmitted(mode string) string {
	switch mode {
	case captureMetadata:
		return "capture_metadata"
	case captureNone:
		return "capture_none"
	}
	return ""
}

// capturePayloadNote describes what a call's capture mode left out.
func capturePayloadNote(mode string) string {
	switch mode {
	case captureMetadata:
		return "Input and response not captured (capture=metadata)."
	case captureNone:
		return "Payload not captured (capture=none): no input, response, console output, error message or caller identity."
	}
	return ""
}

// purgeInvocationPayloads clears the stored payloads of one function's
// finished calls started before the cutoff: input event, response body,
// console output, error message, resource records and caller identity. The
// rows stay as summaries (status, timing, exit code, trigger), marked
// details_expired, exactly as retention would leave them. Each batch is its
// own short transaction, and secure_delete overwrites the freed content in
// the database file.
func purgeInvocationPayloads(parent context.Context, db *sql.DB, pid string, fnID int64, before time.Time) (int64, bool, error) {
	conn, err := db.Conn(parent)
	if err != nil {
		return 0, false, err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(parent, "PRAGMA secure_delete=ON"); err != nil {
		return 0, false, err
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "PRAGMA secure_delete=OFF") }()
	cutoff := before.UTC().Format(time.RFC3339Nano)
	var total int64
	for {
		n, err := purgeBatch(parent, conn, pid, fnID, cutoff, 500)
		total += n
		if err != nil || n == 0 {
			return total, walCleared(conn), err
		}
	}
}

// walCleared copies the WAL into the database and truncates it, so the old
// page images holding purged payloads leave the WAL too. It waits at most a
// second for readers and reports false when they kept it from finishing (the
// regular checkpoints then overwrite those frames later).
func walCleared(conn *sql.Conn) bool {
	ctx := context.Background()
	var timeout int64
	_ = conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout)
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout=1000"); err != nil {
		return false
	}
	defer func() { _, _ = conn.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout=%d", timeout)) }()
	var busy, frames, done int64
	if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &done); err != nil {
		return false
	}
	return busy == 0
}

func purgeBatch(ctx context.Context, conn *sql.Conn, pid string, fnID int64, cutoff string, limit int) (int64, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id FROM function_invocations WHERE project_id=? AND function_id=? AND status!='running' AND details_expired=0 AND started_at<? ORDER BY id LIMIT ?`, pid, fnID, cutoff, limit)
	if err != nil {
		return 0, err
	}
	ids := []any{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	in := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	for _, table := range []string{"function_invocation_resources", "function_invocation_identities"} {
		if _, err = tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE invocation_id IN (`+in+`)`, ids...); err != nil {
			return 0, err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE function_invocations SET event_json=NULL,response_body=NULL,stderr=NULL,error=NULL,details_expired=1 WHERE id IN (`+in+`)`, ids...); err != nil {
		return 0, err
	}
	return int64(len(ids)), tx.Commit()
}

func (a *App) toolInvocationsPurge(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id, err := resolveFunctionID(ctx, pid, args)
	if err != nil {
		return nil, err
	}
	before := time.Now()
	if raw := strings.TrimSpace(strArg(args, "before")); raw != "" {
		t, ok := parseStoredTime(raw)
		if !ok {
			if d, e := time.Parse("2006-01-02", raw); e == nil {
				t, ok = d, true
			}
		}
		if !ok {
			return nil, errors.New("before must be an RFC 3339 time or a YYYY-MM-DD date")
		}
		before = t
	}
	parent, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	n, cleared, err := purgeInvocationPayloads(parent, ctx.AppDB(), pid, id, before)
	if err != nil {
		return map[string]any{"function_id": id, "purged": n}, err
	}
	ctx.Logger().Info("function invocation payloads purged", "function_id", id, "purged", n, "wal_cleared", cleared)
	// wal_cleared false: readers kept the WAL from being emptied; its old
	// copies are overwritten by later checkpoints.
	return map[string]any{"function_id": id, "purged": n, "wal_cleared": cleared, "before": before.UTC().Format(time.RFC3339)}, nil
}
