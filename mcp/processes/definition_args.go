package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const definitionShapeHint = `expected shape: {"definition": {"name": "...", "instructions": "...", "completion_criteria": "...", "steps": [...]}}`

// definitionTopLevelArgs are the arguments validate_definition, create and
// update accept beside the definition itself. Keys starting with "_" are
// platform metadata (reasons, project hints) and are always allowed.
var definitionTopLevelArgs = map[string]bool{
	"definition": true, "process_id": true, "project_id": true,
	"expected_version": true, "save_as_draft": true,
}

// definitionFromArgs reads args["definition"] and fails with a message that
// names the real problem: a missing or string-encoded wrapper, procedure
// fields sent at the top level, or unknown arguments. Without this a
// misplaced payload decoded to an empty definition and surfaced as a
// misleading name-length error.
func definitionFromArgs(args map[string]any, strict bool) (Definition, error) {
	misplaced, unknown := []string{}, []string{}
	fields := definitionFieldNames()
	for k := range args {
		switch {
		case definitionTopLevelArgs[k] || strings.HasPrefix(k, "_"):
		case fields[k]:
			misplaced = append(misplaced, k)
		default:
			unknown = append(unknown, k)
		}
	}
	sort.Strings(misplaced)
	sort.Strings(unknown)
	raw, present := args["definition"]
	if !present || raw == nil {
		if len(misplaced) > 0 {
			return Definition{}, fmt.Errorf("definition is required: procedure fields (%s) were sent at the top level; nest them inside definition; %s", strings.Join(misplaced, ", "), definitionShapeHint)
		}
		if len(unknown) > 0 {
			return Definition{}, fmt.Errorf("definition is required; unknown argument(s) %s; %s", strings.Join(unknown, ", "), definitionShapeHint)
		}
		return Definition{}, errors.New("definition is required; " + definitionShapeHint)
	}
	if _, isString := raw.(string); isString {
		return Definition{}, errors.New("definition must be a JSON object, not a JSON-encoded string; " + definitionShapeHint)
	}
	switch raw.(type) {
	case []any, bool, float64, json.Number:
		return Definition{}, errors.New("definition must be a JSON object; " + definitionShapeHint)
	}
	if strict && len(misplaced)+len(unknown) > 0 {
		return Definition{}, fmt.Errorf("unknown top-level argument(s) %s; procedure fields belong inside definition", strings.Join(append(misplaced, unknown...), ", "))
	}
	return decodeDefinition(raw)
}

func definitionFieldNames() map[string]bool {
	var probe map[string]any
	raw, _ := json.Marshal(Definition{Quality: &QualityConfig{}, Schedule: &Schedule{}})
	_ = json.Unmarshal(raw, &probe)
	names := map[string]bool{}
	for k := range probe {
		names[k] = true
	}
	for _, k := range []string{"summary_fields", "steps", "parameters", "category", "tags", "owner_agent_id"} {
		names[k] = true
	}
	return names
}
