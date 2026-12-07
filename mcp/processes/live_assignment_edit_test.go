package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func updateAssignment(t *testing.T, a *App, p *Process, x *Assignment, changes map[string]any) (*Assignment, error) {
	t.Helper()
	out, err := a.execute(p.ProjectID, "agent:7:main", "assignment_update", map[string]any{
		"process_id": p.ID, "assignment_id": x.ID, "expected_revision": float64(x.Revision), "assignment": changes,
	})
	if err != nil {
		return nil, err
	}
	return out.(*Assignment), nil
}

// The Daily Operations Report case: an active assignment is changed without
// pausing it. It stays active, keeps its next run, and the change reaches the
// next run only.
func TestLiveAssignmentEditKeepsItActive(t *testing.T) {
	a, p, x := scheduledActive(t)
	before, err := a.start(p.ProjectID, p.ID, "before-edit", "")
	if err != nil {
		t.Fatal(err)
	}
	oldRun := before.(map[string]any)["run"].(Run)

	y, err := updateAssignment(t, a, p, x, map[string]any{"instructions": "Add a Yesterday in numbers section.", "name": "Daily Operations Report"})
	if err != nil {
		t.Fatalf("live edit refused: %v", err)
	}
	if y.Status != "active" || y.SyncPending || y.SyncError != "" {
		t.Fatalf("assignment left active state: %s sync=%v %q", y.Status, y.SyncPending, y.SyncError)
	}
	if y.NextRunAt != x.NextRunAt || y.Revision != x.Revision+1 {
		t.Fatalf("next run moved or revision wrong: next=%q (was %q) rev=%d", y.NextRunAt, x.NextRunAt, y.Revision)
	}
	if y.Instructions == "" || y.Name != "Daily Operations Report" {
		t.Fatalf("change not saved: %+v", y.AssignmentConfig)
	}
	if q, _ := a.get(p.ProjectID, p.ID); q.Status != "active" || q.SyncPending {
		t.Fatalf("process changed: %s sync=%v", q.Status, q.SyncPending)
	}
	// The run already started keeps its settings; the next one gets the change.
	if r, _ := a.getRun(p.ProjectID, p.ID, oldRun.ID); r.Binding.Instructions != "" {
		t.Fatal("started run picked up the edit")
	}
	after, err := a.start(p.ProjectID, p.ID, "after-edit", "")
	if err != nil {
		t.Fatal(err)
	}
	if r := after.(map[string]any)["run"].(Run); !strings.Contains(r.Binding.Instructions, "Yesterday in numbers") {
		t.Fatal("new run missed the edit")
	}
}

// Moving an active assignment to another procedure version (the reported
// failure) keeps its next run, and the scheduler fires once on that version.
func TestLiveAssignmentEditPinsVersion(t *testing.T) {
	a, p, x := scheduledActive(t)
	d := p.Definition
	d.Instructions += "\n\n[numbers]\nAdd yesterday's numbers."
	q, err := a.save(p.ProjectID, p.ID, "operator", p.Version, d)
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := a.assignment(p.ProjectID, p.ID, x.ID)
	y, err := updateAssignment(t, a, q, &cur, map[string]any{"follow_latest": false, "procedure_version": float64(p.Version)})
	if err != nil {
		t.Fatalf("pin refused on active assignment: %v", err)
	}
	if y.Status != "active" || y.FollowLatest || y.ProcedureVersion != p.Version || y.NextRunAt != x.NextRunAt || y.ScheduledVersion != p.Version {
		t.Fatalf("pin: status=%s follow=%v v=%d next=%q (was %q) scheduled=%d", y.Status, y.FollowLatest, y.ProcedureVersion, y.NextRunAt, x.NextRunAt, y.ScheduledVersion)
	}
	if err = a.tickDirect(context.Background(), time.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	runs, _ := a.dispatches(p.ID)
	scheduled := 0
	for _, r := range runs {
		if r.ScheduledFor != "" {
			scheduled++
			if r.Version != p.Version {
				t.Fatal("scheduled run on wrong version", r.Version)
			}
		}
	}
	if scheduled != 1 {
		t.Fatal("scheduled runs after pin", scheduled)
	}
}

// Changing the schedule itself recomputes the next run.
func TestLiveAssignmentScheduleChangeRecomputesNextRun(t *testing.T) {
	a, p, x := scheduledActive(t)
	y, err := updateAssignment(t, a, p, x, map[string]any{"schedule": map[string]any{"kind": "interval", "every": "5h"}})
	if err != nil {
		t.Fatal(err)
	}
	next, err := time.Parse(time.RFC3339Nano, y.NextRunAt)
	if err != nil || y.Status != "active" || y.SyncPending {
		t.Fatalf("schedule change: %+v %v", y, err)
	}
	if d := time.Until(next); d < 4*time.Hour || d > 5*time.Hour+time.Minute {
		t.Fatal("next run not recomputed from the new schedule", y.NextRunAt)
	}
}

// A change the assignment could not run with is refused and nothing changes.
func TestLiveAssignmentEditRefusedWhenItCannotRun(t *testing.T) {
	a, _, p := directSetup(t)
	p = status(t, a, p.ID, "paused")
	d := p.Definition
	d.Parameters = []Parameter{{Key: "brand", Type: "string", Required: true}}
	p, err := a.save(p.ProjectID, p.ID, "operator", p.Version, d)
	if err != nil {
		t.Fatal(err)
	}
	x := addAssignment(t, a, p, "Daily", 7, "agent", &Schedule{Kind: "interval", Every: "1h"}, map[string]any{"brand": "hgv"})
	p = status(t, a, p.ID, "active")
	if _, err = a.assignmentStatus(p.ProjectID, p.ID, x.ID, "active"); err != nil {
		t.Fatal(err)
	}
	cur, _ := a.assignment(p.ProjectID, p.ID, x.ID)
	if _, err = updateAssignment(t, a, p, &cur, map[string]any{"parameters": map[string]any{"brand": nil}}); err == nil || !strings.Contains(err.Error(), "could not run with this change") {
		t.Fatal("unrunnable live edit accepted", err)
	}
	got, _ := a.assignment(p.ProjectID, p.ID, x.ID)
	if got.Revision != cur.Revision || got.Parameters["brand"] != "hgv" || got.Status != "active" || got.NextRunAt != cur.NextRunAt {
		t.Fatalf("refused edit changed the assignment: %+v", got)
	}
	// Archived assignments still cannot be edited.
	if _, err = a.assignmentStatus(p.ProjectID, p.ID, x.ID, "archived"); err != nil {
		t.Fatal(err)
	}
	got, _ = a.assignment(p.ProjectID, p.ID, x.ID)
	if _, err = updateAssignment(t, a, p, &got, map[string]any{"name": "x"}); err == nil || !strings.Contains(err.Error(), "archived") {
		t.Fatal("archived edit accepted", err)
	}
}
