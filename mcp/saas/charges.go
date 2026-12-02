package main

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.17.0 -- one list of what an account was charged: paid Billing
// invoices (plan, card add-ons, wallet top-ups) and wallet charges from
// Credits (add-on fees paid from the wallet, and usage grouped per add-on or
// meter per day). Amounts are micro-units of the currency.

const chargesDefaultLimit = 100

func dbAccountAddonCount(db *sql.DB, pid, accountID string) (int, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM saas_account_addons WHERE project_id=? AND account_id=?`, pid, accountID).Scan(&n)
	return n, err
}

type chargeRow struct {
	At           string `json:"at"`
	Description  string `json:"description"`
	AmountMicros int64  `json:"amount_micros"`
	Currency     string `json:"currency"`
	Kind         string `json:"kind"`
	AddonKey     string `json:"addon_key,omitempty"`
	Quantity     int64  `json:"quantity,omitempty"`
	ReceiptURL   string `json:"receipt_url,omitempty"`
	InvoiceID    int64  `json:"invoice_id,omitempty"`
}

func (a *App) toolAccountChargesList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	if ctx.PlatformAPI() == nil {
		return nil, errors.New("platform API unavailable")
	}
	db := ctx.AppDB()
	acct, err := dbAccountGet(db, pid, strArg(args, "account_id"))
	if err != nil || acct == nil {
		return nil, firstErr(err, errors.New("account not found"))
	}
	since := strings.TrimSpace(strArg(args, "since"))
	if since != "" {
		t, err := time.Parse(time.RFC3339, since)
		if err != nil {
			return nil, errors.New("since must be an RFC3339 time")
		}
		since = t.UTC().Format(time.RFC3339)
	}
	limit := int(int64Arg(args, "limit"))
	if limit <= 0 || limit > 500 {
		limit = chargesDefaultLimit
	}
	addonNames := map[string]string{}
	if defs, err := dbAddonsList(db, pid, true); err == nil {
		for _, d := range defs {
			addonNames[d.Key] = d.Name
		}
	}
	var rows []chargeRow
	var warnings []string
	invoices, err := a.invoiceCharges(ctx, pid, acct, addonNames)
	if err != nil {
		warnings = append(warnings, err.Error())
	}
	rows = append(rows, invoices...)
	plan, err := dbPlanGet(db, pid, acct.PlanKey)
	if err != nil {
		return nil, err
	}
	if planHasWallet(plan) {
		wallet, err := a.walletCharges(ctx, pid, acct, prepaidSettingsFor(plan).CreditsUnit, addonNames)
		if err != nil {
			warnings = append(warnings, err.Error())
		}
		rows = append(rows, wallet...)
	}
	filtered := rows[:0]
	for _, r := range rows {
		if since == "" || normalizeTime(r.At) >= since {
			filtered = append(filtered, r)
		}
	}
	sort.SliceStable(filtered, func(i, j int) bool { return normalizeTime(filtered[i].At) > normalizeTime(filtered[j].At) })
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	out := map[string]any{"account_id": acct.ID, "charges": filtered, "count": len(filtered)}
	if len(warnings) > 0 {
		out["warnings"] = warnings
	}
	return out, nil
}

// normalizeTime turns "2006-01-02 15:04:05" (SQLite) into RFC3339 so rows
// from different apps sort together.
func normalizeTime(s string) string {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return s
}

// invoiceCharges lists the account's paid Billing invoices.
func (a *App) invoiceCharges(ctx *sdk.AppCtx, pid string, acct *Account, addonNames map[string]string) ([]chargeRow, error) {
	customer, err := dbCustomerGet(ctx.AppDB(), pid, acct.CustomerID)
	if err != nil || customer == nil || int64PtrValue(customer.BillingCustomerID) == 0 {
		return nil, err
	}
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("billing", "invoices_search", map[string]any{
		"_project_id": pid, "customer_id": int64PtrValue(customer.BillingCustomerID), "limit": 200,
	}, &out); err != nil {
		return nil, fmt.Errorf("billing invoices: %w", err)
	}
	var rows []chargeRow
	for _, raw := range sliceFromAny(out["invoices"]) {
		inv := mapFromAny(raw)
		if strArg(inv, "status") != "paid" {
			continue
		}
		meta := mapFromAny(inv["metadata"])
		// Invoices of another account of the same customer are left out.
		if id := strArg(meta, "saas_account_id"); id != "" && id != acct.ID {
			continue
		}
		row := chargeRow{
			At:           firstNonEmpty(strArg(inv, "paid_at"), strArg(inv, "finalized_at"), strArg(inv, "created_at")),
			AmountMicros: int64Arg(inv, "total_cents") * microsPerCent,
			Currency:     strings.ToLower(strArg(inv, "currency")),
			ReceiptURL:   strArg(inv, "external_url"),
			InvoiceID:    int64Arg(inv, "id"),
			Kind:         "plan",
		}
		switch {
		case strArg(meta, "saas_addon_key") != "":
			row.Kind, row.AddonKey = "addon", strArg(meta, "saas_addon_key")
			row.Description = firstNonEmpty(addonNames[row.AddonKey], row.AddonKey)
		case strArg(meta, "source") == "credits":
			row.Kind, row.Description = "topup", "Wallet top-up"
		case strArg(meta, "saas_plan_change_id") != "":
			row.Description = "Plan change"
		default:
			row.Description = firstInvoiceLine(inv)
		}
		if row.Description == "" {
			row.Description = "Invoice " + strArg(inv, "number")
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func firstInvoiceLine(inv map[string]any) string {
	for _, raw := range sliceFromAny(inv["line_items"]) {
		if d := strArg(mapFromAny(raw), "description"); d != "" {
			return d
		}
	}
	return ""
}

// walletCharges lists committed wallet holds: add-on fees one by one, usage
// grouped per add-on (or meter) per day.
func (a *App) walletCharges(ctx *sdk.AppCtx, pid string, acct *Account, unit string, addonNames map[string]string) ([]chargeRow, error) {
	input := walletRef(pid, acct.ID, unit)
	input["status"] = "committed"
	input["limit"] = 200
	var out struct {
		Holds []struct {
			ID        int64          `json:"id"`
			Committed int64          `json:"committed"`
			Metadata  map[string]any `json:"metadata"`
			CreatedAt string         `json:"created_at"`
			SettledAt string         `json:"settled_at"`
		} `json:"holds"`
	}
	if err := ctx.PlatformAPI().CallAppResult("credits", "credits_holds_list", input, &out); err != nil {
		return nil, fmt.Errorf("wallet charges: %w", err)
	}
	var rows []chargeRow
	type dayKey struct{ day, addon, meter string }
	usage := map[dayKey]*chargeRow{}
	for _, h := range out.Holds {
		if h.Committed <= 0 {
			continue
		}
		at := firstNonEmpty(h.SettledAt, h.CreatedAt)
		addonKey := strArg(h.Metadata, "addon_key")
		if strArg(h.Metadata, "kind") == "addon_fee" {
			desc := firstNonEmpty(addonNames[addonKey], addonKey)
			if q := int64Arg(h.Metadata, "quantity"); q > 1 {
				desc = fmt.Sprintf("%s × %d", desc, q)
			}
			rows = append(rows, chargeRow{At: at, Description: desc, AmountMicros: h.Committed, Currency: unit, Kind: "addon", AddonKey: addonKey})
			continue
		}
		meter := strArg(h.Metadata, "meter")
		day := normalizeTime(at)
		if len(day) >= 10 {
			day = day[:10]
		}
		k := dayKey{day: day, addon: addonKey, meter: meter}
		r := usage[k]
		if r == nil {
			name := firstNonEmpty(addonNames[addonKey], addonKey)
			desc := "Usage"
			switch {
			case name != "":
				desc = name + " usage"
			case meter != "":
				desc = meter + " usage"
			}
			r = &chargeRow{Description: desc, Currency: unit, Kind: "usage", AddonKey: addonKey}
			usage[k] = r
		}
		r.AmountMicros += h.Committed
		r.Quantity++
		if t := normalizeTime(at); r.Quantity == 1 || t > r.At {
			r.At = t
		}
	}
	for _, r := range usage {
		r.Description = fmt.Sprintf("%s (%d requests)", r.Description, r.Quantity)
		rows = append(rows, *r)
	}
	return rows, nil
}
