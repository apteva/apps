package main

import (
	"os"
	"testing"
)

func liveSteps(t *testing.T, a *App, run string) int {
	t.Helper()
	var n int
	if e := a.db.QueryRow(`SELECT count(*) FROM process_step_runs WHERE run_id=? AND state IN (`+liveStepStates+`)`, run).Scan(&n); e != nil {
		t.Fatal(e)
	}
	return n
}

// Cancelling a run closes its running step too, not only the queued ones.
func TestCancelClosesRunningSteps(t *testing.T) {
	a, _, p, r := sequentialSetup(t)
	noteClaim(t, a, p, r)
	if s := stepBy(t, a, r, "research"); s.State != "running" {
		t.Fatal("setup: research not running", s.State)
	}
	if _, e := a.cancelWorkflow(p.ProjectID, "operator", p.ID, r.ID, "brand changed"); e != nil {
		t.Fatal(e)
	}
	if n := liveSteps(t, a, r.ID); n != 0 {
		t.Fatal("live steps after cancel", n)
	}
	s := stepBy(t, a, r, "research")
	if s.State != "cancelled" || s.Error != "brand changed" {
		t.Fatalf("research after cancel: %s %q", s.State, s.Error)
	}
	var events int
	a.db.QueryRow(`SELECT count(*) FROM process_step_events WHERE step_id=? AND state='cancelled'`, s.ID).Scan(&events)
	if events != 1 {
		t.Fatal("cancel event", events)
	}
}

// Migration 032 closes steps left live in runs that ended before the fix.
func TestMigrationClosesStepsOfEndedRuns(t *testing.T) {
	a, _, p, r := sequentialSetup(t)
	noteClaim(t, a, p, r)
	// Old behaviour: the run ended, its claimed step stayed running.
	if _, e := a.db.Exec(`UPDATE process_runs SET state='cancelled' WHERE id=?`, r.ID); e != nil {
		t.Fatal(e)
	}
	before := liveSteps(t, a, r.ID)
	if before == 0 {
		t.Fatal("setup: no live steps")
	}
	sql, e := os.ReadFile("migrations/032_close_steps_of_ended_runs.sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.db.Exec(string(sql)); e != nil {
		t.Fatal(e)
	}
	if n := liveSteps(t, a, r.ID); n != 0 {
		t.Fatal("migration left live steps", n)
	}
}

// A run still going keeps its steps.
func TestMigrationLeavesActiveRuns(t *testing.T) {
	a, _, p, r := sequentialSetup(t)
	noteClaim(t, a, p, r)
	before := liveSteps(t, a, r.ID)
	sql, _ := os.ReadFile("migrations/032_close_steps_of_ended_runs.sql")
	if _, e := a.db.Exec(string(sql)); e != nil {
		t.Fatal(e)
	}
	if liveSteps(t, a, r.ID) != before {
		t.Fatal("migration touched an active run")
	}
}
