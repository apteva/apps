package main

// Alert events (v0.3.0): job.failed, job.missed, job.recovered.
//
// job.updated fires on every attempt and is meant for live UI. These events
// are for whoever has to act, so they are self-contained and rate limited.
// State changes share the transaction that records the attempt; events are
// emitted after it commits, best-effort like every other job event.
//
// Manual runs share the alert state of the job they belong to: they hit the
// same target, so a successful run-now ends the failure.

import (
	"context"
	"database/sql"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	// Starts within this margin are normal: dispatcher ticks, a busy pool or a
	// quick redeploy.
	lateStartGrace = 2 * time.Minute
	// Repeat gaps run 1h, 2h, 4h, 8h, 16h and then stay at the maximum. That
	// is just under a day so a daily job still alerts on each failed day.
	firstAlertGap = time.Hour
	maxAlertGap   = 23 * time.Hour
	// Missed alerts start again at the shortest gap after this much quiet.
	missedQuietPeriod = 24 * time.Hour
)

type alertEvent struct {
	topic string
	data  map[string]any
}

func emitAlert(app *sdk.AppCtx, j *Job, ev *alertEvent) {
	if ev != nil {
		app.EmitWithProject(ev.topic, j.ProjectID, ev.data)
	}
}

func alertDue(notices int, last string, now time.Time) bool {
	if notices <= 0 {
		return true
	}
	gap := maxAlertGap
	if notices <= 5 {
		gap = min(firstAlertGap<<(notices-1), maxAlertGap)
	}
	at, err := time.Parse(time.RFC3339Nano, last)
	return err != nil || !now.Before(at.Add(gap))
}

// alertJobID is the row holding alert state: the job itself, or the parent of
// a manual run.
func alertJobID(j *Job) int64 {
	if j.ParentJobID != 0 {
		return j.ParentJobID
	}
	return j.ID
}

func alertPayload(j *Job, status string) map[string]any {
	p := map[string]any{
		"id": alertJobID(j), "name": j.Name, "status": status,
		"owner_app": j.OwnerApp, "owner_instance": j.OwnerInstance,
	}
	if j.ParentJobID != 0 {
		p["manual_run_id"] = j.ID
	}
	return p
}

type failedAttempt struct {
	err        string
	httpStatus int
	attempt    int
	runStatus  string // status of the executed row after this attempt
	nextRun    time.Time
	willRetry  bool
}

func recordFailure(ctx context.Context, tx *sql.Tx, j *Job, f failedAttempt, now time.Time) (*alertEvent, error) {
	stamp := now.Format(time.RFC3339Nano)
	var streak, notices int
	var since, last, status string
	err := tx.QueryRowContext(ctx, `UPDATE jobs SET failure_streak=failure_streak+1,failing_since=COALESCE(failing_since,?) WHERE id=? AND project_id=?
 RETURNING failure_streak,failure_notices,failing_since,COALESCE(failure_notified_at,''),status`, stamp, alertJobID(j), j.ProjectID).Scan(&streak, &notices, &since, &last, &status)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// A job that has given up for good is always reported: nothing will run
	// later to send a delayed reminder.
	gaveUp := j.ParentJobID == 0 && f.runStatus == "failed"
	if !gaveUp && !alertDue(notices, last, now) {
		return nil, nil
	}
	if _, err = tx.ExecContext(ctx, `UPDATE jobs SET failure_notices=failure_notices+1,failure_notified_at=? WHERE id=? AND project_id=?`, stamp, alertJobID(j), j.ProjectID); err != nil {
		return nil, err
	}
	p := alertPayload(j, status)
	p["error"] = f.err
	p["consecutive_failures"] = streak
	p["failing_since"] = since
	p["failed_at"] = stamp
	p["attempt"] = f.attempt
	p["will_retry"] = f.willRetry
	if f.httpStatus != 0 {
		p["http_status"] = f.httpStatus
	}
	if !f.nextRun.IsZero() && f.runStatus == "pending" {
		p["next_run_at"] = f.nextRun.UTC().Format(time.RFC3339)
	}
	return &alertEvent{"job.failed", p}, nil
}

// recordOutcome updates alert state for a finished attempt. An interrupted
// attempt (Jobs shutting down or losing its lease) says nothing about the
// target, so it neither extends nor ends a failure.
func recordOutcome(ctx context.Context, tx *sql.Tx, j *Job, status string, started, finished time.Time, f failedAttempt) ([]*alertEvent, error) {
	switch status {
	case "interrupted":
		return nil, nil
	case "ok":
		recovered, err := recordRecovery(ctx, tx, j, finished)
		if err != nil || f.runStatus == "paused" {
			return []*alertEvent{recovered}, err
		}
		missed, err := recordOverrun(ctx, tx, j, started, finished, f.nextRun)
		return []*alertEvent{recovered, missed}, err
	default:
		failed, err := recordFailure(ctx, tx, j, f, finished)
		return []*alertEvent{failed}, err
	}
}

func recordRecovery(ctx context.Context, tx *sql.Tx, j *Job, now time.Time) (*alertEvent, error) {
	var streak int
	var since, status string
	err := tx.QueryRowContext(ctx, `SELECT failure_streak,COALESCE(failing_since,''),status FROM jobs WHERE id=? AND project_id=? AND failure_streak>0`, alertJobID(j), j.ProjectID).Scan(&streak, &since, &status)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE jobs SET failure_streak=0,failing_since=NULL,failure_notices=0,failure_notified_at=NULL WHERE id=? AND project_id=?`, alertJobID(j), j.ProjectID); err != nil {
		return nil, err
	}
	p := alertPayload(j, status)
	p["consecutive_failures"] = streak
	p["failing_since"] = since
	p["recovered_at"] = now.Format(time.RFC3339Nano)
	return &alertEvent{"job.recovered", p}, nil
}

// recordLateStart runs as an attempt begins. next_run_at is when this attempt
// was due; resume moves it to now, so time spent paused never counts.
func recordLateStart(ctx context.Context, tx *sql.Tx, j *Job, interrupted bool, started time.Time) (*alertEvent, error) {
	due, err := time.Parse(time.RFC3339Nano, j.NextRunAt)
	if err != nil {
		return nil, nil
	}
	// A one-time job may be created with a run_at already in the past.
	if created, err := time.Parse(time.RFC3339Nano, j.CreatedAt); err == nil && created.After(due) {
		due = created
	}
	if started.Sub(due) <= lateStartGrace {
		return nil, nil
	}
	j.startedLate = true
	reason := "late"
	if interrupted {
		reason = "interrupted"
	}
	_, skipped := skippedRuns(j, due, started)
	return recordMissed(ctx, tx, j, reason, due, skipped, started, map[string]any{
		"actual_at": started.Format(time.RFC3339), "late_seconds": int64(started.Sub(due).Seconds()),
	})
}

// recordOverrun runs after a successful attempt and reports occurrences that
// passed while it was still busy. Occurrences lost to a failing run or its
// retries belong to job.failed.
func recordOverrun(ctx context.Context, tx *sql.Tx, j *Job, started, finished, nextRun time.Time) (*alertEvent, error) {
	if j.ParentJobID != 0 {
		return nil, nil
	}
	if j.ScheduleKind == "cron" {
		if first, n := skippedRuns(j, started, finished); n > 0 {
			extra := map[string]any{}
			if !nextRun.IsZero() {
				extra["next_run_at"] = nextRun.UTC().Format(time.RFC3339)
			}
			return recordMissed(ctx, tx, j, "skipped", first, n, finished, extra)
		}
	}
	if j.startedLate {
		return nil, nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE jobs SET missed_streak=0,missed_notices=CASE WHEN missed_notified_at<? THEN 0 ELSE missed_notices END WHERE id=? AND project_id=? AND missed_streak+missed_notices>0`,
		finished.Add(-missedQuietPeriod).Format(time.RFC3339), j.ID, j.ProjectID)
	return nil, err
}

func recordMissed(ctx context.Context, tx *sql.Tx, j *Job, reason string, expected time.Time, skipped int64, now time.Time, extra map[string]any) (*alertEvent, error) {
	var streak, notices int
	var last, status string
	err := tx.QueryRowContext(ctx, `UPDATE jobs SET missed_streak=missed_streak+1 WHERE id=? AND project_id=?
 RETURNING missed_streak,missed_notices,COALESCE(missed_notified_at,''),status`, alertJobID(j), j.ProjectID).Scan(&streak, &notices, &last, &status)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !alertDue(notices, last, now) {
		return nil, nil
	}
	if _, err = tx.ExecContext(ctx, `UPDATE jobs SET missed_notices=missed_notices+1,missed_notified_at=? WHERE id=? AND project_id=?`, now.Format(time.RFC3339), alertJobID(j), j.ProjectID); err != nil {
		return nil, err
	}
	p := alertPayload(j, status)
	p["reason"] = reason
	p["expected_at"] = expected.UTC().Format(time.RFC3339)
	p["skipped_runs"] = skipped
	p["consecutive_missed"] = streak
	for k, v := range extra {
		p[k] = v
	}
	return &alertEvent{"job.missed", p}, nil
}

// skippedRuns returns the first occurrence in (from, to] that will never run,
// and how many there are. Random schedules replay theirs, so none are lost.
func skippedRuns(j *Job, from, to time.Time) (time.Time, int64) {
	switch j.ScheduleKind {
	case "every":
		if j.EverySeconds == nil || *j.EverySeconds <= 0 {
			return time.Time{}, 0
		}
		every := time.Duration(*j.EverySeconds) * time.Second
		return from.Add(every), int64(to.Sub(from) / every)
	case "cron":
		c, err := parseCron(j.CronExpr)
		if err != nil {
			return time.Time{}, 0
		}
		loc, err := time.LoadLocation(j.Timezone)
		if err != nil {
			loc = time.UTC
		}
		var first time.Time
		var n int64
		for t := c.next(from.In(loc)); !t.IsZero() && !t.After(to); t = c.next(t) {
			if n == 0 {
				first = t
			}
			n++
		}
		return first, n
	}
	return time.Time{}, 0
}
