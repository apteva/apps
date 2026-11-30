package main

import (
	"strings"
	"testing"
)

// A specialist assignment started by another SOP gets its record IDs per run,
// so it activates without them; each start must still supply them. A scheduled
// assignment has no caller, so it keeps requiring a fixed value.
func TestUnscheduledAssignmentTakesRequiredParametersPerRun(t *testing.T) {
	a, _, p := directSetup(t)
	p = status(t, a, p.ID, "paused")
	d := p.Definition
	d.Parameters = []Parameter{{Key: "contact_id", Type: "string", Required: true}, {Key: "message_id", Type: "string", Required: true}}
	p, e := a.save(p.ProjectID, p.ID, "operator", p.Version, d)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.assignmentStatus(p.ProjectID, p.ID, "assignment-"+p.ID, "archived"); e != nil {
		t.Fatal(e)
	}
	specialist := addAssignment(t, a, p, "Customer enquiries", 7, "agent", nil, nil)
	scheduled := addAssignment(t, a, p, "Daily sweep", 8, "agent", &Schedule{Kind: "cron", Cron: "0 8 * * *", Timezone: "Europe/Madrid"}, map[string]any{"contact_id": "contact-1"})
	p = status(t, a, p.ID, "active")
	specialist = enableAssignment(t, a, p, specialist)
	if _, e = a.assignmentStatus(p.ProjectID, p.ID, scheduled.ID, "active"); e == nil || !strings.Contains(e.Error(), "parameter message_id is required") {
		t.Fatal("scheduled assignment activated without a required value", e)
	}

	if _, e = a.startAssignment(p.ProjectID, p.ID, specialist.ID, "inbox-msg-1", "", map[string]any{"contact_id": "contact-11"}); e == nil || !strings.Contains(e.Error(), "parameter message_id is required") {
		t.Fatal("start without a required value accepted", e)
	}
	var saved int
	if e = a.db.QueryRow(`SELECT count(*) FROM process_runs WHERE assignment_id=?`, specialist.ID).Scan(&saved); e != nil || saved != 0 {
		t.Fatal("refused start saved a run", saved, e)
	}

	values := map[string]any{"contact_id": "contact-11", "message_id": "msg-1"}
	r := startOn(t, a, p, specialist, "inbox-msg-1", values)
	if r.Binding.Parameters["contact_id"] != "contact-11" || r.Binding.Parameters["message_id"] != "msg-1" {
		t.Fatalf("run lost its parameters: %+v", r.Binding.Parameters)
	}
	// A redelivered handoff with the same key returns the same run.
	again := startOn(t, a, p, specialist, "inbox-msg-1", values)
	if again.ID != r.ID {
		t.Fatal("duplicate handoff started a second run", again.ID, r.ID)
	}
}
