package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.18.0 -- changing an add-on's quantity, card add-ons on accounts
// without a subscription (card_mode "invoice"), and add-ons a plan includes.

const (
	cardModeSubscription = "subscription"
	cardModeInvoice      = "invoice"
	addonPaymentIncluded = "included"

	pendingIncrease = "increase"
	pendingDecrease = "decrease"
	pendingRenewal  = "renewal"
)

// addonPending is a change waiting on a payment or on the period's end.
type addonPending struct {
	Kind           string         `json:"kind,omitempty"`
	Quantity       int64          `json:"quantity,omitempty"`
	Previous       int64          `json:"previous,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	ChangeID       int64          `json:"change_id,omitempty"`
	InvoiceID      int64          `json:"invoice_id,omitempty"`
	PeriodStart    string         `json:"period_start,omitempty"`
	PeriodEnd      string         `json:"period_end,omitempty"`
	At             string         `json:"at,omitempty"`
	Link           map[string]any `json:"link,omitempty"`
}

func (r *AccountAddon) pending() addonPending {
	var p addonPending
	_ = json.Unmarshal(r.Pending, &p)
	return p
}

func (r *AccountAddon) setPending(p addonPending) {
	if p.Kind == "" {
		r.Pending = json.RawMessage("{}")
		return
	}
	b, _ := json.Marshal(p)
	r.Pending = b
}

// usesInvoiceCard reports a card add-on billed by SaaS's own invoices.
func (r *AccountAddon) usesInvoiceCard() bool {
	return r.Payment == addonPaymentCard && r.CardMode == cardModeInvoice
}

// ─── One-off invoices ────────────────────────────────────────────────

// addonInvoice creates and finalizes a one-off invoice for an add-on charge.
func (a *App) addonInvoice(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, amountCents int64, currency, description, opKey string, extra map[string]any) (int64, error) {
	customer, err := dbCustomerGet(ctx.AppDB(), pid, acct.CustomerID)
	if err != nil || customer == nil {
		return 0, firstErr(err, errors.New("customer not found"))
	}
	billingCustomerID, _, err := a.ensureBillingCustomer(ctx, pid, customer, map[string]any{})
	if err != nil {
		return 0, err
	}
	meta := map[string]any{"source_app": "saas", "operation_key": opKey, "saas_account_id": acct.ID, "saas_addon_key": addon.Key, "saas_account_addon_id": row.ID}
	for k, v := range extra {
		meta[k] = v
	}
	line := map[string]any{"description": description, "quantity": 1, "unit_price_cents": amountCents}
	var inv map[string]any
	if err := ctx.PlatformAPI().CallAppResult("billing", "invoices_create_from_prepared_lines", map[string]any{
		"_project_id": pid, "customer_id": billingCustomerID, "currency": strings.ToUpper(currency),
		"line_items": []any{line}, "finalize": true, "metadata": meta,
	}, &inv); err != nil {
		return 0, fmt.Errorf("create add-on invoice: %w", err)
	}
	id := int64Arg(unwrapMap(inv, "invoice"), "id")
	if id == 0 {
		return 0, errors.New("Billing returned no add-on invoice id")
	}
	return id, nil
}

// collectOrLink charges the saved card when there is one; otherwise (or
// when the charge can't start) it returns a payment link that saves the
// card for the next periods.
func (a *App) collectOrLink(ctx *sdk.AppCtx, pid string, invoiceID int64, idem string, args map[string]any) (collected bool, link map[string]any, err error) {
	out, cerr := a.collectInvoice(ctx, pid, invoiceID, idem)
	if cerr == nil {
		if status := strArg(mapFromAny(out["collection_attempt"]), "status"); status != "failed" {
			return true, nil, nil
		}
	}
	link, err = a.createPaymentLink(ctx, pid, invoiceID, map[string]any{
		"success_url": strArg(args, "success_url"), "cancel_url": strArg(args, "cancel_url"),
		"save_payment_method": true, "set_default_payment_method": true,
	})
	return false, link, err
}

func periodLabel(start, end string) string {
	s, e := normalizeTime(start), normalizeTime(end)
	if len(s) >= 10 && len(e) >= 10 {
		return s[:10] + " – " + e[:10]
	}
	return ""
}

// activateAddonByInvoice bills a card add-on on an account without a
// subscription: an invoice for the rest of the period, collected from the
// saved card or paid through a link that saves the card. The add-on
// activates on invoice.paid; the worker invoices each next period.
func (a *App) activateAddonByInvoice(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, price addonPrice, args map[string]any) (any, error) {
	db := ctx.AppDB()
	now := addonNow()
	start, end := a.addonPeriod(ctx, pid, acct, now)
	row.CardMode = cardModeInvoice
	row.PeriodStart, row.PeriodEnd = start.Format(time.RFC3339), end.Format(time.RFC3339)
	cents := proratedMicros(price.UnitAmountCents*max(row.Quantity, 1), start, end, now)
	if cents <= 0 {
		return a.completeCardActivation(ctx, pid, acct, addon, row, row.ActivatedAt == "", map[string]any{"payment": addonPaymentCard, "amount_cents": int64(0)})
	}
	desc := addon.Name
	if row.Quantity > 1 {
		desc = fmt.Sprintf("%s × %d", desc, row.Quantity)
	}
	if label := periodLabel(row.PeriodStart, row.PeriodEnd); label != "" {
		desc += " (" + label + ")"
	}
	opKey := fmt.Sprintf("addon:%s:%d", row.ID, row.ActivationSeq)
	invoiceID, err := a.addonInvoice(ctx, pid, acct, addon, row, cents, price.Currency, desc, opKey, nil)
	if err != nil {
		return a.failAddon(ctx, pid, row, err)
	}
	row.InvoiceID = &invoiceID
	collected, link, err := a.collectOrLink(ctx, pid, invoiceID, "saas-"+opKey, args)
	if err != nil {
		return a.failAddon(ctx, pid, row, err)
	}
	row.Status = AddonAwaitingPayment
	row.PaymentLink = json.RawMessage(jsonOrEmpty(link, "{}"))
	if err := dbAccountAddonUpdate(db, row); err != nil {
		return nil, err
	}
	if collected {
		// A saved card may settle at once; otherwise invoice.paid activates.
		if _, err := a.handleAddonInvoicePaid(ctx, pid, invoiceID); err != nil {
			return nil, err
		}
		if fresh, _ := dbAccountAddonByID(db, pid, row.ID); fresh != nil {
			row = fresh
		}
	}
	return a.addonResponse(ctx, pid, row, nil), nil
}

// renewInvoiceAddon invoices the next period of an invoice-billed card
// add-on and charges the saved card. The period advances on invoice.paid; a
// charge that fails starts grace (paying the invoice brings it back).
func (a *App) renewInvoiceAddon(ctx *sdk.AppCtx, pid string, acct *Account, row *AccountAddon) error {
	addon, err := dbAddonGet(ctx.AppDB(), pid, row.AddonKey)
	if err != nil || addon == nil {
		return firstErr(err, errors.New("add-on not found"))
	}
	if acct.Status != StatusActive {
		row.CancelAt = row.PeriodEnd
		return a.startAddonGrace(ctx, pid, acct, row)
	}
	end, err := time.Parse(time.RFC3339, row.PeriodEnd)
	if err != nil {
		return err
	}
	a.applyDueDecrease(ctx, pid, acct, addon, row)
	start, next := calendarMonth(end)
	if !next.After(end) {
		return fmt.Errorf("add-on %s: no next period after %s", row.AddonKey, row.PeriodEnd)
	}
	cents := row.UnitAmountCents * max(row.Quantity, 1)
	if cents <= 0 {
		row.PeriodStart, row.PeriodEnd = start.Format(time.RFC3339), next.Format(time.RFC3339)
		return dbAccountAddonUpdate(ctx.AppDB(), row)
	}
	desc := addon.Name
	if row.Quantity > 1 {
		desc = fmt.Sprintf("%s × %d", desc, row.Quantity)
	}
	ps, pe := start.Format(time.RFC3339), next.Format(time.RFC3339)
	desc += " (" + periodLabel(ps, pe) + ")"
	opKey := fmt.Sprintf("addon:%s:renew:%s", row.ID, ps)
	invoiceID, err := a.addonInvoice(ctx, pid, acct, addon, row, cents, row.Currency, desc, opKey, map[string]any{"saas_addon_renewal": true})
	if err != nil {
		row.LastError = safeAddonError(err)
		_ = dbAccountAddonUpdate(ctx.AppDB(), row)
		return err
	}
	row.setPending(addonPending{Kind: pendingRenewal, InvoiceID: invoiceID, PeriodStart: ps, PeriodEnd: pe})
	if err := dbAccountAddonUpdate(ctx.AppDB(), row); err != nil {
		return err
	}
	out, cerr := a.collectInvoice(ctx, pid, invoiceID, "saas-"+opKey)
	if cerr == nil && strArg(mapFromAny(out["collection_attempt"]), "status") != "failed" {
		_, err := a.handleAddonInvoicePaid(ctx, pid, invoiceID)
		return err
	}
	reason := "card charge failed"
	if cerr != nil {
		reason = safeAddonError(cerr)
	}
	row.LastError = "renewal not paid: " + reason
	_ = recordEvent(ctx.AppDB(), pid, acct.ID, "addon.renewal_failed", "saas", map[string]any{"addon_key": addon.Key, "invoice_id": invoiceID, "amount_cents": cents, "error": reason})
	return a.startAddonGrace(ctx, pid, acct, row)
}

// handlePendingInvoicePaid completes the change waiting on invoiceID: a
// quantity increase or an invoice-billed renewal.
func (a *App) handlePendingInvoicePaid(ctx *sdk.AppCtx, pid string, invoiceID int64) (bool, error) {
	db := ctx.AppDB()
	rows, err := dbAccountAddonsQuery(db, `project_id=? AND json_extract(pending_json, '$.invoice_id')=?`, pid, invoiceID)
	if err != nil || len(rows) == 0 {
		return false, err
	}
	row := rows[0]
	p := row.pending()
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("billing", "invoices_get", map[string]any{"_project_id": pid, "id": invoiceID}, &out); err != nil {
		return true, fmt.Errorf("add-on invoice %d: %w", invoiceID, err)
	}
	if strArg(unwrapMap(out, "invoice"), "status") != "paid" {
		return true, nil
	}
	// Claim the pending change so a replayed invoice.paid applies it once.
	res, err := db.Exec(`UPDATE saas_account_addons SET pending_json='{}', updated_at=CURRENT_TIMESTAMP WHERE project_id=? AND id=? AND json_extract(pending_json, '$.invoice_id')=?`, pid, row.ID, invoiceID)
	if err != nil {
		return true, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return true, nil
	}
	row.Pending = json.RawMessage("{}")
	acct, err := dbAccountGet(db, pid, row.AccountID)
	if err != nil || acct == nil {
		return true, firstErr(err, errors.New("account not found"))
	}
	addon, err := dbAddonGet(db, pid, row.AddonKey)
	if err != nil || addon == nil {
		return true, firstErr(err, errors.New("add-on not found"))
	}
	switch p.Kind {
	case pendingIncrease:
		if p.ChangeID != 0 {
			if err := a.applyAddonSubscriptionChange(ctx, pid, p.ChangeID); err != nil {
				row.LastError = safeAddonError(err)
				_ = dbAccountAddonUpdate(db, row)
				return true, err
			}
		}
		return true, a.applyQuantity(ctx, pid, acct, addon, row, p.Quantity, p.IdempotencyKey)
	case pendingRenewal:
		row.PeriodStart, row.PeriodEnd, row.LastError = p.PeriodStart, p.PeriodEnd, ""
		if row.Status == AddonGrace {
			// Paid during grace: it comes back without re-running actions.
			return true, a.finishAddonActivation(ctx, pid, acct, addon, row, false)
		}
		if err := dbAccountAddonUpdate(db, row); err != nil {
			return true, err
		}
		_ = recordEvent(db, pid, acct.ID, "addon.renewed", "saas", map[string]any{"addon_key": addon.Key, "invoice_id": invoiceID, "period_end": row.PeriodEnd})
	}
	return true, nil
}

// ─── Quantity ────────────────────────────────────────────────────────


// toolAccountAddonUpdate changes an active add-on's quantity. An increase is
// charged now for the rest of the period (wallet, or card: prorated on the
// subscription or a one-off invoice) and applies once paid. A decrease
// applies when the paid period ends, with no refund.
func (a *App) toolAccountAddonUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, acct, row, err := a.loadAccountAddonFor(ctx, args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	idem := strings.TrimSpace(strArg(args, "idempotency_key"))
	if idem == "" {
		return nil, errors.New("idempotency_key required")
	}
	addon, err := dbAddonGet(db, pid, row.AddonKey)
	if err != nil || addon == nil {
		return nil, firstErr(err, errors.New("add-on not found"))
	}
	p := row.pending()
	if p.IdempotencyKey == idem {
		if p.Kind == pendingIncrease && p.InvoiceID != 0 {
			if _, err := a.handlePendingInvoicePaid(ctx, pid, p.InvoiceID); err != nil {
				return nil, err
			}
			row, _ = dbAccountAddonByID(db, pid, row.ID)
		}
		return a.quantityResponse(ctx, pid, row, nil), nil
	}
	if row.Source == "plan" || row.Payment == addonPaymentIncluded {
		return nil, errors.New("add-on " + row.AddonKey + " is included in the plan")
	}
	if row.Status != AddonActive {
		return nil, fmt.Errorf("add-on %s is %s; only an active add-on can change quantity", row.AddonKey, row.Status)
	}
	if p.Kind == pendingIncrease || p.Kind == pendingRenewal {
		return nil, fmt.Errorf("add-on %s has a payment in progress; pay it or wait for it first", row.AddonKey)
	}
	quantity := int64Arg(args, "quantity")
	if quantity < addon.QuantityMin || quantity > addon.QuantityMax || quantity <= 0 {
		return nil, fmt.Errorf("quantity must be between %d and %d", max(addon.QuantityMin, 1), addon.QuantityMax)
	}
	switch {
	case quantity == row.Quantity:
		if p.Kind == pendingDecrease {
			// Undo a scheduled decrease.
			if err := a.scheduleCardQuantity(ctx, pid, acct, addon, row, row.Quantity, "next_cycle", idem); err != nil {
				return nil, err
			}
			row.setPending(addonPending{})
			if err := dbAccountAddonUpdate(db, row); err != nil {
				return nil, err
			}
		}
		return a.quantityResponse(ctx, pid, row, nil), nil
	case quantity < row.Quantity:
		return a.decreaseAddonQuantity(ctx, pid, acct, addon, row, quantity, idem)
	}
	if p.Kind == pendingDecrease {
		row.setPending(addonPending{})
	}
	return a.increaseAddonQuantity(ctx, pid, acct, addon, row, quantity, idem, args)
}

func (a *App) quantityResponse(ctx *sdk.AppCtx, pid string, row *AccountAddon, receipt map[string]any) map[string]any {
	out := map[string]any{"addon": a.accountAddonView(ctx.AppDB(), pid, row, nil), "quantity": row.Quantity}
	if p := row.pending(); p.Kind != "" {
		pending := map[string]any{"kind": p.Kind, "quantity": p.Quantity}
		if p.At != "" {
			pending["at"] = p.At
		}
		if p.InvoiceID != 0 {
			pending["invoice_id"] = p.InvoiceID
		}
		out["pending"] = pending
		if len(p.Link) > 0 {
			out["checkout_url"] = firstNonEmpty(strArg(p.Link, "url"), strArg(p.Link, "payment_url"), strArg(p.Link, "checkout_url"))
			out["payment_link"] = p.Link
		}
	}
	out["updated"] = row.pending().Kind != pendingIncrease
	if receipt != nil {
		out["receipt"] = receipt
	}
	return out
}

func (a *App) decreaseAddonQuantity(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, quantity int64, idem string) (any, error) {
	if row.Payment == addonPaymentFree || row.UnitAmountCents == 0 {
		if err := a.applyQuantity(ctx, pid, acct, addon, row, quantity, idem); err != nil {
			return nil, err
		}
		return a.quantityResponse(ctx, pid, row, nil), nil
	}
	if err := a.scheduleCardQuantity(ctx, pid, acct, addon, row, quantity, "next_cycle", idem); err != nil {
		return nil, err
	}
	row.setPending(addonPending{Kind: pendingDecrease, Quantity: quantity, Previous: row.Quantity, IdempotencyKey: idem, At: row.PeriodEnd})
	if err := dbAccountAddonUpdate(ctx.AppDB(), row); err != nil {
		return nil, err
	}
	return a.quantityResponse(ctx, pid, row, nil), nil
}

// scheduleCardQuantity sets the add-on's subscription item to quantity at the
// next cycle (subscription card add-ons only).
func (a *App) scheduleCardQuantity(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, quantity int64, mode, idem string) error {
	if row.Payment != addonPaymentCard || row.usesInvoiceCard() || int64PtrValue(acct.SubscriptionID) == 0 {
		return nil
	}
	price, err := a.addonCatalogPrice(ctx, pid, int64PtrValue(addon.CatalogPriceID))
	if err != nil {
		return err
	}
	subID := int64PtrValue(acct.SubscriptionID)
	items, err := a.subscriptionItemsWithout(ctx, pid, subID, addon.Key)
	if err != nil {
		return err
	}
	next := *row
	next.Quantity = quantity
	items = append(items, addonSubscriptionItem(addon, &next, price))
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("subscriptions", "subscription_changes_create", map[string]any{
		"_project_id": pid, "subscription_id": subID, "items": items, "effective_at": mode, "proration_policy": "none", "discount_policy": "preserve",
		"idempotency_key": fmt.Sprintf("saas-addon-qty:%s:%s", row.ID, idem), "source_app": "saas", "source_ref": "addon:" + row.ID,
	}, &out); err != nil {
		return fmt.Errorf("change the add-on's quantity on the subscription: %w", err)
	}
	return nil
}

func (a *App) increaseAddonQuantity(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, quantity int64, idem string, args map[string]any) (any, error) {
	db := ctx.AppDB()
	delta := quantity - row.Quantity
	now := addonNow()
	start, err1 := time.Parse(time.RFC3339, row.PeriodStart)
	end, err2 := time.Parse(time.RFC3339, row.PeriodEnd)
	if err1 != nil || err2 != nil {
		start, end = a.addonPeriod(ctx, pid, acct, now)
	}
	switch {
	case row.Payment == addonPaymentFree || row.UnitAmountCents == 0:
		if err := a.applyQuantity(ctx, pid, acct, addon, row, quantity, idem); err != nil {
			return nil, err
		}
		return a.quantityResponse(ctx, pid, row, nil), nil

	case row.Payment == addonPaymentWallet:
		amount := proratedMicros(row.UnitAmountCents*microsPerCent*delta, start, end, now)
		if amount > 0 {
			input := walletRef(pid, acct.ID, addon.CreditsUnit)
			input["amount"] = amount
			input["reference"] = fmt.Sprintf("saas/addon/%s/qty/%s", row.ID, idem)
			input["metadata"] = map[string]any{"kind": "addon_fee", "addon_key": addon.Key, "quantity": delta, "period_start": row.PeriodStart, "period_end": row.PeriodEnd, "quantity_change": true}
			var spend struct {
				Denied         bool   `json:"denied"`
				Reason         string `json:"reason"`
				AvailableAfter int64  `json:"available_after"`
			}
			if err := ctx.PlatformAPI().CallAppResult("credits", "credits_spend", input, &spend); err != nil {
				return nil, fmt.Errorf("credits spend: %w", err)
			}
			if spend.Denied {
				out := addonRefusal(firstNonEmpty(spend.Reason, "no_credit"), "the wallet can't pay for the extra quantity", map[string]any{
					"addon_key": addon.Key, "amount_micros": amount, "unit": addon.CreditsUnit, "available": spend.AvailableAfter,
				})
				delete(out, "activated")
				out["updated"] = false
				return out, nil
			}
		}
		if err := a.applyQuantity(ctx, pid, acct, addon, row, quantity, idem); err != nil {
			return nil, err
		}
		return a.quantityResponse(ctx, pid, row, map[string]any{"payment": addonPaymentWallet, "amount_micros": amount, "unit": addon.CreditsUnit}), nil

	case row.usesInvoiceCard():
		cents := proratedMicros(row.UnitAmountCents*delta, start, end, now)
		if cents <= 0 {
			if err := a.applyQuantity(ctx, pid, acct, addon, row, quantity, idem); err != nil {
				return nil, err
			}
			return a.quantityResponse(ctx, pid, row, nil), nil
		}
		desc := fmt.Sprintf("%s × %d (%s)", addon.Name, delta, periodLabel(row.PeriodStart, row.PeriodEnd))
		opKey := fmt.Sprintf("addon:%s:qty:%s", row.ID, idem)
		invoiceID, err := a.addonInvoice(ctx, pid, acct, addon, row, cents, row.Currency, desc, opKey, map[string]any{"saas_addon_quantity": quantity})
		if err != nil {
			return nil, err
		}
		row.setPending(addonPending{Kind: pendingIncrease, Quantity: quantity, Previous: row.Quantity, IdempotencyKey: idem, InvoiceID: invoiceID})
		if err := dbAccountAddonUpdate(db, row); err != nil {
			return nil, err
		}
		collected, link, err := a.collectOrLink(ctx, pid, invoiceID, "saas-"+opKey, args)
		if err != nil {
			return nil, err
		}
		if !collected {
			p := row.pending()
			p.Link = link
			row.setPending(p)
			if err := dbAccountAddonUpdate(db, row); err != nil {
				return nil, err
			}
		} else if _, err := a.handlePendingInvoicePaid(ctx, pid, invoiceID); err != nil {
			return nil, err
		}
		row, _ = dbAccountAddonByID(db, pid, row.ID)
		return a.quantityResponse(ctx, pid, row, nil), nil

	default: // card on the account's subscription
		price, err := a.addonCatalogPrice(ctx, pid, int64PtrValue(addon.CatalogPriceID))
		if err != nil {
			return nil, err
		}
		subID := int64PtrValue(acct.SubscriptionID)
		if subID == 0 {
			return nil, errors.New("the account has no subscription to change")
		}
		items, err := a.subscriptionItemsWithout(ctx, pid, subID, addon.Key)
		if err != nil {
			return nil, err
		}
		next := *row
		next.Quantity = quantity
		items = append(items, addonSubscriptionItem(addon, &next, price))
		var out map[string]any
		if err := ctx.PlatformAPI().CallAppResult("subscriptions", "subscription_changes_create", map[string]any{
			"_project_id": pid, "subscription_id": subID, "items": items,
			"effective_at": "immediate", "proration_policy": "prorate", "discount_policy": "preserve",
			"idempotency_key": fmt.Sprintf("saas-addon-qty:%s:%s", row.ID, idem), "source_app": "saas", "source_ref": "addon:" + row.ID,
			"defer_apply": true,
		}, &out); err != nil {
			return nil, fmt.Errorf("change the add-on's quantity on the subscription: %w", err)
		}
		change := unwrapMap(out, "change")
		changeID := int64Arg(change, "id")
		if changeID == 0 {
			return nil, errors.New("subscription_changes_create returned no change id")
		}
		proration := mapFromAny(change["proration"])
		if int64Arg(proration, "charge_cents") <= 0 {
			if err := a.applyAddonSubscriptionChange(ctx, pid, changeID); err != nil {
				return nil, err
			}
			if err := a.applyQuantity(ctx, pid, acct, addon, row, quantity, idem); err != nil {
				return nil, err
			}
			return a.quantityResponse(ctx, pid, row, nil), nil
		}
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
			"metadata": map[string]any{"source_app": "saas", "operation_key": "addon:" + row.ID + ":qty:" + idem, "saas_account_id": acct.ID, "saas_addon_key": addon.Key,
				"saas_account_addon_id": row.ID, "saas_addon_quantity": quantity, "subscription_id": subID},
		}, &inv); err != nil {
			return nil, fmt.Errorf("create add-on invoice: %w", err)
		}
		invoiceID := int64Arg(unwrapMap(inv, "invoice"), "id")
		if invoiceID == 0 {
			return nil, errors.New("Billing returned no add-on invoice id")
		}
		link, err := a.createPaymentLink(ctx, pid, invoiceID, map[string]any{"success_url": strArg(args, "success_url"), "cancel_url": strArg(args, "cancel_url")})
		if err != nil {
			return nil, err
		}
		row.setPending(addonPending{Kind: pendingIncrease, Quantity: quantity, Previous: row.Quantity, IdempotencyKey: idem, ChangeID: changeID, InvoiceID: invoiceID, Link: link})
		if err := dbAccountAddonUpdate(db, row); err != nil {
			return nil, err
		}
		return a.quantityResponse(ctx, pid, row, nil), nil
	}
}

// applyQuantity sets the new quantity, runs addon_quantity_changed actions
// and re-grants (allowance, limits).
func (a *App) applyQuantity(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon, quantity int64, idem string) error {
	db := ctx.AppDB()
	previous := row.Quantity
	row.Quantity = quantity
	row.setPending(addonPending{})
	row.LastError = ""
	if err := dbAccountAddonUpdate(db, row); err != nil {
		return err
	}
	if err := a.runAddonActions(ctx, pid, acct, addon, row, "addon_quantity_changed", "quantity:"+idem); err != nil {
		row.LastError = safeAddonError(err)
		_ = dbAccountAddonUpdate(db, row)
		_ = recordEvent(db, pid, acct.ID, "addon.action_failed", "saas", map[string]any{"addon_key": addon.Key, "event": "addon_quantity_changed", "error": row.LastError})
	}
	if err := a.afterAddonGrantChange(ctx, pid, acct); err != nil {
		_ = recordEvent(db, pid, acct.ID, "addon.access_failed", "saas", map[string]any{"addon_key": addon.Key, "error": err.Error()})
	}
	payload := map[string]any{"account_id": acct.ID, "addon_key": addon.Key, "quantity": quantity, "previous_quantity": previous}
	_ = recordEvent(db, pid, acct.ID, "addon.quantity_changed", "saas", payload)
	ctx.EmitWithProject("saas.addon.quantity_changed", pid, payload)
	return nil
}

// applyDueDecrease applies a scheduled decrease once the period it waits on
// has ended (before a renewal is charged).
func (a *App) applyDueDecrease(ctx *sdk.AppCtx, pid string, acct *Account, addon *Addon, row *AccountAddon) {
	p := row.pending()
	if p.Kind != pendingDecrease || p.Quantity <= 0 {
		return
	}
	if p.At != "" && normalizeTime(p.At) > addonNow().UTC().Format(time.RFC3339) {
		return
	}
	_ = a.applyQuantity(ctx, pid, acct, addon, row, p.Quantity, firstNonEmpty(p.IdempotencyKey, "decrease"))
}

// rollSubscriptionCardAddon moves a subscription card add-on to the current
// cycle (Subscriptions renews the item) and applies a scheduled decrease.
func (a *App) rollSubscriptionCardAddon(ctx *sdk.AppCtx, pid string, acct *Account, row *AccountAddon) error {
	addon, err := dbAddonGet(ctx.AppDB(), pid, row.AddonKey)
	if err != nil || addon == nil {
		return firstErr(err, errors.New("add-on not found"))
	}
	a.applyDueDecrease(ctx, pid, acct, addon, row)
	start, end := a.addonPeriod(ctx, pid, acct, addonNow())
	row.PeriodStart, row.PeriodEnd = start.Format(time.RFC3339), end.Format(time.RFC3339)
	return dbAccountAddonUpdate(ctx.AppDB(), row)
}

// ─── Add-ons a plan includes ─────────────────────────────────────────

type includedAddon struct {
	Key      string `json:"key"`
	Quantity int64  `json:"quantity"`
}

// planIncludedAddons parses plan metadata.included_addons: keys, or
// {key, quantity} objects.
func planIncludedAddons(plan *Plan) []includedAddon {
	if plan == nil {
		return nil
	}
	meta := map[string]any{}
	_ = json.Unmarshal(plan.Metadata, &meta)
	var out []includedAddon
	seen := map[string]bool{}
	for _, raw := range sliceFromAny(meta["included_addons"]) {
		var it includedAddon
		switch v := raw.(type) {
		case string:
			it.Key = v
		default:
			m := mapFromAny(v)
			it.Key, it.Quantity = strArg(m, "key"), int64Arg(m, "quantity")
		}
		it.Key = strings.ToLower(strings.TrimSpace(it.Key))
		if it.Key == "" || seen[it.Key] {
			continue
		}
		if it.Quantity <= 0 {
			it.Quantity = 1
		}
		seen[it.Key] = true
		out = append(out, it)
	}
	return out
}

func validateIncludedAddons(db *sql.DB, pid string, meta map[string]any) error {
	raw, ok := meta["included_addons"]
	if !ok || raw == nil {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return errors.New("metadata.included_addons must be a list of add-on keys or {key, quantity}")
	}
	for _, entry := range list {
		key, quantity := "", int64(1)
		switch v := entry.(type) {
		case string:
			key = v
		case map[string]any:
			key = strArg(v, "key")
			if _, has := v["quantity"]; has {
				quantity = int64Arg(v, "quantity")
			}
		default:
			return errors.New("metadata.included_addons entries must be keys or {key, quantity}")
		}
		d, err := dbAddonGet(db, pid, strings.ToLower(strings.TrimSpace(key)))
		if err != nil {
			return err
		}
		if d == nil {
			return fmt.Errorf("metadata.included_addons: add-on %q not found", key)
		}
		if quantity < 1 || quantity > max(d.QuantityMax, 1) {
			return fmt.Errorf("metadata.included_addons: %s quantity must be between 1 and %d", d.Key, max(d.QuantityMax, 1))
		}
	}
	return nil
}

func planIncludesAddon(plan *Plan, key string) (includedAddon, bool) {
	for _, it := range planIncludedAddons(plan) {
		if it.Key == key {
			return it, true
		}
	}
	return includedAddon{}, false
}

// planIncludedGranting returns the add-ons the account's plan includes as
// granting rows (source plan, payment included). An add-on the account
// also bought grants once, from the purchase.
func planIncludedGranting(db *sql.DB, pid, accountID string, bought map[string]bool) ([]grantingAddon, error) {
	acct, err := dbAccountGet(db, pid, accountID)
	if err != nil || acct == nil {
		return nil, err
	}
	plan, err := dbPlanGet(db, pid, acct.PlanKey)
	if err != nil || plan == nil {
		return nil, err
	}
	var out []grantingAddon
	for _, it := range planIncludedAddons(plan) {
		if bought[it.Key] {
			continue
		}
		d, err := dbAddonGet(db, pid, it.Key)
		if err != nil {
			return nil, err
		}
		if d == nil || d.Status != "active" {
			continue
		}
		out = append(out, grantingAddon{Addon: d, Row: includedAddonRow(pid, acct, d, it.Quantity)})
	}
	return out, nil
}

func includedAddonRow(pid string, acct *Account, d *Addon, quantity int64) *AccountAddon {
	return &AccountAddon{
		ProjectID: pid, ID: "plan:" + d.Key, AccountID: acct.ID, AddonKey: d.Key, Quantity: quantity,
		Status: AddonActive, Source: "plan", Payment: addonPaymentIncluded,
		Args: json.RawMessage("{}"), Settings: jsonRawOr(d.OverageDefault, "{}"), Metadata: json.RawMessage("{}"),
		PaymentLink: json.RawMessage("{}"), Pending: json.RawMessage("{}"),
	}
}

func includedAddonsSig(plan *Plan) string {
	b, _ := json.Marshal(planIncludedAddons(plan))
	return string(b)
}

func (a *App) reapplyPlanAddonAccess(ctx *sdk.AppCtx, pid, planKey string) {
	if ctx.PlatformAPI() == nil {
		return
	}
	rows, err := ctx.AppDB().Query(`SELECT id FROM saas_accounts WHERE project_id=? AND plan_key=? AND status=?`, pid, planKey, StatusActive)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		acct, err := dbAccountGet(ctx.AppDB(), pid, id)
		if err != nil || acct == nil {
			continue
		}
		if err := a.afterAddonGrantChange(ctx, pid, acct); err != nil {
			_ = recordEvent(ctx.AppDB(), pid, acct.ID, "addon.access_failed", "saas", map[string]any{"error": err.Error()})
		}
	}
}

// ─── Wallet ──────────────────────────────────────────────────────────

func (a *App) walletAccount(ctx *sdk.AppCtx, args map[string]any) (string, *Account, *Plan, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return "", nil, nil, err
	}
	acct, err := dbAccountGet(ctx.AppDB(), pid, strArg(args, "account_id"))
	if err != nil || acct == nil {
		return "", nil, nil, firstErr(err, errors.New("account not found"))
	}
	plan, err := dbPlanGet(ctx.AppDB(), pid, acct.PlanKey)
	if err != nil {
		return "", nil, nil, err
	}
	if !planHasWallet(plan) {
		return "", nil, nil, fmt.Errorf("plan %s has no wallet", acct.PlanKey)
	}
	if ctx.PlatformAPI() == nil {
		return "", nil, nil, errors.New("platform API unavailable")
	}
	if err := a.ensureAccountWallet(ctx, pid, acct.ID); err != nil {
		return "", nil, nil, err
	}
	return pid, acct, plan, nil
}

// toolAccountWalletTopup starts a paid top-up of the account's wallet (a
// Billing invoice and payment session; the credit lands on invoice.paid).
func (a *App) toolAccountWalletTopup(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, acct, plan, err := a.walletAccount(ctx, args)
	if err != nil {
		return nil, err
	}
	cents := int64Arg(args, "amount_cents")
	if cents <= 0 {
		return nil, errors.New("amount_cents must be positive")
	}
	idem := strings.TrimSpace(strArg(args, "idempotency_key"))
	if idem == "" {
		return nil, errors.New("idempotency_key required")
	}
	customer, err := dbCustomerGet(ctx.AppDB(), pid, acct.CustomerID)
	if err != nil || customer == nil {
		return nil, firstErr(err, errors.New("customer not found"))
	}
	billingCustomerID, _, err := a.ensureBillingCustomer(ctx, pid, customer, map[string]any{})
	if err != nil {
		return nil, err
	}
	unit := prepaidSettingsFor(plan).CreditsUnit
	input := walletRef(pid, acct.ID, unit)
	input["price_cents"] = cents
	input["customer_id"] = billingCustomerID
	input["idempotency_key"] = "saas-topup:" + acct.ID + ":" + idem
	input["description"] = firstNonEmpty(strArg(args, "description"), "Wallet top-up")
	input["save_payment_method"] = boolArgDefault(args, "save_payment_method", true)
	for _, k := range []string{"success_url", "cancel_url", "return_url"} {
		if v := strArg(args, k); v != "" {
			input[k] = v
		}
	}
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("credits", "credits_topup_create", input, &out); err != nil {
		return nil, fmt.Errorf("credits top-up: %w", err)
	}
	session := mapFromAny(out["payment_session"])
	res := map[string]any{"account_id": acct.ID, "topup": out["topup"], "amount_cents": cents, "unit": unit}
	if url := firstNonEmpty(strArg(session, "url"), strArg(unwrapMap(session, "session"), "url"), strArg(session, "checkout_url")); url != "" {
		res["checkout_url"] = url
	}
	if len(session) > 0 {
		res["payment_session"] = session
	}
	return res, nil
}

// toolAccountWalletSettingsSet sets the wallet's low-balance threshold and
// automatic top-up (charged to the saved card when the balance drops below
// the threshold).
func (a *App) toolAccountWalletSettingsSet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, acct, plan, err := a.walletAccount(ctx, args)
	if err != nil {
		return nil, err
	}
	unit := prepaidSettingsFor(plan).CreditsUnit
	input := walletRef(pid, acct.ID, unit)
	changed := false
	if v, ok := args["low_threshold_micros"]; ok && v != nil {
		n := int64Arg(args, "low_threshold_micros")
		if n < 0 {
			return nil, errors.New("low_threshold_micros must not be negative")
		}
		input["low_threshold"] = n
		changed = true
	}
	if raw, ok := args["auto_topup"]; ok && raw != nil {
		at := mapFromAny(raw)
		enabled := boolArg(at, "enabled")
		reload := map[string]any{"enabled": enabled}
		if enabled {
			cents := int64Arg(at, "amount_cents")
			if cents <= 0 {
				return nil, errors.New("auto_topup.amount_cents must be positive")
			}
			customer, err := dbCustomerGet(ctx.AppDB(), pid, acct.CustomerID)
			if err != nil || customer == nil {
				return nil, firstErr(err, errors.New("customer not found"))
			}
			billingCustomerID, _, err := a.ensureBillingCustomer(ctx, pid, customer, map[string]any{})
			if err != nil {
				return nil, err
			}
			input["billing_customer_id"] = billingCustomerID
			reload["price_cents"] = cents
			reload["amount"] = cents * microUnitsPerCent
			if _, has := input["low_threshold"]; !has && int64Arg(at, "below_micros") > 0 {
				input["low_threshold"] = int64Arg(at, "below_micros")
			}
		}
		input["auto_reload"] = reload
		changed = true
	}
	if !changed {
		return nil, errors.New("pass low_threshold_micros or auto_topup")
	}
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("credits", "credits_wallet_update", input, &out); err != nil {
		return nil, fmt.Errorf("credits wallet update: %w", err)
	}
	return map[string]any{"account_id": acct.ID, "unit": unit, "wallet": firstNonNil(out["wallet"], out)}, nil
}

// ─── Tools ───────────────────────────────────────────────────────────

func (a *App) addonV018Tools() []sdk.Tool {
	return []sdk.Tool{
		{Name: "saas_account_addon_settings_set", Description: "Set what happens past an add-on's allowance for one account. mode: pay (charge the wallet; monthly_limit_micros caps that per period, 0 = no cap), ask (refuse with reason approval_required until saas_account_addon_allow), pause (refuse with reason addon_paused). Defaults come from the add-on's overage_default.", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "addon_key": strSchema(), "mode": strSchema(), "monthly_limit_micros": intSchema(),
		}, []string{"account_id", "addon_key"}), Handler: a.toolAccountAddonSettingsSet},
		{Name: "saas_account_addon_allow", Description: "Let usage past an add-on's allowance through for the rest of the current period (or until an RFC3339 time). Switches pause to ask.", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "addon_key": strSchema(), "until": strSchema(),
		}, []string{"account_id", "addon_key"}), Handler: a.toolAccountAddonAllow},
		{Name: "saas_account_addon_update", Description: "Change an active add-on's quantity. An increase is charged now for the rest of the period (wallet; or card: prorated on the subscription, or a one-off invoice charged to the saved card) and applies once paid (checkout_url when the customer has to pay). A decrease applies when the paid period ends, with no refund (pending.at). Runs addon_quantity_changed actions and emits saas.addon.quantity_changed. Same idempotency_key returns the same change.", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "addon_key": strSchema(), "quantity": intSchema(), "idempotency_key": strSchema(), "success_url": strSchema(), "cancel_url": strSchema(),
		}, []string{"account_id", "addon_key", "quantity", "idempotency_key"}), Handler: a.toolAccountAddonUpdate},
		{Name: "saas_account_wallet_topup", Description: "Start a paid top-up of an account's wallet: amount_cents is billed (one-off invoice, VAT applies) and credited when paid. Returns checkout_url. save_payment_method (default true) saves the card for automatic top-ups.", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "amount_cents": intSchema(), "idempotency_key": strSchema(), "description": strSchema(),
			"success_url": strSchema(), "cancel_url": strSchema(), "return_url": strSchema(), "save_payment_method": boolSchema(),
		}, []string{"account_id", "amount_cents", "idempotency_key"}), Handler: a.toolAccountWalletTopup},
		{Name: "saas_account_wallet_settings_set", Description: "Set an account wallet's low_threshold_micros and automatic top-up: auto_topup {enabled, amount_cents, below_micros?}. When the balance drops below the threshold, amount_cents is charged to the saved card and credited. Needs a saved card (a top-up with save_payment_method saves one).", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "low_threshold_micros": intSchema(), "auto_topup": objSchema(),
		}, []string{"account_id"}), Handler: a.toolAccountWalletSettingsSet},
		{Name: "saas_plan_change_addons", Description: "Preview what moving an account to plan_key does to its add-ons: carried (stay, card items move with the plan change), cancelled_at_period_end (the plan doesn't offer them), now_included (the plan includes them; their separate charge stops), and no_longer_included (the current plan includes them, the new one doesn't).", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "plan_key": strSchema(),
		}, []string{"account_id", "plan_key"}), Handler: a.toolPlanChangeAddons},
	}
}
