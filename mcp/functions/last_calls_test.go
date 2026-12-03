package main

import (
	"context"
	"strings"
	"testing"
)

func TestLastCallsPerFunction(t *testing.T) {
	db := timingTestDB(t)
	last, err := dbLastCalls(context.Background(), db, "a")
	if err != nil {
		t.Fatal(err)
	}
	var want1, want2 string
	if err = db.QueryRow(`SELECT MAX(started_at) FROM function_invocations WHERE function_id=1`).Scan(&want1); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT MAX(started_at) FROM function_invocations WHERE function_id=2`).Scan(&want2); err != nil {
		t.Fatal(err)
	}
	if last["1"] != want1 || last["2"] != want2 || len(last) != 2 {
		t.Fatalf("last=%v want %s %s", last, want1, want2)
	}
	// Another project's function is not listed, and one never called is absent.
	if other, err := dbLastCalls(context.Background(), db, "b"); err != nil || len(other) != 0 {
		t.Fatalf("project b: %v %v", other, err)
	}
	plan := historyPlan(t, db, `SELECT f.id, (SELECT MAX(i.started_at) FROM function_invocations i WHERE i.function_id=f.id AND i.project_id=f.project_id) FROM functions f WHERE f.project_id=?`, "a")
	if !strings.Contains(plan, "COVERING INDEX ix_inv_fn_timing") {
		t.Fatalf("plan: %s", plan)
	}
}
