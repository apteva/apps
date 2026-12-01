package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func timingTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := historyTestDB(t)
	if err := migrateTimingIndexes(context.Background(), db, nil); err != nil {
		t.Fatal(err)
	}
	// A populated project, so the planner chooses as it would on a real install.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 3000; i++ {
		started := base.Add(time.Duration(i) * 15 * time.Minute).Format(time.RFC3339Nano)
		if _, err = tx.Exec(`INSERT INTO function_invocations(project_id,function_id,started_at,finished_at,status,trigger_kind,duration_ms,execution_ms,queue_ms,response_body)
			VALUES('a',?,?,?,'ok','http',?,?,?,?)`, 1+i%2, started, started, i%500, i%400, i%7, strings.Repeat("x", 6000)); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("ANALYZE"); err != nil {
		t.Fatal(err)
	}
	return db
}

func timingFilter(fid int64, sort string) performanceFilter {
	return performanceFilter{
		Since: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), Until: time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC),
		FunctionID: fid, Sort: sort, Limit: 25,
	}
}

func TestTimingIndexesReplaceOldIndexes(t *testing.T) {
	db := timingTestDB(t)
	names := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='function_invocations'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err = rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names[n] = true
	}
	rows.Close()
	if !names["ix_inv_fn_timing"] || !names["ix_inv_proj_timing"] || names["ix_inv_fn"] || names["ix_inv_proj"] {
		t.Fatalf("indexes: %v", names)
	}
	// Running again is a no-op.
	if err = migrateTimingIndexes(context.Background(), db, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPerformanceQueriesUseCoveringTimingIndexes(t *testing.T) {
	db := timingTestDB(t)
	for _, sort := range []string{"duration_ms", "execution_ms", "queue_ms"} {
		for _, fid := range []int64{0, 1} {
			want := "COVERING INDEX ix_inv_proj_timing"
			if fid != 0 {
				want = "COVERING INDEX ix_inv_fn_timing"
			}
			f := timingFilter(fid, sort)
			query, args := slowInvocationsQuery("a", f)
			if plan := historyPlan(t, db, query, args...); !strings.Contains(plan, want) {
				t.Fatalf("slow %s fn=%d: want %s\n%s", sort, fid, want, plan)
			}
			// Project-wide, a skip-scan over the function index is also index-only.
			plan := historyPlan(t, db, performanceReportQuery(f), append(f.queryArgs("a"), "a")...)
			covered := strings.Contains(plan, want) || fid == 0 && strings.Contains(plan, "COVERING INDEX ix_inv_fn_timing")
			if !covered || strings.Contains(plan, "USING INDEX ix_inv") {
				t.Fatalf("report fn=%d: want %s\n%s", fid, want, plan)
			}
		}
	}
	// Filtered by status and paged by cursor, the page is still picked from the index.
	f := timingFilter(1, "duration_ms")
	f.Status = "ok"
	f.Cursor = &slowCallCursor{Value: 100, ID: 50}
	query, args := slowInvocationsQuery("a", f)
	if plan := historyPlan(t, db, query, args...); !strings.Contains(plan, "COVERING INDEX ix_inv_fn_timing") {
		t.Fatalf("filtered: %s", plan)
	}
}

func TestSlowInvocationsResultsUnchangedByFunctionFilter(t *testing.T) {
	db := timingTestDB(t)
	all, err := dbSlowInvocations(context.Background(), db, "a", timingFilter(0, "duration_ms"))
	if err != nil {
		t.Fatal(err)
	}
	one, err := dbSlowInvocations(context.Background(), db, "a", timingFilter(1, "duration_ms"))
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Invocations) != 25 || len(one.Invocations) != 25 || all.NextCursor == "" {
		t.Fatalf("pages: %d %d", len(all.Invocations), len(one.Invocations))
	}
	prev := int64(1 << 62)
	for _, inv := range one.Invocations {
		if inv.FunctionID != 1 || inv.DurationMS > prev || inv.FunctionName != "first" {
			t.Fatalf("row: %+v", inv)
		}
		prev = inv.DurationMS
	}
	report, err := dbFunctionPerformance(context.Background(), db, "a", timingFilter(2, "calls"))
	if err != nil || len(report.Functions) != 1 || report.Functions[0].FunctionID != 2 {
		t.Fatalf("report: %+v %v", report, err)
	}
}

func TestPerformanceQueryTimeout(t *testing.T) {
	ctx, cancel := performanceQueryContext(context.Background())
	deadline, _ := ctx.Deadline()
	cancel()
	if left := time.Until(deadline); left > performanceQueryLimit || left < performanceQueryLimit-time.Second {
		t.Fatalf("default limit: %v", left)
	}
	parent, cancelParent := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelParent()
	ctx, cancel = performanceQueryContext(parent)
	deadline, _ = ctx.Deadline()
	cancel()
	if left := time.Until(deadline); left > 2*time.Second {
		t.Fatalf("not under caller deadline: %v", left)
	}

	expired, cancelExpired := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancelExpired()
	<-expired.Done()
	if err := performanceQueryError(expired, errors.New("interrupted (9)")); !errors.Is(err, errQueryTooSlow) || !strings.Contains(err.Error(), "name a function") {
		t.Fatalf("deadline error: %v", err)
	}
	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if err := performanceQueryError(canceled, fmt.Errorf("interrupted")); errors.Is(err, errQueryTooSlow) {
		t.Fatal("cancellation reported as too slow")
	}
	db := timingTestDB(t)
	short, cancelShort := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancelShort()
	<-short.Done()
	if _, err := dbSlowInvocations(short, db, "a", timingFilter(0, "duration_ms")); err == nil {
		t.Fatal("expired caller ran the query")
	}
}
