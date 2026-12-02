package main

// SaaS v0.16.0 -- usage charged past the included allowance on any plan
// with a wallet (planHasWallet), not only prepaid plans.

import (
	"database/sql"
	"errors"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// walletEnsured remembers accounts whose wallet exists, so the request path
// ensures it once per process.
var walletEnsured sync.Map

// ensureAccountWallet creates the account's wallet (and signup credit) when
// the plan has one; for accounts activated before their plan had a wallet.
func (a *App) ensureAccountWallet(ctx *sdk.AppCtx, pid, accountID string) error {
	key := pid + "\x00" + accountID
	if _, ok := walletEnsured.Load(key); ok {
		return nil
	}
	acct, err := dbAccountGet(ctx.AppDB(), pid, accountID)
	if err != nil || acct == nil {
		return firstErr(err, errors.New("account not found"))
	}
	plan, err := dbPlanGet(ctx.AppDB(), pid, acct.PlanKey)
	if err != nil || !planHasWallet(plan) {
		return err
	}
	customer, _ := dbCustomerGet(ctx.AppDB(), pid, acct.CustomerID)
	if _, err := a.ensurePrepaidWallet(ctx, pid, acct, customer, plan); err != nil {
		return err
	}
	walletEnsured.Store(key, true)
	return nil
}

// overagePeriod is the period an overage counts toward: the allowance's
// current period when the meter has one, otherwise the UTC month.
func (a *App) overagePeriod(ctx *sdk.AppCtx, pid, accountID string, item *includedUsageItem, now time.Time) time.Time {
	if item != nil {
		if acct, err := dbAccountGet(ctx.AppDB(), pid, accountID); err == nil && acct != nil {
			if period, ok, err := currentIncludedPeriod(*item, acct, &subscriptionPeriodReader{ctx: ctx, pid: pid}, now); err == nil && ok {
				return period.Start
			}
		}
	}
	start, _ := calendarMonth(now)
	return start
}

// recordOverage counts units charged past the allowance; a retried settle
// (same reference) counts once.
func recordOverage(db *sql.DB, pid, reference, accountID, meterKey, addonKey string, periodStart time.Time, quantity, amount int64) error {
	if quantity <= 0 {
		return nil
	}
	_, err := db.Exec(`INSERT OR IGNORE INTO saas_overage_usage (project_id, reference, account_id, meter_key, period_start, quantity, amount, addon_key)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, pid, reference, accountID, meterKey, periodStart.Format(time.RFC3339), quantity, amount, addonKey)
	return err
}

func dbOverageQuantity(db *sql.DB, pid, accountID, meterKey string, periodStart time.Time) (int64, error) {
	var n int64
	err := db.QueryRow(`SELECT COALESCE(SUM(quantity),0) FROM saas_overage_usage WHERE project_id=? AND account_id=? AND meter_key=? AND period_start=?`,
		pid, accountID, meterKey, periodStart.Format(time.RFC3339)).Scan(&n)
	return n, err
}

// overagePrice describes a meter's unit price: the Catalog price as set
// (unit_amount_cents per unit_size units) and price_micros, the price of
// one unit in wallet micro-units, rounded up like charges are.
func overagePrice(m *resolvedMeter) map[string]any {
	if m == nil || m.Unit == nil || m.Unit.UnitSize <= 0 {
		return nil
	}
	num := m.Unit.UnitAmountCents * microUnitsPerCent
	return map[string]any{
		"price_micros":      (num + m.Unit.UnitSize - 1) / m.Unit.UnitSize,
		"unit_amount_cents": m.Unit.UnitAmountCents,
		"unit_size":         m.Unit.UnitSize,
		"exact":             num%m.Unit.UnitSize == 0,
	}
}
