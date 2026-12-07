package main

import (
	"fmt"
	"testing"
)

// Completing a step that was blocked clears its old reason; agents no longer
// have to send error="" to avoid a completed step that still shows a blocker.
func TestCompletingBlockedStepClearsReason(t *testing.T) {
	a, _, p, r := sequentialSetup(t)
	noteClaim(t, a, p, r)
	s := stepBy(t, a, r, "research")
	actor := fmt.Sprintf("agent:%d:%s", s.Executor.AgentID, s.ThreadID)
	update := func(args map[string]any) StepRun {
		t.Helper()
		if _, e := a.stepAction(p.ProjectID, actor, p.ID, r.ID, s.ID, "step_update", args); e != nil {
			t.Fatal(e)
		}
		return stepBy(t, a, r, "research")
	}
	if got := update(map[string]any{"state": "blocked", "error": "Catalog asset not approved yet"}); got.Error != "Catalog asset not approved yet" {
		t.Fatal("blocked reason", got.Error)
	}
	if got := update(map[string]any{"state": "running"}); got.Error != "" {
		t.Fatal("resumed step kept its blocker", got.Error)
	}
	update(map[string]any{"state": "blocked", "error": "Still waiting"})
	// A blocked step updated while still blocked keeps its reason.
	if got := update(map[string]any{"state": "blocked", "progress": float64(40)}); got.Error != "Still waiting" {
		t.Fatal("blocked update lost its reason", got.Error)
	}
	if got := update(map[string]any{"state": "completed", "output": "research done"}); got.State != "completed" || got.Error != "" {
		t.Fatalf("completed step: %s %q", got.State, got.Error)
	}
	// An identical completion retry stays idempotent.
	update(map[string]any{"state": "completed", "output": "research done"})
	// An explicit error on completion is still kept.
	b, _, q, r2 := sequentialSetup(t)
	noteClaim(t, b, q, r2)
	s2 := stepBy(t, b, r2, "research")
	actor2 := fmt.Sprintf("agent:%d:%s", s2.Executor.AgentID, s2.ThreadID)
	if _, e := b.stepAction(q.ProjectID, actor2, q.ID, r2.ID, s2.ID, "step_update", map[string]any{"state": "completed", "output": "done", "error": "one source skipped"}); e != nil {
		t.Fatal(e)
	}
	if got := stepBy(t, b, r2, "research"); got.Error != "one source skipped" {
		t.Fatal("explicit completion note dropped", got.Error)
	}
}

func TestCompletingBlockedDirectRunClearsReason(t *testing.T) {
	a, _, p := directSetup(t)
	raw, e := a.start(p.ProjectID, p.ID, "clear", "")
	if e != nil {
		t.Fatal(e)
	}
	r := raw.(map[string]any)["run"].(Run)
	if _, e = a.directRun(p.ProjectID, "agent:7:x", p.ID, r.ID, "run_update", map[string]any{"state": "blocked", "error": "Waiting for login"}); e != nil {
		t.Fatal(e)
	}
	if _, e = a.directRun(p.ProjectID, "agent:7:x", p.ID, r.ID, "run_update", map[string]any{"state": "completed", "result": "Report https://example.com/r"}); e != nil {
		t.Fatal(e)
	}
	if got, _ := a.getRun(p.ProjectID, p.ID, r.ID); got.State != "completed" || got.Error != "" {
		t.Fatalf("completed run: %s %q", got.State, got.Error)
	}
}
