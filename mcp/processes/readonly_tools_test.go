package main

import "testing"

// Read tools carry readOnlyHint so read-only tool searches find them; Core
// otherwise classes names like run_get (verb "run") or runs as non-reads.
func TestReadToolsAreMarkedReadOnly(t *testing.T) {
	a, _ := setup(t)
	seen := map[string]bool{}
	for _, tool := range a.MCPTools() {
		hint, _ := tool.Annotations["readOnlyHint"].(bool)
		if hint != readOnlyTools[tool.Name] {
			t.Fatalf("%s readOnlyHint=%v, want %v", tool.Name, hint, readOnlyTools[tool.Name])
		}
		seen[tool.Name] = true
	}
	for name := range readOnlyTools {
		if !seen[name] {
			t.Fatalf("read-only tool %s is not served", name)
		}
	}
	for _, name := range []string{"runs", "run_get", "notes", "step_read"} {
		if !readOnlyTools[name] {
			t.Fatal(name, "not marked read-only")
		}
	}
}
