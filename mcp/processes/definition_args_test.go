package main

import (
	"strings"
	"testing"
)

func TestCreateExplainsMisplacedDefinition(t *testing.T) {
	a, _ := setup(t)
	fields := map[string]any{"name": "Weekly report", "instructions": "Write it.", "completion_criteria": "Sent", "_reason": "test"}
	cases := []struct {
		name string
		args map[string]any
		want []string
	}{
		{"fields at top level", fields, []string{"definition is required", "completion_criteria, instructions, name", "top level", `{"definition": {`}},
		{"json string under unknown key", map[string]any{"_reason": "x", "process": `{"name":"Weekly report"}`}, []string{"definition is required", "unknown argument(s) process"}},
		{"json string definition", map[string]any{"definition": `{"name":"Weekly report"}`}, []string{"not a JSON-encoded string"}},
		{"nothing", map[string]any{}, []string{"definition is required", "expected shape"}},
		{"extra arg beside definition", map[string]any{"definition": map[string]any{"name": "Weekly report", "instructions": "Write it.", "completion_criteria": "Sent"}, "name": "dup"}, []string{"unknown top-level argument(s) name"}},
	}
	for _, c := range cases {
		for _, action := range []string{"create", "validate_definition"} {
			_, err := a.executeMCP("project-a", "agent:7:t", action, c.args)
			if err == nil {
				t.Fatalf("%s/%s: expected error", c.name, action)
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("%s/%s: %q missing %q", c.name, action, err, w)
				}
			}
			if strings.Contains(err.Error(), "1–160") {
				t.Fatalf("%s/%s: misleading name-length error %q", c.name, action, err)
			}
		}
	}
	if items, _ := a.list("project-a"); len(items) != 0 {
		t.Fatalf("no process should be created, got %d", len(items))
	}
	wrapped := map[string]any{"_reason": "x", "definition": map[string]any{"name": "Weekly report", "instructions": "Write it.", "completion_criteria": "Sent"}}
	if _, err := a.executeMCP("project-a", "agent:7:t", "create", wrapped); err != nil {
		t.Fatalf("wrapped create failed: %v", err)
	}
}
