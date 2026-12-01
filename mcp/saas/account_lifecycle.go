package main

// SaaS v0.15.0 -- cancellation grace, reactivation and failed-account
// recovery. All plan-level policy; nothing here knows about any add-on.
//
// Plan metadata:
//
//	cancel_grace_days: N   keep the account's API keys for N days after
//	                       cancel (default 0: revoke at cancel). Services
//	                       read saas_access_check's cancel_grace_until to
//	                       allow what they choose (e.g. read-only) meanwhile.
//	reactivation: never | within_grace | always
//	                       whether a cancelled account can become active
//	                       again (default never).
//
// When the grace ends (at cancel when it is 0) the cancel-grace worker
// revokes the keys and runs the plan's account_grace_ended actions, e.g. to
// retire an add-on's data.

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	cancelGraceKey       = "cancel_grace"
	eventAccountGraceEnd = "account_grace_ended"

	reactivationNever       = "never"
	reactivationWithinGrace = "within_grace"
	reactivationAlways      = "always"

	cancelGraceSweepLimit = 100
	maxCancelGraceDays    = 3650
)

// lifecycleNow is the clock for grace periods; tests replace it.
var lifecycleNow = func() time.Time { return time.Now().UTC() }

func planCancelGraceDays(plan *Plan) int64 {
	if plan == nil {
		return 0
	}
	return int64Arg(mapFromAny(plan.Metadata), "cancel_grace_days")
}

func planReactivation(plan *Plan) string {
	if plan == nil {
		return reactivationNever
	}
	return firstNonEmpty(strings.TrimSpace(strArg(mapFromAny(plan.Metadata), "reactivation")), reactivationNever)
}

// validateLifecyclePolicy runs on plan upsert.
func validateLifecyclePolicy(metadata map[string]any) error {
	if v, ok := metadata["cancel_grace_days"]; ok && v != nil {
		f, isNum := v.(float64)
		days := int64Arg(metadata, "cancel_grace_days")
		if (isNum && f != float64(int64(f))) || days < 0 || days > maxCancelGraceDays {
			return fmt.Errorf("metadata.cancel_grace_days must be a whole number of days from 0 to %d", maxCancelGraceDays)
		}
	}
	switch r := strings.TrimSpace(strArg(metadata, "reactivation")); r {
	case "", reactivationNever, reactivationAlways:
	case reactivationWithinGrace:
		if int64Arg(metadata, "cancel_grace_days") <= 0 {
			return errors.New("metadata.reactivation within_grace needs cancel_grace_days")
		}
	default:
		return errors.New("metadata.reactivation must be never, within_grace or always")
	}
	return nil
}

// cancelGrace is the account's cancel_grace metadata.
type cancelGrace struct {
	Until   time.Time
	EndedAt string
}

func accountCancelGrace(acct *Account) (cancelGrace, bool) {
	m := mapFromAny(mapFromAny(acct.Metadata)[cancelGraceKey])
	if m == nil {
		return cancelGrace{}, false
	}
	until, err := time.Parse(time.RFC3339, strArg(m, "until"))
	if err != nil {
		return cancelGrace{}, false
	}
	return cancelGrace{Until: until, EndedAt: strArg(m, "ended_at")}, true
}

func (g cancelGrace) active(now time.Time) bool { return g.EndedAt == "" && now.Before(g.Until) }

// startCancelGrace runs when an account becomes cancelled: it records when
// the grace ends and revokes keys now when the plan has no grace.
func (a *App) startCancelGrace(ctx *sdk.AppCtx, pid string, acct *Account) {
	plan, _ := dbPlanGet(ctx.AppDB(), pid, acct.PlanKey)
	days := planCancelGraceDays(plan)
	now := lifecycleNow()
	until := now.AddDate(0, 0, int(days))
	if days <= 0 {
		a.revokeAllAccountKeys(ctx, pid, acct.ID)
	}
	grace := map[string]any{"started_at": now.Format(time.RFC3339), "until": until.Format(time.RFC3339), "days": days}
	_, _ = ctx.AppDB().Exec(`UPDATE saas_accounts SET metadata_json=json_set(COALESCE(metadata_json,'{}'), '$.`+cancelGraceKey+`', json(?)) WHERE project_id=? AND id=?`,
		jsonOrEmpty(grace, "{}"), pid, acct.ID)
	if days > 0 {
		_ = recordEvent(ctx.AppDB(), pid, acct.ID, "cancel_grace.started", "saas", grace)
	}
}

// clearCancelGrace runs when a cancelled account is reactivated.
func clearCancelGrace(db *sql.DB, pid, accountID string) {
	_, _ = db.Exec(`UPDATE saas_accounts SET metadata_json=json_remove(metadata_json, '$.`+cancelGraceKey+`') WHERE project_id=? AND id=?`, pid, accountID)
}

// reactivationError says why a cancelled account may not become active
// again, or nil when the plan allows it. Plans that need payment come back
// through a new subscription (saas_subscription_sync), not a manual resume.
func (a *App) reactivationError(ctx *sdk.AppCtx, pid string, acct *Account, event string) error {
	plan, err := dbPlanGet(ctx.AppDB(), pid, acct.PlanKey)
	if err != nil {
		return err
	}
	policy := planReactivation(plan)
	if policy == reactivationNever {
		return errors.New("cancelled account requires explicit reactivation policy (plan metadata reactivation: within_grace or always)")
	}
	if policy == reactivationWithinGrace {
		if g, ok := accountCancelGrace(acct); !ok || !g.active(lifecycleNow()) {
			return errors.New("the cancellation grace period has ended; the account cannot be reactivated")
		}
	}
	if plan != nil && (plan.BillingMode == "paid" || plan.SubscriptionRequired) && !strings.HasPrefix(event, "subscription.") {
		return errors.New("a paid plan is reactivated by a new subscription (saas_subscription_sync), not saas_account_resume")
	}
	return nil
}

// runCancelGrace is the cancel-grace worker: for cancelled accounts whose
// grace has ended it revokes the keys and runs account_grace_ended actions,
// most overdue first, until none are left.
func (a *App) runCancelGrace(ctx *sdk.AppCtx) error {
	seen := map[string]bool{}
	for batch := 0; batch < 50; batch++ {
		accounts, err := dbAccountsGraceEnded(ctx.AppDB(), projectID(ctx, nil), lifecycleNow(), cancelGraceSweepLimit)
		if err != nil {
			return err
		}
		progress := false
		for _, acct := range accounts {
			key := acct.ProjectID + "\x00" + acct.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			progress = true
			_ = a.endCancelGrace(ctx, acct.ProjectID, acct)
		}
		if len(accounts) < cancelGraceSweepLimit || !progress {
			return nil
		}
	}
	return nil
}

func (a *App) endCancelGrace(ctx *sdk.AppCtx, pid string, acct *Account) error {
	g, ok := accountCancelGrace(acct)
	if !ok || g.EndedAt != "" || acct.Status != StatusCancelled {
		return nil
	}
	a.revokeAllAccountKeys(ctx, pid, acct.ID)
	transition, err := dbLifecycleTransitionReserve(ctx.AppDB(), pid, acct.ID, eventAccountGraceEnd, acct.Status, acct.Status, "grace_ended:"+g.Until.Format(time.RFC3339))
	if err != nil {
		return err
	}
	if transition.Status != "completed" {
		if _, err := a.runFulfillment(ctx, pid, acct, eventAccountGraceEnd, transition.ID); err != nil {
			_ = recordEvent(ctx.AppDB(), pid, acct.ID, "cancel_grace.end_failed", "saas", map[string]any{"error": err.Error(), "transition_id": transition.ID})
			// Look again in an hour rather than on every sweep.
			_, _ = ctx.AppDB().Exec(`UPDATE saas_accounts SET metadata_json=json_set(metadata_json, '$.`+cancelGraceKey+`.retry_at', ?) WHERE project_id=? AND id=?`,
				lifecycleNow().Add(time.Hour).Format(time.RFC3339), pid, acct.ID)
			return err
		}
		if err := dbLifecycleTransitionComplete(ctx.AppDB(), pid, transition, StatusCancelled); err != nil {
			return err
		}
	}
	now := lifecycleNow().Format(time.RFC3339)
	if _, err := ctx.AppDB().Exec(`UPDATE saas_accounts SET metadata_json=json_set(metadata_json, '$.`+cancelGraceKey+`.ended_at', ?) WHERE project_id=? AND id=?`, now, pid, acct.ID); err != nil {
		return err
	}
	_ = recordEvent(ctx.AppDB(), pid, acct.ID, "cancel_grace.ended", "saas", map[string]any{"transition_id": transition.ID})
	ctx.Emit("saas.account.grace_ended", map[string]any{"account_id": acct.ID, "plan_key": acct.PlanKey})
	return nil
}

func dbAccountsGraceEnded(db *sql.DB, pid string, now time.Time, limit int) ([]*Account, error) {
	g := `json_extract(metadata_json, '$.` + cancelGraceKey
	query := accountSelect() + ` WHERE status=? AND ` + g + `.until') IS NOT NULL AND ` + g + `.until') <= ?
		AND ` + g + `.ended_at') IS NULL AND COALESCE(` + g + `.retry_at'), '') <= ?`
	nowS := now.Format(time.RFC3339)
	args := []any{StatusCancelled, nowS, nowS}
	if pid != "" {
		query += ` AND project_id=?`
		args = append(args, pid)
	}
	query += ` ORDER BY ` + g + `.until'), id LIMIT ?`
	args = append(args, limit)
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Account
	for rows.Next() {
		acct, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, acct)
	}
	return out, rows.Err()
}

// recoverFailedAccount finishes the transition a failed account was in once
// its fulfillment has succeeded: provisioning resumes (its finished steps are
// skipped) and any other transition completes to its target status.
func (a *App) recoverFailedAccount(ctx *sdk.AppCtx, pid string, acct *Account, event string) (bool, error) {
	if acct.Status != StatusFailed {
		return false, nil
	}
	transition, err := dbLatestLifecycleTransition(ctx.AppDB(), pid, acct.ID, event)
	if err != nil || transition == nil || transition.Status == "completed" {
		return false, err
	}
	if transition.SourceKey == "provisioning:activation" {
		customer, err := dbCustomerGet(ctx.AppDB(), pid, acct.CustomerID)
		if err != nil {
			return false, err
		}
		plan, err := dbPlanGet(ctx.AppDB(), pid, acct.PlanKey)
		if err != nil || plan == nil {
			return false, firstErr(err, errors.New("plan not found"))
		}
		acct, err = dbAccountSetStatus(ctx.AppDB(), pid, acct.ID, StatusProvisioning, "")
		if err != nil {
			return false, err
		}
		if _, err := a.resumeProvisioning(ctx, pid, acct, customer, plan); err != nil {
			_, _ = dbAccountSetStatus(ctx.AppDB(), pid, acct.ID, StatusFailed, err.Error())
			return false, err
		}
		_ = recordEvent(ctx.AppDB(), pid, acct.ID, "account.recovered", "saas", map[string]any{"transition_id": transition.ID, "status": StatusActive})
		ctx.Emit("saas.account.active", map[string]any{"account_id": acct.ID, "customer_id": acct.CustomerID, "plan_key": acct.PlanKey})
		return true, nil
	}
	if err := dbLifecycleTransitionComplete(ctx.AppDB(), pid, transition, transition.ToStatus); err != nil {
		return false, err
	}
	a.afterAccountStatus(ctx, pid, acct, transition.FromStatus, transition.ToStatus)
	_ = recordEvent(ctx.AppDB(), pid, acct.ID, "account.recovered", "saas", map[string]any{"transition_id": transition.ID, "status": transition.ToStatus})
	return true, nil
}

// afterAccountStatus applies the side effects of an account reaching a
// status.
func (a *App) afterAccountStatus(ctx *sdk.AppCtx, pid string, acct *Account, from, status string) {
	pricing.invalidateAccount(pid, acct.ID)
	if status == StatusActive {
		if from == StatusCancelled {
			clearCancelGrace(ctx.AppDB(), pid, acct.ID)
		}
		a.ensureIncludedUsageSoft(ctx, pid, acct.ID)
	}
	if status == StatusCancelled {
		a.startCancelGrace(ctx, pid, acct)
	}
}
