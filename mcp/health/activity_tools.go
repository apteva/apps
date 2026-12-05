package main

import (
	"encoding/json"
	sdk "github.com/apteva/app-sdk"
)

type activitySpec struct {
	name, description string
	keys, required    []string
}

var activitySpecs = []activitySpec{
	{"activity_quick_log", "Log a saved exercise by name or alias, or create a new activity with Name | Field=value, Duration=15 min. Returns the finished session ID.", []string{"text", "started_at", "request_id"}, []string{"text", "request_id"}},
	{"exercises_list", "List reusable exercise IDs, aliases and typed fields.", nil, nil},
	{"exercise_save", "Create or update an exercise. Fields have key, type (number, text or boolean) and optional unit. On edit include all existing fields and the current version.", []string{"id", "version", "name", "fields", "aliases", "request_id"}, []string{"name", "fields", "request_id"}},
	{"exercise_history", "Page through finished sessions with recorded results for this exercise, newest first. Filter returned parts by exercise_id.", []string{"exercise_id", "limit", "offset"}, []string{"exercise_id"}},
	{"routines_list", "List workout templates and ordered exercise targets.", nil, nil},
	{"routine_save", "Create or replace a named workout template with ordered parts and target sets.", []string{"id", "version", "name", "parts", "request_id"}, []string{"name", "parts", "request_id"}},
	{"routine_delete", "Remove a workout template. Logged sessions keep their copy.", []string{"id", "version", "request_id"}, []string{"id", "version", "request_id"}},
	{"sessions_list", "Read sessions including nested exercise parts, targets and actual results. Filter by id or state, or paginate.", []string{"id", "state", "offset", "limit"}, nil},
	{"session_save", "Start, log, correct or finish a workout or activity. To start from a template supply routine_id. To edit, send a complete session with its id, version and started_at. Each result is one completed effort with typed field values. Use an empty object for a completed unmeasured effort. Retry the same edit with the same request_id.", []string{"id", "version", "name", "routine_id", "parts", "state", "started_at", "duration_min", "distance_km", "avg_hr", "perceived", "counts_as_workout", "notes", "request_id"}, []string{"request_id"}},
	{"session_delete", "Delete one session including its exercise results.", []string{"id", "version", "request_id"}, []string{"id", "version", "request_id"}},
}

func activityTools() []sdk.Tool {
	typ := func(t string) map[string]any { return map[string]any{"type": t} }
	array := func(i any) any { return map[string]any{"type": "array", "items": i} }
	fields := array(schemaObject(map[string]any{"key": typ("string"), "type": map[string]any{"enum": []string{"number", "text", "boolean"}}, "unit": typ("string")}, []string{"key", "type"}))
	values := array(map[string]any{"type": "object", "additionalProperties": map[string]any{"type": []string{"string", "boolean", "number"}}})
	parts := array(schemaObject(map[string]any{"exercise_id": typ("integer"), "label": typ("string"), "depth": typ("integer"), "targets": values, "results": values}, []string{"exercise_id"}))
	all := map[string]any{"text": typ("string"), "id": typ("integer"), "version": typ("integer"), "exercise_id": typ("integer"), "routine_id": typ("integer"), "limit": typ("integer"), "offset": typ("integer"), "name": typ("string"), "request_id": typ("string"), "notes": typ("string"), "started_at": typ("string"), "duration_min": map[string]any{"type": []string{"integer", "null"}}, "distance_km": map[string]any{"type": []string{"number", "null"}}, "avg_hr": map[string]any{"type": []string{"integer", "null"}}, "perceived": map[string]any{"type": []string{"integer", "null"}}, "counts_as_workout": typ("boolean"), "state": map[string]any{"enum": []string{"active", "finished"}}, "parts": parts, "fields": fields, "aliases": array(typ("string"))}
	tools := []sdk.Tool{}
	for _, s := range activitySpecs {
		props := map[string]any{}
		for _, k := range s.keys {
			props[k] = all[k]
		}
		tools = append(tools, sdk.Tool{Name: s.name, Description: s.description, InputSchema: schemaObject(props, s.required), Handler: func(ctx *sdk.AppCtx, args map[string]any) (any, error) {
			var a activityArgs
			raw, err := json.Marshal(args)
			if err != nil {
				return nil, err
			}
			if err = json.Unmarshal(raw, &a); err != nil {
				return nil, err
			}
			return activityAction(ctx.AppDB(), projectScope(ctx), s.name, a)
		}})
	}
	return tools
}
