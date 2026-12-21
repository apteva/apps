package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

var errBudget = errors.New("source attempt budget exhausted")

// Charge before network I/O. Concurrent crawlers and resumed workers share the same ceiling.
func reserveSource(ctx *sdk.AppCtx, j *prospectingJob) error {
	if j == nil {
		return nil
	}
	result, err := ctx.AppDB().Exec(`UPDATE prospecting_jobs SET source_attempts=source_attempts+1 WHERE id=? AND project_id=? AND lease_token=? AND (?=0 OR source_attempts<?)`, j.ID, ctx.CurrentProject(), j.leaseToken, j.Options.MaxSourceAttempts, j.Options.MaxSourceAttempts)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errBudget
	}
	return nil
}

func approvedQueries(args map[string]any) ([]string, error) {
	raw, ok := args["queries"]
	if !ok {
		return nil, nil
	}
	var queries []string
	switch v := raw.(type) {
	case []string:
		queries = v
	case []any:
		for _, q := range v {
			s, ok := q.(string)
			if !ok {
				return nil, errors.New("expected query strings")
			}
			queries = append(queries, s)
		}
	default:
		return nil, errors.New("queries must be an array")
	}
	if len(queries) == 0 || len(queries) > 10 || stringArg(args, "query") != "" {
		return nil, errors.New("supply either query or 1–10 approved queries")
	}
	seen := map[string]bool{}
	out := []string{}
	for _, q := range queries {
		q = strings.TrimSpace(q)
		k := strings.ToLower(compactWhitespace(q))
		if k == "" || len(q) > 512 {
			return nil, errors.New("each query must be 1–512 bytes")
		}
		if !seen[k] {
			out = append(out, q)
			seen[k] = true
		}
	}
	return out, nil
}
func (j *prospectingJob) query() string {
	if j.State.QueryIndex < len(j.Options.Queries) {
		return j.Options.Queries[j.State.QueryIndex]
	}
	return j.Options.Query
}
func (j *prospectingJob) progressCount() int {
	if j.Options.QualificationMode == "commercial" {
		return j.Counts["reviewable"]
	}
	return j.Counts["complete_leads"]
}
func (j *prospectingJob) candidateLimit() int {
	if j.Options.MaxCandidates > 0 {
		return j.Options.MaxCandidates
	}
	return j.Options.Limit
}
func (j *prospectingJob) moreQueries() bool {
	return j.State.QueryIndex+1 < len(j.Options.Queries) && j.Counts["discovered"] < j.candidateLimit() && (j.Options.Source != "google_places" || j.State.PlacesRequests < j.Options.MaxPlacesRequests) && (j.Options.MaxSourceAttempts == 0 || j.SourceAttempts < j.Options.MaxSourceAttempts)
}
func (j *prospectingJob) rotate() {
	j.State.QueryIndex++
	j.State.Phase = "discover"
	j.State.PageToken = ""
	j.State.NextPageToken = ""
	j.State.Page = nil
	j.State.Index = 0
	j.State.WebResults = nil
}
func discoveryFailure(j *prospectingJob, err error) error {
	if errors.Is(err, errBudget) || containsAny(strings.ToLower(err.Error()), []string{"daily google", "not authorized", "permission denied", "unauthorized"}) {
		return err
	}
	if len(j.Options.Queries) == 0 {
		return err
	}
	j.State.Failures = append(j.State.Failures, fmt.Sprintf("query %d: %s", j.State.QueryIndex+1, truncate(err.Error(), 240)))
	j.State.ConsecutiveFailures++
	if j.moreQueries() {
		j.rotate()
		j.State.RetryAt = time.Now().Unix() + (2 << min(5, j.State.ConsecutiveFailures-1))
	} else {
		j.State.Phase = "qualify"
	}
	return nil
}

// A campaign can share a scope across workers, including new runs after an
// interruption. An explicit scope avoids changing unrelated searches.
func claimQuery(ctx *sdk.AppCtx, j *prospectingJob) (bool, error) {
	if j.Options.SearchScope == "" || len(j.State.WebResults) > 0 || len(j.State.Page) > 0 || j.State.PageToken != "" {
		return true, nil
	}
	res, err := ctx.AppDB().Exec(`INSERT INTO prospecting_query_claims(project_id,scope,source,normalized_query,run_id) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, ctx.CurrentProject(), j.Options.SearchScope, j.Options.Source, strings.ToLower(compactWhitespace(j.query())), j.ID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func stockIDs(args map[string]any) ([]int64, error) {
	v, ok := args["candidate_ids"]
	if !ok {
		return nil, nil
	}
	var ids []int64
	if err := json.Unmarshal([]byte(mustJSON(v)), &ids); err != nil || len(ids) < 1 || len(ids) > 20 {
		return nil, errors.New("candidate_ids must contain 1–20 unique IDs")
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] || id < 1 {
			return nil, errors.New("invalid or duplicate candidate id")
		}
		seen[id] = true
	}
	return ids, nil
}
func loadStock(ctx *sdk.AppCtx, j *prospectingJob) error {
	for _, id := range j.Options.CandidateIDs {
		x, err := getCandidate(ctx.AppDB(), ctx.CurrentProject(), id)
		if err != nil {
			return err
		}
		if x == nil || x.ProfileID != j.ProfileID {
			return errors.New("candidate missing from this target profile")
		}
		if err := recordRunItem(ctx, j, fmt.Sprintf("stock:%d", id), x, false, ""); err != nil {
			return err
		}
	}
	j.State.Phase = "qualify"
	return nil
}
