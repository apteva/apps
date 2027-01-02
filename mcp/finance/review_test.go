package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAuditPointAfterSale(t *testing.T) {
	ctx := newCtx(t)
	app := &App{}
	account := mustCreateAccount(t, app, ctx, "Broker", "brokerage", "EUR", 10000)
	_, err := ctx.AppDB().Exec(`UPDATE accounts SET opening_at=? WHERE id=?`, "2026-01-01T00:00:00Z", account.ID)
	if err != nil {
		t.Fatal(err)
	}
	instrument := mustCreateInstrument(t, app, ctx, "stock", "ACME", "Acme", "EUR")
	if _, err := app.toolTxnsBuy(ctx, map[string]any{
		"account_id": float64(account.ID), "instrument_id": float64(instrument.ID),
		"quantity": float64(1), "amount": float64(5000), "posted_at": "2026-01-10T12:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolPricesSet(ctx, map[string]any{
		"instrument_id": float64(instrument.ID), "price": float64(6000), "as_of": "2026-02-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolTxnsSell(ctx, map[string]any{
		"account_id": float64(account.ID), "instrument_id": float64(instrument.ID),
		"quantity": float64(1), "amount": float64(7000), "posted_at": "2026-02-20T12:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	result, err := app.toolReportsNetWorth(ctx, map[string]any{"at": "2026-02-10T12:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.(map[string]any)["total"]; got != int64(11000) {
		t.Errorf("before sale got %v want 11000", got)
	}
}
func TestAuditFX(t *testing.T) {
	ctx := newCtx(t)
	app := &App{}
	acc := mustCreateAccount(t, app, ctx, "USD", "cash", "USD", 10000)
	if _, err := ctx.AppDB().Exec("UPDATE accounts SET opening_at='2025-01-01T00:00:00Z' WHERE id=?", acc.ID); err != nil {
		t.Fatal(err)
	}
	for date, rate := range map[string]float64{"2025-01-01": 0.8, "2025-03-01": 0.9} {
		if _, err := app.toolFXSet(ctx, map[string]any{"base": "USD", "quote": "EUR", "as_of": date, "rate": rate}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := app.toolReportsNetWorth(ctx, map[string]any{"series": "daily", "from": "2025-02-01", "to": "2025-02-02"})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.(map[string]any)["points"].([]map[string]any)[0]["total"]; got != int64(8000) {
		t.Errorf("February got %v want 8000", got)
	}
}
func TestAuditTransfer(t *testing.T) {
	ctx := newCtx(t)
	app := &App{}
	for i, amt := range []int64{-10000, 10000} {
		name := fmt.Sprint(i)
		acc := mustCreateAccount(t, app, ctx, name, "cash", "EUR", 20000)
		_, _, err := importBankingTxn(ctx, "teller", 1, bankingLink{Account: acc, ExternalID: name}, bankingTxn{AccountExternalID: name, ExternalID: name, AmountMinor: amt, PostedAt: "2026-01-10T12:00:00Z", Payee: "Transfer between my accounts"}, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	r, err := app.toolReportsCashflow(ctx, map[string]any{"from": "2026-01-01", "to": "2026-02-01"})
	if err != nil {
		t.Fatal(err)
	}
	m := r.(map[string]any)
	if m["total_income"] != int64(0) || m["total_expense"] != int64(0) {
		t.Errorf("internal transfer income %v expense %v want both zero", m["total_income"], m["total_expense"])
	}
}
func TestAuditHistoryTiming(t *testing.T) {
	for _, currency := range []string{"EUR", "USD"} {
		ctx := newCtx(t)
		app := &App{}
		for i := 0; i < 50; i++ {
			mustCreateAccount(t, app, ctx, fmt.Sprint(i), "cash", currency, 10000)
		}
		if _, err := ctx.AppDB().Exec("UPDATE accounts SET opening_at='2025-01-01T00:00:00Z'"); err != nil {
			t.Fatal(err)
		}
		if _, err := app.toolFXSet(ctx, map[string]any{"base": "USD", "quote": "EUR", "as_of": "2025-01-01", "rate": 0.8}); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		for i := 0; i < 5; i++ {
			if _, err := app.toolReportsNetWorth(ctx, map[string]any{"series": "daily", "from": "2025-01-01", "to": "2025-12-31"}); err != nil {
				t.Fatal(err)
			}
		}
		t.Log(currency, time.Since(start)/5)
	}
}

func TestReviewSettlements(t *testing.T) {
	ctx := newCtx(t)
	app := &App{}
	acc := mustCreateAccount(t, app, ctx, "Current", "cash", "EUR", 0)
	add := func(amount int64, kind string) int64 {
		id, err := insertTxn(ctx, txnIn{AccountID: acc.ID, Amount: amount, Currency: "EUR", Kind: kind, PostedAt: "2025-01-10"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	payout := add(9700, "income")
	refund := add(2000, "income")
	add(-12000, "expense")
	var in settlementInput
	request := func(body string) error {
		in = settlementInput{}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			t.Fatal(err)
		}
		return classifySettlement(ctx, in)
	}
	body := func(id int64) string {
		return fmt.Sprintf(`{"id":%d,"fee":300,"items":[{"kind":"income","amount":7000,"key":"p1-1","currency":"EUR"},{"kind":"income","amount":3000,"key":"p2-1","currency":"EUR"}]}`, id)
	}
	if err := request(body(refund)); err == nil {
		t.Fatal("mismatch accepted")
	}
	if err := request(body(payout)); err != nil {
		t.Fatal(err)
	}
	if err := request(body(payout)); err == nil {
		t.Fatal("duplicate accepted")
	}
	if err := request(fmt.Sprintf(`{"id":%d,"items":[{"kind":"expense","amount":2000,"key":"p2-1","currency":"EUR"}]}`, refund)); err == nil {
		t.Fatal("same reference used twice")
	}
	if err := request(fmt.Sprintf(`{"id":%d,"items":[{"kind":"expense","amount":2000,"key":"refund","currency":"EUR"}]}`, refund)); err != nil {
		t.Fatal(err)
	}
	out, err := app.toolReportsCashflow(ctx, map[string]any{"from": "2025-01-01", "to": "2025-02-01"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["total_income"] != int64(10000) || m["total_expense"] != int64(-10300) || m["net"] != int64(-300) || mustCashBalance(ctx, acc.ID, 0) != -300 {
		t.Fatal(m)
	}
	spent, err := computeSpent(ctx, 0, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC), "EUR", rateBook{})
	if err != nil || spent != 10300 {
		t.Fatal(spent, err)
	}
	if err := classifySettlement(ctx, settlementInput{ID: payout, Undo: true}); err != nil {
		t.Fatal(err)
	}
	if err := request(body(payout)); err != nil {
		t.Fatal(err)
	}
}

func TestReviewMoneyAndPages(t *testing.T) {
	for _, s := range []string{"12.3456", "12abc", "1,234", "90071992547409.92", "8.9.9"} {
		if _, err := parseMoneyToMinor(s); err == nil {
			t.Fatal(s)
		}
	}
	if _, err := checkedBankPage("plaid", "a", map[string]any{"total_transactions": float64(2), "transactions": []any{}}); err == nil {
		t.Fatal("accepted incomplete page")
	}
	ctx := newCtx(t)
	app := &App{}
	acc := mustCreateAccount(t, app, ctx, "Current", "cash", "EUR", 0)
	for i := 0; i < 201; i++ {
		if _, err := insertTxn(ctx, txnIn{AccountID: acc.ID, Amount: 1, Currency: "EUR", Kind: "income", PostedAt: "2025-01-10"}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := app.toolTxnsList(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows := out.(map[string]any)["transactions"].([]Transaction)
	if len(rows) != 200 {
		t.Fatal(len(rows))
	}
	out, err = app.toolTxnsList(ctx, map[string]any{"before": rows[199].PostedAt, "before_id": float64(rows[199].ID)})
	if err != nil {
		t.Fatal(err)
	}
	rest := out.(map[string]any)["transactions"].([]Transaction)
	if len(rest) != 1 || rest[0].ID >= rows[199].ID {
		t.Fatal(rest)
	}
}

func TestReviewTradeDeletion(t *testing.T) {
	ctx := newCtx(t)
	app := &App{}
	acc := mustCreateAccount(t, app, ctx, "Broker", "brokerage", "EUR", 0)
	ins := mustCreateInstrument(t, app, ctx, "stock", "DEMO", "Demo", "EUR")
	args := map[string]any{"account_id": float64(acc.ID), "instrument_id": float64(ins.ID), "quantity": float64(2), "amount": float64(10000), "posted_at": "2025-01-01", "fee": float64(50)}
	buy, err := app.toolTxnsBuy(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	args["posted_at"] = "2025-02-01"
	args["quantity"] = float64(1)
	sale, err := app.toolTxnsSell(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	remove := func(row any) error {
		_, err := app.toolTxnsDelete(ctx, map[string]any{"id": float64(row.(Transaction).ID)})
		return err
	}
	if remove(buy) == nil {
		t.Fatal("removed dependent buy")
	}
	if err := remove(sale); err != nil {
		t.Fatal(err)
	}
	if err := remove(buy); err != nil {
		t.Fatal(err)
	}
	if got := mustCashBalance(ctx, acc.ID, 0); got != 0 {
		t.Fatal(got)
	}
}

func TestReviewLargePortfolio(t *testing.T) {
	if testing.Short() {
		t.Skip("large synthetic portfolio")
	}
	ctx := newCtx(t)
	app := &App{}
	acc := mustCreateAccount(t, app, ctx, "Current", "cash", "EUR", 0)
	db := ctx.AppDB()
	_, err := db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<100000)
 INSERT INTO transactions(account_id,posted_at,kind,amount,currency)
 SELECT ?,strftime('%Y-%m-%dT%H:%M:%SZ','2025-01-01',printf('+%d seconds',i)),'income',1,'EUR' FROM n`, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<500)
 INSERT INTO instruments(project_id,kind,symbol,name,quote_currency)
 SELECT 'test-proj','fund','F'||i,'Fund '||i,'USD' FROM n`)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO holdings(account_id,instrument_id,quantity) SELECT 1,id,1 FROM instruments`,
		`INSERT INTO prices(instrument_id,as_of,price,source) SELECT id,'2025-01-01T00:00:00Z',100,'manual' FROM instruments`,
		`INSERT INTO fx_rates(base,quote,as_of,rate) VALUES('USD','EUR','2025-01-01',0.8)`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	out, err := app.toolAccountsList(ctx, map[string]any{"overview": true})
	if err != nil {
		t.Fatal(err)
	}
	got := out.(map[string]any)["allocation"].(map[string]any)["total"]
	if got != int64(140000) {
		t.Fatal(got)
	}
	t.Log("portfolio snapshot", time.Since(start))
	start = time.Now()
	hist, err := app.toolReportsNetWorth(ctx, map[string]any{"series": "daily", "from": "2025-01-01", "to": "2025-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	points := hist.(map[string]any)["points"].([]map[string]any)
	if len(points) != 365 || points[364]["total"] != got {
		t.Fatal("history mismatch")
	}
	t.Log("365 samples", time.Since(start))
}

func TestReviewBankChangesAndTransferUndo(t *testing.T) {
	ctx := newCtx(t)
	app := &App{}
	left := mustCreateAccount(t, app, ctx, "Current", "cash", "EUR", 0)
	right := mustCreateAccount(t, app, ctx, "Savings", "cash", "EUR", 0)
	add := func(acc Account, amt int64) error {
		_, _, err := importBankingTxn(ctx, "teller", 1, bankingLink{Account: acc, ExternalID: acc.Name}, bankingTxn{AccountExternalID: acc.Name, ExternalID: "same", PostedAt: "2025-01-01", AmountMinor: amt, Payee: "Transfer"}, false)
		return err
	}
	if err := add(left, -100); err != nil {
		t.Fatal(err)
	}
	if err := add(left, -200); err == nil {
		t.Fatal("ignored provider correction")
	}
	if err := add(right, 100); err != nil {
		t.Fatal(err)
	}
	out, err := app.toolTxnsList(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows := out.(map[string]any)["transactions"].([]Transaction)
	if len(rows) != 2 || rows[0].Kind == "transfer" {
		t.Fatal(rows)
	}
	body := func(undo bool) string {
		return fmt.Sprintf(`{"id":%d,"other":%d,"undo":%t}`, rows[0].ID, rows[1].ID, undo)
	}
	for _, undo := range []bool{false, true} {
		rec := httptest.NewRecorder()
		app.handleMatch(rec, httptest.NewRequest("POST", "/txns/match", strings.NewReader(body(undo))))
		if rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
		row, err := readTxn(ctx, rows[0].ID)
		if err != nil || (row.Kind == "transfer") == undo {
			t.Fatal(row, err)
		}
		if mustCashBalance(ctx, left.ID, 0) != -100 || mustCashBalance(ctx, right.ID, 0) != 100 {
			t.Fatal("changed cash")
		}
	}
}
