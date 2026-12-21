package main

import (
	"encoding/json"
	"errors"

	sdk "github.com/apteva/app-sdk"
)

func decisionBatch(ctx *sdk.AppCtx, args map[string]any, accept bool) (any, error) {
	var items []map[string]any
	if args["id"] != nil || json.Unmarshal([]byte(mustJSON(args["items"])), &items) != nil || len(items) == 0 || len(items) > 25 {
		return nil, errors.New("use either id or 1–25 items")
	}
	rows := make([]map[string]any, 0, len(items))
	seen := map[int64]bool{}
	succeeded := 0
	for _, item := range items {
		id := int64Arg(item, "id")
		row := map[string]any{"id": id}
		var err error
		switch {
		case id < 1 || seen[id] || mustJSON(item["id"]) != mustJSON(id):
			err = errors.New("invalid or duplicate candidate id")
		case accept:
			// A malformed bulk request must never fall back to the legacy write path.
			var result map[string]any
			input := map[string]any{}
			for _, k := range []string{"dossier_field", "run_id", "minimum_score", "list_ids", "collect_public_business_phones"} {
				if v, ok := args[k]; ok {
					input[k] = v
				}
			}
			for _, k := range []string{"id", "run_id", "ai_score", "dossier", "dossier_field", "list_ids"} {
				if v, ok := item[k]; ok {
					input[k] = v
				}
			}
			result, err = acceptReviewed(ctx, input)
			if err == nil {
				row = result
			}
		default:
			_, err = setCandidateDecision(ctx.AppDB(), ctx.CurrentProject(), id, "deferred", defaultString(stringArg(item, "reason"), stringArg(args, "reason")))
		}
		seen[id] = true
		row["success"] = err == nil
		if err != nil {
			row["error"] = truncate(err.Error(), 300)
		} else {
			succeeded++
		}
		rows = append(rows, row)
	}
	return map[string]any{"results": rows, "succeeded": succeeded, "failed": len(rows) - succeeded}, nil
}

func configureTools(tools []sdk.Tool) []sdk.Tool {
	for i := range tools {
		t := &tools[i]
		name := t.Name
		fields := t.InputSchema["properties"].(map[string]any)
		switch name {
		case "prospecting_candidates_accept", "prospecting_candidates_defer":
			delete(t.InputSchema, "required")
			item := map[string]any{"id": sInteger(), "reason": sString()}
			required := []string{"id"}
			if name == "prospecting_candidates_accept" {
				item = map[string]any{"id": sInteger(), "dossier": map[string]any{"type": "object"}, "ai_score": sInteger(), "run_id": sInteger(), "dossier_field": sString(), "list_ids": map[string]any{"type": "array"}}
				required = append(required, "dossier", "ai_score")
				for k, v := range item {
					fields[k] = v
				}
				fields["minimum_score"] = sInteger()
				fields["collect_public_business_phones"] = sBoolean()
				t.Description += " For reviewed writes use items [{id,dossier,ai_score}], dossier_field, minimum_score, run_id and list_ids. Verifies each CRM record before listing. Up to 25."
			} else {
				t.Description += " Or items [{id,reason}] for up to 25 decisions."
			}
			fields["items"] = map[string]any{"type": "array", "minItems": 1, "maxItems": 25, "items": schemaObject(item, required)}
			continue
		case "prospecting_run", "prospecting_candidates_qualify", "prospecting_candidates_qualify_batch":
			fields["qualification_mode"] = map[string]any{"type": "string", "enum": []string{"standard", "commercial"}}
			fields["dossier_field"] = sString()
			t.Description += " Use qualification_mode=commercial with dossier_field for first-party workflows, local email checks and CRM context. Review only."
			if name == "prospecting_run" {
				fields["candidate_ids"] = map[string]any{"type": "array", "items": sInteger(), "maxItems": 20}
				fields["search_scope"] = sString()
				fields["queries"] = sStringArray()
				fields["max_candidates"] = sInteger()
				fields["max_source_attempts"] = sInteger()
				t.Description += " Use candidate_ids for queued stock without searching. search_scope deduplicates across runs. Supply queries instead of query for approved rotation. max_candidates caps the run (default limit), max_source_attempts counts searches and page attempts."
			}
		case "prospecting_run_get":
			fields["summary_only"] = sBoolean()
			fields["limit"] = sInteger()
			fields["offset"] = sInteger()
			t.Description += " compact=true returns progress while running, then reviewable candidates with cited evidence. Use summary_only for counts."
		case "prospecting_overview", "prospecting_capabilities", "prospecting_profiles_get", "prospecting_profiles_list", "prospecting_runs_list", "prospecting_candidates_export", "prospecting_candidates_search", "prospecting_candidates_get", "prospecting_candidate_outreach_get", "prospecting_exclusions_list", "prospecting_run_list", "prospecting_places_connections", "prospecting_settings", "prospecting_candidates_research", "prospecting_search_run", "prospecting_run_resume":
		default:
			continue
		}
		fields["compact"] = sBoolean()
		if name == "prospecting_run_get" {
			continue
		}
		handler := t.Handler
		t.Handler = func(ctx *sdk.AppCtx, args map[string]any) (any, error) {
			out, err := handler(ctx, args)
			if err != nil || !boolArg(args, "compact", false) {
				return out, err
			}
			return compactOutput(name, out), nil
		}
	}
	return tools
}
