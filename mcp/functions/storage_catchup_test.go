package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	tk "github.com/apteva/app-sdk/testkit"
)

// A busy install writes far more than one batch per tick. Each run must keep
// taking short batches until nothing is due or the budget is spent, and report
// the backlog so the next run gets the catch-up budget.
func TestStorageCleanupKeepsUpWithinBudget(t *testing.T) {
	db := historyTestDB(t)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3000; i++ {
		if _, err = tx.Exec(`INSERT INTO function_invocations(id,project_id,function_id,status,trigger_kind,started_at,event_json,response_body,stderr,duration_ms,execution_ms) VALUES(?,'a',1,'ok','http',?,'event','body','console',10,9)`,
			i, fmt.Sprintf("2026-10-%02dT00:00:00Z", 1+i%10)); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	policy := storagePolicy{SummaryDays: 30, SuccessDays: 7, FailureDays: 30, Batch: 32}

	// A budget far too small for 3000 rows: some batches, then a backlog.
	short, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	w, err := maintainInvocationStorage(short, db, policy, now, true, 0)
	cancel()
	if err != nil && w.BudgetExhausted == "" {
		t.Fatal(err)
	}
	if !w.Backlog || w.DetailsExpired == 0 || w.DetailsExpired >= 3000 {
		t.Fatalf("short run=%+v", w)
	}
	// Before 1.27.0 a run expired at most one batch per step.
	if w.Batches < 2 {
		t.Fatalf("one batch per run: %+v", w)
	}
	long, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	w2, err := maintainInvocationStorage(long, db, policy, now, true, 1)
	cancel()
	if err != nil || w2.Backlog || w.DetailsExpired+w2.DetailsExpired != 3000 {
		t.Fatalf("long run=%+v err=%v", w2, err)
	}
	if n := storageScalar(t, db, "SELECT count(*) FROM function_invocations WHERE details_expired=0"); n != 0 {
		t.Fatalf("%d rows still carry details", n)
	}
}

func TestStorageSettingsFromInstallConfig(t *testing.T) {
	// Later tests must not see this install's settings.
	prev := globalCtx
	t.Cleanup(func() { globalCtx = prev })
	t.Setenv("APTEVA_FUNCTIONS_INVOCATION_RETENTION_DAYS", "20")
	t.Setenv("APTEVA_FUNCTIONS_STORAGE_WARN_GIB", "50")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProj), tk.WithConfig(map[string]string{
		"invocation_retention_days": "7",
		"success_details_days":      "0",
		"failure_details_days":      "900", // out of range: falls back to the default
		"storage_warn_gib":          "",    // empty: the environment variable applies
	}))
	mountApp(t, ctx)
	p := invocationStoragePolicy()
	if p.SummaryDays != 7 || p.SuccessDays != 0 || p.FailureDays != 7 || p.WarnGiB != 50 {
		t.Fatalf("policy=%+v", p)
	}
	if p.CatchUpBudgetMS < p.BudgetMS || p.Batch != 128 {
		t.Fatalf("budgets=%+v", p)
	}
}

// errors_only keeps nothing but the summary of a successful call, and every
// detail of a failed one.
func TestErrorsOnlyStoresSuccessAsSummary(t *testing.T) {
	requireBin(t, "node")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProj))
	app := mountApp(t, ctx)
	fn := createFn(t, app, ctx, map[string]any{"name": "ui-api", "store_responses": storeResponsesErrorsOnly,
		"source": `export default async (e)=>{console.log("console-marker"); if (e.fail) throw new Error("boom"); return {rows:[1,2,3]}}`})
	ok, err := invokeFunction(ctx, context.Background(), fn, map[string]any{"q": "event-marker"}, "http")
	if err != nil || ok.Status != "ok" {
		t.Fatalf("ok call: %+v %v", ok, err)
	}
	inv, err := dbGetInvocation(ctx.AppDB(), testProj, ok.InvocationID)
	if err != nil || inv == nil {
		t.Fatal(err)
	}
	if !inv.DetailsExpired || inv.EventJSON != "" || inv.ResponseBody != "" || inv.Stderr != "" || inv.ResponseBytes == 0 || inv.Status != "ok" {
		t.Fatalf("successful record kept details: %+v", inv)
	}
	if n := storageScalar(t, ctx.AppDB(), "SELECT count(*) FROM function_invocation_resources WHERE invocation_id=?", ok.InvocationID); n != 0 {
		t.Fatalf("resources kept: %d", n)
	}
	failed, err := invokeFunction(ctx, context.Background(), fn, map[string]any{"fail": true}, "http")
	if err != nil || failed.Status != "error" {
		t.Fatalf("failed call: %+v %v", failed, err)
	}
	inv, _ = dbGetInvocation(ctx.AppDB(), testProj, failed.InvocationID)
	if inv.DetailsExpired || inv.EventJSON == "" || inv.Error == "" {
		t.Fatalf("failed record lost details: %+v", inv)
	}
}
