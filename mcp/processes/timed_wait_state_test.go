package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A recheck of in-flight work seconds away is not a wait: the worker keeps the
// step running and paces on its own thread instead of being released.
func TestShortTimerWaitIsRefusedAndStepStaysRunningOnSameWorker(t *testing.T) {
	a, f, p, r := sequentialSetup(t)
	s := stepBy(t, a, r, "research")
	actor := fmt.Sprintf("agent:%d:%s", s.Executor.AgentID, s.ThreadID)
	wake := time.Now().UTC().Add(20 * time.Second).Format(time.RFC3339Nano)
	_, err := a.stepAction(p.ProjectID, actor, p.ID, r.ID, s.ID, "step_update", map[string]any{"state": "waiting", "output": "actor run 9434 accepted", "outcome": "actor 9434 running", "wait": map[string]any{"kind": "timer", "wake_at": wake}})
	if err == nil || !strings.Contains(err.Error(), "keep this step running") || !strings.Contains(err.Error(), "pace(sleep") {
		t.Fatal("short timer was not refused with the keep-running guidance", err)
	}
	saved := stepBy(t, a, r, s.Key)
	if saved.State == "waiting" || saved.State == "blocked" || saved.DeliverySuspended || saved.Wait != nil {
		t.Fatalf("refused timer still parked the step: %+v", saved)
	}
	raw, err := a.stepAction(p.ProjectID, actor, p.ID, r.ID, s.ID, "step_update", map[string]any{"state": "running", "progress": float64(30), "output": "actor run 9434 accepted; recheck the same ID"})
	if err != nil {
		t.Fatal(err)
	}
	if raw.(map[string]any)["done"] == true {
		t.Fatal("a running checkpoint released the worker", raw)
	}
	if retiring, _ := a.workerRetiring(r.ID, s.Executor.AgentID, s.ThreadID); retiring {
		t.Fatal("short poll retired the worker")
	}
	if _, err = a.stepAction(p.ProjectID, actor, p.ID, r.ID, s.ID, "step_update", map[string]any{"state": "completed", "output": "actor run 9434 completed: eligible"}); err != nil {
		t.Fatal("same worker could not finish after polling", err)
	}
	if len(f.kills) != 0 {
		t.Fatal("polling killed a worker", f.kills)
	}
	fresh, err := a.getRun(p.ProjectID, p.ID, r.ID)
	if err != nil || fresh.State == "blocked" || fresh.State == "waiting" {
		t.Fatal("run left a wait state", fresh.State, err)
	}
}

// A long timer parks as waiting: the run is waiting, the overview shows when it
// resumes, and it is not flagged until it is overdue.
func TestLongTimerWaitParksAsWaitingAndIsFlaggedOnlyWhenOverdue(t *testing.T) {
	a, _, p, r := sequentialSetup(t)
	s := stepBy(t, a, r, "research")
	actor := fmt.Sprintf("agent:%d:%s", s.Executor.AgentID, s.ThreadID)
	wake := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	raw, err := a.stepAction(p.ProjectID, actor, p.ID, r.ID, s.ID, "step_update", map[string]any{"state": "waiting", "output": "message-123 sent; read the reply at the deadline", "outcome": "waiting for the customer reply window", "wait": map[string]any{"kind": "timer", "wake_at": wake.Format(time.RFC3339Nano)}})
	if err != nil {
		t.Fatal(err)
	}
	if raw.(map[string]any)["done"] != true {
		t.Fatal("long timer kept its worker", raw)
	}
	saved := stepBy(t, a, r, s.Key)
	if saved.State != "waiting" || !saved.DeliverySuspended || saved.RetainWorker || saved.Wait == nil || saved.Wait.Kind != "timer" {
		t.Fatalf("timer not parked as waiting: %+v", saved)
	}
	fresh, err := a.getRun(p.ProjectID, p.ID, r.ID)
	if err != nil || fresh.State != "waiting" {
		t.Fatal("run is not waiting", fresh.State, err)
	}
	view, err := a.overview(p.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Counts.Attention != 0 || len(view.Attention) != 0 {
		t.Fatal("on-time timer flagged for attention", view.Counts.Attention, view.Attention)
	}
	var found bool
	for _, x := range view.Active {
		for _, step := range x.Steps {
			if step.ID == s.ID {
				found = true
				if step.State != "waiting" || step.WakeAt == "" {
					t.Fatalf("overview step lacks its resume time: %+v", step)
				}
			}
		}
		if x.ID == r.ID && x.NeedsAttention {
			t.Fatal("on-time timer run needs attention", x)
		}
	}
	if !found {
		t.Fatal("waiting step missing from overview")
	}
	for _, x := range view.Assignments {
		if x.Warning == "Run blocked" {
			t.Fatal("timed wait reported as a blocked run", x)
		}
	}
	// Ten minutes past its wake time, the wait did not resume: flag it.
	late := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339Nano)
	if _, err = a.db.Exec(`UPDATE process_step_runs SET wait_wake_at=? WHERE id=?`, late, s.ID); err != nil {
		t.Fatal(err)
	}
	view, err = a.overview(p.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Counts.Attention != 1 {
		t.Fatal("overdue timer not flagged", view.Counts.Attention)
	}
}

// A hold still needs someone, so it stays blocked and flagged.
func TestHoldWaitStillParksAsBlocked(t *testing.T) {
	a, _, p, r := sequentialSetup(t)
	s := stepBy(t, a, r, "research")
	actor := fmt.Sprintf("agent:%d:%s", s.Executor.AgentID, s.ThreadID)
	if _, err := a.stepAction(p.ProjectID, actor, p.ID, r.ID, s.ID, "step_update", map[string]any{"state": "waiting", "output": "operation-77 accepted; inspect before retry", "outcome": "provider capability missing", "wait": map[string]any{"kind": "hold"}}); err != nil {
		t.Fatal(err)
	}
	if saved := stepBy(t, a, r, s.Key); saved.State != "blocked" {
		t.Fatal("hold not blocked", saved.State)
	}
	view, err := a.overview(p.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Counts.Attention != 1 {
		t.Fatal("hold not flagged", view.Counts.Attention)
	}
}

// Steps parked by 0.26.x on a timer were saved as blocked; they still resume,
// and an operator can still resume a parked timer early.
func TestLegacyBlockedTimerAndOperatorResumeOfWaitingTimer(t *testing.T) {
	a, f, p, r := sequentialSetup(t)
	s := stepBy(t, a, r, "research")
	actor := fmt.Sprintf("agent:%d:%s", s.Executor.AgentID, s.ThreadID)
	wake := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	if _, err := a.stepAction(p.ProjectID, actor, p.ID, r.ID, s.ID, "step_update", map[string]any{"state": "waiting", "output": "checkpoint A", "outcome": "delay", "wait": map[string]any{"kind": "timer", "wake_at": wake.Format(time.RFC3339Nano)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`UPDATE process_step_runs SET state='blocked' WHERE id=?`, s.ID); err != nil {
		t.Fatal(err)
	}
	a = &App{ctx: a.ctx, db: a.db}
	if err := a.cleanupWorkers(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	next, err := a.nextRunWake(context.Background(), p.ProjectID, time.Now())
	if err != nil || !next.Equal(wake) {
		t.Fatal("legacy timer deadline lost", next, wake, err)
	}
	if err = a.tickDirect(context.Background(), wake); err != nil {
		t.Fatal(err)
	}
	resumed := stepBy(t, a, r, s.Key)
	if resumed.ThreadID == s.ThreadID || resumed.Output != "checkpoint A" || resumed.Wait != nil || len(f.threads) != 2 {
		t.Fatalf("legacy blocked timer did not resume: %+v", resumed)
	}

	// Park the new worker on a timer again, then resume it early as operator.
	actor = fmt.Sprintf("agent:%d:%s", resumed.Executor.AgentID, resumed.ThreadID)
	if _, err = a.stepAction(p.ProjectID, actor, p.ID, r.ID, resumed.ID, "step_claim", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = a.stepAction(p.ProjectID, actor, p.ID, r.ID, resumed.ID, "step_update", map[string]any{"state": "waiting", "output": "checkpoint B", "outcome": "delay", "wait": map[string]any{"kind": "timer", "wake_at": time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339Nano)}}); err != nil {
		t.Fatal(err)
	}
	if err = a.cleanupWorkers(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	parked := stepBy(t, a, r, s.Key)
	if parked.State != "waiting" {
		t.Fatal("second timer not waiting", parked.State)
	}
	if _, err = a.stepAction(p.ProjectID, "operator", p.ID, r.ID, parked.ID, "step_update", map[string]any{"state": "running"}); err != nil {
		t.Fatal("operator could not resume a waiting timer", err)
	}
	early := stepBy(t, a, r, s.Key)
	if early.Wait != nil || early.Output != "checkpoint B" || early.DeliverySuspended {
		t.Fatalf("operator resume lost the checkpoint: %+v", early)
	}
}
