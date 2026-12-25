package main

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	cleanupBatch        = 200
	cleanupRetryDelay   = 5 * time.Minute
	pruneInterval       = time.Hour
	pruneBatch          = 1000
	defaultRecordDays   = 90
	terminalExecutionIn = `status IN ('succeeded','failed','cancelled')`
)

// retainExecutionLogs drops captured output after execution_retention_hours,
// then removes the runs' control folders from containers that are running. A
// stopped or unreachable container only delays its own folders.
func retainExecutionLogs(ctx context.Context, app *sdk.AppCtx, a *App) error {
	db, project := app.AppDB(), app.CurrentProject()
	hours := max(configInt(app, "execution_retention_hours", 24), 1)
	before := time.Now().UTC().Add(-time.Duration(hours) * time.Hour).Format(time.RFC3339)
	if _, err := db.ExecContext(ctx, `UPDATE containers_executions SET output='', updated_at=?
		WHERE project_id=? AND `+terminalExecutionIn+` AND finished_at < ? AND output != ''`, nowUTC(), project, before); err != nil {
		return err
	}
	// Folders went away with their container.
	if _, err := db.ExecContext(ctx, `UPDATE containers_executions SET runtime_container_id='', runtime_container_name='', updated_at=?
		WHERE project_id=? AND `+terminalExecutionIn+` AND finished_at < ? AND runtime_container_name != ''
		AND NOT EXISTS (SELECT 1 FROM containers_workloads w WHERE w.id=workload_id AND w.status!='destroyed')`, nowUTC(), project, before); err != nil {
		return err
	}
	rows, err := listCleanupExecutions(db, project, before, a.polls.cleanupWaiting())
	if err != nil {
		return err
	}
	byWorkload := map[string][]*Execution{}
	var order []string
	for _, e := range rows {
		if byWorkload[e.WorkloadID] == nil {
			order = append(order, e.WorkloadID)
		}
		byWorkload[e.WorkloadID] = append(byWorkload[e.WorkloadID], e)
	}
	for _, id := range order {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		done, err := a.removeExecutionFolders(ctx, app, byWorkload[id])
		for _, e := range done {
			if err := expireExecutionOutput(db, e.ID); err != nil {
				return err
			}
		}
		if err != nil {
			a.polls.delayCleanup(id)
			app.Logger().Warn("execution cleanup delayed", "workload_id", id, "retry_in", cleanupRetryDelay.String(), "error", err)
		}
	}
	return nil
}

func (t *pollTracker) cleanupWaiting() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var ids []string
	for id, until := range t.cleanup {
		if time.Now().Before(until) {
			ids = append(ids, id)
		} else {
			delete(t.cleanup, id)
		}
	}
	return ids
}

func (t *pollTracker) delayCleanup(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cleanup == nil {
		t.cleanup = map[string]time.Time{}
	}
	t.cleanup[id] = time.Now().Add(cleanupRetryDelay)
}

func listCleanupExecutions(db *sql.DB, project, before string, waiting []string) ([]*Execution, error) {
	query := `SELECT ` + executionColumns + ` FROM containers_executions
		WHERE project_id=? AND ` + terminalExecutionIn + ` AND finished_at < ? AND runtime_container_name != ''
		AND EXISTS (SELECT 1 FROM containers_workloads w WHERE w.id=workload_id AND w.status='running')`
	args := []any{project, before}
	if len(waiting) > 0 {
		query += ` AND workload_id NOT IN (?` + strings.Repeat(",?", len(waiting)-1) + `)`
		for _, id := range waiting {
			args = append(args, id)
		}
	}
	rows, err := db.Query(query+` ORDER BY finished_at LIMIT ?`, append(args, cleanupBatch)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Execution
	for rows.Next() {
		e, err := scanExecution(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// executionBatchRemover deletes several control folders in one call. All
// executions share a container and user.
type executionBatchRemover interface {
	RemoveExecutionFolders(ctx context.Context, container, user string, ids []string) error
}

func removeFoldersArgs(container, user string, ids []string) []string {
	argv := []string{"rm", "-rf"}
	for _, id := range ids {
		argv = append(argv, executionControlDir(id))
	}
	return execAs(user, container, argv...)
}

func (d LocalDocker) RemoveExecutionFolders(ctx context.Context, container, user string, ids []string) error {
	_, err := docker(ctx, removeFoldersArgs(container, user, ids)...)
	return err
}

func (d *RemoteDocker) RemoveExecutionFolders(ctx context.Context, container, user string, ids []string) error {
	_, err := d.remoteDocker(ctx, 30, removeFoldersArgs(container, user, ids)...)
	return err
}

// removeExecutionFolders cleans one workload's finished runs and returns those
// that are clean.
func (a *App) removeExecutionFolders(ctx context.Context, app *sdk.AppCtx, runs []*Execution) ([]*Execution, error) {
	backend, err := a.executionBackendFor(app, runs[0])
	if err != nil {
		return nil, err
	}
	var done []*Execution
	var errs []error
	remove := func(list []*Execution, fn func(context.Context) error) {
		c, cancel := context.WithTimeout(ctx, executionCallTimeout(backend, 15*time.Second))
		defer cancel()
		if err := fn(c); err != nil && !isDockerMissingResourceError(err, "container") {
			errs = append(errs, err)
			return
		}
		done = append(done, list...)
	}
	batch, batched := backend.(executionBatchRemover)
	type group struct{ container, user string }
	groups := map[group][]*Execution{}
	for _, e := range runs {
		if !batched || legacyExecutionContainer(e) || persistentShellRuntime(e.RuntimeContainerID) {
			remove([]*Execution{e}, func(c context.Context) error { return backend.RemoveExecution(c, e) })
			continue
		}
		g := group{e.RuntimeContainerName, e.User}
		groups[g] = append(groups[g], e)
	}
	for g, list := range groups {
		ids := make([]string, len(list))
		for i, e := range list {
			ids[i] = e.ID
		}
		remove(list, func(c context.Context) error { return batch.RemoveExecutionFolders(c, g.container, g.user, ids) })
	}
	return done, errors.Join(errs...)
}

// pruneRecords deletes history older than record_retention_days: finished
// runs, events, and destroyed workloads that keep no volume.
func (a *App) pruneRecords(ctx context.Context, app *sdk.AppCtx) error {
	a.polls.mu.Lock()
	if a.polls.lastPrune.IsZero() {
		// Wait after a start, so record_retention_days can be raised first.
		a.polls.lastPrune = time.Now()
	}
	due := time.Since(a.polls.lastPrune) >= pruneInterval
	if due {
		a.polls.lastPrune = time.Now()
	}
	a.polls.mu.Unlock()
	if !due {
		return nil
	}
	days := max(configInt(app, "record_retention_days", defaultRecordDays), 1)
	cut := time.Now().UTC().AddDate(0, 0, -days).Format(time.RFC3339)
	for _, q := range []string{
		`DELETE FROM containers_executions WHERE id IN (SELECT id FROM containers_executions
			WHERE ` + terminalExecutionIn + ` AND output='' AND runtime_container_name='' AND datetime(finished_at) < datetime(?) LIMIT ?)`,
		`DELETE FROM containers_events WHERE id IN (SELECT id FROM containers_events WHERE datetime(created_at) < datetime(?) LIMIT ?)`,
		`DELETE FROM containers_workloads WHERE id IN (SELECT w.id FROM containers_workloads w
			WHERE w.status='destroyed' AND datetime(w.updated_at) < datetime(?)
			AND NOT EXISTS (SELECT 1 FROM containers_volumes v WHERE v.workload_id=w.id)
			AND NOT EXISTS (SELECT 1 FROM containers_executions e WHERE e.workload_id=w.id)
			AND NOT EXISTS (SELECT 1 FROM containers_runtime_cleanup c WHERE c.workload_id=w.id) LIMIT ?)`,
	} {
		if _, err := app.AppDB().ExecContext(ctx, q, cut, pruneBatch); err != nil {
			return err
		}
	}
	return nil
}
