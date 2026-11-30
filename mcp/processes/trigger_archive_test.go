package main

import (
	"strings"
	"testing"
)

// Agents delete a trigger with trigger_status archived: the listener stops,
// the trigger leaves the lists, and it can't be revived or edited. Runs it
// already started and its event history stay.
func TestTriggerArchiveStopsListenerAndLeavesLists(t *testing.T) {
	a, f, p, tr := triggerSetup(t)
	if e := a.receiveTriggerEvent(a.ctx, signupEvent(tr, "before")); e != nil {
		t.Fatal(e)
	}
	before, _ := a.dispatches(p.ID)
	if len(before) != 1 {
		t.Fatal("setup run missing", len(before))
	}

	action, args, e := statusAction("trigger_status", map[string]any{"process_id": p.ID, "trigger_id": tr.ID, "status": "archived", "expected_revision": float64(tr.Revision)})
	if e != nil || action != "trigger_archive" {
		t.Fatal("trigger_status archived did not route to trigger_archive", action, e)
	}
	raw, e := a.execute(p.ProjectID, "agent:7:main", action, args)
	if e != nil {
		t.Fatal(e)
	}
	archived := raw.(Trigger)
	if archived.Status != "archived" || archived.SubscriptionEnabled {
		t.Fatalf("archive left the trigger listening: %+v", archived)
	}
	if sub, ok := f.subscriptions[tr.ID]; ok && sub.Enabled {
		t.Fatal("platform subscription still enabled")
	}

	list, e := a.triggers(p.ProjectID, p.ID, tr.AssignmentID)
	if e != nil || len(list) != 0 {
		t.Fatal("archived trigger still listed", list, e)
	}
	assignments, e := a.projectAssignments(p.ProjectID)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(jsonText(assignments), `"status":"active","subscription_enabled":true`) {
		t.Fatal("project view still shows a live trigger")
	}

	// A late delivery for the old subscription starts nothing.
	if e = a.receiveTriggerEvent(a.ctx, signupEvent(tr, "after")); e != nil {
		t.Fatal(e)
	}
	after, _ := a.dispatches(p.ID)
	if len(after) != 1 {
		t.Fatal("archived trigger started a run", len(after))
	}

	for _, attempt := range []struct {
		action string
		args   map[string]any
	}{
		{"trigger_activate", map[string]any{"expected_revision": float64(archived.Revision)}},
		{"trigger_pause", map[string]any{"expected_revision": float64(archived.Revision)}},
		{"trigger_test_run", map[string]any{"idempotency_key": "x", "event": map[string]any{"topic": "customer.signed_up", "data": map[string]any{"id": "c", "plan": "pro"}}}},
		{"trigger_update", map[string]any{"assignment_id": tr.AssignmentID, "expected_revision": float64(archived.Revision), "trigger": map[string]any{"name": "Revived", "source_install_id": 41, "topic": "customer.signed_up", "mappings": map[string]any{"customer_id": "data.id"}}}},
	} {
		attempt.args["process_id"], attempt.args["trigger_id"] = p.ID, tr.ID
		if _, e = a.execute(p.ProjectID, "agent:7:main", attempt.action, attempt.args); e == nil || !strings.Contains(e.Error(), "archived") {
			t.Fatal(attempt.action, "accepted on an archived trigger", e)
		}
	}
	// It can still be read, with its history, by ID.
	if _, e = a.execute(p.ProjectID, "agent:7:main", "trigger_get", map[string]any{"process_id": p.ID, "trigger_id": tr.ID}); e != nil {
		t.Fatal("archived trigger unreadable", e)
	}
	if _, e = a.execute(p.ProjectID, "agent:7:main", "trigger_events", map[string]any{"process_id": p.ID, "trigger_id": tr.ID}); e != nil {
		t.Fatal("archived trigger history unreadable", e)
	}
}
