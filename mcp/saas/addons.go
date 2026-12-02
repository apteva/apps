package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.17.0 -- add-ons bought one by one on top of a plan.
//
// An add-on (saas_addons) can sell any mix of a monthly fee (a recurring
// Catalog price, per unit of quantity), an included allowance, a price per
// unit past it, features it turns on and limits it raises. Its meters and
// actions are stored like a plan's, under the owner key addon:<key>.
//
// An account's add-ons (saas_account_addons) are paid by card (an item on
// the account's subscription, prorated like a plan change) or from the
// Credits wallet (the rest of the period now, the full fee each renewal), or
// are free. While active or cancelling an add-on grants: its allowance is
// merged into the plan's per meter, its meter prices win over the plan's,
// its features are granted and its limits are added to the plan's (x
// quantity). Cancelling keeps it until the period end, then the plan's
// cancel_grace_days of grace (nothing granted, resources kept, buying again
// brings it back), then addon_grace_ended actions and removal.

const (
	AddonProvisioning    = "provisioning"
	AddonAwaitingPayment = "awaiting_payment"
	AddonActive          = "active"
	AddonFailed          = "failed"
	AddonCancelling      = "cancelling"
	AddonGrace           = "grace"
	AddonRemoved         = "removed"

	addonPaymentCard   = "card"
	addonPaymentWallet = "wallet"
	addonPaymentFree   = "free"

	addonOwnerPrefix = "addon:"
	// Wallet amounts are micro-units of the currency; Catalog prices are cents.
	microsPerCent = 10_000
	// addonHoldSeconds keeps the first fee's hold while actions run.
	addonHoldSeconds = 3600
	addonSweepLimit  = 100
)

var addonKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// addonNow is the clock for add-on periods; tests replace it.
var addonNow = func() time.Time { return time.Now().UTC() }

func addonOwnerKey(key string) string {
	return addonOwnerPrefix + strings.ToLower(strings.TrimSpace(key))
}

// addonKeyOf returns the add-on key of a meter/action owner key, or "".
func addonKeyOf(ownerKey string) string {
	if strings.HasPrefix(ownerKey, addonOwnerPrefix) {
		return strings.TrimPrefix(ownerKey, addonOwnerPrefix)
	}
	return ""
}

func validAddonEvent(event string) bool {
	switch event {
	case "addon_activated", "addon_cancelled", "addon_grace_ended", "addon_quantity_changed":
		return true
	}
	return false
}

// actionOwnerKey resolves plan_key, or addon_key to addon:<key>.
func actionOwnerKey(db *sql.DB, pid string, args map[string]any) (string, error) {
	if k := strings.TrimSpace(strArg(args, "addon_key")); k != "" {
		addon, err := dbAddonGet(db, pid, k)
		if err != nil || addon == nil {
			return "", firstErr(err, errors.New("add-on not found"))
		}
		return addonOwnerKey(addon.Key), nil
	}
	planKey, err := normalizeKey(strArg(args, "plan_key"))
	if err != nil {
		return "", err
	}
	if err := requirePlanExists(db, pid, planKey); err != nil {
		return "", err
	}
	return planKey, nil
}

// ─── Definitions ─────────────────────────────────────────────────────

type addonFeature struct {
	FeatureKey string `json:"feature_key"`
	GrantType  string `json:"grant_type,omitempty"`
}

type Addon struct {
	ProjectID      string           `json:"project_id"`
	Key            string           `json:"key"`
	Name           string           `json:"name"`
	Description    string           `json:"description"`
	Category       string           `json:"category"`
	CatalogPriceID *int64           `json:"catalog_price_id,omitempty"`
	CreditsUnit    string           `json:"credits_unit"`
	QuantityMin    int64            `json:"quantity_min"`
	QuantityMax    int64            `json:"quantity_max"`
	IncludedUsage  json.RawMessage  `json:"included_usage"`
	Features       []addonFeature   `json:"features"`
	Limits         map[string]int64 `json:"limits"`
	Plans          []string         `json:"plans"`
	OverageDefault json.RawMessage  `json:"overage_default"`
	Metadata       json.RawMessage  `json:"metadata"`
	Status         string           `json:"status"`
	CreatedAt      string           `json:"created_at"`
	UpdatedAt      string           `json:"updated_at"`
}

func (d *Addon) includedItems() []includedUsageItem {
	var raw []any
	_ = json.Unmarshal(d.IncludedUsage, &raw)
	return includedUsageFromMetadata(map[string]any{"included_usage": raw})
}

func (d *Addon) quantityJSON() map[string]any {
	return map[string]any{"min": d.QuantityMin, "max": d.QuantityMax}
}

const addonColumns = `project_id, key, name, description, category, catalog_price_id, credits_unit, quantity_min, quantity_max,
	included_usage_json, features_json, limits_json, plans_json, overage_default_json, metadata_json, status, created_at, updated_at`

func scanAddon(r interface{ Scan(...any) error }) (*Addon, error) {
	var d Addon
	var price sql.NullInt64
	var included, features, limits, plans, overage, meta string
	if err := r.Scan(&d.ProjectID, &d.Key, &d.Name, &d.Description, &d.Category, &price, &d.CreditsUnit, &d.QuantityMin, &d.QuantityMax,
		&included, &features, &limits, &plans, &overage, &meta, &d.Status, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return nil, err
	}
	d.CatalogPriceID = nullInt(price)
	d.IncludedUsage = json.RawMessage(firstNonEmpty(included, "[]"))
	_ = json.Unmarshal([]byte(features), &d.Features)
	_ = json.Unmarshal([]byte(limits), &d.Limits)
	_ = json.Unmarshal([]byte(plans), &d.Plans)
	if d.Features == nil {
		d.Features = []addonFeature{}
	}
	if d.Limits == nil {
		d.Limits = map[string]int64{}
	}
	if d.Plans == nil {
		d.Plans = []string{}
	}
	d.OverageDefault = json.RawMessage(firstNonEmpty(overage, "{}"))
	d.Metadata = json.RawMessage(firstNonEmpty(meta, "{}"))
	return &d, nil
}

func dbAddonGet(db *sql.DB, pid, key string) (*Addon, error) {
	d, err := scanAddon(db.QueryRow(`SELECT `+addonColumns+` FROM saas_addons WHERE project_id=? AND key=?`, pid, strings.ToLower(strings.TrimSpace(key))))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return d, err
}

func dbAddonsList(db *sql.DB, pid string, includeArchived bool) ([]*Addon, error) {
	q := `SELECT ` + addonColumns + ` FROM saas_addons WHERE project_id=?`
	if !includeArchived {
		q += ` AND status='active'`
	}
	rows, err := db.Query(q+` ORDER BY category, name, key`, pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Addon{}
	for rows.Next() {
		d, err := scanAddon(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// parseAddonFeatures accepts ["custom_domain"] or [{feature_key, grant_type}].
func parseAddonFeatures(v any) ([]addonFeature, error) {
	out := []addonFeature{}
	for i, raw := range sliceFromAny(v) {
		var f addonFeature
		if s, ok := raw.(string); ok {
			f.FeatureKey = s
		} else {
			m := mapFromAny(raw)
			f.FeatureKey, f.GrantType = strArg(m, "feature_key"), strArg(m, "grant_type")
		}
		key, err := normalizeKey(f.FeatureKey)
		if err != nil {
			return nil, fmt.Errorf("features[%d]: %w", i, err)
		}
		f.FeatureKey = key
		out = append(out, f)
	}
	return out, nil
}

// parseAddonLimits accepts {storage_gb: 10} or [{feature_key, limit_value}].
func parseAddonLimits(v any) (map[string]int64, error) {
	out := map[string]int64{}
	add := func(key string, value int64) error {
		k, err := normalizeKey(key)
		if err != nil {
			return fmt.Errorf("limits: %w", err)
		}
		if value <= 0 {
			return fmt.Errorf("limits.%s must be a positive whole number (it is added to the plan's value)", k)
		}
		out[k] = value
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		for k, raw := range m {
			if err := add(k, int64FromAny(raw)); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	for _, raw := range sliceFromAny(v) {
		m := mapFromAny(raw)
		if err := add(strArg(m, "feature_key"), int64Arg(m, "limit_value")); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func validateOverageDefault(v map[string]any) error {
	if len(v) == 0 {
		return nil
	}
	switch strArg(v, "mode") {
	case "", "pay", "ask", "pause":
	default:
		return errors.New("overage_default.mode must be pay, ask or pause")
	}
	if int64Arg(v, "monthly_limit_micros") < 0 {
		return errors.New("overage_default.monthly_limit_micros must not be negative")
	}
	return nil
}

func (a *App) toolAddonUpsert(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	key := strings.ToLower(strings.TrimSpace(strArg(args, "key")))
	if !addonKeyRe.MatchString(key) {
		return nil, errors.New("key must match [a-z][a-z0-9_-]{0,39} (e.g. mail, phone)")
	}
	existing, err := dbAddonGet(db, pid, key)
	if err != nil {
		return nil, err
	}
	d := existing
	if d == nil {
		d = &Addon{Key: key, CreditsUnit: "usd", QuantityMin: 1, QuantityMax: 1, IncludedUsage: json.RawMessage("[]"),
			Features: []addonFeature{}, Limits: map[string]int64{}, Plans: []string{}, OverageDefault: json.RawMessage("{}"), Metadata: json.RawMessage("{}"), Status: "active"}
	}
	oldIncluded, oldFeatures, oldLimits := string(d.IncludedUsage), jsonOrEmpty(d.Features, "[]"), jsonOrEmpty(d.Limits, "{}")
	if _, ok := args["name"]; ok {
		d.Name = strings.TrimSpace(strArg(args, "name"))
	}
	if d.Name == "" {
		return nil, errors.New("name required")
	}
	if _, ok := args["description"]; ok {
		d.Description = strArg(args, "description")
	}
	if _, ok := args["category"]; ok {
		d.Category = strings.TrimSpace(strArg(args, "category"))
	}
	if _, ok := args["credits_unit"]; ok {
		d.CreditsUnit = strings.ToLower(strings.TrimSpace(strArg(args, "credits_unit")))
	}
	if d.CreditsUnit == "" {
		return nil, errors.New("credits_unit required (e.g. usd)")
	}
	if _, ok := args["catalog_price_id"]; ok {
		if id := int64Arg(args, "catalog_price_id"); id > 0 {
			d.CatalogPriceID = &id
		} else {
			d.CatalogPriceID = nil
		}
	}
	if d.CatalogPriceID != nil {
		price, err := a.addonCatalogPrice(ctx, pid, *d.CatalogPriceID)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(price.Currency, d.CreditsUnit) {
			return nil, fmt.Errorf("catalog_price_id is priced in %s but the add-on's credits_unit is %s", price.Currency, d.CreditsUnit)
		}
	}
	if q := mapFromAny(args["quantity"]); q != nil {
		if _, ok := q["min"]; ok {
			d.QuantityMin = int64Arg(q, "min")
		}
		if _, ok := q["max"]; ok {
			d.QuantityMax = int64Arg(q, "max")
		}
	}
	if d.QuantityMin < 1 || d.QuantityMax < d.QuantityMin {
		return nil, errors.New("quantity needs 1 <= min <= max")
	}
	if raw, ok := args["included_usage"]; ok {
		meta := map[string]any{"included_usage": raw, "credits_unit": d.CreditsUnit}
		if err := validateIncludedUsage(meta, "paid", true); err != nil {
			return nil, errors.New(strings.ReplaceAll(err.Error(), "metadata.included_usage", "included_usage"))
		}
		d.IncludedUsage = json.RawMessage(jsonOrEmpty(firstNonNil(raw, []any{}), "[]"))
	}
	if raw, ok := args["features"]; ok {
		if d.Features, err = parseAddonFeatures(raw); err != nil {
			return nil, err
		}
	}
	if raw, ok := args["limits"]; ok {
		if d.Limits, err = parseAddonLimits(raw); err != nil {
			return nil, err
		}
	}
	if raw, ok := args["plans"]; ok {
		d.Plans = []string{}
		for _, p := range sliceFromAny(raw) {
			k, err := normalizeKey(strFromAny(p))
			if err != nil {
				return nil, fmt.Errorf("plans: %w", err)
			}
			d.Plans = append(d.Plans, k)
		}
	}
	if raw, ok := args["overage_default"]; ok {
		m := mapFromAny(raw)
		if err := validateOverageDefault(m); err != nil {
			return nil, err
		}
		d.OverageDefault = json.RawMessage(jsonOrEmpty(m, "{}"))
	}
	if raw, ok := args["metadata"]; ok {
		d.Metadata = json.RawMessage(jsonOrEmpty(mapFromAny(raw), "{}"))
	}
	if status := strings.TrimSpace(strArg(args, "status")); status != "" {
		if status != "active" && status != "archived" {
			return nil, errors.New("status must be active or archived")
		}
		d.Status = status
	}
	if _, err := db.Exec(`INSERT INTO saas_addons
		(project_id, key, name, description, category, catalog_price_id, credits_unit, quantity_min, quantity_max,
		 included_usage_json, features_json, limits_json, plans_json, overage_default_json, metadata_json, status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(project_id, key) DO UPDATE SET
			name=excluded.name, description=excluded.description, category=excluded.category,
			catalog_price_id=excluded.catalog_price_id, credits_unit=excluded.credits_unit,
			quantity_min=excluded.quantity_min, quantity_max=excluded.quantity_max,
			included_usage_json=excluded.included_usage_json, features_json=excluded.features_json,
			limits_json=excluded.limits_json, plans_json=excluded.plans_json,
			overage_default_json=excluded.overage_default_json, metadata_json=excluded.metadata_json,
			status=excluded.status, updated_at=CURRENT_TIMESTAMP`,
		pid, d.Key, d.Name, d.Description, d.Category, nullableInt64(int64PtrValue(d.CatalogPriceID)), d.CreditsUnit, d.QuantityMin, d.QuantityMax,
		string(d.IncludedUsage), jsonOrEmpty(d.Features, "[]"), jsonOrEmpty(d.Limits, "{}"), jsonOrEmpty(d.Plans, "[]"),
		string(d.OverageDefault), string(d.Metadata), d.Status); err != nil {
		return nil, err
	}
	pricing.invalidateProject(pid)
	if existing != nil {
		if string(d.IncludedUsage) != oldIncluded {
			_ = markAddonIncludedChanged(db, pid, d.Key)
		}
		if jsonOrEmpty(d.Features, "[]") != oldFeatures || jsonOrEmpty(d.Limits, "{}") != oldLimits {
			a.reapplyAddonAccess(ctx, pid, d.Key)
		}
	}
	saved, err := dbAddonGet(db, pid, d.Key)
	if err != nil {
		return nil, err
	}
	return map[string]any{"addon": a.addonView(saved)}, nil
}

func (a *App) addonView(d *Addon) map[string]any {
	b, _ := json.Marshal(d)
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	out["quantity"] = d.quantityJSON()
	delete(out, "quantity_min")
	delete(out, "quantity_max")
	return out
}

func (a *App) toolAddonGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	d, err := dbAddonGet(ctx.AppDB(), pid, strArg(args, "key"))
	if err != nil || d == nil {
		return nil, firstErr(err, errors.New("add-on not found"))
	}
	out := a.addonView(d)
	if meters, err := dbPlanMetersList(ctx.AppDB(), pid, addonOwnerKey(d.Key), ""); err == nil {
		out["meters"] = meters
	}
	if actions, err := dbPlanActions(ctx.AppDB(), pid, addonOwnerKey(d.Key), "", false); err == nil {
		out["actions"] = actions
	}
	return map[string]any{"addon": out}, nil
}

func (a *App) toolAddonList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	list, err := dbAddonsList(ctx.AppDB(), pid, boolArg(args, "include_archived"))
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, d := range list {
		out = append(out, a.addonView(d))
	}
	return map[string]any{"addons": out, "count": len(out)}, nil
}

type addonPrice struct {
	ProductID       int64
	PriceID         int64
	UnitAmountCents int64
	Currency        string
	Interval        string
	IntervalCount   int64
}

// addonCatalogPrice reads the add-on's recurring monthly Catalog price.
func (a *App) addonCatalogPrice(ctx *sdk.AppCtx, pid string, id int64) (addonPrice, error) {
	if ctx.PlatformAPI() == nil {
		return addonPrice{}, errors.New("platform API unavailable")
	}
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("catalog", "catalog_prices_get", map[string]any{"_project_id": pid, "id": id}, &out); err != nil {
		return addonPrice{}, fmt.Errorf("catalog price %d: %w", id, err)
	}
	pm := unwrapMap(out, "price")
	p := addonPrice{
		ProductID: int64Arg(pm, "product_id"), PriceID: firstNonZero(int64Arg(pm, "id"), id),
		UnitAmountCents: int64Arg(pm, "unit_amount_cents"), Currency: strings.ToLower(strArg(pm, "currency")),
		Interval: firstNonEmpty(strArg(pm, "interval"), "month"), IntervalCount: firstNonZero(int64Arg(pm, "interval_count"), 1),
	}
	if p.ProductID == 0 {
		return p, fmt.Errorf("catalog price %d not found", id)
	}
	if p.Interval != "month" || p.IntervalCount != 1 {
		return p, fmt.Errorf("catalog price %d must be monthly (got every %d %s)", id, p.IntervalCount, p.Interval)
	}
	if p.UnitAmountCents < 0 {
		return p, fmt.Errorf("catalog price %d has a negative amount", id)
	}
	return p, nil
}

// addonOffered reports whether a plan can buy an add-on: the plan has a
// wallet in the add-on's unit, and the add-on lists the plan (or no plans).
func addonOffered(d *Addon, plan *Plan) error {
	if d == nil || d.Status != "active" {
		return errors.New("add-on not available")
	}
	if plan == nil {
		return errors.New("plan not found")
	}
	if !planHasWallet(plan) {
		return fmt.Errorf("plan %s has no wallet (set metadata.credits_unit); add-ons need one", plan.Key)
	}
	if unit := prepaidSettingsFor(plan).CreditsUnit; !strings.EqualFold(unit, d.CreditsUnit) {
		return fmt.Errorf("add-on %s is sold in %s but plan %s uses %s", d.Key, d.CreditsUnit, plan.Key, unit)
	}
	if len(d.Plans) == 0 {
		return nil
	}
	for _, k := range d.Plans {
		if k == plan.Key {
			return nil
		}
	}
	return fmt.Errorf("add-on %s is not offered on plan %s", d.Key, plan.Key)
}

// ─── Account add-ons ─────────────────────────────────────────────────

type AccountAddon struct {
	ProjectID            string          `json:"project_id"`
	ID                   string          `json:"id"`
	AccountID            string          `json:"account_id"`
	AddonKey             string          `json:"addon_key"`
	Quantity             int64           `json:"quantity"`
	Status               string          `json:"status"`
	Source               string          `json:"source"`
	Payment              string          `json:"payment"`
	UnitAmountCents      int64           `json:"unit_amount_cents"`
	Currency             string          `json:"currency"`
	Args                 json.RawMessage `json:"args"`
	Settings             json.RawMessage `json:"settings"`
	Metadata             json.RawMessage `json:"metadata"`
	IdempotencyKey       string          `json:"-"`
	ActivationSeq        int64           `json:"-"`
	ChargeAttempts       int64           `json:"-"`
	PeriodStart          string          `json:"period_start,omitempty"`
	PeriodEnd            string          `json:"period_end,omitempty"`
	CancelAt             string          `json:"cancel_at,omitempty"`
	GraceUntil           string          `json:"grace_until,omitempty"`
	SubscriptionChangeID *int64          `json:"subscription_change_id,omitempty"`
	InvoiceID            *int64          `json:"invoice_id,omitempty"`
	PaymentLink          json.RawMessage `json:"-"`
	CardMode             string          `json:"card_mode,omitempty"`
	Pending              json.RawMessage `json:"-"`
	LastError            string          `json:"error,omitempty"`
	ActivatedAt          string          `json:"activated_at,omitempty"`
	CancelledAt          string          `json:"cancelled_at,omitempty"`
	RemovedAt            string          `json:"removed_at,omitempty"`
	CreatedAt            string          `json:"created_at"`
	UpdatedAt            string          `json:"updated_at"`
}

func (r *AccountAddon) granting() bool { return r.Status == AddonActive || r.Status == AddonCancelling }

const accountAddonColumns = `project_id, id, account_id, addon_key, quantity, status, source, payment, unit_amount_cents, currency,
	args_json, settings_json, metadata_json, idempotency_key, activation_seq, charge_attempts, period_start, period_end, cancel_at, grace_until,
	subscription_change_id, invoice_id, payment_link_json, last_error, activated_at, cancelled_at, removed_at, created_at, updated_at, card_mode, pending_json`

func scanAccountAddon(r interface{ Scan(...any) error }) (*AccountAddon, error) {
	var x AccountAddon
	var change, invoice sql.NullInt64
	var args, settings, meta, link, pending string
	if err := r.Scan(&x.ProjectID, &x.ID, &x.AccountID, &x.AddonKey, &x.Quantity, &x.Status, &x.Source, &x.Payment, &x.UnitAmountCents, &x.Currency,
		&args, &settings, &meta, &x.IdempotencyKey, &x.ActivationSeq, &x.ChargeAttempts, &x.PeriodStart, &x.PeriodEnd, &x.CancelAt, &x.GraceUntil,
		&change, &invoice, &link, &x.LastError, &x.ActivatedAt, &x.CancelledAt, &x.RemovedAt, &x.CreatedAt, &x.UpdatedAt, &x.CardMode, &pending); err != nil {
		return nil, err
	}
	x.SubscriptionChangeID, x.InvoiceID = nullInt(change), nullInt(invoice)
	x.Args = json.RawMessage(firstNonEmpty(args, "{}"))
	x.Settings = json.RawMessage(firstNonEmpty(settings, "{}"))
	x.Metadata = json.RawMessage(firstNonEmpty(meta, "{}"))
	x.PaymentLink = json.RawMessage(firstNonEmpty(link, "{}"))
	x.Pending = json.RawMessage(firstNonEmpty(pending, "{}"))
	return &x, nil
}

func dbAccountAddonGet(db *sql.DB, pid, accountID, key string) (*AccountAddon, error) {
	x, err := scanAccountAddon(db.QueryRow(`SELECT `+accountAddonColumns+` FROM saas_account_addons WHERE project_id=? AND account_id=? AND addon_key=?`, pid, accountID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return x, err
}

func dbAccountAddonByID(db *sql.DB, pid, id string) (*AccountAddon, error) {
	x, err := scanAccountAddon(db.QueryRow(`SELECT `+accountAddonColumns+` FROM saas_account_addons WHERE project_id=? AND id=?`, pid, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return x, err
}

func dbAccountAddonsQuery(db *sql.DB, where string, args ...any) ([]*AccountAddon, error) {
	rows, err := db.Query(`SELECT `+accountAddonColumns+` FROM saas_account_addons WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AccountAddon{}
	for rows.Next() {
		x, err := scanAccountAddon(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func dbAccountAddons(db *sql.DB, pid, accountID string) ([]*AccountAddon, error) {
	return dbAccountAddonsQuery(db, `project_id=? AND account_id=? ORDER BY created_at, addon_key`, pid, accountID)
}

func dbAccountAddonUpdate(db *sql.DB, x *AccountAddon) error {
	_, err := db.Exec(`UPDATE saas_account_addons SET quantity=?, status=?, payment=?, unit_amount_cents=?, currency=?, args_json=?, settings_json=?,
		idempotency_key=?, activation_seq=?, charge_attempts=?, period_start=?, period_end=?, cancel_at=?, grace_until=?, subscription_change_id=?, invoice_id=?,
		payment_link_json=?, last_error=?, activated_at=?, cancelled_at=?, removed_at=?, card_mode=?, pending_json=?, updated_at=CURRENT_TIMESTAMP
		WHERE project_id=? AND id=?`,
		x.Quantity, x.Status, x.Payment, x.UnitAmountCents, x.Currency, string(x.Args), string(x.Settings),
		x.IdempotencyKey, x.ActivationSeq, x.ChargeAttempts, x.PeriodStart, x.PeriodEnd, x.CancelAt, x.GraceUntil,
		nullableInt64(int64PtrValue(x.SubscriptionChangeID)), nullableInt64(int64PtrValue(x.InvoiceID)),
		string(x.PaymentLink), x.LastError, x.ActivatedAt, x.CancelledAt, x.RemovedAt, x.CardMode, string(jsonRawOr(x.Pending, "{}")), x.ProjectID, x.ID)
	return err
}

// grantingAddon is an account add-on that currently grants, with its
// definition.
type grantingAddon struct {
	Addon *Addon
	Row   *AccountAddon
}

func dbGrantingAddons(db *sql.DB, pid, accountID string) ([]grantingAddon, error) {
	rows, err := dbAccountAddonsQuery(db, `project_id=? AND account_id=? AND status IN ('active','cancelling') ORDER BY activated_at, addon_key`, pid, accountID)
	if err != nil {
		return nil, err
	}
	out := []grantingAddon{}
	bought := map[string]bool{}
	for _, r := range rows {
		d, err := dbAddonGet(db, pid, r.AddonKey)
		if err != nil {
			return nil, err
		}
		if d != nil {
			out = append(out, grantingAddon{Addon: d, Row: r})
			bought[r.AddonKey] = true
		}
	}
	// Add-ons the plan includes grant like bought ones (v0.18.0).
	included, err := planIncludedGranting(db, pid, accountID, bought)
	if err != nil {
		return nil, err
	}
	return append(out, included...), nil
}

func grantingAddonKeys(g []grantingAddon) []string {
	out := make([]string, 0, len(g))
	for _, x := range g {
		out = append(out, x.Addon.Key)
	}
	return out
}

// mergeIncludedUsage adds the granting add-ons' allowances (x quantity) to
// the plan's, per meter: one allowance per meter, in the plan's unit when the
// plan has one for that meter.
func mergeIncludedUsage(plan []includedUsageItem, addons []grantingAddon) []includedUsageItem {
	out := make([]includedUsageItem, 0, len(plan))
	index := map[string]int{}
	units := map[string]bool{}
	for _, it := range plan {
		it.PlanAmount = it.Amount
		index[it.key()] = len(out)
		units[it.Unit] = true
		out = append(out, it)
	}
	for _, g := range addons {
		for _, it := range g.Addon.includedItems() {
			amount := it.Amount * max(g.Row.Quantity, 1)
			if i, ok := index[it.key()]; ok {
				out[i].Amount += amount
				out[i].Addons = append(out[i].Addons, g.Addon.Key)
				continue
			}
			if units[it.Unit] {
				// Another meter already uses this unit's wallet; an add-on
				// allowance needs its own unit (e.g. phone_minutes).
				continue
			}
			it.Amount = amount
			it.Addons = []string{g.Addon.Key}
			index[it.key()] = len(out)
			units[it.Unit] = true
			out = append(out, it)
		}
	}
	return out
}

// resolveAccountMeter prices a meter from the account's add-ons first (in
// activation order), then from the plan.
func (a *App) resolveAccountMeter(ctx *sdk.AppCtx, pid string, snap *accountSnapshot, sourceApp, meter string) (*resolvedMeter, error) {
	for _, key := range snap.Addons {
		m, err := a.resolveMeter(ctx, pid, addonOwnerKey(key), sourceApp, meter)
		if err != nil {
			return nil, err
		}
		if m != nil {
			return m, nil
		}
	}
	return a.resolveMeter(ctx, pid, snap.PlanKey, sourceApp, meter)
}

// addonLimitTotals sums the granting add-ons' limits (x quantity) per feature.
func addonLimitTotals(db *sql.DB, pid, accountID string) (map[string]int64, error) {
	granting, err := dbGrantingAddons(db, pid, accountID)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, g := range granting {
		for k, v := range g.Addon.Limits {
			out[k] += v * max(g.Row.Quantity, 1)
		}
	}
	return out, nil
}

// effectiveLimit is the plan's value plus the add-ons'. A plan value of 0
// means unlimited and stays so.
func effectiveLimit(planValue int64, planHas bool, addon int64) (int64, bool) {
	if planHas && planValue == 0 {
		return 0, true
	}
	if !planHas && addon == 0 {
		return 0, false
	}
	return planValue + addon, true
}

// applyAddonAccess grants the account's add-on features and sets every limit
// to the plan's value plus the add-ons'. Features of add-ons that no longer
// grant are revoked.
func (a *App) applyAddonAccess(ctx *sdk.AppCtx, pid string, acct *Account) error {
	if ctx.PlatformAPI() == nil {
		return errors.New("platform API unavailable")
	}
	db := ctx.AppDB()
	granting, err := dbGrantingAddons(db, pid, acct.ID)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, g := range granting {
		for _, f := range g.Addon.Features {
			source := acct.ID + ":" + g.Addon.Key
			want[source+"\x00"+f.FeatureKey] = true
			var out map[string]any
			if err := ctx.PlatformAPI().CallAppResult("entitlements", "entitlement_grants_upsert", map[string]any{
				"_project_id": pid, "subject_type": "saas_account", "subject_id": acct.ID, "feature_key": f.FeatureKey,
				"source_type": "saas_addon", "source_id": source,
				"metadata": map[string]any{"addon_key": g.Addon.Key, "grant_type": f.GrantType},
			}, &out); err != nil {
				return fmt.Errorf("grant %s for add-on %s: %w", f.FeatureKey, g.Addon.Key, err)
			}
		}
	}
	var grantsOut map[string]any
	if err := ctx.PlatformAPI().CallAppResult("entitlements", "entitlement_grants_list", map[string]any{
		"_project_id": pid, "subject_type": "saas_account", "subject_id": acct.ID, "status": "active", "limit": 1000,
	}, &grantsOut); err != nil {
		return fmt.Errorf("list account grants: %w", err)
	}
	for _, raw := range sliceFromAny(grantsOut["grants"]) {
		grant := mapFromAny(raw)
		if strArg(grant, "source_type") != "saas_addon" || want[strArg(grant, "source_id")+"\x00"+strArg(grant, "feature_key")] {
			continue
		}
		var ignored map[string]any
		if err := ctx.PlatformAPI().CallAppResult("entitlements", "entitlement_grants_revoke", map[string]any{
			"_project_id": pid, "id": int64Arg(grant, "id"), "reason": "SaaS add-on no longer active",
		}, &ignored); err != nil {
			return fmt.Errorf("revoke add-on grant %s: %w", strArg(grant, "feature_key"), err)
		}
	}
	plan, err := dbPlanGet(db, pid, acct.PlanKey)
	if err != nil {
		return err
	}
	return a.applyAccountLimits(ctx, pid, acct, plan, dbAddonLimitFeatures(db, pid, acct.ID))
}

// dbAddonLimitFeatures lists every feature any of the account's add-ons
// (in any status) ever raised, so a lapsed add-on's limit is set back.
func dbAddonLimitFeatures(db *sql.DB, pid, accountID string) []string {
	rows, err := db.Query(`SELECT DISTINCT j.key FROM saas_account_addons aa
		JOIN saas_addons d ON d.project_id=aa.project_id AND d.key=aa.addon_key, json_each(d.limits_json) j
		WHERE aa.project_id=? AND aa.account_id=?`, pid, accountID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out = append(out, k)
		}
	}
	return out
}

// applyAccountLimits sets each Entitlements limit to the plan's value plus
// the granting add-ons'. extra names features to set even when neither the
// plan nor a granting add-on has them now (they are set to 0).
func (a *App) applyAccountLimits(ctx *sdk.AppCtx, pid string, acct *Account, plan *Plan, extra []string) error {
	totals, err := addonLimitTotals(ctx.AppDB(), pid, acct.ID)
	if err != nil {
		return err
	}
	type lim struct {
		value int64
		has   bool
		reset string
	}
	features := map[string]lim{}
	if plan != nil {
		for _, l := range plan.Limits {
			features[l.FeatureKey] = lim{value: l.LimitValue, has: true, reset: l.ResetInterval}
		}
	}
	keys := map[string]bool{}
	for k := range features {
		keys[k] = true
	}
	for k := range totals {
		keys[k] = true
	}
	for _, k := range extra {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		l := features[k]
		value, _ := effectiveLimit(l.value, l.has, totals[k])
		input := map[string]any{
			"_project_id": pid, "subject_type": "saas_account", "subject_id": acct.ID, "feature_key": k,
			"limit_type": "quota", "limit_value": value, "reset_interval": firstNonEmpty(l.reset, "none"),
			"metadata": map[string]any{"plan_key": acct.PlanKey, "addon_amount": totals[k]},
		}
		var out map[string]any
		if err := ctx.PlatformAPI().CallAppResult("entitlements", "entitlement_limits_set", input, &out); err != nil {
			return fmt.Errorf("limit %s: %w", k, err)
		}
	}
	return nil
}

// reapplyAddonAccess re-grants features and limits on every account that has
// an add-on, after its definition changed. Best-effort; failures are logged
// as account events.
func (a *App) reapplyAddonAccess(ctx *sdk.AppCtx, pid, key string) {
	if ctx.PlatformAPI() == nil {
		return
	}
	rows, err := dbAccountAddonsQuery(ctx.AppDB(), `project_id=? AND addon_key=? AND status IN ('active','cancelling')`, pid, key)
	if err != nil {
		return
	}
	for _, r := range rows {
		acct, err := dbAccountGet(ctx.AppDB(), pid, r.AccountID)
		if err != nil || acct == nil {
			continue
		}
		if err := a.applyAddonAccess(ctx, pid, acct); err != nil {
			_ = recordEvent(ctx.AppDB(), pid, acct.ID, "addon.access_failed", "saas", map[string]any{"addon_key": key, "error": err.Error()})
		}
	}
}

// markAccountIncludedDue makes an account's allowances due for a grant check
// now (an add-on started or stopped granting).
func markAccountIncludedDue(db *sql.DB, pid, accountID string) {
	_, _ = db.Exec(`UPDATE saas_accounts SET metadata_json=json_remove(metadata_json, '$.`+includedUsageStateKey+`.next_check_at')
		WHERE project_id=? AND id=? AND json_extract(metadata_json, '$.`+includedUsageStateKey+`') IS NOT NULL`, pid, accountID)
}

func markAddonIncludedChanged(db *sql.DB, pid, key string) error {
	_, err := db.Exec(`UPDATE saas_accounts SET metadata_json=json_remove(metadata_json, '$.`+includedUsageStateKey+`.next_check_at')
		WHERE project_id=? AND json_extract(metadata_json, '$.`+includedUsageStateKey+`') IS NOT NULL
		  AND id IN (SELECT account_id FROM saas_account_addons WHERE project_id=? AND addon_key=? AND status IN ('active','cancelling'))`, pid, pid, key)
	return err
}

// afterAddonGrantChange refreshes everything an add-on grants after it
// started or stopped granting.
func (a *App) afterAddonGrantChange(ctx *sdk.AppCtx, pid string, acct *Account) error {
	pricing.invalidateAccount(pid, acct.ID)
	markAccountIncludedDue(ctx.AppDB(), pid, acct.ID)
	a.ensureIncludedUsageSoft(ctx, pid, acct.ID)
	return a.applyAddonAccess(ctx, pid, acct)
}

// ─── Periods and prices ──────────────────────────────────────────────

// addonPeriod is the period an add-on is billed for: the subscription's
// current cycle when the account has one, otherwise the UTC calendar month.
func (a *App) addonPeriod(ctx *sdk.AppCtx, pid string, acct *Account, now time.Time) (time.Time, time.Time) {
	if subID := int64PtrValue(acct.SubscriptionID); subID != 0 && ctx.PlatformAPI() != nil {
		subs := &subscriptionPeriodReader{ctx: ctx, pid: pid}
		if start, end, err := subs.period(subID); err == nil && !now.Before(start) && now.Before(end) {
			return start, end
		}
	}
	return calendarMonth(now)
}

// proratedMicros is the fee for the rest of a period, rounded up.
func proratedMicros(fullMicros int64, start, end, now time.Time) int64 {
	total := end.Sub(start)
	left := end.Sub(now)
	if total <= 0 || left >= total {
		return fullMicros
	}
	if left <= 0 {
		return 0
	}
	return int64(math.Ceil(float64(fullMicros) * float64(left) / float64(total)))
}

func addonFeeMicros(row *AccountAddon) int64 {
	return row.UnitAmountCents * microsPerCent * max(row.Quantity, 1)
}

// ─── Activation ──────────────────────────────────────────────────────

func addonRefusal(reason, message string, extra map[string]any) map[string]any {
	out := map[string]any{"activated": false, "reason": reason, "error": message, "http_status": http.StatusPaymentRequired, "error_type": "payment_required"}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func (a *App) toolAccountAddonActivate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	acct, err := dbAccountGet(db, pid, strArg(args, "account_id"))
	if err != nil || acct == nil {
		return nil, firstErr(err, errors.New("account not found"))
	}
	if acct.Status != StatusActive {
		return nil, fmt.Errorf("add-ons need an active account, got %s", acct.Status)
	}
	idem := strings.TrimSpace(strArg(args, "idempotency_key"))
	if idem == "" {
		return nil, errors.New("idempotency_key required")
	}
	addon, err := dbAddonGet(db, pid, strArg(args, "addon_key"))
	if err != nil || addon == nil {
		return nil, firstErr(err, errors.New("add-on not found"))
	}
	row, err := dbAccountAddonGet(db, pid, acct.ID, addon.Key)
	if err != nil {
		return nil, err
	}
	// Same key: report or continue the same activation.
	if row != nil && row.IdempotencyKey == idem {
		switch row.Status {
		case AddonFailed, AddonProvisioning:
			return a.retryAddonActivation(ctx, pid, acct, addon, row)
		case AddonAwaitingPayment:
			if handled, err := a.handleAddonInvoicePaid(ctx, pid, int64PtrValue(row.InvoiceID)); err != nil || handled {
				if err != nil {
					return nil, err
				}
				row, _ = dbAccountAddonByID(db, pid, row.ID)
			}
		}
		return a.addonResponse(ctx, pid, row, nil), nil
	}
	plan, err := dbPlanGet(db, pid, acct.PlanKey)
	if err != nil {
		return nil, err
	}
	if err := addonOffered(addon, plan); err != nil {
		return nil, err
	}
	if _, ok := planIncludesAddon(plan, addon.Key); ok {
		return nil, fmt.Errorf("add-on %s is included in plan %s", addon.Key, plan.Key)
	}
	quantity := int64Arg(args, "quantity")
	if quantity == 0 {
		quantity = 1
	}
	if quantity < addon.QuantityMin || quantity > addon.QuantityMax {
		return nil, fmt.Errorf("quantity must be between %d and %d", addon.QuantityMin, addon.QuantityMax)
	}
	var price addonPrice
	if addon.CatalogPriceID != nil {
		if price, err = a.addonCatalogPrice(ctx, pid, *addon.CatalogPriceID); err != nil {
			return nil, err
		}
	}
	payment := strings.ToLower(strings.TrimSpace(strArg(args, "payment")))
	if price.UnitAmountCents == 0 {
		payment = addonPaymentFree
	} else if payment == "" {
		payment = addonPaymentWallet
	}
	switch payment {
	case addonPaymentFree, addonPaymentWallet:
	case addonPaymentCard:
	default:
		return nil, errors.New("payment must be card or wallet")
	}
	reactivate := false
	if row != nil {
		switch row.Status {
		case AddonActive, AddonCancelling:
			return nil, fmt.Errorf("add-on %s is already %s on this account", addon.Key, row.Status)
		case AddonProvisioning, AddonAwaitingPayment:
			return nil, fmt.Errorf("add-on %s is already being activated (%s); retry with the same idempotency_key", addon.Key, row.Status)
		case AddonGrace:
			// Bought again during grace: it comes back with its resources,
			// so addon_activated actions don't run again.
			reactivate = true
		}
	} else {
		row = &AccountAddon{ProjectID: pid, ID: newID("sad"), AccountID: acct.ID, AddonKey: addon.Key, Source: "purchase",
			Args: json.RawMessage("{}"), Settings: json.RawMessage(firstNonEmpty(string(addon.OverageDefault), "{}")), Metadata: json.RawMessage("{}"), PaymentLink: json.RawMessage("{}")}
		if _, err := db.Exec(`INSERT INTO saas_account_addons (project_id, id, account_id, addon_key, status, settings_json) VALUES (?, ?, ?, ?, ?, ?)`,
			pid, row.ID, acct.ID, addon.Key, AddonProvisioning, string(row.Settings)); err != nil {
			return nil, fmt.Errorf("add-on %s is already being activated: %w", addon.Key, err)
		}
	}
	prevStatus := row.Status
	row.Quantity, row.Payment, row.UnitAmountCents, row.Currency = quantity, payment, price.UnitAmountCents, price.Currency
	row.Args = json.RawMessage(jsonOrEmpty(firstNonNil(mapFromAny(args["args"]), map[string]any{}), "{}"))
	row.IdempotencyKey, row.ActivationSeq = idem, row.ActivationSeq+1
	row.Status, row.LastError = AddonProvisioning, ""
	row.SubscriptionChangeID, row.InvoiceID, row.PaymentLink = nil, nil, json.RawMessage("{}")
	row.CardMode = ""
	if payment == addonPaymentCard {
		// Without a subscription SaaS bills the add-on itself (v0.18.0).
		row.CardMode = cardModeSubscription
		if int64PtrValue(acct.SubscriptionID) == 0 {
			row.CardMode = cardModeInvoice
		}
	}
	if err := dbAccountAddonUpdate(db, row); err != nil {
		return nil, err
	}
	switch payment {
	case addonPaymentCard:
		if row.CardMode == cardModeInvoice {
			return a.activateAddonByInvoice(ctx, pid, acct, addon, row, price, args)
		}
		return a.activateAddonByCard(ctx, pid, acct, addon, row, price, reactivate, args)
	case addonPaymentWallet:
		return a.activateAddonFromWallet(ctx, pid, acct, addon, row, reactivate, prevStatus)
	default:
		now := addonNow()
		start, end := a.addonPeriod(ctx, pid, acct, now)
		row.PeriodStart, row.PeriodEnd = start.Format(time.RFC3339), end.Format(time.RFC3339)
		if err := a.finishAddonActivation(ctx, pid, acct, addon, row, !reactivate); err != nil {
			return a.addonResponse(ctx, pid, row, nil), nil
		}
		return a.addonResponse(ctx, pid, row, nil), nil
	}
}

// retryAddonActivation re-runs a failed or interrupted activation under the
// same idempotency key.
func (a *App) retryAddonActivation(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon) (any, error) {
	switch row.Payment {
	case addonPaymentWallet:
		return a.activateAddonFromWallet(ctx, pid, acct, addon, row, false, AddonFailed)
	case addonPaymentCard:
		if row.usesInvoiceCard() {
			price, err := a.addonCatalogPrice(ctx, pid, int64PtrValue(addon.CatalogPriceID))
			if err != nil {
				return nil, err
			}
			return a.activateAddonByInvoice(ctx, pid, acct, addon, row, price, nil)
		}
		if int64PtrValue(row.SubscriptionChangeID) != 0 {
			// Paid (or nothing to pay) and the item is on the subscription:
			// only the actions are left.
			if err := a.finishAddonActivation(ctx, pid, acct, addon, row, true); err != nil {
				return a.addonResponse(ctx, pid, row, nil), nil
			}
			return a.addonResponse(ctx, pid, row, nil), nil
		}
		price, err := a.addonCatalogPrice(ctx, pid, int64PtrValue(addon.CatalogPriceID))
		if err != nil {
			return nil, err
		}
		return a.activateAddonByCard(ctx, pid, acct, addon, row, price, false, nil)
	default:
		_ = a.finishAddonActivation(ctx, pid, acct, addon, row, true)
		return a.addonResponse(ctx, pid, row, nil), nil
	}
}

// activateAddonFromWallet holds the fee for the rest of the period, runs the
// actions, then commits the hold (or releases it when an action failed).
func (a *App) activateAddonFromWallet(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, reactivate bool, prevStatus string) (any, error) {
	db := ctx.AppDB()
	now := addonNow()
	start, end := a.addonPeriod(ctx, pid, acct, now)
	amount := proratedMicros(addonFeeMicros(row), start, end, now)
	row.PeriodStart, row.PeriodEnd = start.Format(time.RFC3339), end.Format(time.RFC3339)
	var holdID int64
	if amount > 0 {
		if err := a.ensureAccountWallet(ctx, pid, acct.ID); err != nil {
			return nil, err
		}
		input := walletRef(pid, acct.ID, addon.CreditsUnit)
		input["amount"] = amount
		row.ChargeAttempts++
		if err := dbAccountAddonUpdate(db, row); err != nil {
			return nil, err
		}
		input["reference"] = fmt.Sprintf("saas/addon/%s/%d/%d", row.ID, row.ActivationSeq, row.ChargeAttempts)
		input["ttl_seconds"] = addonHoldSeconds
		input["metadata"] = map[string]any{"kind": "addon_fee", "addon_key": addon.Key, "quantity": row.Quantity, "period_start": row.PeriodStart, "period_end": row.PeriodEnd}
		var reserve struct {
			Denied         bool   `json:"denied"`
			Reason         string `json:"reason"`
			HoldID         int64  `json:"hold_id"`
			AvailableAfter int64  `json:"available_after"`
		}
		if err := ctx.PlatformAPI().CallAppResult("credits", "credits_reserve", input, &reserve); err != nil {
			return nil, fmt.Errorf("credits reserve: %w", err)
		}
		if reserve.Denied || reserve.HoldID == 0 {
			// Nothing activated: put the row back as it was.
			reason := "no_credit"
			if reserve.Reason == "cap_reached" || reserve.Reason == "frozen" {
				reason = reserve.Reason
			}
			if prevStatus == AddonProvisioning || prevStatus == "" {
				_, _ = db.Exec(`DELETE FROM saas_account_addons WHERE project_id=? AND id=? AND activated_at=''`, pid, row.ID)
			}
			if fresh, _ := dbAccountAddonByID(db, pid, row.ID); fresh != nil {
				fresh.Status, fresh.IdempotencyKey = firstNonEmpty(prevStatus, AddonRemoved), ""
				if fresh.Status == AddonProvisioning {
					fresh.Status = AddonRemoved
				}
				_ = dbAccountAddonUpdate(db, fresh)
			}
			return addonRefusal(reason, "the wallet can't pay this add-on's first period", map[string]any{
				"addon_key": addon.Key, "amount_micros": amount, "unit": addon.CreditsUnit, "available": reserve.AvailableAfter,
			}), nil
		}
		holdID = reserve.HoldID
	}
	if err := a.finishAddonActivation(ctx, pid, acct, addon, row, !reactivate); err != nil {
		if holdID != 0 {
			var ignored map[string]any
			_ = ctx.PlatformAPI().CallAppResult("credits", "credits_release", map[string]any{"_project_id": pid, "hold_id": holdID}, &ignored)
		}
		return a.addonResponse(ctx, pid, row, nil), nil
	}
	receipt := map[string]any{"payment": addonPaymentWallet, "amount_micros": int64(0), "unit": addon.CreditsUnit, "period_start": row.PeriodStart, "period_end": row.PeriodEnd}
	if holdID != 0 {
		var commit struct {
			Committed int64 `json:"committed"`
		}
		if err := ctx.PlatformAPI().CallAppResult("credits", "credits_commit", map[string]any{"_project_id": pid, "hold_id": holdID}, &commit); err != nil {
			// Active but unpaid (e.g. the hold lapsed): recorded for review.
			_ = recordEvent(db, pid, acct.ID, "addon.charge_failed", "saas", map[string]any{"addon_key": addon.Key, "amount_micros": amount, "error": err.Error()})
			receipt["error"] = "charge not taken: " + safeAddonError(err)
		} else {
			receipt["amount_micros"] = firstNonZero(commit.Committed, amount)
		}
	}
	return a.addonResponse(ctx, pid, row, receipt), nil
}

// activateAddonByCard adds the add-on as an item on the account's
// subscription, prorated for the rest of the cycle. When there is something
// to pay it returns checkout_url and activates once the invoice is paid.
func (a *App) activateAddonByCard(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, price addonPrice, reactivate bool, args map[string]any) (any, error) {
	db := ctx.AppDB()
	subID := int64PtrValue(acct.SubscriptionID)
	items, err := a.subscriptionItemsWithout(ctx, pid, subID, addon.Key)
	if err != nil {
		return nil, err
	}
	items = append(items, addonSubscriptionItem(addon, row, price))
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("subscriptions", "subscription_changes_create", map[string]any{
		"_project_id": pid, "subscription_id": subID, "items": items,
		"effective_at": "immediate", "proration_policy": "prorate", "discount_policy": "preserve",
		"idempotency_key": fmt.Sprintf("saas-addon:%s:%d", row.ID, row.ActivationSeq), "source_app": "saas", "source_ref": "addon:" + row.ID,
		"defer_apply": true,
	}, &out); err != nil {
		return a.failAddon(ctx, pid, row, fmt.Errorf("add the add-on to the subscription: %w", err))
	}
	change := unwrapMap(out, "change")
	changeID := int64Arg(change, "id")
	if changeID == 0 {
		return a.failAddon(ctx, pid, row, errors.New("subscription_changes_create returned no change id"))
	}
	proration := mapFromAny(change["proration"])
	if int64Arg(proration, "charge_cents") > 0 {
		customer, err := dbCustomerGet(db, pid, acct.CustomerID)
		if err != nil || customer == nil {
			return nil, firstErr(err, errors.New("customer not found"))
		}
		billingCustomerID, _, err := a.ensureBillingCustomer(ctx, pid, customer, map[string]any{})
		if err != nil {
			return nil, err
		}
		var inv map[string]any
		if err := ctx.PlatformAPI().CallAppResult("billing", "invoices_create_from_prepared_lines", map[string]any{
			"_project_id": pid, "customer_id": billingCustomerID, "currency": strArg(proration, "currency"),
			"line_items": sliceFromAny(proration["line_items"]), "finalize": true,
			"metadata": map[string]any{"source_app": "saas", "operation_key": "addon:" + row.ID + fmt.Sprintf(":%d", row.ActivationSeq), "saas_account_id": acct.ID, "saas_addon_key": addon.Key, "saas_account_addon_id": row.ID, "subscription_id": subID},
		}, &inv); err != nil {
			return a.failAddon(ctx, pid, row, fmt.Errorf("create add-on invoice: %w", err))
		}
		invoiceID := int64Arg(unwrapMap(inv, "invoice"), "id")
		if invoiceID == 0 {
			return a.failAddon(ctx, pid, row, errors.New("Billing returned no add-on invoice id"))
		}
		link, err := a.createPaymentLink(ctx, pid, invoiceID, map[string]any{"success_url": strArg(args, "success_url"), "cancel_url": strArg(args, "cancel_url")})
		if err != nil {
			return a.failAddon(ctx, pid, row, err)
		}
		row.SubscriptionChangeID, row.InvoiceID, row.PaymentLink = &changeID, &invoiceID, json.RawMessage(jsonOrEmpty(link, "{}"))
		row.Status = AddonAwaitingPayment
		if err := dbAccountAddonUpdate(db, row); err != nil {
			return nil, err
		}
		return a.addonResponse(ctx, pid, row, nil), nil
	}
	row.SubscriptionChangeID = &changeID
	if err := dbAccountAddonUpdate(db, row); err != nil {
		return nil, err
	}
	if err := a.applyAddonSubscriptionChange(ctx, pid, changeID); err != nil {
		return a.failAddon(ctx, pid, row, err)
	}
	return a.completeCardActivation(ctx, pid, acct, addon, row, !reactivate, map[string]any{"payment": addonPaymentCard, "amount_cents": int64(0)})
}

func (a *App) completeCardActivation(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, runActions bool, receipt map[string]any) (any, error) {
	now := addonNow()
	start, end := a.addonPeriod(ctx, pid, acct, now)
	row.PeriodStart, row.PeriodEnd = start.Format(time.RFC3339), end.Format(time.RFC3339)
	if err := a.finishAddonActivation(ctx, pid, acct, addon, row, runActions); err != nil {
		return a.addonResponse(ctx, pid, row, nil), nil
	}
	return a.addonResponse(ctx, pid, row, receipt), nil
}

func (a *App) applyAddonSubscriptionChange(ctx *sdk.AppCtx, pid string, changeID int64) error {
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("subscriptions", "subscription_changes_apply", map[string]any{"_project_id": pid, "change_id": changeID}, &out); err != nil {
		return fmt.Errorf("apply subscription change: %w", err)
	}
	if status := strArg(unwrapMap(out, "change"), "status"); status != "applied" {
		return fmt.Errorf("subscription change returned status %q", status)
	}
	return nil
}

func addonSubscriptionItem(addon *Addon, row *AccountAddon, price addonPrice) map[string]any {
	return map[string]any{
		"catalog_product_id": price.ProductID, "catalog_price_id": price.PriceID, "title": addon.Name,
		"quantity": row.Quantity, "unit_amount_cents": price.UnitAmountCents, "currency": strings.ToUpper(price.Currency),
		"metadata": map[string]any{"saas_addon_key": addon.Key, "saas_account_addon_id": row.ID},
	}
}

// subscriptionItemsWithout returns the subscription's active items as change
// input, leaving out the given add-on's item (Subscriptions replaces every
// active item on a change, so the plan and other add-ons must be resent).
func (a *App) subscriptionItemsWithout(ctx *sdk.AppCtx, pid string, subID int64, addonKey string) ([]any, error) {
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("subscriptions", "subscription_items_list", map[string]any{"_project_id": pid, "subscription_id": subID}, &out); err != nil {
		return nil, fmt.Errorf("subscription items: %w", err)
	}
	items := []any{}
	for _, raw := range sliceFromAny(out["items"]) {
		it := mapFromAny(raw)
		if strArg(it, "status") != "active" {
			continue
		}
		meta := mapFromAny(it["metadata"])
		if addonKey != "" && strArg(meta, "saas_addon_key") == addonKey {
			continue
		}
		items = append(items, subscriptionItemInput(it))
	}
	return items, nil
}

// subscriptionItemInput copies an item into subscription change input.
func subscriptionItemInput(it map[string]any) map[string]any {
	in := map[string]any{
		"title": strArg(it, "title"), "quantity": it["quantity"], "unit_amount_cents": int64Arg(it, "unit_amount_cents"),
		"currency": strArg(it, "currency"), "metadata": firstNonNil(it["metadata"], map[string]any{}),
	}
	for _, k := range []string{"catalog_product_id", "catalog_price_id"} {
		if v := int64Arg(it, k); v != 0 {
			in[k] = v
		}
	}
	for _, k := range []string{"sku", "billing_scheme", "meter_key"} {
		if v := strArg(it, k); v != "" {
			in[k] = v
		}
	}
	for _, k := range []string{"included_units", "unit_size"} {
		if v := int64Arg(it, k); v != 0 {
			in[k] = v
		}
	}
	return in
}

// handleAddonInvoicePaid activates a card add-on once its invoice is paid.
func (a *App) handleAddonInvoicePaid(ctx *sdk.AppCtx, pid string, invoiceID int64) (bool, error) {
	if invoiceID == 0 {
		return false, nil
	}
	if handled, err := a.handlePendingInvoicePaid(ctx, pid, invoiceID); handled || err != nil {
		return handled, err
	}
	db := ctx.AppDB()
	rows, err := dbAccountAddonsQuery(db, `project_id=? AND invoice_id=?`, pid, invoiceID)
	if err != nil || len(rows) == 0 {
		return false, err
	}
	row := rows[0]
	if row.Status != AddonAwaitingPayment {
		return true, nil
	}
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("billing", "invoices_get", map[string]any{"_project_id": pid, "id": invoiceID}, &out); err != nil {
		return true, fmt.Errorf("add-on invoice %d: %w", invoiceID, err)
	}
	if strArg(unwrapMap(out, "invoice"), "status") != "paid" {
		return true, nil
	}
	// Claim it so a replayed invoice.paid activates once.
	res, err := db.Exec(`UPDATE saas_account_addons SET status=?, updated_at=CURRENT_TIMESTAMP WHERE project_id=? AND id=? AND status=?`, AddonProvisioning, pid, row.ID, AddonAwaitingPayment)
	if err != nil {
		return true, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return true, nil
	}
	row.Status = AddonProvisioning
	acct, err := dbAccountGet(db, pid, row.AccountID)
	if err != nil || acct == nil {
		return true, firstErr(err, errors.New("account not found"))
	}
	addon, err := dbAddonGet(db, pid, row.AddonKey)
	if err != nil || addon == nil {
		return true, firstErr(err, errors.New("add-on not found"))
	}
	if !row.usesInvoiceCard() {
		if err := a.applyAddonSubscriptionChange(ctx, pid, int64PtrValue(row.SubscriptionChangeID)); err != nil {
			_, _ = a.failAddon(ctx, pid, row, err)
			return true, err
		}
	}
	if row.usesInvoiceCard() {
		// Keep the period that was invoiced.
		if err := a.finishAddonActivation(ctx, pid, acct, addon, row, row.ActivatedAt == ""); err != nil {
			return true, err
		}
		return true, nil
	}
	_, err = a.completeCardActivation(ctx, pid, acct, addon, row, row.ActivatedAt == "", map[string]any{"payment": addonPaymentCard, "invoice_id": invoiceID})
	return true, err
}

func (a *App) failAddon(ctx *sdk.AppCtx, pid string, row *AccountAddon, cause error) (any, error) {
	row.Status, row.LastError = AddonFailed, safeAddonError(cause)
	if err := dbAccountAddonUpdate(ctx.AppDB(), row); err != nil {
		return nil, err
	}
	_ = recordEvent(ctx.AppDB(), pid, row.AccountID, "addon.failed", "saas", map[string]any{"addon_key": row.AddonKey, "error": row.LastError})
	ctx.EmitWithProject("saas.addon.failed", pid, map[string]any{"account_id": row.AccountID, "addon_key": row.AddonKey, "error": row.LastError})
	return a.addonResponse(ctx, pid, row, nil), nil
}

// safeAddonError keeps the first line of an error, short enough to show.
func safeAddonError(err error) string {
	msg := strings.TrimSpace(strings.SplitN(err.Error(), "\n", 2)[0])
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	return msg
}

// finishAddonActivation runs addon_activated actions (unless the add-on is
// coming back from grace), then marks it active and grants what it sells.
// On an action failure the add-on is left failed and the error returned.
func (a *App) finishAddonActivation(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, runActions bool) error {
	db := ctx.AppDB()
	if runActions {
		if err := a.runAddonActions(ctx, pid, acct, addon, row, "addon_activated", fmt.Sprintf("activated:%d", row.ActivationSeq)); err != nil {
			_, _ = a.failAddon(ctx, pid, row, err)
			return err
		}
	}
	now := addonNow().Format(time.RFC3339)
	row.Status, row.LastError = AddonActive, ""
	row.CancelAt, row.GraceUntil, row.CancelledAt, row.RemovedAt = "", "", "", ""
	if row.ActivatedAt == "" || runActions {
		row.ActivatedAt = now
	}
	if err := dbAccountAddonUpdate(db, row); err != nil {
		return err
	}
	if err := a.afterAddonGrantChange(ctx, pid, acct); err != nil {
		_ = recordEvent(db, pid, acct.ID, "addon.access_failed", "saas", map[string]any{"addon_key": addon.Key, "error": err.Error()})
	}
	payload := map[string]any{"account_id": acct.ID, "addon_key": addon.Key, "quantity": row.Quantity, "payment": row.Payment}
	_ = recordEvent(db, pid, acct.ID, "addon.activated", "saas", payload)
	ctx.EmitWithProject("saas.addon.activated", pid, payload)
	return nil
}

// runAddonActions runs an add-on's actions for event, once per step (step
// names the activation or cancellation, so a retry skips what succeeded).
func (a *App) runAddonActions(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, event, step string) error {
	transition, err := dbLifecycleTransitionReserve(ctx.AppDB(), pid, acct.ID, event, acct.Status, acct.Status, "addon:"+row.ID+":"+step)
	if err != nil {
		return err
	}
	extra := map[string]any{"addon": map[string]any{
		"key": addon.Key, "name": addon.Name, "quantity": row.Quantity, "args": mapFromAny(row.Args), "id": row.ID, "payment": row.Payment,
	}}
	_, err = a.runFulfillmentActions(ctx, pid, acct, addonOwnerKey(addon.Key), acct.PlanKey, event, extra, transition.ID)
	return err
}

// ─── Cancelling, grace, renewals ─────────────────────────────────────

func (a *App) toolAccountAddonCancel(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	acct, err := dbAccountGet(db, pid, strArg(args, "account_id"))
	if err != nil || acct == nil {
		return nil, firstErr(err, errors.New("account not found"))
	}
	row, err := dbAccountAddonGet(db, pid, acct.ID, strings.ToLower(strings.TrimSpace(strArg(args, "addon_key"))))
	if err != nil || row == nil {
		return nil, firstErr(err, errors.New("the account doesn't have this add-on"))
	}
	addon, err := dbAddonGet(db, pid, row.AddonKey)
	if err != nil || addon == nil {
		return nil, firstErr(err, errors.New("add-on not found"))
	}
	atPeriodEnd := boolArgDefault(args, "at_period_end", true)
	if row.Source == "plan" {
		return nil, fmt.Errorf("add-on %s is included in the plan", row.AddonKey)
	}
	switch row.Status {
	case AddonCancelling, AddonGrace, AddonRemoved:
		if row.Status == AddonCancelling && !atPeriodEnd {
			break
		}
		return a.addonResponse(ctx, pid, row, nil), nil
	case AddonFailed, AddonAwaitingPayment, AddonProvisioning:
		// Never active: remove it, and take a card item back off.
		if row.Payment == addonPaymentCard && !row.usesInvoiceCard() && int64PtrValue(row.SubscriptionChangeID) != 0 && row.Status == AddonFailed {
			if err := a.removeAddonItem(ctx, pid, acct, row, "immediate"); err != nil {
				return nil, err
			}
		}
		row.Status, row.RemovedAt, row.IdempotencyKey = AddonRemoved, addonNow().Format(time.RFC3339), ""
		if err := dbAccountAddonUpdate(db, row); err != nil {
			return nil, err
		}
		return a.addonResponse(ctx, pid, row, nil), nil
	}
	now := addonNow()
	if row.Status == AddonActive {
		if err := a.runAddonActions(ctx, pid, acct, addon, row, "addon_cancelled", fmt.Sprintf("cancelled:%d", row.ActivationSeq)); err != nil {
			return nil, err
		}
		if row.Payment == addonPaymentCard && !row.usesInvoiceCard() {
			mode := "next_cycle"
			if !atPeriodEnd {
				mode = "immediate"
			}
			if err := a.removeAddonItem(ctx, pid, acct, row, mode); err != nil {
				return nil, err
			}
		}
	}
	row.CancelledAt = now.Format(time.RFC3339)
	cancelAt := now
	if atPeriodEnd {
		if end, err := time.Parse(time.RFC3339, row.PeriodEnd); err == nil && end.After(now) {
			cancelAt = end
		}
	}
	row.CancelAt = cancelAt.Format(time.RFC3339)
	row.Status = AddonCancelling
	if err := dbAccountAddonUpdate(db, row); err != nil {
		return nil, err
	}
	payload := map[string]any{"account_id": acct.ID, "addon_key": addon.Key, "cancel_at": row.CancelAt}
	_ = recordEvent(db, pid, acct.ID, "addon.cancelled", "saas", payload)
	ctx.EmitWithProject("saas.addon.cancelled", pid, payload)
	if !cancelAt.After(now) {
		if err := a.startAddonGrace(ctx, pid, acct, row); err != nil {
			return nil, err
		}
	}
	return a.addonResponse(ctx, pid, row, nil), nil
}

// removeAddonItem takes the add-on's item off the subscription, at the next
// cycle (no refund) or now (no proration).
func (a *App) removeAddonItem(ctx *sdk.AppCtx, pid string, acct *Account, row *AccountAddon, mode string) error {
	subID := int64PtrValue(acct.SubscriptionID)
	if subID == 0 {
		return nil
	}
	items, err := a.subscriptionItemsWithout(ctx, pid, subID, row.AddonKey)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return errors.New("can't remove the add-on: it is the subscription's only item")
	}
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("subscriptions", "subscription_changes_create", map[string]any{
		"_project_id": pid, "subscription_id": subID, "items": items, "effective_at": mode, "proration_policy": "none", "discount_policy": "preserve",
		"idempotency_key": fmt.Sprintf("saas-addon-remove:%s:%d", row.ID, row.ActivationSeq), "source_app": "saas", "source_ref": "addon:" + row.ID,
	}, &out); err != nil {
		return fmt.Errorf("remove add-on from subscription: %w", err)
	}
	if mode == "immediate" {
		change := unwrapMap(out, "change")
		if strArg(change, "status") != "applied" {
			return a.applyAddonSubscriptionChange(ctx, pid, int64Arg(change, "id"))
		}
	}
	return nil
}

// startAddonGrace stops what the add-on grants; with no grace days it ends
// right away.
func (a *App) startAddonGrace(ctx *sdk.AppCtx, pid string, acct *Account, row *AccountAddon) error {
	plan, err := dbPlanGet(ctx.AppDB(), pid, acct.PlanKey)
	if err != nil {
		return err
	}
	now := addonNow()
	row.Status = AddonGrace
	row.GraceUntil = now.Add(time.Duration(planCancelGraceDays(plan)) * 24 * time.Hour).Format(time.RFC3339)
	if err := dbAccountAddonUpdate(ctx.AppDB(), row); err != nil {
		return err
	}
	if err := a.afterAddonGrantChange(ctx, pid, acct); err != nil {
		_ = recordEvent(ctx.AppDB(), pid, acct.ID, "addon.access_failed", "saas", map[string]any{"addon_key": row.AddonKey, "error": err.Error()})
	}
	_ = recordEvent(ctx.AppDB(), pid, acct.ID, "addon.grace_started", "saas", map[string]any{"addon_key": row.AddonKey, "grace_until": row.GraceUntil})
	if planCancelGraceDays(plan) == 0 {
		return a.endAddonGrace(ctx, pid, acct, row)
	}
	return nil
}

func (a *App) endAddonGrace(ctx *sdk.AppCtx, pid string, acct *Account, row *AccountAddon) error {
	addon, err := dbAddonGet(ctx.AppDB(), pid, row.AddonKey)
	if err != nil {
		return err
	}
	if addon != nil {
		if err := a.runAddonActions(ctx, pid, acct, addon, row, "addon_grace_ended", fmt.Sprintf("grace_ended:%d", row.ActivationSeq)); err != nil {
			row.LastError = safeAddonError(err)
			_ = dbAccountAddonUpdate(ctx.AppDB(), row)
			return err
		}
	}
	row.Status, row.RemovedAt, row.LastError, row.IdempotencyKey = AddonRemoved, addonNow().Format(time.RFC3339), "", ""
	if err := dbAccountAddonUpdate(ctx.AppDB(), row); err != nil {
		return err
	}
	payload := map[string]any{"account_id": acct.ID, "addon_key": row.AddonKey}
	_ = recordEvent(ctx.AppDB(), pid, acct.ID, "addon.grace_ended", "saas", payload)
	ctx.EmitWithProject("saas.addon.grace_ended", pid, payload)
	return nil
}

// runAddons is the add-ons worker: cancelling add-ons whose period ended go
// into grace, grace that ended removes the add-on, and wallet add-ons whose
// period ended are renewed from the wallet (an unpaid renewal starts grace).
func (a *App) runAddons(ctx *sdk.AppCtx) error {
	db := ctx.AppDB()
	now := addonNow().Format(time.RFC3339)
	pidFilter, pidArgs := "", []any{}
	if pid := projectID(ctx, nil); pid != "" {
		pidFilter, pidArgs = " AND project_id=?", []any{pid}
	}
	due, err := dbAccountAddonsQuery(db, `((status='cancelling' AND cancel_at<>'' AND cancel_at<=?)
		OR (status='grace' AND grace_until<>'' AND grace_until<=?)
		OR (status='active' AND payment IN ('wallet','card') AND period_end<>'' AND period_end<=?
		    AND COALESCE(json_extract(pending_json, '$.kind'), '') <> 'renewal'))`+pidFilter+` ORDER BY updated_at LIMIT ?`,
		append(append([]any{now, now, now}, pidArgs...), addonSweepLimit)...)
	if err != nil {
		return err
	}
	for _, row := range due {
		acct, err := dbAccountGet(db, row.ProjectID, row.AccountID)
		if err != nil || acct == nil {
			continue
		}
		switch row.Status {
		case AddonCancelling:
			_ = a.startAddonGrace(ctx, row.ProjectID, acct, row)
		case AddonGrace:
			_ = a.endAddonGrace(ctx, row.ProjectID, acct, row)
		case AddonActive:
			switch {
			case row.Payment == addonPaymentWallet:
				_ = a.renewWalletAddon(ctx, row.ProjectID, acct, row)
			case row.usesInvoiceCard():
				_ = a.renewInvoiceAddon(ctx, row.ProjectID, acct, row)
			default:
				_ = a.rollSubscriptionCardAddon(ctx, row.ProjectID, acct, row)
			}
		}
	}
	return nil
}

// renewWalletAddon charges the full fee for the next period. An account that
// is no longer active, or a wallet that can't pay, starts grace.
func (a *App) renewWalletAddon(ctx *sdk.AppCtx, pid string, acct *Account, row *AccountAddon) error {
	addon, err := dbAddonGet(ctx.AppDB(), pid, row.AddonKey)
	if err != nil || addon == nil {
		return firstErr(err, errors.New("add-on not found"))
	}
	end, err := time.Parse(time.RFC3339, row.PeriodEnd)
	if err != nil {
		return err
	}
	if acct.Status != StatusActive {
		row.CancelAt = row.PeriodEnd
		return a.startAddonGrace(ctx, pid, acct, row)
	}
	a.applyDueDecrease(ctx, pid, acct, addon, row)
	start, next := a.addonPeriod(ctx, pid, acct, end)
	if !next.After(end) {
		start, next = calendarMonth(end)
	}
	amount := addonFeeMicros(row)
	input := walletRef(pid, acct.ID, addon.CreditsUnit)
	input["amount"] = amount
	input["reference"] = fmt.Sprintf("saas/addon/%s/renew/%s", row.ID, start.Format(time.RFC3339))
	input["metadata"] = map[string]any{"kind": "addon_fee", "addon_key": addon.Key, "quantity": row.Quantity, "period_start": start.Format(time.RFC3339), "period_end": next.Format(time.RFC3339), "renewal": true}
	var spend struct {
		Denied bool   `json:"denied"`
		Reason string `json:"reason"`
	}
	if amount > 0 {
		if err := ctx.PlatformAPI().CallAppResult("credits", "credits_spend", input, &spend); err != nil {
			return fmt.Errorf("renew add-on %s: %w", addon.Key, err)
		}
	}
	if spend.Denied {
		row.LastError = "renewal not paid: " + firstNonEmpty(spend.Reason, "no_credit")
		_ = recordEvent(ctx.AppDB(), pid, acct.ID, "addon.renewal_failed", "saas", map[string]any{"addon_key": addon.Key, "reason": spend.Reason, "amount_micros": amount})
		return a.startAddonGrace(ctx, pid, acct, row)
	}
	row.PeriodStart, row.PeriodEnd, row.LastError = start.Format(time.RFC3339), next.Format(time.RFC3339), ""
	if err := dbAccountAddonUpdate(ctx.AppDB(), row); err != nil {
		return err
	}
	_ = recordEvent(ctx.AppDB(), pid, acct.ID, "addon.renewed", "saas", map[string]any{"addon_key": addon.Key, "amount_micros": amount, "period_end": row.PeriodEnd})
	return nil
}

// ─── Listing ─────────────────────────────────────────────────────────

func (a *App) addonResponse(ctx *sdk.AppCtx, pid string, row *AccountAddon, receipt map[string]any) map[string]any {
	view := a.accountAddonView(ctx.AppDB(), pid, row, nil)
	out := map[string]any{"addon": view, "activated": row.Status == AddonActive}
	if link := mapFromAny(row.PaymentLink); row.Status == AddonAwaitingPayment && len(link) > 0 {
		out["checkout_url"] = firstNonEmpty(strArg(link, "url"), strArg(link, "payment_url"), strArg(link, "checkout_url"))
		out["payment_link"] = link
	}
	if row.Status == AddonFailed {
		out["error"] = row.LastError
	}
	if receipt != nil {
		out["receipt"] = receipt
	}
	return out
}

func (a *App) accountAddonView(db *sql.DB, pid string, row *AccountAddon, acctMeta map[string]any) map[string]any {
	b, _ := json.Marshal(row)
	view := map[string]any{}
	_ = json.Unmarshal(b, &view)
	view["price"] = map[string]any{"unit_amount_cents": row.UnitAmountCents, "currency": row.Currency, "quantity": row.Quantity}
	if p := row.pending(); p.Kind != "" {
		pending := map[string]any{"kind": p.Kind, "quantity": p.Quantity}
		if p.At != "" {
			pending["at"] = p.At
		}
		if p.InvoiceID != 0 {
			pending["invoice_id"] = p.InvoiceID
		}
		view["pending"] = pending
	}
	view["rule"] = parseAddonRule(row.Settings)
	if d, _ := dbAddonGet(db, pid, row.AddonKey); d != nil {
		view["name"] = d.Name
		view["category"] = d.Category
		view["description"] = d.Description
		if d.CatalogPriceID != nil {
			view["catalog_price_id"] = *d.CatalogPriceID
		}
		view["definition_metadata"] = mapFromAny(d.Metadata)
		if row.granting() {
			view["features"] = d.Features
			limits := map[string]int64{}
			for k, v := range d.Limits {
				limits[k] = v * max(row.Quantity, 1)
			}
			view["limits"] = limits
		} else {
			view["features"] = []addonFeature{}
			view["limits"] = map[string]int64{}
		}
	}
	if acctMeta == nil {
		if acct, _ := dbAccountGet(db, pid, row.AccountID); acct != nil {
			acctMeta = mapFromAny(acct.Metadata)
		}
	}
	if state := mapFromAny(mapFromAny(acctMeta["addons"])[row.AddonKey]); state != nil {
		view["state"] = state
	}
	return view
}

func (a *App) toolAccountAddonsList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	acct, err := dbAccountGet(db, pid, strArg(args, "account_id"))
	if err != nil || acct == nil {
		return nil, firstErr(err, errors.New("account not found"))
	}
	rows, err := dbAccountAddons(db, pid, acct.ID)
	if err != nil {
		return nil, err
	}
	meta := mapFromAny(acct.Metadata)
	have := map[string]bool{}
	list := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		if r.Status == AddonRemoved && !boolArg(args, "include_removed") {
			continue
		}
		have[r.AddonKey] = r.Status != AddonRemoved
		list = append(list, a.accountAddonView(db, pid, r, meta))
	}
	plan, err := dbPlanGet(db, pid, acct.PlanKey)
	if err != nil {
		return nil, err
	}
	bought := map[string]bool{}
	for k, granting := range have {
		if granting {
			bought[k] = true
		}
	}
	if included, err := planIncludedGranting(db, pid, acct.ID, bought); err == nil {
		for _, g := range included {
			have[g.Addon.Key] = true
			list = append(list, a.accountAddonView(db, pid, g.Row, meta))
		}
	}
	out := map[string]any{"account_id": acct.ID, "plan_key": acct.PlanKey, "addons": list, "count": len(list)}
	if boolArg(args, "available") {
		defs, err := dbAddonsList(db, pid, false)
		if err != nil {
			return nil, err
		}
		available := []map[string]any{}
		for _, d := range defs {
			if have[d.Key] || addonOffered(d, plan) != nil {
				continue
			}
			available = append(available, a.addonView(d))
		}
		out["available"] = available
	}
	return out, nil
}

// addonPlanChange sorts an account's add-ons for a move to target (v0.18.0):
// Keep are card add-ons on the subscription the target offers (their items
// are resent with the plan change), Carry every add-on that stays, Cancel
// those the target doesn't offer (cancelled at period end), Included the
// purchases the target includes (no longer charged).
type addonPlanChange struct {
	Keep     []*AccountAddon
	Carry    []*AccountAddon
	Cancel   []*AccountAddon
	Included []*AccountAddon
}

func planChangeAddons(db *sql.DB, pid, accountID string, target *Plan) (addonPlanChange, error) {
	var out addonPlanChange
	rows, err := dbAccountAddonsQuery(db, `project_id=? AND account_id=? AND status IN ('active','cancelling','awaiting_payment','provisioning')`, pid, accountID)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		d, err := dbAddonGet(db, pid, r.AddonKey)
		if err != nil {
			return out, err
		}
		if r.Status == AddonCancelling {
			continue
		}
		if _, ok := planIncludesAddon(target, r.AddonKey); ok {
			out.Included = append(out.Included, r)
			continue
		}
		if addonOffered(d, target) != nil {
			out.Cancel = append(out.Cancel, r)
			continue
		}
		out.Carry = append(out.Carry, r)
		if r.Payment == addonPaymentCard && !r.usesInvoiceCard() && r.Status == AddonActive {
			out.Keep = append(out.Keep, r)
		}
	}
	return out, nil
}

// planChangeAddonCheck returns the card add-ons whose subscription items must
// be resent with a plan change to target.
func planChangeAddonCheck(db *sql.DB, pid, accountID string, target *Plan) ([]*AccountAddon, error) {
	c, err := planChangeAddons(db, pid, accountID, target)
	return c.Keep, err
}

// settleAddonsAfterPlanChange runs once the account is on target: add-ons
// target doesn't offer are cancelled at the end of their paid period (their
// subscription item already left with the plan change), purchases target
// includes are retired without actions (the plan keeps granting them).
func (a *App) settleAddonsAfterPlanChange(ctx *sdk.AppCtx, pid string, acct *Account, from, target *Plan) {
	db := ctx.AppDB()
	c, err := planChangeAddons(db, pid, acct.ID, target)
	if err != nil {
		return
	}
	now := addonNow()
	for _, r := range c.Included {
		r.Status, r.RemovedAt, r.IdempotencyKey = AddonRemoved, now.Format(time.RFC3339), ""
		r.LastError = "included in plan " + target.Key
		r.setPending(addonPending{})
		if dbAccountAddonUpdate(db, r) == nil {
			_ = recordEvent(db, pid, acct.ID, "addon.included_by_plan", "saas", map[string]any{"addon_key": r.AddonKey, "plan_key": target.Key})
		}
	}
	for _, r := range c.Cancel {
		if r.Status != AddonActive {
			r.Status, r.RemovedAt, r.IdempotencyKey = AddonRemoved, now.Format(time.RFC3339), ""
			_ = dbAccountAddonUpdate(db, r)
			continue
		}
		if addon, err := dbAddonGet(db, pid, r.AddonKey); err == nil && addon != nil {
			if err := a.runAddonActions(ctx, pid, acct, addon, r, "addon_cancelled", fmt.Sprintf("cancelled:%d", r.ActivationSeq)); err != nil {
				_ = recordEvent(db, pid, acct.ID, "addon.action_failed", "saas", map[string]any{"addon_key": r.AddonKey, "event": "addon_cancelled", "error": err.Error()})
			}
		}
		cancelAt := now
		if end, err := time.Parse(time.RFC3339, r.PeriodEnd); err == nil && end.After(now) {
			cancelAt = end
		}
		r.CancelledAt, r.CancelAt, r.Status = now.Format(time.RFC3339), cancelAt.Format(time.RFC3339), AddonCancelling
		r.setPending(addonPending{})
		if err := dbAccountAddonUpdate(db, r); err != nil {
			continue
		}
		payload := map[string]any{"account_id": acct.ID, "addon_key": r.AddonKey, "cancel_at": r.CancelAt, "reason": "plan_change", "plan_key": target.Key}
		_ = recordEvent(db, pid, acct.ID, "addon.cancelled", "saas", payload)
		ctx.EmitWithProject("saas.addon.cancelled", pid, payload)
	}
	// Add-ons the old plan included and the new one doesn't stop granting.
	if from != nil {
		for _, it := range planIncludedAddons(from) {
			if _, still := planIncludesAddon(target, it.Key); !still {
				_ = recordEvent(db, pid, acct.ID, "addon.plan_inclusion_ended", "saas", map[string]any{"addon_key": it.Key, "plan_key": target.Key})
			}
		}
	}
	if len(c.Included)+len(c.Cancel) > 0 || len(planIncludedAddons(from)) > 0 || len(planIncludedAddons(target)) > 0 {
		if err := a.afterAddonGrantChange(ctx, pid, acct); err != nil {
			_ = recordEvent(db, pid, acct.ID, "addon.access_failed", "saas", map[string]any{"error": err.Error()})
		}
	}
}

// toolPlanChangeAddons previews what a move to plan_key does to the
// account's add-ons.
func (a *App) toolPlanChangeAddons(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	acct, err := dbAccountGet(db, pid, strArg(args, "account_id"))
	if err != nil || acct == nil {
		return nil, firstErr(err, errors.New("account not found"))
	}
	target, err := dbPlanGet(db, pid, strArg(args, "plan_key"))
	if err != nil || target == nil {
		return nil, firstErr(err, errors.New("plan not found"))
	}
	c, err := planChangeAddons(db, pid, acct.ID, target)
	if err != nil {
		return nil, err
	}
	keys := func(rows []*AccountAddon) []string {
		out := []string{}
		for _, r := range rows {
			out = append(out, r.AddonKey)
		}
		return out
	}
	included := []string{}
	for _, it := range planIncludedAddons(target) {
		included = append(included, it.Key)
	}
	lost := []string{}
	if from, err := dbPlanGet(db, pid, acct.PlanKey); err == nil {
		for _, it := range planIncludedAddons(from) {
			if _, ok := planIncludesAddon(target, it.Key); !ok {
				lost = append(lost, it.Key)
			}
		}
	}
	return map[string]any{
		"account_id": acct.ID, "from_plan_key": acct.PlanKey, "plan_key": target.Key,
		"carried": keys(c.Carry), "cancelled_at_period_end": keys(c.Cancel), "now_included": keys(c.Included),
		"plan_includes": included, "no_longer_included": lost,
	}, nil
}

// addonItemsForPlanChange returns the active card add-ons' current items to
// resend with a plan change, so they stay on the subscription.
func (a *App) addonItemsForPlanChange(ctx *sdk.AppCtx, pid string, subID int64, keep []*AccountAddon) ([]any, error) {
	if len(keep) == 0 {
		return nil, nil
	}
	want := map[string]bool{}
	for _, r := range keep {
		want[r.AddonKey] = true
	}
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("subscriptions", "subscription_items_list", map[string]any{"_project_id": pid, "subscription_id": subID}, &out); err != nil {
		return nil, fmt.Errorf("subscription items: %w", err)
	}
	items := []any{}
	for _, raw := range sliceFromAny(out["items"]) {
		it := mapFromAny(raw)
		if strArg(it, "status") == "active" && want[strArg(mapFromAny(it["metadata"]), "saas_addon_key")] {
			items = append(items, subscriptionItemInput(it))
		}
	}
	return items, nil
}

func firstNonNil(values ...any) any {
	for _, v := range values {
		if v == nil {
			continue
		}
		if m, ok := v.(map[string]any); ok && m == nil {
			continue
		}
		return v
	}
	return nil
}

func (a *App) addonMCPTools() []sdk.Tool {
	return append([]sdk.Tool{
		{Name: "saas_addon_upsert", Description: "Create or update an add-on accounts can buy on top of their plan. Fields: key ([a-z][a-z0-9_-]{0,39}), name, description, category, catalog_price_id (recurring monthly Catalog price per unit of quantity; empty = free), credits_unit (default usd; the plan's wallet unit), quantity {min, max} (default 1/1), included_usage (same shape as plan metadata.included_usage; x quantity, merged with the plan's allowance per meter), features (feature keys it grants), limits ({feature: amount}, added to the plan's value x quantity), plans (plan keys that can buy it; empty = every plan with a wallet in credits_unit), overage_default, metadata (icon, inputs it asks for...), status (active|archived). Only the fields passed change. Meters: saas_plan_meter_set with addon_key. Actions: saas_plan_action_add with addon_key on addon_activated, addon_cancelled, addon_grace_ended.", InputSchema: schemaObject(map[string]any{
			"key": strSchema(), "name": strSchema(), "description": strSchema(), "category": strSchema(), "catalog_price_id": intSchema(),
			"credits_unit": strSchema(), "quantity": objSchema(), "included_usage": map[string]any{"type": "array"}, "features": map[string]any{"type": "array"},
			"limits": map[string]any{}, "plans": strArraySchema(), "overage_default": objSchema(), "metadata": objSchema(), "status": strSchema(),
		}, []string{"key"}), Handler: a.toolAddonUpsert},
		{Name: "saas_addon_get", Description: "Read an add-on definition with its meters and actions.", InputSchema: schemaObject(map[string]any{"key": strSchema()}, []string{"key"}), Handler: a.toolAddonGet},
		{Name: "saas_addon_list", Description: "List add-on definitions (archived ones with include_archived).", InputSchema: schemaObject(map[string]any{"include_archived": boolSchema()}, nil), Handler: a.toolAddonList},
		{Name: "saas_account_addon_activate", Description: "Add an add-on to an account. payment: wallet (default when priced; the rest of the current period is charged to the Credits wallet now, the full fee each renewal; an empty wallet returns activated:false reason no_credit and activates nothing) or card (an item on the account's subscription, prorated; returns checkout_url when there is something to pay and activates once paid). Runs the add-on's addon_activated actions, then grants its allowance, features and limits. A failed action leaves status failed with error; call again with the same idempotency_key to retry. Buying it again during grace brings it back without re-running actions.", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "addon_key": strSchema(), "quantity": intSchema(), "payment": strSchema(), "args": objSchema(),
			"idempotency_key": strSchema(), "success_url": strSchema(), "cancel_url": strSchema(),
		}, []string{"account_id", "addon_key", "idempotency_key"}), Handler: a.toolAccountAddonActivate},
		{Name: "saas_account_addon_cancel", Description: "Cancel an account's add-on. at_period_end (default true) keeps it until the paid period ends (status cancelling), then the plan's cancel_grace_days of grace (nothing granted, resources kept), then addon_grace_ended actions and removal. Runs addon_cancelled actions now. A card add-on leaves the subscription at the next cycle (no refund).", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "addon_key": strSchema(), "at_period_end": boolSchema(),
		}, []string{"account_id", "addon_key"}), Handler: a.toolAccountAddonCancel},
		{Name: "saas_account_addons_list", Description: "List an account's add-ons: status (provisioning, awaiting_payment, active, failed, cancelling, grace, removed), quantity, price, payment, period, settings, features and limits granted, and state (account metadata.addons.<key>, written by provisioning actions). available: true also lists the add-ons the account's plan can buy.", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "available": boolSchema(), "include_removed": boolSchema(),
		}, []string{"account_id"}), Handler: a.toolAccountAddonsList},
		{Name: "saas_account_charges_list", Description: "One list of what an account was charged, newest first: paid invoices (kind plan, addon for card add-ons, topup for wallet top-ups, with receipt_url) and wallet charges (kind addon for add-on fees, usage grouped per add-on or meter per day). Each row: {at, description, amount_micros, currency, kind, addon_key?, receipt_url?}.", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "since": strSchema(), "limit": intSchema(),
		}, []string{"account_id"}), Handler: a.toolAccountChargesList},
	}, a.addonV018Tools()...)
}
