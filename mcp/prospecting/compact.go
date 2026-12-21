package main

import (
	"encoding/json"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

func compactCandidate(x *Candidate, evidence []Evidence) map[string]any {
	result := map[string]any{"id": x.ID, "company_name": x.CompanyName, "status": x.Status, "eligibility": x.Eligibility}
	for k, v := range map[string]string{"email": x.Email, "phone": x.Phone, "website": x.Website, "location": x.Location, "decision_maker": x.PersonDisplayName, "job_title": x.JobTitle, "reason": x.DecisionReason} {
		if v != "" {
			result[k] = truncate(v, 240)
		}
	}
	if x.CRMContactID != nil {
		result["crm_contact_id"] = *x.CRMContactID
	}
	if x.Commercial != nil {
		review := *x.Commercial
		review.Pages = nil
		budget := 2400
		seen := map[string]bool{}
		for _, p := range x.Commercial.Pages {
			if budget <= 0 || len(review.Pages) >= 5 {
				break
			}
			page := reviewPage{URL: p.URL, Topics: p.Topics, Excerpts: []string{}}
			for _, line := range p.Excerpts {
				if seen[line] || line == "" || budget <= 0 {
					continue
				}
				seen[line] = true
				sample := truncate(line, min(325, budget))
				page.Excerpts = append(page.Excerpts, sample)
				budget -= len(sample)
				if len(page.Excerpts) == 5 {
					break
				}
			}
			review.Pages = append(review.Pages, page)
		}
		result["commercial"] = review
	} else {
		if len(evidence) == 0 || x.EnrichedAt == "" {
			result["summary"] = truncate(x.Summary, 300)
		}
		seen := map[string]bool{}
		var refs []map[string]string
		for _, e := range evidence {
			sample := truncate(compactWhitespace(e.Excerpt), 280)
			if seen[sample] {
				continue
			}
			seen[sample] = true
			refs = append(refs, map[string]string{"url": e.URL, "excerpt": sample})
			if len(refs) == 3 {
				break
			}
		}
		if len(refs) > 0 {
			result["evidence"] = refs
		}
		result["fit_score"] = x.FitScore
		result["confidence_score"] = x.ConfidenceScore
	}
	return result
}

func jobSummary(j *prospectingJob) map[string]any {
	d := map[string]any{"id": j.ID, "status": j.Status, "phase": j.State.Phase, "counts": j.Counts, "query": j.query(), "profile_id": j.ProfileID, "source": j.Options.Source, "source_attempts": j.SourceAttempts, "places_requests": j.State.PlacesRequests, "search_pages": j.State.SearchPages}
	if j.Error != "" {
		d["error"] = truncate(j.Error, 320)
	}
	if j.State.RetryAt > 0 {
		d["retry_at"] = j.State.RetryAt
	}
	if len(j.State.Failures) > 0 {
		d["provider_failures"] = j.State.Failures
	}
	if len(j.Options.Queries) > 0 {
		d["query_index"] = j.State.QueryIndex
	}
	return d
}
func compactJob(ctx *sdk.AppCtx, j *prospectingJob, args map[string]any) (any, error) {
	run := jobSummary(j)
	out := map[string]any{"run": run}
	if j.Status == "running" || j.Status == "queued" || boolArg(args, "summary_only", false) {
		return out, nil
	}
	candidates := []map[string]any{}
	skipped := []map[string]any{}
	seen := map[string]bool{}
	offset, limit := max(0, intArg(args, "offset", 0)), clamp(intArg(args, "limit", 20), 1, 100)
	for _, item := range j.Items {
		if item.CandidateID == nil {
			continue
		}
		id := *item.CandidateID
		if item.Status != "qualified" {
			row := map[string]any{"id": id, "status": item.Status, "reason": truncate(item.Reason, 150)}
			if item.CRMContactID != nil {
				row["crm_contact_id"] = *item.CRMContactID
			}
			skipped = append(skipped, row)
			continue
		}
		x, err := getCandidate(ctx.AppDB(), ctx.CurrentProject(), id)
		if err != nil {
			return nil, err
		}
		if x == nil {
			continue
		}
		if (x.Status != "ready" && !(x.Status == "deferred" && len(j.Options.CandidateIDs) > 0)) || (j.Options.QualificationMode == "commercial" && (x.Commercial == nil || !x.Commercial.Reviewable || x.Commercial.RunID != j.ID)) {
			skipped = append(skipped, map[string]any{"id": id, "status": x.Status, "reason": "no longer reviewable"})
			continue
		}
		key := strings.ToLower(x.Email)
		if key != "" && seen[key] {
			skipped = append(skipped, map[string]any{"id": id, "reason": "duplicate email"})
			continue
		}
		seen[key] = true
		if offset > 0 {
			offset--
			continue
		}
		if len(candidates) >= limit {
			out["next_offset"] = max(0, intArg(args, "offset", 0)) + limit
			break
		}
		var evidence []Evidence
		if x.Commercial == nil {
			evidence, err = listEvidence(ctx.AppDB(), ctx.CurrentProject(), id)
			if err != nil {
				return nil, err
			}
		}
		candidates = append(candidates, compactCandidate(x, evidence))
	}
	out["candidates"] = candidates
	if len(skipped) > 0 {
		out["other_items"] = skipped
	}
	return out, nil
}

// Preserve full, typed responses unless the caller explicitly requests a projection.
func compactOutput(name string, out any) any {
	m, ok := out.(map[string]any)
	if !ok {
		return out
	}
	switch name {
	case "prospecting_candidates_get", "prospecting_candidates_qualify", "prospecting_candidates_research":
		if x, ok := m["candidate"].(*Candidate); ok {
			e, _ := m["evidence"].([]Evidence)
			return map[string]any{"candidate": compactCandidate(x, e)}
		}
	case "prospecting_candidates_qualify_batch":
		rows, _ := m["results"].([]map[string]any)
		for _, row := range rows {
			if x, ok := row["candidate"].(*Candidate); ok {
				row["candidate"] = compactCandidate(x, nil)
				delete(row, "company_name")
				delete(row, "id")
			}
		}
		return m
	case "prospecting_candidates_search", "prospecting_candidates_export", "prospecting_search_run":
		if j, ok := m["run"].(*prospectingJob); ok {
			return map[string]any{"run": jobSummary(j)}
		}
		if xs, ok := m["candidates"].([]Candidate); ok {
			rows := []map[string]any{}
			for i := range xs {
				rows = append(rows, compactCandidate(&xs[i], nil))
			}
			m["candidates"] = rows
			return m
		}
	case "prospecting_run_list":
		jobs, _ := m["runs"].([]*prospectingJob)
		rows := []map[string]any{}
		for _, j := range jobs {
			rows = append(rows, jobSummary(j))
		}
		return map[string]any{"runs": rows}
	case "prospecting_run", "prospecting_run_resume":
		if j, ok := m["run"].(*prospectingJob); ok {
			m["run"] = jobSummary(j)
		}
		return m
	case "prospecting_candidate_outreach_get":
		if state, ok := m["context"].(map[string]any); ok {
			contact, _ := state["contact"].(map[string]any)
			state["contact"] = map[string]any{"id": contact["id"], "status": contact["status"], "primary_email": contact["primary_email"], "primary_phone": contact["primary_phone"]}
			for _, k := range []string{"activities", "conversations", "opportunities"} {
				rows, _ := state[k].([]any)
				summary := []map[string]any{}
				for _, v := range rows[:min(3, len(rows))] {
					row, _ := v.(map[string]any)
					entry := map[string]any{}
					for _, field := range []string{"id", "status", "kind", "channel", "subject", "last_activity_at", "occurred_at"} {
						if value := row[field]; value != nil {
							entry[field] = value
						}
					}
					summary = append(summary, entry)
				}
				state[k] = summary
			}
			delete(state, "included")
			delete(state, "excluded")
		}
	}
	var projected any
	if json.Unmarshal([]byte(mustJSON(m)), &projected) != nil {
		return out
	}
	pruneMetadata(projected)
	return projected
}
func pruneMetadata(value any) {
	switch v := value.(type) {
	case map[string]any:
		for k, x := range v {
			if k == "project_id" || k == "created_at" || k == "updated_at" || k == "canonical_key" || x == nil || x == "" {
				delete(v, k)
			} else {
				pruneMetadata(x)
			}
		}
	case []any:
		for _, x := range v {
			pruneMetadata(x)
		}
	}
}
