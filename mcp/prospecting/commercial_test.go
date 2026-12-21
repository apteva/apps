package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type reviewPlatform struct {
	platformStub
	contact                                               map[string]any
	attrs                                                 []any
	upserts, updates, adds, checks                        int
	suppressed, ignorePatch, missingMembership, failFirst bool
	searches                                              []string
}

func (p *reviewPlatform) CallAppResultContext(c context.Context, app, tool string, args map[string]any, out any) error {
	var result any
	switch tool {
	case "web_search":
		q := stringArg(args, "query")
		p.searches = append(p.searches, q)
		if p.failFirst && q != "good" {
			return errors.New("HTTP 503")
		}
		result = map[string]any{"results": []any{map[string]any{"title": "Acme Repairs", "url": "https://acme.example/", "snippet": "Repair services and quotes"}}}
	case "email_check":
		if args["smtp"] != false || args["provider"] != "local" {
			return errors.New("unexpected external check")
		}
		p.checks++
		result = map[string]any{"syntax_ok": true, "routable": true, "disposable": false, "mailbox_status": "unknown"}
	case "contacts_get_context", "contacts_get":
		if p.contact != nil {
			p.contact["attributes"] = p.attrs
		}
		result = map[string]any{"found": p.contact != nil, "contact": p.contact}
		if p.suppressed {
			result.(map[string]any)["conversations"] = []any{map[string]any{"status": "open"}}
		}
	case "contacts_search":
		result = map[string]any{"total": 0, "contacts": []any{}}
	case "contacts_upsert_by_channel":
		p.upserts++
		p.contact = map[string]any{"id": 91, "primary_email": args["value"], "status": "active", "updated_at": "revision-one"}
		result = map[string]any{"contact": p.contact, "was_created": true}
	case "contacts_update":
		p.updates++
		patch := args["patch"].(map[string]any)
		if patch["expected_updated_at"] != "revision-one" {
			return errors.New("missing version guard")
		}
		if !p.ignorePatch {
			p.attrs = patch["attributes"].([]any)
		}
		result = map[string]any{}
	case "lists_add_contact":
		p.adds++
		result = map[string]any{}
	case "lists_membership":
		result = map[string]any{"lists": []any{map[string]any{"id": 42}}}
		if p.missingMembership {
			result = map[string]any{"lists": []any{}}
		}
	default:
		return p.platformStub.CallAppResult(app, tool, args, out)
	}
	return json.Unmarshal([]byte(mustJSON(result)), out)
}
func reviewFixture(t *testing.T) (*reviewPlatform, *sdk.AppCtx, *TargetProfile) {
	t.Helper()
	p := &reviewPlatform{}
	p.sourcePages = map[string]any{
		"https://acme.example/":         map[string]any{"status": 200, "text": "Our repair services. Email office@acme.example", "links": []webLink{{URL: "/quote", Text: "Request an estimate"}, {URL: "/policies", Text: "Policies"}, {URL: "https://others.example/quote"}}},
		"https://acme.example/quote":    map[string]any{"status": 200, "text": "For a repair estimate, submit photos and dimensions. Book an appointment by phone. We confirm within 24 hours."},
		"https://acme.example/policies": map[string]any{"status": 200, "text": "A deposit is required before work begins."},
	}
	ctx := newTestContext(t, p)
	profile, err := createProfile(ctx.AppDB(), ctx.CurrentProject(), map[string]any{"name": "Repairs"})
	if err != nil {
		t.Fatal(err)
	}
	return p, ctx, profile
}
func reviewSeed(t *testing.T, ctx *sdk.AppCtx, profile *TargetProfile) *Candidate {
	t.Helper()
	x, _, err := insertCandidate(ctx.AppDB(), ctx.CurrentProject(), candidateInput{ProfileID: profile.ID, CompanyName: "Acme", Website: "https://acme.example/"}, profile)
	if err != nil {
		t.Fatal(err)
	}
	out, err := qualifyCandidateContext(context.Background(), ctx, x.ID, 3, reviewOptions{"commercial", "test_dossier"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return out["candidate"].(*Candidate)
}
func reviewedItem(x *Candidate) map[string]any {
	return map[string]any{"id": x.ID, "ai_score": 85, "dossier": map[string]any{"date": "2026-12-21", "campaign_key": "repairs", "brand_key": "demo", "offer_key": "intake", "market": "US", "country_code": "US", "language": "en", "industry": "Repairs", "location": "Dallas TX", "assumptions": []string{"Volume unknown"}, "observation": "Requests need photos and dimensions", "solution": "Collect both on intake", "expected_outcome": "May reduce follow-up", "hook": "Repair estimate photos", "discovery_question": "How do you check dimensions?", "score_breakdown": []int{24, 18, 18, 17, 8}, "evidence_confidence": "high", "evidence": []string{x.Commercial.Pages[1].URL}}}
}
func TestCommercialCrawlAndReadTools(t *testing.T) {
	p, ctx, profile := reviewFixture(t)
	x := reviewSeed(t, ctx, profile)
	if !x.Commercial.Reviewable || len(p.calls) != 3 || p.checks != 1 || p.upserts != 0 {
		t.Fatalf("review=%+v calls=%d", x.Commercial, len(p.calls))
	}
	for _, term := range []string{"quotation", "intake", "booking", "requirements", "workflow", "services", "dimensions", "deposit"} {
		if !strings.Contains(mustJSON(x.Commercial.Pages), term) {
			t.Fatal(term)
		}
	}
	tools := (&App{}).MCPTools()
	if len(tools) != len((&App{}).Manifest().Provides.MCPTools) {
		t.Fatal("MCP surface changed")
	}
	for _, tool := range tools {
		if tool.Name == "prospecting_candidates_get" {
			full, err := tool.Handler(ctx, map[string]any{"id": x.ID})
			if err != nil {
				t.Fatal(err)
			}
			brief, err := tool.Handler(ctx, map[string]any{"id": x.ID, "compact": true})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(mustJSON(full), "artifact_id") && !strings.Contains(mustJSON(full), "retrieved_at") {
				t.Fatal("missing full evidence")
			}
			if !strings.Contains(mustJSON(brief), "dimensions") || strings.Contains(mustJSON(brief), "project_id") {
				t.Fatal(brief)
			}
		}
	}
	if _, err := updateCandidate(ctx.AppDB(), ctx.CurrentProject(), x.ID, map[string]any{"email": "new@acme.example"}); err != nil {
		t.Fatal(err)
	}
	next, _ := getCandidate(ctx.AppDB(), ctx.CurrentProject(), x.ID)
	if next.Commercial != nil {
		t.Fatal("stale email review survived edit")
	}
}
func TestReviewedBatchAndRetry(t *testing.T) {
	p, ctx, profile := reviewFixture(t)
	x := reviewSeed(t, ctx, profile)
	a := &App{}
	input := map[string]any{"list_ids": []any{42}, "dossier_field": "test_dossier", "items": []any{reviewedItem(x), map[string]any{"id": 999}, reviewedItem(x)}}
	for i := 0; i < 2; i++ {
		out, err := a.toolCandidatesAccept(ctx, input)
		if err != nil || out.(map[string]any)["succeeded"] != 1 {
			t.Fatalf("%v %v", out, err)
		}
	}
	if p.upserts != 1 || p.updates != 1 || p.adds != 2 {
		t.Fatalf("upserts=%d updates=%d adds=%d", p.upserts, p.updates, p.adds)
	}
	y, _ := getCandidate(ctx.AppDB(), ctx.CurrentProject(), x.ID)
	if y.Status != "accepted" || *y.CRMContactID != 91 {
		t.Fatal(y)
	}
}
func TestVerificationAndRelationshipFailures(t *testing.T) {
	for _, test := range []string{"readback", "membership", "conversation", "other offer", "insufficient score", "missing dossier"} {
		t.Run(test, func(t *testing.T) {
			p, ctx, profile := reviewFixture(t)
			x := reviewSeed(t, ctx, profile)
			args := reviewedItem(x)
			args["dossier_field"] = "test_dossier"
			args["list_ids"] = []any{42}
			switch test {
			case "readback":
				p.ignorePatch = true
			case "membership":
				p.missingMembership = true
			case "conversation":
				p.contact = map[string]any{"id": 91, "primary_email": x.Email}
				p.suppressed = true
			case "other offer":
				p.contact = map[string]any{"id": 91, "primary_email": x.Email, "updated_at": "revision-one"}
				p.attrs = []any{map[string]any{"key": "offer_key", "value": "another"}}
			case "insufficient score":
				args["minimum_score"] = 90
			case "missing dossier":
				delete(args, "dossier")
			}
			_, err := (&App{}).toolCandidatesAccept(ctx, args)
			if test == "other offer" {
				if err != nil || len(p.attrs) != 1 || p.upserts != 0 {
					t.Fatal(err, p.attrs)
				}
				return
			}
			if err == nil {
				t.Fatal("accepted")
			}
			if test == "readback" && p.updates != 2 {
				t.Fatal("expected one repair")
			}
			if test != "membership" && p.adds > 0 {
				t.Fatal("listed without verification")
			}
			y, _ := getCandidate(ctx.AppDB(), ctx.CurrentProject(), x.ID)
			if y.Status == "accepted" {
				t.Fatal("premature handoff")
			}
		})
	}
}
func TestRotationBudgetAndCompactResults(t *testing.T) {
	p, ctx, profile := reviewFixture(t)
	p.failFirst = true
	args := map[string]any{"source": "web", "queries": []string{"bad", " BAD ", "next", "good", "unused"}, "max_source_attempts": 6, "qualification_mode": "commercial", "max_pages": 3, "target_leads": 1, "idempotency_key": "rotation"}
	id := startPipeline(t, ctx, profile, args)
	for step := 0; step < 2; step++ {
		if err := pipelineWorker(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		j, _ := getProspectingJob(ctx, id)
		if j.State.RetryAt <= time.Now().Unix() || j.State.QueryIndex != step+1 {
			t.Fatalf("progress=%+v", j.State)
		}
		if err := pipelineWorker(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if len(p.searches) != step+1 {
			t.Fatal("ignored backoff")
		}
		ctx.AppDB().Exec("UPDATE prospecting_jobs SET lease_until=0 WHERE id=?", id)
	}
	j := finishPipeline(t, ctx, id)
	if fmt.Sprint(p.searches) != "[bad next good]" || j.Counts["reviewable"] != 1 || j.SourceAttempts != 6 || p.upserts != 0 {
		t.Fatalf("searches=%v job=%+v", p.searches, j)
	}
	out, e := (&App{}).toolRunGet(ctx, map[string]any{"id": id, "compact": true})
	if e != nil || !strings.Contains(mustJSON(out), "dimensions") || strings.Contains(mustJSON(out), "project_id") {
		t.Fatal(out, e)
	}
	if id != startPipeline(t, ctx, profile, args) {
		t.Fatal("duplicate run")
	}
	args["crm_mode"] = "auto"
	delete(args, "idempotency_key")
	args["profile_id"] = profile.ID
	if _, e := (&App{}).toolRun(ctx, args); e == nil {
		t.Fatal("commercial auto acceptance")
	}
}
func TestBudgetAndBulkDefer(t *testing.T) {
	p, ctx, profile := reviewFixture(t)
	id := startPipeline(t, ctx, profile, map[string]any{"source": "web", "queries": []string{"good", "unused"}, "max_source_attempts": 1, "qualification_mode": "commercial"})
	j := finishPipeline(t, ctx, id)
	if len(p.calls) != 0 || len(p.searches) != 1 || j.SourceAttempts != 1 {
		t.Fatal(j)
	}
	x := *j.Items[0].CandidateID
	result, err := (&App{}).toolCandidatesDefer(ctx, map[string]any{"items": []any{map[string]any{"id": x, "reason": "review later"}, map[string]any{"id": 999}}})
	if err != nil || result.(map[string]any)["succeeded"] != 1 {
		t.Fatal(result, err)
	}
}

func TestStockAndScopedQueries(t *testing.T) {
	p, ctx, profile := reviewFixture(t)
	x := reviewSeed(t, ctx, profile)
	if _, err := setCandidateDecision(ctx.AppDB(), ctx.CurrentProject(), x.ID, "deferred", "stock"); err != nil {
		t.Fatal(err)
	}
	id := startPipeline(t, ctx, profile, map[string]any{"source": "web", "candidate_ids": []int64{x.ID}, "qualification_mode": "commercial", "max_pages": 3})
	job := finishPipeline(t, ctx, id)
	if job.Counts["reviewable"] != 1 || len(p.searches) != 0 || p.checks != 2 {
		t.Fatal(job, p.searches, p.checks)
	}
	after, _ := getCandidate(ctx.AppDB(), ctx.CurrentProject(), x.ID)
	if after.Status != "deferred" || after.Commercial.RunID != id {
		t.Fatal("stock decision was changed")
	}
	for _, q := range []string{"Acme Repairs", "  ACME   REPAIRS "} {
		id = startPipeline(t, ctx, profile, map[string]any{"source": "web", "queries": []string{q}, "search_scope": "demo:day", "qualify": false})
		finishPipeline(t, ctx, id)
	}
	if len(p.searches) != 1 {
		t.Fatal(p.searches)
	}
}
func TestCommercialExcerptsIgnoreBoilerplate(t *testing.T) {
	pages := commercialPages([]webExtractPage{{URL: "https://site.test", Text: "All rights reserved. Information on performance."}, {URL: "https://other.test", Text: "Make a booking online."}}, "site.test")
	if len(pages) != 1 || len(pages[0].Topics) != 0 {
		t.Fatal(pages)
	}
}
func TestCommercialReplenishesAfterUnusableResults(t *testing.T) {
	p, ctx, profile := reviewFixture(t)
	p.sourcePages["https://acme.example/"] = map[string]any{"status": 200, "text": "No published email"}
	p.extractPages = p.sourcePages
	id := startPipeline(t, ctx, profile, map[string]any{"source": "web", "queries": []string{"one", "two"}, "limit": 1, "max_candidates": 2, "qualification_mode": "commercial", "target_leads": 1})
	j := finishPipeline(t, ctx, id)
	if len(p.searches) != 2 || j.Counts["reviewable"] != 0 || j.Counts["discovered"] != 1 {
		t.Fatal(j, p.searches)
	}
}

func TestCommercialExclusionAfterCrawlAndHandoffGuard(t *testing.T) {
	_, ctx, profile := reviewFixture(t)
	if _, err := addExclusion(ctx.AppDB(), ctx.CurrentProject(), "email", "office@acme.example", "opt out"); err != nil {
		t.Fatal(err)
	}
	x := reviewSeed(t, ctx, profile)
	if !x.Commercial.Excluded || x.Commercial.Reviewable {
		t.Fatal("extracted address bypassed an exclusion")
	}
	if _, err := setCandidateDecision(ctx.AppDB(), ctx.CurrentProject(), x.ID, "rejected", "opt out"); err != nil {
		t.Fatal(err)
	}
	if _, err := saveHandoffMode(ctx.AppDB(), ctx.CurrentProject(), x.ID, 91, "email", x.Email, false, "", true, &x.EditRevision); err == nil {
		t.Fatal("overrode a concurrent rejection")
	}
	if h, err := getHandoff(ctx.AppDB(), ctx.CurrentProject(), x.ID); h != nil || err != nil {
		t.Fatal(h, err)
	}
}

func TestCommercialCRMBlocksSuppressionAndExistingClients(t *testing.T) {
	for _, raw := range []string{
		`{"contact":{"channels":[{"kind":"email","deliverability":[{"suppressed":true}]}]}}`,
		`{"contact":{"tags":["client"]}}`,
		`{"contact":{"attributes":[{"key":"opted_out","value":true}]}}`,
		`{"contact":{"attributes":[{"key":"test_dossier","value":"prior"}]}}`,
		`{"collection_info":{"conversations":{"truncated":true}}}`,
	} {
		var state recordState
		if err := json.Unmarshal([]byte(raw), &state); err != nil {
			t.Fatal(err)
		}
		if state.blockReason("test_dossier", "") == "" {
			t.Fatal(raw)
		}
	}
}
