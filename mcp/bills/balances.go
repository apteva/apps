package main

import (
	"database/sql"
	"errors"
	sdk "github.com/apteva/app-sdk"
	"strings"
)

func requiresW9(ctx *sdk.AppCtx) bool {
	return strings.EqualFold(strings.TrimSpace(configString(ctx, "require_w9_before_payment", "false")), "true")
}

func validatePayment(amount, outstanding int64, requireW9 bool, w9 sql.NullString) error {
	if amount <= 0 {
		return errors.New("payment amount must be positive")
	}
	if amount > outstanding {
		return errors.New("payment exceeds outstanding payable")
	}
	if requireW9 && strings.TrimSpace(w9.String) == "" {
		return errors.New("vendor has no W-9 on file (require_w9_before_payment=true)")
	}
	return nil
}

// Keep the original scalar fields for single-currency callers only.
func dbVendorTotals(db *sql.DB, pid string, vid int64) (map[string]any, error) {
	rows, err := db.Query(`SELECT upper(b.currency),count(*),sum(b.total_cents-`+creditSQL+`),sum(b.amount_paid_cents),sum(`+unpaidBalanceSQL+`)
 FROM bills b WHERE b.project_id=? AND b.vendor_id=? AND b.deleted_at IS NULL
 AND b.status IN ('received','approved','scheduled','paid') GROUP BY upper(b.currency) ORDER BY 1`, pid, vid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []map[string]any{}
	count := 0
	for rows.Next() {
		var cur string
		var n int
		var billed, paid, owed int64
		if err := rows.Scan(&cur, &n, &billed, &paid, &owed); err != nil {
			return nil, err
		}
		groups = append(groups, map[string]any{"currency": cur, "bill_count": n, "billed_cents": billed, "paid_cents": paid, "outstanding_cents": owed})
		count += n
	}
	out := map[string]any{"bill_count": count, "by_currency": groups}
	if len(groups) == 1 {
		for k, v := range groups[0] {
			out[k] = v
		}
	}
	if len(groups) == 0 {
		for _, k := range []string{"billed_cents", "paid_cents", "outstanding_cents"} {
			out[k] = int64(0)
		}
	}
	return out, rows.Err()
}

const creditSQL = "COALESCE((SELECT sum(a.amount_minor) FROM bill_adjustments a WHERE a.bill_id = b.id AND a.kind = 'credit'),0)"
const unpaidBalanceSQL = "max(b.total_cents - b.amount_paid_cents - " + creditSQL + ", 0)"

type adjustmentEntry struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	Amount    int64  `json:"amount_minor"`
	Reason    string `json:"reason"`
	Created   string `json:"created_at"`
	PaymentID int64  `json:"payment_id,omitempty"`
}

func loadAdjustments(db *sql.DB, pid string, b *Bill) error {
	rows, err := db.Query("SELECT id,kind,amount_minor,reason,created_at,coalesce(payment_id,0) FROM bill_adjustments WHERE bill_id=? AND project_id=? ORDER BY id DESC", b.ID, pid)
	if err != nil {
		return err
	}
	defer rows.Close()
	b.Adjustments = nil
	for rows.Next() {
		var a adjustmentEntry
		if err := rows.Scan(&a.ID, &a.Kind, &a.Amount, &a.Reason, &a.Created, &a.PaymentID); err != nil {
			return err
		}
		b.Adjustments = append(b.Adjustments, a)
	}
	return rows.Err()
}

// Bill list and count queries use the table name instead of alias b.
var billBalanceSQL = "CASE WHEN bills.status='void' THEN 0 ELSE " + strings.ReplaceAll(unpaidBalanceSQL, "b.", "bills.") + " END"

// Amounts are positive integer minor units. JSON numbers must round-trip
// exactly rather than silently truncating a fractional payment.
func minorArg(m map[string]any, key string) int64 {
	n := int64Arg(m, key)
	if f, ok := m[key].(float64); ok && (float64(n) != f || f > 9007199254740991) {
		return 0
	}
	return n
}
