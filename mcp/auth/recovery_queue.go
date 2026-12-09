package main

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	maxRecoveryAttempts = 5
	recoveryRetryDelay  = 5 * time.Minute
)

// The same SQL statement handles known and unknown mailboxes. Delivery occurs
// outside the public request, avoiding a synchronous mail-provider timing leak.
//
// A pending job for the same user, client and kind absorbs the request, so a
// burst of requests sends one email. A job that used up its attempts is reset
// instead: without this it would swallow every new request until maintenance
// removed it seven days later.
func enqueueRecovery(ctx *sdk.AppCtx, pid string, org *Organization, c *Client, email, kind, continueURL string) error {
	now := time.Now().Unix()
	_, err := ctx.AppDB().Exec(`INSERT INTO auth_recovery_jobs(project_id,organization_id,user_id,client_id,kind,continue_url,next_attempt,created_at)
 SELECT project_id,organization_id,id,?,?,?,?,? FROM users WHERE project_id=? AND organization_id=? AND email=? AND status='active' AND (?<>'verify_email' OR email_verified_at IS NULL)
 ON CONFLICT(project_id,organization_id,user_id,client_id,kind) DO UPDATE SET attempts=0,next_attempt=excluded.next_attempt,continue_url=excluded.continue_url,created_at=excluded.created_at
 WHERE auth_recovery_jobs.attempts>=?`, c.ClientID, kind, continueURL, now, now, pid, org.ID, email, kind, maxRecoveryAttempts)
	return err
}
func (a *App) deliverRecoveryJobs(runCtx context.Context, ctx *sdk.AppCtx) error {
	for i := 0; i < 20; i++ {
		if err := runCtx.Err(); err != nil {
			return err
		}
		var id, oid, uid int64
		var pid, cid, kind, continuation string
		// Atomic lease supports multiple workers without holding a DB lock during mail.
		err := ctx.AppDB().QueryRow(`UPDATE auth_recovery_jobs SET attempts=attempts+1,next_attempt=? WHERE id=(SELECT id FROM auth_recovery_jobs WHERE next_attempt<=? AND attempts<? ORDER BY id LIMIT 1) RETURNING id,project_id,organization_id,user_id,client_id,kind,continue_url`, time.Now().Add(recoveryRetryDelay).Unix(), time.Now().Unix(), maxRecoveryAttempts).Scan(&id, &pid, &oid, &uid, &cid, &kind, &continuation)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		org, orgErr := dbGetOrgByID(ctx.AppDB(), pid, oid)
		user, userErr := dbGetUserByID(ctx.AppDB(), pid, oid, uid)
		client, clientErr := dbGetClientByClientID(ctx.AppDB(), pid, cid)
		valid := orgErr == nil && userErr == nil && clientErr == nil && org.Status == "active" && user.Status == "active" && client.DisabledAt == "" && (client.OrganizationID == 0 || client.OrganizationID == oid)
		if valid {
			err = issueRecoveryToken(ctx, pid, org, uid, user.Email, kind, recoveryLinkOptions{ClientID: cid, ContinueURL: continuation})
		}
		if !valid || err == nil {
			if _, err = ctx.AppDB().Exec(`DELETE FROM auth_recovery_jobs WHERE id=?`, id); err != nil {
				return err
			}
		} else {
			ctx.Logger().Warn("recovery delivery queued for retry", "job_id", id)
		}
	}
	return nil
}

// recoveryRunner delivers queued recovery mail as soon as a public request
// queues it, instead of waiting for the one-minute worker. It is one
// long-lived goroutine woken through a one-slot channel: any number of
// requests while a run is in progress collapse into one more run. Jobs are
// claimed atomically, so this run and the scheduled worker can overlap.
type recoveryRunner struct {
	mu     sync.Mutex
	wakeCh chan struct{}
	cancel context.CancelFunc
	done   chan struct{}
	wakes  atomic.Int64
}

func (r *recoveryRunner) start(ctx *sdk.AppCtx, deliver func(context.Context, *sdk.AppCtx) error) {
	r.stop()
	runCtx, cancel := context.WithCancel(context.Background())
	wake, done := make(chan struct{}, 1), make(chan struct{})
	r.mu.Lock()
	r.wakeCh, r.cancel, r.done = wake, cancel, done
	r.mu.Unlock()
	go func() {
		defer close(done)
		for {
			select {
			case <-runCtx.Done():
				return
			case <-wake:
				if err := deliver(runCtx, ctx); err != nil && runCtx.Err() == nil {
					ctx.Logger().Warn("immediate recovery delivery failed; the scheduled worker will retry", "err", err)
				}
			}
		}
	}()
}

// wake requests a delivery run without blocking. It is a no-op before mount.
func (r *recoveryRunner) wake() {
	r.wakes.Add(1)
	r.mu.Lock()
	wake := r.wakeCh
	r.mu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

// stop cancels the runner and waits briefly for an in-flight run; a claimed
// job that is interrupted is retried by the worker after its retry delay.
func (r *recoveryRunner) stop() {
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.wakeCh, r.cancel, r.done = nil, nil, nil
	r.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
}
