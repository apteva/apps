package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.18.0 -- what happens past an add-on's allowance. Each account
// add-on carries a rule in settings_json (defaulting to the add-on's
// overage_default):
//
//   pay   -- charge usage past the allowance to the wallet, up to
//            monthly_limit_micros per period when set (0 = no limit);
//   ask   -- refuse until the customer allows it for this period
//            (saas_account_addon_allow sets allowed_until);
//   pause -- refuse.
//
// The rule belongs to the add-on that prices the meter, or else to the
// add-on that supplies the whole allowance. The first request past the
// allowance in a period emits saas.usage.exhausted.

const (
	ruleModePay   = "pay"
	ruleModeAsk   = "ask"
	ruleModePause = "pause"
)

type addonRule struct {
	Mode               string `json:"mode"`
	MonthlyLimitMicros int64  `json:"monthly_limit_micros,omitempty"`
	AllowedUntil       string `json:"allowed_until,omitempty"`
}

func parseAddonRule(raw json.RawMessage) addonRule {
	var r addonRule
	_ = json.Unmarshal(raw, &r)
	if r.Mode == "" {
		r.Mode = ruleModePay
	}
	return r
}

func jsonRawOr(v json.RawMessage, fallback string) json.RawMessage {
	if len(strings.TrimSpace(string(v))) == 0 {
		return json.RawMessage(fallback)
	}
	return v
}

// ruleAddonKey is the add-on whose rule applies past the allowance.
func ruleAddonKey(included *includedUsageItem, meter *resolvedMeter) string {
	if meter != nil && meter.Meter != nil {
		if k := addonKeyOf(meter.Meter.PlanKey); k != "" {
			return k
		}
	}
	if included != nil && included.PlanAmount == 0 && len(included.Addons) > 0 {
		return included.Addons[0]
	}
	return ""
}

// rulePeriod is the period the rule's limit and approval count toward.
func (a *App) rulePeriod(ctx *sdk.AppCtx, pid, accountID string, included *includedUsageItem) (time.Time, time.Time) {
	now := includedNow()
	if included != nil {
		if acct, err := dbAccountGet(ctx.AppDB(), pid, accountID); err == nil && acct != nil {
			if p, ok, err := currentIncludedPeriod(*included, acct, &subscriptionPeriodReader{ctx: ctx, pid: pid}, now); err == nil && ok {
				return p.Start, p.End
			}
		}
	}
	return calendarMonth(now)
}

func dbAddonOverageSpent(db *sql.DB, pid, accountID, addonKey string, periodStart time.Time) (int64, error) {
	var n int64
	err := db.QueryRow(`SELECT COALESCE(SUM(amount),0) FROM saas_overage_usage WHERE project_id=? AND account_id=? AND addon_key=? AND period_start=?`,
		pid, accountID, addonKey, periodStart.Format(time.RFC3339)).Scan(&n)
	return n, err
}

// checkAddonRule returns a denial when the add-on's rule refuses charging
// amount (wallet micros) past the allowance, or nil.
func (a *App) checkAddonRule(ctx *sdk.AppCtx, pid, accountID string, included *includedUsageItem, meter *resolvedMeter, amount int64) map[string]any {
	key := ruleAddonKey(included, meter)
	if key == "" {
		return nil
	}
	row, err := dbAccountAddonGet(ctx.AppDB(), pid, accountID, key)
	if err != nil || row == nil || !row.granting() {
		return nil
	}
	rule := parseAddonRule(row.Settings)
	switch rule.Mode {
	case ruleModePause:
		return withAddon(denyUsage(http.StatusTooManyRequests, "insufficient_quota", "usage past the "+key+" allowance is paused", "addon_paused"), key)
	case ruleModeAsk:
		if rule.AllowedUntil == "" || normalizeTime(rule.AllowedUntil) <= includedNow().UTC().Format(time.RFC3339) {
			return withAddon(denyUsage(http.StatusTooManyRequests, "insufficient_quota", "the "+key+" allowance is used up; allow extra usage to continue", "approval_required"), key)
		}
	}
	if rule.MonthlyLimitMicros > 0 {
		start, _ := a.rulePeriod(ctx, pid, accountID, included)
		spent, err := dbAddonOverageSpent(ctx.AppDB(), pid, accountID, key, start)
		if err == nil && spent+amount > rule.MonthlyLimitMicros {
			return withAddon(denyUsage(http.StatusTooManyRequests, "insufficient_quota", "the "+key+" spending limit for this period is reached", "addon_limit_reached"), key)
		}
	}
	return nil
}

func withAddon(deny map[string]any, key string) map[string]any {
	deny["addon_key"] = key
	return deny
}

// noteUsageExhausted emits saas.usage.exhausted the first time a request
// goes past an allowance in a period.
func (a *App) noteUsageExhausted(ctx *sdk.AppCtx, pid, accountID, sourceApp string, included *includedUsageItem, meter *resolvedMeter) {
	start, end := a.rulePeriod(ctx, pid, accountID, included)
	res, err := ctx.AppDB().Exec(`INSERT OR IGNORE INTO saas_usage_exhausted (project_id, account_id, meter_key, period_start) VALUES (?, ?, ?, ?)`,
		pid, accountID, included.key(), start.Format(time.RFC3339))
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	payload := map[string]any{
		"account_id": accountID, "source_app": sourceApp, "meter": included.Meter, "unit": included.Unit,
		"included": included.Amount, "period_start": start.Format(time.RFC3339), "resets_at": end.Format(time.RFC3339),
		"priced": meter != nil && meter.Unit != nil,
	}
	if key := ruleAddonKey(included, meter); key != "" {
		payload["addon_key"] = key
		if row, err := dbAccountAddonGet(ctx.AppDB(), pid, accountID, key); err == nil && row != nil {
			payload["rule"] = parseAddonRule(row.Settings).Mode
		}
	}
	ctx.EmitWithProject("saas.usage.exhausted", pid, payload)
}

// addonRuleView is the rule block of saas_account_included_usage.
func (a *App) addonRuleView(ctx *sdk.AppCtx, pid, accountID, key string, periodStart time.Time) map[string]any {
	row, err := dbAccountAddonGet(ctx.AppDB(), pid, accountID, key)
	if err != nil || row == nil {
		return nil
	}
	rule := parseAddonRule(row.Settings)
	out := map[string]any{"addon_key": key, "mode": rule.Mode}
	if rule.MonthlyLimitMicros > 0 {
		spent, _ := dbAddonOverageSpent(ctx.AppDB(), pid, accountID, key, periodStart)
		out["monthly_limit_micros"] = rule.MonthlyLimitMicros
		out["spent_micros"] = spent
	}
	if rule.Mode == ruleModeAsk {
		allowed := rule.AllowedUntil != "" && normalizeTime(rule.AllowedUntil) > includedNow().UTC().Format(time.RFC3339)
		out["allowed"] = allowed
		if allowed {
			out["allowed_until"] = rule.AllowedUntil
		}
	}
	return out
}

func (a *App) loadAccountAddonFor(ctx *sdk.AppCtx, args map[string]any) (string, *Account, *AccountAddon, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return "", nil, nil, err
	}
	db := ctx.AppDB()
	acct, err := dbAccountGet(db, pid, strArg(args, "account_id"))
	if err != nil || acct == nil {
		return "", nil, nil, firstErr(err, errors.New("account not found"))
	}
	key := strings.ToLower(strings.TrimSpace(strArg(args, "addon_key")))
	row, err := dbAccountAddonGet(db, pid, acct.ID, key)
	if err != nil {
		return "", nil, nil, err
	}
	if row == nil || row.Status == AddonRemoved {
		return "", nil, nil, errors.New("the account does not have add-on " + key)
	}
	return pid, acct, row, nil
}

// toolAccountAddonSettingsSet sets the rule past the add-on's allowance.
func (a *App) toolAccountAddonSettingsSet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, acct, row, err := a.loadAccountAddonFor(ctx, args)
	if err != nil {
		return nil, err
	}
	rule := parseAddonRule(row.Settings)
	if v, ok := args["mode"]; ok && v != nil {
		mode := strings.ToLower(strings.TrimSpace(strArg(args, "mode")))
		switch mode {
		case ruleModePay, ruleModeAsk, ruleModePause:
		default:
			return nil, errors.New("mode must be pay, ask or pause")
		}
		if mode != rule.Mode {
			rule.AllowedUntil = ""
		}
		rule.Mode = mode
	}
	if v, ok := args["monthly_limit_micros"]; ok && v != nil {
		n := int64Arg(args, "monthly_limit_micros")
		if n < 0 {
			return nil, errors.New("monthly_limit_micros must not be negative")
		}
		rule.MonthlyLimitMicros = n
	}
	if err := a.saveAddonRule(ctx, pid, row, rule); err != nil {
		return nil, err
	}
	return map[string]any{"account_id": acct.ID, "addon_key": row.AddonKey, "rule": rule}, nil
}

// toolAccountAddonAllow lets usage past an ask-mode allowance through until
// the end of the current period (or until).
func (a *App) toolAccountAddonAllow(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, acct, row, err := a.loadAccountAddonFor(ctx, args)
	if err != nil {
		return nil, err
	}
	if !row.granting() {
		return nil, errors.New("add-on " + row.AddonKey + " is " + row.Status)
	}
	rule := parseAddonRule(row.Settings)
	until := strings.TrimSpace(strArg(args, "until"))
	if until != "" {
		t, err := time.Parse(time.RFC3339, until)
		if err != nil {
			return nil, errors.New("until must be an RFC3339 time")
		}
		until = t.UTC().Format(time.RFC3339)
	} else {
		var item *includedUsageItem
		if addon, err := dbAddonGet(ctx.AppDB(), pid, row.AddonKey); err == nil && addon != nil {
			if items := addon.includedItems(); len(items) > 0 {
				item = &items[0]
			}
		}
		_, end := a.rulePeriod(ctx, pid, acct.ID, item)
		until = end.UTC().Format(time.RFC3339)
	}
	if rule.Mode == ruleModePause {
		rule.Mode = ruleModeAsk
	}
	rule.AllowedUntil = until
	if err := a.saveAddonRule(ctx, pid, row, rule); err != nil {
		return nil, err
	}
	return map[string]any{"account_id": acct.ID, "addon_key": row.AddonKey, "rule": rule}, nil
}

func (a *App) saveAddonRule(ctx *sdk.AppCtx, pid string, row *AccountAddon, rule addonRule) error {
	settings := map[string]any{}
	_ = json.Unmarshal(row.Settings, &settings)
	settings["mode"] = rule.Mode
	delete(settings, "monthly_limit_micros")
	delete(settings, "allowed_until")
	if rule.MonthlyLimitMicros > 0 {
		settings["monthly_limit_micros"] = rule.MonthlyLimitMicros
	}
	if rule.AllowedUntil != "" {
		settings["allowed_until"] = rule.AllowedUntil
	}
	raw, _ := json.Marshal(settings)
	_, err := ctx.AppDB().Exec(`UPDATE saas_account_addons SET settings_json=?, updated_at=CURRENT_TIMESTAMP WHERE project_id=? AND id=?`, string(raw), pid, row.ID)
	if err == nil {
		row.Settings = raw
	}
	return err
}
