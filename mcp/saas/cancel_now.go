package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.21.1 -- an account cancelled now closes what is still open.
//
// A cancel at period end lets the paid period run out. A cancel now (an
// explicit immediate cancel, or an account that never paid its first invoice)
// also stops the subscription now and voids the unpaid invoices SaaS created
// for the account, so the customer can no longer pay for an account that is
// gone. Paid invoices are never touched. A payment that still lands on a
// cancelled account does not reactivate it; it is recorded as needing a refund.

const (
	accountCancelVoidReason = "Account cancelled"

	// Commerce operation and checkout status for work closed by an account
	// cancel. Neither is in any claim or recovery set, so nothing retries it.
	commerceStatusCancelled = "cancelled"
	// Commerce operation status for an invoice paid after the account was
	// cancelled. The money needs a refund; access is not restored.
	commerceStatusPaidAfterCancel = "paid_after_cancel"
)

// decideCancelAtPeriodEnd returns whether the account's subscription is
// cancelled at period end (true) or now (false).
//
//   - immediate: now.
//   - an account that never paid its first invoice (no trial): now, as there
//     is no paid period to run out.
//   - a cancel already requested by SaaS for the same subscription: the
//     stored decision, so a retry or reconcile never turns a cancel now into
//     one at period end.
//   - otherwise the plan's cancel_at_period_end setting.
func (a *App) decideCancelAtPeriodEnd(ctx *sdk.AppCtx, pid string, acct *Account, immediate bool) bool {
	if immediate || dbAccountAwaitingFirstPayment(ctx.AppDB(), pid, acct) {
		return false
	}
	if prev := subscriptionCancelState(acct); len(prev) > 0 && int64Arg(prev, "subscription_id") == int64PtrValue(acct.SubscriptionID) {
		if v, ok := prev["at_period_end"]; ok {
			b, _ := v.(bool)
			return b
		}
	}
	return a.accountCancelAtPeriodEnd(ctx, pid, acct)
}

// cancelOverridesPrevious reports whether a cancel now must be sent although
// an earlier cancel already succeeded: the earlier one was at period end.
func cancelOverridesPrevious(prev map[string]any, atPeriodEnd bool) bool {
	return !atPeriodEnd && strArg(prev, "status") == subscriptionCancelDone && boolArg(prev, "at_period_end")
}

// accountInvoiceIDs lists the Billing invoices SaaS created for the account
// that may still be unpaid. Invoices the local projections already show as
// paid or void are left out.
func dbAccountInvoiceIDs(db *sql.DB, pid, accountID string) ([]int64, error) {
	rows, err := db.Query(`
		SELECT invoice_id FROM saas_commerce_operations WHERE project_id=? AND account_id=? AND invoice_id > 0 AND status <> 'paid'
		UNION SELECT invoice_id FROM saas_checkouts WHERE project_id=? AND account_id=? AND invoice_id > 0
		UNION SELECT invoice_id FROM saas_plan_changes WHERE project_id=? AND account_id=? AND invoice_id > 0
		UNION SELECT invoice_id FROM saas_account_addons WHERE project_id=? AND account_id=? AND invoice_id > 0
		UNION SELECT billing_invoice_id FROM saas_credit_checkouts WHERE project_id=? AND account_id=? AND billing_invoice_id > 0
		UNION SELECT invoice_id FROM saas_billing_invoices WHERE project_id=? AND account_id=? AND invoice_id > 0`,
		pid, accountID, pid, accountID, pid, accountID, pid, accountID, pid, accountID, pid, accountID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	closed := map[int64]bool{}
	prow, err := db.Query(`SELECT invoice_id FROM saas_billing_invoices WHERE project_id=? AND account_id=? AND status IN ('paid','void','voided')`, pid, accountID)
	if err != nil {
		return nil, err
	}
	for prow.Next() {
		var id int64
		if err := prow.Scan(&id); err != nil {
			prow.Close()
			return nil, err
		}
		closed[id] = true
	}
	prow.Close()
	out := ids[:0]
	for _, id := range ids {
		if !closed[id] {
			out = append(out, id)
		}
	}
	return out, prow.Err()
}

// closeUnpaidAccountInvoices cancels any payment in progress and voids each
// unpaid SaaS-created invoice of the account, then closes its open checkouts
// and commerce operations. Paid, partly paid and draft invoices are left as
// they are. It stops at the first Billing error so the caller can retry.
func (a *App) closeUnpaidAccountInvoices(ctx *sdk.AppCtx, pid string, acct *Account, actorName string) (map[string]any, error) {
	db := ctx.AppDB()
	ids, err := dbAccountInvoiceIDs(db, pid, acct.ID)
	if err != nil {
		return nil, err
	}
	voided := []int64{}
	skipped := []map[string]any{}
	for _, id := range ids {
		var got struct {
			Found   *bool          `json:"found"`
			Invoice map[string]any `json:"invoice"`
		}
		if err := ctx.PlatformAPI().CallAppResult("billing", "invoices_get", map[string]any{"_project_id": pid, "id": id}, &got); err != nil {
			return nil, fmt.Errorf("read invoice %d: %w", id, err)
		}
		if got.Invoice == nil || (got.Found != nil && !*got.Found) {
			continue
		}
		status := strings.ToLower(strArg(got.Invoice, "status"))
		switch {
		case status == "void" || status == "voided":
			voided = append(voided, id)
			continue
		case status != "open" && status != "uncollectible":
			if status != "paid" {
				skipped = append(skipped, map[string]any{"invoice_id": id, "status": status})
			}
			continue
		case int64Arg(got.Invoice, "amount_paid_cents") != 0:
			skipped = append(skipped, map[string]any{"invoice_id": id, "status": status, "reason": "partially_paid"})
			continue
		}
		var cancelOut map[string]any
		if err := ctx.PlatformAPI().CallAppResult("billing", "invoices_cancel_payment", map[string]any{"_project_id": pid, "invoice_id": id}, &cancelOut); err != nil {
			if strings.Contains(err.Error(), "already succeeded") {
				// The customer paid just now; invoice.paid will record it.
				skipped = append(skipped, map[string]any{"invoice_id": id, "status": "paid", "reason": "payment_succeeded"})
				continue
			}
			return nil, fmt.Errorf("cancel payment on invoice %d: %w", id, err)
		}
		var voidOut map[string]any
		if err := ctx.PlatformAPI().CallAppResult("billing", "invoices_void", map[string]any{
			"_project_id": pid, "invoice_id": id, "reason": accountCancelVoidReason, "actor": actorName,
		}, &voidOut); err != nil {
			return nil, fmt.Errorf("void invoice %d: %w", id, err)
		}
		voided = append(voided, id)
		if inv := mapFromAny(voidOut["invoice"]); len(inv) > 0 {
			_, _ = db.Exec(`UPDATE saas_billing_invoices SET status=?, synced_at=CURRENT_TIMESTAMP WHERE project_id=? AND invoice_id=?`,
				firstNonEmpty(strArg(inv, "status"), "void"), pid, id)
		}
	}
	checkouts, err := dbCloseOpenAccountCommerce(db, pid, acct.ID, voided)
	if err != nil {
		return nil, err
	}
	return map[string]any{"voided_invoice_ids": voided, "skipped_invoices": skipped, "cancelled_checkouts": checkouts}, nil
}

// dbCloseOpenAccountCommerce marks the account's open checkouts and the
// commerce operations of voided invoices (or with no invoice yet) cancelled,
// so recovery never creates or collects a new invoice for the account.
func dbCloseOpenAccountCommerce(db *sql.DB, pid, accountID string, voided []int64) (int64, error) {
	res, err := db.Exec(`UPDATE saas_checkouts SET status=?, last_error='account cancelled', lease_until=NULL, updated_at=CURRENT_TIMESTAMP
		WHERE project_id=? AND account_id=? AND status IN ('pending','processing','awaiting_payment','awaiting_payment_method','failed','payment_failed','setup_expired')`,
		commerceStatusCancelled, pid, accountID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err := db.Exec(`UPDATE saas_accounts SET metadata_json=json_set(metadata_json, '$.checkout_status', ?), updated_at=CURRENT_TIMESTAMP
			WHERE project_id=? AND id=? AND json_extract(metadata_json, '$.checkout_status') IN ('pending','processing','awaiting_payment','awaiting_payment_method','failed','payment_failed','setup_expired')`,
			commerceStatusCancelled, pid, accountID); err != nil {
			return n, err
		}
	}
	if _, err := db.Exec(`UPDATE saas_commerce_operations SET status=?, last_error='account cancelled', lease_until=NULL, updated_at=CURRENT_TIMESTAMP
		WHERE project_id=? AND account_id=? AND status IN ('pending','failed_billing') AND COALESCE(invoice_id,0)=0`,
		commerceStatusCancelled, pid, accountID); err != nil {
		return n, err
	}
	for _, id := range voided {
		if _, err := db.Exec(`UPDATE saas_commerce_operations SET status=?, last_error='account cancelled', lease_until=NULL, updated_at=CURRENT_TIMESTAMP
			WHERE project_id=? AND account_id=? AND invoice_id=? AND status IN ('pending','awaiting_payment','failed_billing','failed_payment','processing_billing','processing_payment')`,
			commerceStatusCancelled, pid, accountID, id); err != nil {
			return n, err
		}
	}
	return n, nil
}

// handlePaidAfterCancel records a payment on a cancelled account's invoice
// without reactivating the account or its subscription. It returns handled
// =false when the account is not cancelled.
func (a *App) handlePaidAfterCancel(ctx *sdk.AppCtx, pid string, op *CommerceOperation, invoice *billingInvoiceProjection) (bool, error) {
	db := ctx.AppDB()
	acct, err := dbAccountGet(db, pid, op.AccountID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if acct == nil || acct.Status != StatusCancelled {
		return false, nil
	}
	switch op.Status {
	case "paid":
		// Paid before the cancel (a redelivered event): nothing to do here.
		return false, nil
	case commerceStatusPaidAfterCancel:
		return true, nil
	}
	if err := persistBillingInvoiceProjection(db, pid, op, invoice); err != nil {
		return true, err
	}
	msg := fmt.Sprintf("invoice %d paid after the account was cancelled; refund needed", int64PtrValue(op.InvoiceID))
	if err := dbCommerceOperationFail(db, pid, op.ID, commerceStatusPaidAfterCancel, msg); err != nil {
		return true, err
	}
	_ = recordEvent(db, pid, acct.ID, "invoice.paid_after_cancel", "billing", map[string]any{
		"invoice_id": int64PtrValue(op.InvoiceID), "subscription_id": op.SubscriptionID, "cycle_id": op.CycleID,
		"amount_paid_cents": invoice.AmountPaidCents, "refund_needed": true,
	})
	return true, nil
}
