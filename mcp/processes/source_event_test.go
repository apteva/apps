package main

import (
	"fmt"
	"strings"
	"testing"
)

// A triggered run's worker gets the whole app event it came from: where it
// came from (app, install, topic, trigger, event and delivery IDs) and its full
// data, not only the mapped parameters.
func TestTriggeredStepGetsFullSourceEvent(t *testing.T) {
	a, _, p, tr := triggerSetup(t)
	ev := signupEvent(tr, "one")
	ev.Data["data"].(map[string]any)["channel"] = "email"
	ev.Data["data"].(map[string]any)["text"] = "Hello, do you sell gift cards?"
	if e := a.receiveTriggerEvent(a.ctx, ev); e != nil {
		t.Fatal(e)
	}
	runs, e := a.dispatches(p.ID)
	if e != nil || len(runs) != 1 {
		t.Fatal(runs, e)
	}
	r := runs[0]
	s := stepBy(t, a, r, "research")
	actor := fmt.Sprintf("agent:%d:%s", s.Executor.AgentID, s.ThreadID)
	raw, e := a.stepAction(p.ProjectID, actor, p.ID, r.ID, s.ID, "step_claim", nil)
	if e != nil {
		t.Fatal(e)
	}
	claim := raw.(map[string]any)
	if !strings.Contains(fmt.Sprint(claim["inputs"]), "source_event") {
		t.Fatal("run inputs do not point at source_event", claim["inputs"])
	}
	check := func(label string, source map[string]any) {
		t.Helper()
		data, _ := source["data"].(map[string]any)
		if source["trigger_event_id"] != r.TriggerEventID || source["trigger_id"] != tr.ID || source["trigger_name"] != "Pro onboarding" ||
			source["source_app"] != "signup" || source["source_install_id"] != int64(41) || source["topic"] != "customer.signed_up" ||
			source["event_id"] != "one" || source["delivery_id"] != "delivery-one" || source["test"] != false || source["received_at"] == "" {
			t.Fatalf("%s: source event identity: %+v", label, source)
		}
		// Every field, including ones no mapping uses.
		if data["id"] != "customer-123" || data["plan"] != "pro" || data["channel"] != "email" || data["text"] != "Hello, do you sell gift cards?" {
			t.Fatalf("%s: source event data: %+v", label, data)
		}
	}
	source, ok := claim["source_event"].(map[string]any)
	if !ok {
		t.Fatalf("claim lacks source_event: %v", claim)
	}
	check("claim", source)

	read, e := a.execute(p.ProjectID, actor, "step_read", map[string]any{"process_id": p.ID, "run_id": r.ID, "step_id": s.ID, "target": "source_event"})
	if e != nil {
		t.Fatal(e)
	}
	check("step_read", read.(map[string]any)["source_event"].(map[string]any))
}

// A large event stays complete: the claim defers it to step_read instead of
// cutting it.
func TestLargeSourceEventIsDeferredNotCut(t *testing.T) {
	a, _, p, tr := triggerSetup(t)
	ev := signupEvent(tr, "big")
	body := strings.Repeat("x", 40<<10)
	ev.Data["data"].(map[string]any)["text"] = body
	if e := a.receiveTriggerEvent(a.ctx, ev); e != nil {
		t.Fatal(e)
	}
	runs, _ := a.dispatches(p.ID)
	r := runs[0]
	s := stepBy(t, a, r, "research")
	actor := fmt.Sprintf("agent:%d:%s", s.Executor.AgentID, s.ThreadID)
	raw, e := a.stepAction(p.ProjectID, actor, p.ID, r.ID, s.ID, "step_claim", nil)
	if e != nil {
		t.Fatal(e)
	}
	claim := raw.(map[string]any)
	if _, inline := claim["source_event"]; inline {
		t.Fatal("oversized event inlined past the claim budget")
	}
	refs, _ := claim["context_refs"].(map[string]any)
	if _, ok := refs["source_event"]; !ok {
		t.Fatalf("no source_event reference: %v", claim["context_refs"])
	}
	read, e := a.execute(p.ProjectID, actor, "step_read", map[string]any{"process_id": p.ID, "run_id": r.ID, "step_id": s.ID, "target": "source_event"})
	if e != nil {
		t.Fatal(e)
	}
	got := read.(map[string]any)["source_event"].(map[string]any)
	if got["data"].(map[string]any)["text"] != body || got["data_truncated"] != nil {
		t.Fatal("step_read did not return the whole event")
	}
}

// Runs not started by an event carry no source_event.
func TestManualRunHasNoSourceEvent(t *testing.T) {
	a, _, p, r := sequentialSetup(t)
	s := stepBy(t, a, r, "research")
	actor := fmt.Sprintf("agent:%d:%s", s.Executor.AgentID, s.ThreadID)
	raw, e := a.stepAction(p.ProjectID, actor, p.ID, r.ID, s.ID, "step_claim", nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := raw.(map[string]any)["source_event"]; ok {
		t.Fatal("manual run has a source_event")
	}
	if _, e = a.execute(p.ProjectID, actor, "step_read", map[string]any{"process_id": p.ID, "run_id": r.ID, "step_id": s.ID, "target": "source_event"}); e == nil || !strings.Contains(e.Error(), "not started by an app event") {
		t.Fatal("step_read source_event on a manual run", e)
	}
}
