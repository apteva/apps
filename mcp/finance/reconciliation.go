package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"github.com/google/uuid"
	"net/http"
	"strings"
)

// Preserve both original bank rows. The prefix distinguishes a classification
// from a synthetic ledger transfer whose two legs are created together.
func matchTransfer(tx *sql.Tx, pid string, one, two int64) error {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM transactions a JOIN transactions b ON a.id=? AND b.id=?
 JOIN accounts x ON x.id=a.account_id JOIN accounts y ON y.id=b.account_id
 WHERE x.project_id=? AND y.project_id=? AND x.id<>y.id AND a.currency=b.currency AND a.amount=-b.amount
 AND a.pending=0 AND b.pending=0 AND a.settlement_kind='' AND b.settlement_kind='' AND a.transfer_id IS NULL AND b.transfer_id IS NULL
 AND ((a.kind='income' AND b.kind='expense') OR (a.kind='expense' AND b.kind='income'))
 AND a.external_id LIKE '%:bank:%' AND b.external_id LIKE '%:bank:%'`, one, two, pid, pid).Scan(&n)
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("select opposite booked bank entries in two accounts of the same currency")
	}
	_, err = tx.Exec("UPDATE transactions SET kind='transfer',transfer_id=?,updated_at=CURRENT_TIMESTAMP WHERE id IN (?,?)", "matched:"+uuid.NewString(), one, two)
	return err
}

func matchExplicitTransfer(tx *sql.Tx, pid string, id int64) error {
	// Require the same explicit own-account description, date and amount.
	var other, n int64
	err := tx.QueryRow(`SELECT COALESCE(MIN(b.id),0),count(*) FROM transactions a JOIN transactions b
 ON a.currency=b.currency AND a.amount=-b.amount AND a.account_id<>b.account_id AND lower(trim(a.payee))=lower(trim(b.payee))
 AND substr(a.posted_at,1,10)=substr(b.posted_at,1,10)
 JOIN accounts x ON x.id=b.account_id WHERE a.id=? AND x.project_id=? AND b.kind IN ('income','expense')
 AND b.external_id LIKE '%:bank:%' AND b.pending=0 AND b.transfer_id IS NULL AND b.settlement_kind=''`, id, pid).Scan(&other, &n)
	if err != nil || n != 1 {
		return err
	}
	return matchTransfer(tx, pid, id, other)
}

func (a *App) handleMatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "POST required", 405)
		return
	}
	var input struct {
		ID, Other int64
		Undo      bool
	}
	if json.NewDecoder(r.Body).Decode(&input) != nil || input.ID <= 0 {
		http.Error(w, "invalid match", 400)
		return
	}
	ctx := globalCtx
	row, err := readTxn(ctx, input.ID)
	if err != nil {
		writeOrErr(w, nil, err)
		return
	}
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		writeOrErr(w, nil, err)
		return
	}
	defer tx.Rollback()
	if input.Undo {
		if !strings.HasPrefix(row.TransferID, "matched:") {
			http.Error(w, "not a matched transfer", 400)
			return
		}
		var res sql.Result
		res, err = tx.Exec(`UPDATE transactions SET transfer_id=NULL,kind=CASE WHEN amount>0 THEN 'income' ELSE 'expense' END,updated_at=CURRENT_TIMESTAMP
 WHERE transfer_id=? AND account_id IN (SELECT id FROM accounts WHERE project_id=?)`, row.TransferID, projectID(ctx))
		if err == nil {
			if n, _ := res.RowsAffected(); n != 2 {
				err = errors.New("transfer pair changed")
			}
		}
	} else {
		err = matchTransfer(tx, projectID(ctx), input.ID, input.Other)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		ctx.Emit("txn.updated", map[string]any{"txn_id": input.ID})
	}
	writeOrErr(w, map[string]bool{"ok": err == nil}, err)
}

// A settlement is an explicit user classification. Evidence from a connected
// project never authorizes a payment, changes a booked amount or copies a payee.
type settlementInput struct {
	ID    int64
	Undo  bool
	Fee   int64
	Items []struct {
		Key, Currency, Kind string
		Amount              int64
	}
}

func (a *App) handleSettlement(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "POST required", 405)
		return
	}
	var input settlementInput
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&input) != nil {
		http.Error(w, "invalid settlement", 400)
		return
	}
	err := classifySettlement(globalCtx, input)
	if err == nil {
		globalCtx.Emit("txn.updated", map[string]any{"txn_id": input.ID})
	}
	writeOrErr(w, map[string]bool{"ok": err == nil}, err)
}

func classifySettlement(ctx *sdk.AppCtx, input settlementInput) error {
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var booked int64
	var currency, prior string
	if err := tx.QueryRow(`SELECT t.amount,t.currency,t.settlement_kind FROM transactions t JOIN accounts a ON t.account_id=a.id
 WHERE t.id=? AND a.project_id=? AND t.pending=0 AND t.kind IN ('income','expense','deposit','withdraw')
 AND COALESCE(t.external_id,'') NOT LIKE '%:balance-reconcile:%'`, input.ID, projectID(ctx)).Scan(&booked, &currency, &prior); err != nil {
		return err
	}
	var kind string
	if input.Undo {
		if prior == "" {
			return errors.New("no linked settlement")
		}
		if _, err := tx.Exec("DELETE FROM settlement_refs WHERE txn_id=?", input.ID); err != nil {
			return err
		}
		input.Fee = 0
	} else {
		const max = 9007199254740991
		if prior != "" || input.Fee < 0 || input.Fee > max || len(input.Items) == 0 || len(input.Items) > 100 {
			return errors.New("invalid or already classified settlement")
		}
		kind = input.Items[0].Kind
		if kind != "income" && kind != "expense" || input.Fee > 0 && (kind != "income" || booked <= 0) {
			return errors.New("fees require a positive income payout")
		}
		var total int64
		for _, item := range input.Items {
			if item.Kind != kind || item.Currency != currency || item.Amount == 0 || item.Amount > max || item.Amount < -max || len(item.Key) == 0 || len(item.Key) > 1024 {
				return errors.New("choose payments of the same type and currency")
			}
			total += item.Amount
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(projectID(ctx)+"\x00"+item.Key)))
			if _, err := tx.Exec("INSERT INTO settlement_refs(txn_id,source_digest) VALUES(?,?)", input.ID, digest); err != nil {
				return errors.New("payment already matched or unavailable")
			}
		}
		if total-input.Fee != booked {
			return errors.New("payments less fees must equal the booked cash movement")
		}
	}
	if _, err := tx.Exec("UPDATE transactions SET settlement_kind=?,processor_fee=?,updated_at=CURRENT_TIMESTAMP WHERE id=?", kind, input.Fee, input.ID); err != nil {
		return err
	}
	return tx.Commit()
}
