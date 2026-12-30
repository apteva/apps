package main

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.22.0 -- what happens when a metered account's credit runs out.
//
// An episode opens when the account cannot pay for one more unit. The plan's
// credit_exhausted actions run at once. When the plan sets
// credit_grace_minutes, its credit_grace_ended actions run that long after,
// unless the customer has topped up by then: the balance is read again right
// before, and an unreadable balance postpones them. credit_restored actions
// run when an episode ends with a top-up.

const (
	eventCreditExhausted = "credit_exhausted"
	eventCreditGraceEnd  = "credit_grace_ended"
	eventCreditRestored  = "credit_restored"

	creditGraceKey        = "credit_grace_minutes"
	maxCreditGraceMinutes = 525600
	creditActionClaim     = 15 * time.Minute
)

func validateCreditGrace(metadata map[string]any) error {
	raw, ok := metadata[creditGraceKey]
	if !ok || raw == nil {
		return nil
	}
	f, isNum := raw.(float64)
	n := int64Arg(metadata, creditGraceKey)
	if (isNum && f != math.Trunc(f)) || n < 1 || n > maxCreditGraceMinutes {
		return fmt.Errorf("metadata.%s must be a whole number of minutes from 1 to %d", creditGraceKey, maxCreditGraceMinutes)
	}
	return nil
}

func planCreditGrace(plan *Plan) time.Duration {
	if plan == nil {
		return 0
	}
	return time.Duration(int64Arg(mapFromAny(plan.Metadata), creditGraceKey)) * time.Minute
}

// validateCreditAction refuses delayed actions on a plan without a delay:
// they would never run.
func validateCreditAction(db *sql.DB, pid string, args map[string]any) error {
	if strArg(args, "addon_key") != "" || normalizeFulfillmentEvent(strArg(args, "event")) != eventCreditGraceEnd {
		return nil
	}
	plan, err := dbPlanGet(db, pid, strArg(args, "plan_key"))
	if err != nil {
		return err
	}
	if plan != nil && planCreditGrace(plan) <= 0 {
		return fmt.Errorf("%s actions need plan metadata %s", eventCreditGraceEnd, creditGraceKey)
	}
	return nil
}

type creditEpisode struct {
	ID              string
	ProjectID       string
	AccountID       string
	SourceApp       string
	Meter           string
	Status          string
	StartedAt       string
	ExhaustedDoneAt string
	GraceStatus     string
	GraceDueAt      string
	GraceClaimedAt  string
	RestoredAt      string
	RestoredDoneAt  string
	Attempts        int64
	NextAttemptAt   string
	LastError       string
}

const creditEpisodeColumns = `id, project_id, account_id, meter_source_app, meter, status, started_at, exhausted_done_at, grace_status, grace_due_at,
	grace_claimed_at, restored_at, restored_done_at, attempts, next_attempt_at, last_error`

func creditEpisodeWhere(db *sql.DB, where string, args ...any) (*creditEpisode, error) {
	var e creditEpisode
	err := db.QueryRow(`SELECT `+creditEpisodeColumns+` FROM saas_credit_episodes WHERE `+where, args...).
		Scan(&e.ID, &e.ProjectID, &e.AccountID, &e.SourceApp, &e.Meter, &e.Status, &e.StartedAt, &e.ExhaustedDoneAt, &e.GraceStatus, &e.GraceDueAt,
			&e.GraceClaimedAt, &e.RestoredAt, &e.RestoredDoneAt, &e.Attempts, &e.NextAttemptAt, &e.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func dbOpenCreditEpisode(db *sql.DB, pid, accountID string) (*creditEpisode, error) {
	return creditEpisodeWhere(db, `project_id=? AND account_id=? AND status='open'`, pid, accountID)
}

func (e *creditEpisode) payload() map[string]any {
	return map[string]any{
		"account_id": e.AccountID, "episode_id": e.ID, "meter_source_app": e.SourceApp, "meter": e.Meter,
		"exhausted_at": e.StartedAt, "grace_ends_at": e.GraceDueAt, "restored_at": e.RestoredAt,
	}
}

// openCreditEpisode returns the new episode's id, or "" when one is open.
func (a *App) openCreditEpisode(ctx *sdk.AppCtx, pid string, acct *Account, sourceApp, meter string) (string, error) {
	db := ctx.AppDB()
	plan, err := dbPlanGet(db, pid, acct.PlanKey)
	if err != nil {
		return "", err
	}
	now := includedNow()
	id, graceStatus, due := newID("crd"), "none", ""
	if grace := planCreditGrace(plan); grace > 0 {
		graceStatus, due = "waiting", meteredTime(now.Add(grace))
	}
	res, err := db.Exec(`INSERT OR IGNORE INTO saas_credit_episodes (id, project_id, account_id, meter_source_app, meter, started_at, grace_status, grace_due_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, pid, acct.ID, sourceApp, meter, meteredTime(now), graceStatus, due)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", nil
	}
	e, err := creditEpisodeWhere(db, `id=?`, id)
	if err != nil {
		return "", err
	}
	_ = recordEvent(db, pid, acct.ID, "credit.exhausted", "saas", e.payload())
	ctx.EmitWithProject("saas.credit.exhausted", pid, e.payload())
	return id, nil
}

// restoreCredit ends an open episode and cancels its delayed actions. It
// reports whether this call ended it.
func (a *App) restoreCredit(ctx *sdk.AppCtx, e *creditEpisode) (bool, error) {
	db := ctx.AppDB()
	now := meteredTime(includedNow())
	res, err := db.Exec(`UPDATE saas_credit_episodes SET status='restored', restored_at=?, attempts=0, next_attempt_at='', last_error='',
		grace_status=CASE WHEN grace_status='waiting' THEN 'cancelled' ELSE grace_status END WHERE id=? AND status='open'`, now, e.ID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	e.RestoredAt = now
	_ = recordEvent(db, e.ProjectID, e.AccountID, "credit.restored", "saas", e.payload())
	ctx.EmitWithProject("saas.credit.restored", e.ProjectID, e.payload())
	return true, nil
}

func (a *App) creditToppedUp(ctx *sdk.AppCtx, pid, accountID string) {
	e, err := dbOpenCreditEpisode(ctx.AppDB(), pid, accountID)
	if err == nil && e != nil {
		err = a.advanceCreditEpisode(ctx, e.ID)
	}
	if err != nil {
		ctx.Logger().Warn("credit check after a top-up failed; it is retried", "account_id", accountID, "err", err)
	}
}

// runCreditEpisodes is the credit-grace worker: due delayed actions, retries
// and top-ups.
func (a *App) runCreditEpisodes(ctx *sdk.AppCtx) error {
	rows, err := ctx.AppDB().Query(`SELECT id FROM saas_credit_episodes WHERE (?='' OR project_id=?)
		AND ((status='open' AND (exhausted_done_at='' OR grace_status IN ('waiting','running'))) OR (status='restored' AND restored_done_at=''))
		ORDER BY started_at, id`, projectID(ctx, nil), projectID(ctx, nil))
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var first error
	for _, id := range ids {
		first = firstErr(first, a.advanceCreditEpisode(ctx, id))
	}
	return first
}

// episodeCredit is the credit the account has for the meter that ran out.
// live is false when the plan no longer charges that meter.
func (a *App) episodeCredit(ctx *sdk.AppCtx, e *creditEpisode, acct *Account) (credit int64, live bool, err error) {
	err = ctx.AppDB().QueryRow(`SELECT EXISTS (SELECT 1 FROM saas_usage_sources WHERE project_id=? AND plan_key=? AND metered=1 AND count_only=0 AND meter_source_app=? AND meter=?)`,
		e.ProjectID, acct.PlanKey, e.SourceApp, e.Meter).Scan(&live)
	if err != nil || !live {
		return 0, live, err
	}
	snap, err := a.accountSnapshotFor(ctx, e.ProjectID, e.AccountID)
	if err != nil || snap == nil {
		return 0, true, firstErr(err, errors.New("account not found"))
	}
	var meter *resolvedMeter
	if snap.Wallet {
		if meter, err = a.resolveAccountMeter(ctx, e.ProjectID, snap, e.SourceApp, e.Meter); err != nil {
			return 0, true, err
		}
	}
	if err := meteredPriceError(meter); err != nil {
		return 0, true, err
	}
	// want 0: an add-on rule does not matter for whether there is credit.
	capacity, err := a.meteredCapacityFor(ctx, e.ProjectID, snap, e.SourceApp, e.Meter, meter, 0)
	return capacity.credit(), true, err
}

// advanceCreditEpisode does whatever an episode is due for. Every action runs
// once per episode (the episode id is its transition), so a repeat is safe.
func (a *App) advanceCreditEpisode(ctx *sdk.AppCtx, id string) error {
	db := ctx.AppDB()
	e, err := creditEpisodeWhere(db, `id=?`, id)
	if err != nil || e == nil {
		return err
	}
	acct, err := dbAccountGet(db, e.ProjectID, e.AccountID)
	if err != nil || acct == nil {
		return err
	}
	now := meteredTime(includedNow())
	if e.Status == "restored" {
		return a.finishRestoredEpisode(ctx, e, acct, now)
	}
	if e.Status != "open" {
		return nil
	}
	credit, live, creditErr := a.episodeCredit(ctx, e, acct)
	if creditErr == nil && !live {
		_, err := db.Exec(`UPDATE saas_credit_episodes SET status='closed', grace_status=CASE WHEN grace_status='waiting' THEN 'cancelled' ELSE grace_status END WHERE id=? AND status='open'`, e.ID)
		return err
	}
	if creditErr == nil && credit > 0 {
		if ok, err := a.restoreCredit(ctx, e); err != nil || !ok {
			return err
		}
		return a.finishRestoredEpisode(ctx, e, acct, now)
	}
	if e.NextAttemptAt > now {
		return nil
	}
	// A failing credit_exhausted action is retried and never holds back the
	// delayed ones.
	var exhaustedErr error
	if e.ExhaustedDoneAt == "" {
		if err := a.runCreditActions(ctx, e, acct, eventCreditExhausted); err != nil {
			exhaustedErr = a.creditActionsFailed(ctx, e, err)
		} else if _, err := db.Exec(`UPDATE saas_credit_episodes SET exhausted_done_at=?, attempts=0, next_attempt_at='', last_error='' WHERE id=?`, now, e.ID); err != nil {
			return err
		}
	}
	if (e.GraceStatus != "waiting" && e.GraceStatus != "running") || e.GraceDueAt > now {
		return exhaustedErr
	}
	// Never run the delayed actions on a balance that could not be read.
	if creditErr != nil {
		return fmt.Errorf("delayed credit actions of %s postponed: %w", e.AccountID, creditErr)
	}
	res, err := db.Exec(`UPDATE saas_credit_episodes SET grace_status='running', grace_claimed_at=? WHERE id=? AND status='open'
		AND (grace_status='waiting' OR (grace_status='running' AND grace_claimed_at<=?))`, now, e.ID, meteredTime(includedNow().Add(-creditActionClaim)))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if err := a.runCreditActions(ctx, e, acct, eventCreditGraceEnd); err != nil {
		if _, dbErr := db.Exec(`UPDATE saas_credit_episodes SET grace_status=CASE WHEN status='open' THEN 'waiting' ELSE 'cancelled' END WHERE id=? AND grace_status='running'`, e.ID); dbErr != nil {
			return dbErr
		}
		return a.creditActionsFailed(ctx, e, err)
	}
	if _, err := db.Exec(`UPDATE saas_credit_episodes SET grace_status='done' WHERE id=?`, e.ID); err != nil {
		return err
	}
	_ = recordEvent(db, e.ProjectID, e.AccountID, "credit.grace_ended", "saas", e.payload())
	ctx.EmitWithProject("saas.credit.grace_ended", e.ProjectID, e.payload())
	return exhaustedErr
}

func (a *App) finishRestoredEpisode(ctx *sdk.AppCtx, e *creditEpisode, acct *Account, now string) error {
	if e.RestoredDoneAt != "" || e.NextAttemptAt > now {
		return nil
	}
	newer, err := dbOpenCreditEpisode(ctx.AppDB(), e.ProjectID, e.AccountID)
	if err != nil {
		return err
	}
	// Nothing to undo when the credit_exhausted actions never ran, and nothing
	// to resume when the credit ran out again or the account is gone.
	if e.ExhaustedDoneAt != "" && newer == nil && acct.Status != StatusCancelled {
		if err := a.runCreditActions(ctx, e, acct, eventCreditRestored); err != nil {
			return a.creditActionsFailed(ctx, e, err)
		}
	}
	_, err = ctx.AppDB().Exec(`UPDATE saas_credit_episodes SET restored_done_at=?, last_error='' WHERE id=?`, now, e.ID)
	return err
}

func (a *App) runCreditActions(ctx *sdk.AppCtx, e *creditEpisode, acct *Account, event string) error {
	_, err := a.runFulfillmentActions(ctx, e.ProjectID, acct, acct.PlanKey, acct.PlanKey, event, map[string]any{"credit": e.payload()}, e.ID)
	return err
}

// creditActionsFailed schedules a retry: after 1 minute, doubling to 1 hour.
func (a *App) creditActionsFailed(ctx *sdk.AppCtx, e *creditEpisode, cause error) error {
	if errors.Is(cause, errFulfillmentInProgress) {
		return nil // another worker is running them; look again next minute
	}
	wait := min(time.Minute<<min(e.Attempts, 6), time.Hour)
	if _, err := ctx.AppDB().Exec(`UPDATE saas_credit_episodes SET attempts=attempts+1, next_attempt_at=?, last_error=? WHERE id=?`,
		meteredTime(includedNow().Add(wait)), cause.Error(), e.ID); err != nil {
		return err
	}
	return cause
}
