package main

import "testing"

// assignment_update takes only the changed fields: the rest keep their saved
// values. This is the H Sites call that failed with "assignment name is
// required" before 0.26.1.
func TestAssignmentUpdateKeepsOmittedFields(t *testing.T) {
	a, _, p := directSetup(t)
	p = status(t, a, p.ID, "paused")
	d := p.Definition
	d.Parameters = []Parameter{{Key: "topic", Type: "string"}, {Key: "old_id", Type: "string"}}
	p, err := a.save(p.ProjectID, p.ID, "operator", p.Version, d)
	if err != nil {
		t.Fatal(err)
	}
	x := addAssignment(t, a, p, "Daily report", 7, "agent", &Schedule{Kind: "cron", Cron: "0 8 * * *", Timezone: "Europe/Madrid"}, map[string]any{"old_id": "conv-1"})

	// Only the parameters change, sent as a JSON string like Core's tool calls.
	out, err := a.execute(p.ProjectID, "agent:7:main", "assignment_update", map[string]any{
		"process_id": p.ID, "assignment_id": x.ID, "expected_revision": float64(x.Revision),
		"assignment": `{"parameters":{"topic":"H Sites Operations"}}`,
	})
	if err != nil {
		t.Fatalf("partial update refused: %v", err)
	}
	y := out.(*Assignment)
	if y.Name != "Daily report" || y.OwnerAgentID != 7 || y.Schedule == nil || y.Schedule.Cron != "0 8 * * *" {
		t.Fatalf("omitted fields lost: %+v", y.AssignmentConfig)
	}
	if y.Parameters["topic"] != "H Sites Operations" || y.Parameters["old_id"] != "conv-1" {
		t.Fatalf("parameters must merge key by key: %+v", y.Parameters)
	}

	// A parameter set to null is removed; the others stay.
	out, err = a.execute(p.ProjectID, "agent:7:main", "assignment_update", map[string]any{
		"process_id": p.ID, "assignment_id": x.ID, "expected_revision": float64(y.Revision),
		"assignment": `{"parameters":{"old_id":null}}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	y = out.(*Assignment)
	if _, kept := y.Parameters["old_id"]; kept || y.Parameters["topic"] != "H Sites Operations" {
		t.Fatalf("null did not remove only that parameter: %+v", y.Parameters)
	}

	// null clears a field; an object payload works too.
	out, err = a.execute(p.ProjectID, "agent:7:main", "assignment_update", map[string]any{
		"process_id": p.ID, "assignment_id": x.ID, "expected_revision": float64(y.Revision),
		"assignment": map[string]any{"schedule": nil, "name": "Report on demand"},
	})
	if err != nil {
		t.Fatal(err)
	}
	z := out.(*Assignment)
	if z.Schedule != nil || z.Name != "Report on demand" || z.Parameters["topic"] != "H Sites Operations" {
		t.Fatalf("null did not clear schedule or other fields changed: %+v", z.AssignmentConfig)
	}

	// A stale revision is still refused.
	if _, err = a.execute(p.ProjectID, "agent:7:main", "assignment_update", map[string]any{
		"process_id": p.ID, "assignment_id": x.ID, "expected_revision": float64(y.Revision),
		"assignment": map[string]any{"name": "Stale"},
	}); err == nil {
		t.Fatal("stale revision accepted")
	}
}
