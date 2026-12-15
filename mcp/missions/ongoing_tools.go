package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"

	sdk "github.com/apteva/app-sdk"
)

// A successful standalone pace call can yield the turn, even with no
// arguments. Read the pending timer from the existing wake context instead.
const wakeGuidance = "Use pending_wake_at in [WAKE STATE] and all responsibilities. Preserve an earlier useful wake. If the timer is missing or too late, set pace(sleep=...) directly for the earliest obligation, at most 24h ahead. Make this your last call. A bare pace() can end the turn without setting a timer."

const continuousBrief = "Read mission_get for objectives, approval boundaries, team and current agreement_revision. Assess the baseline now. Verify business data via authorized sources. Use mission_review with evidence and choose next_review_at yourself. Follow review_policy. Missions manages its event subscriptions. Do not subscribe separately. Preserve the previous last_review.next_review_at during early reviews. Record extra named checkpoints in follow_ups. For derived metrics submit raw samples or numerator and denominator, omitting value. Investigate breaches, verify recovery and notify on material changes. Keep healthy reviews quiet unless requested. Ask via an authorized communication app before consequential decisions, continue independent work and report missing access once. Read mission_commitments before sleeping. " + wakeGuidance + " Reassess after waking. Never finish an ongoing mission. Only the operator ends it."

func requireRound(m *Mission, args map[string]any) error {
	if _, ok := args["round"]; ok || m.Round > 1 {
		n, valid := num(args, "round")
		if !valid || n != float64(m.Round) {
			return errors.New("pass the current round from mission_get")
		}
	}
	return nil
}

func (a *App) commitments(ctx context.Context, app *sdk.AppCtx, _ map[string]any) (any, error) {
	id, project, err := caller(ctx, app)
	if err != nil || project != app.CurrentProject() {
		return nil, errors.New("scoped agent required")
	}
	ms, err := a.store.ActiveFor(project, id)
	if err != nil {
		return nil, err
	}
	type item struct {
		ID       int64  `json:"mission_id"`
		Revision int    `json:"agreement_revision"`
		Due      string `json:"next_review_at"`
		Name     string `json:"name,omitempty"`
		Verify   bool   `json:"verify_pending"`
	}
	out := []item{}
	for _, m := range ms {
		if m.Mode != continuous || m.Status != statusRunning {
			continue
		}
		if m.Pending != nil && id == m.JudgeAgentID {
			out = append(out, item{m.ID, m.Revision, m.Pending.At, "verify", true})
		} else if id == m.LeadAgentID {
			regular := m.Due
			if m.Signal == "" && len(m.Checkpoints) > 0 && regular == m.Checkpoints[0].Due && m.Last != nil && !m.NeedsBaseline {
				regular = m.Last.Next
			}
			if m.Pending != nil && m.Signal == "" {
				regular = m.Pending.Next
			}
			out = append(out, item{m.ID, m.Revision, regular, "review", false})
			if m.Standing != "" && m.Standing != regular {
				out = append(out, item{m.ID, m.Revision, m.Standing, "standing", false})
			}
			for _, cp := range m.Checkpoints {
				out = append(out, item{m.ID, m.Revision, cp.Due, cp.Name, false})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Due < out[j].Due })
	return map[string]any{"commitments": out, "next": wakeGuidance}, nil
}

func field(t, d string) map[string]any { return map[string]any{"type": t, "description": d} }
func options(values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values}
}
func array(item any) map[string]any { return map[string]any{"type": "array", "items": item} }
func policySchema() any {
	return object(nil, map[string]any{
		"events":                 array(object([]string{"source_install_id", "topic"}, map[string]any{"source_install_id": field("integer", "Source app installation in this project"), "topic": field("string", "Exact published business event")})),
		"daily_at":               field("string", "Optional daily local checkpoint HH:MM. Requires timezone. The lead can choose earlier times."),
		"cadence":                field("string", "Operator’s local review schedule, interpreted by the lead"),
		"timezone":               field("string", "IANA zone for local checkpoints"),
		"notifications":          field("string", "When to contact the operator, including digests"),
		"auto_recovery":          field("boolean", "Automatically wake the responsible agent on missed reviews. Defaults to true. Disable only on operator instruction."),
		"grace_minutes":          field("integer", "Mark overdue after this many minutes late, default 2"),
		"escalate_after_minutes": field("integer", "Escalate after this many minutes late, default 15, or 120 for a grace of at least 15 minutes"),
	})
}
func objectiveSchema() any {
	return array(object([]string{"statement"}, map[string]any{
		"aggregation": options("mean", "sum", "min", "max", "ratio", "percent"),
		"measure":     field("string", "Business measure and counting method"), "filters": field("string", "Cohort and exclusions to apply at source"),
		"max_source_lag_minutes": field("integer", "Require observed_at and expire older data"),
		"statement":              field("string", "Condition to maintain, including qualitative criteria."),
		"source":                 field("string", "Authorized data source. Required for numeric targets."),
		"unit":                   field("string", "Measurement unit"), "window": field("string", "Observation period"),
		"target": field("number", "Numeric threshold"), "comparison": options("gt", "gte", "lt", "lte"), "warning": field("number", "Warn beyond this threshold on the healthy side."),
	}))
}
func addPlanSchema(schema map[string]any) {
	schema["required"] = []string{"outcome"}
	p := schema["properties"].(map[string]any)
	p["recurring_budget"] = recurringSchema()
	p["mode"] = options("finite", "continuous")
	p["objectives"] = objectiveSchema()
	p["review_policy"] = policySchema()
	p["max_interval_minutes"] = field("integer", "Optional maximum time between reviews. The lead schedules itself.")
	p["parent_mission_id"] = field("integer", "Finite initiative under a running continuous mission.")
	p["predecessor_mission_id"] = field("integer", "New follow-up to a closed mission.")
}
func (a *App) ongoingTools() []sdk.Tool {
	id := field("integer", "Mission ID")
	props := map[string]any{
		"mission_id": id, "agreement_revision": field("integer", "From mission_get"), "request_id": field("string", "Unique per assessment. Keep on retry."),
		"follow_ups":     array(object([]string{"name", "due_at"}, map[string]any{"name": field("string", "Named additional review"), "due_at": field("string", "Future RFC3339 instant. Keep existing earlier obligations.")})),
		"trigger":        field("string", "Why you reviewed now"),
		"corrects":       field("string", "Previous request ID for a correction"),
		"decisions":      array(object([]string{"reference", "action", "status"}, map[string]any{"reference": field("string", "Opaque decision reference, never a secret"), "action": field("string", "Proposed action and scope"), "status": options("pending", "approved", "denied", "expired", "executed"), "receipt": field("string", "Non-secret execution receipt")})),
		"summary":        field("string", "Findings, corrective action and verification plan, or reviewer reason."),
		"next_review_at": field("string", "Future RFC3339 time chosen by lead. Set pace separately."),
		"decision":       options("verify", "reject"), "review_request_id": field("string", "Reviewer only. ID of pending assessment."),
		"observations": array(object([]string{"objective", "evidence"}, map[string]any{
			"samples": array(field("number", "Raw sample for mean, sum, min, max")), "numerator": field("number", "For ratio or percent"), "denominator": field("number", "For ratio or percent. Zero is unknown."),
			"period": field("string", "Actual measurement window"), "objective": field("integer", "One-based position"), "evidence": field("string", "Proof or missing-data reason"), "observed_at": field("string", "RFC3339 source time"),
			"value": field("number", "Measured value"), "health": options("on_track", "at_risk", "off_track", "unknown"),
		})),
	}
	tools := []sdk.Tool{
		{Name: "mission_review", Description: "Lead submits all observations and next_review_at for an ongoing mission. Separate reviewer sends decision and review_request_id instead. Use unknown for unavailable data.", InputSchema: object([]string{"mission_id", "agreement_revision", "request_id", "summary"}, props), HandlerCtx: a.submitReview},
		{Name: "mission_commitments", Description: "Your pending reviews in this project, earliest first. Use before your own pace call.", InputSchema: object(nil, map[string]any{}), HandlerCtx: a.commitments},
	}
	changeFields := map[string]any{"mission_id": id, "action": options("reopen", "amend", "reassign", "end"), "reason": field("string", "Operator's reason"), "lead_agent_id": field("integer", "Replacement running lead"), "reset_checks": array(field("integer", "Check number to reverify. Default all.")), "objectives": objectiveSchema(), "outcome": field("string", "Revised responsibility"), "approvals": array(field("string", "Requires explicit operator approval")), "max_interval_minutes": field("integer", "Maximum interval or zero for autonomous")}
	changeFields["review_policy"] = policySchema()
	for _, op := range []string{"review-now", "change-preview", "change-apply"} {
		name := "mission_" + map[string]string{"review-now": "review_now", "change-preview": "change_preview", "change-apply": "change_apply"}[op]
		required := []string{"mission_id", "action", "reason"}
		fields := maps.Clone(changeFields)
		desc := "Preview a mission change in an authorized operator conversation. Show affected checks and limits. Wait for explicit approval."
		if op == "change-apply" {
			desc = "Apply the exact operator-approved change. Repeat the preview fields and confirmation."
			fields["confirmation"] = field("string", "Preview token")
			required = append(required, "confirmation")
		}
		if op == "review-now" {
			desc = "Request a fresh review in an operator conversation."
			required = required[:1]
			fields = map[string]any{"mission_id": id}
		}
		tools = append(tools, sdk.Tool{Name: name, Description: desc, InputSchema: object(required, fields), HandlerCtx: func(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
			if !projectReader(ctx, app) || !conversationGrant(ctx, app, controlPermission) {
				return nil, errors.New("requires operator conversation with read and control grants")
			}
			var c Change
			for key := range args {
				if key != "_project_id" && fields[key] == nil {
					return nil, fmt.Errorf("unknown change field %s", key)
				}
			}
			if err := decode(args, &c); err != nil {
				return nil, err
			}
			if c.Action == "reopen" && !conversationGrant(ctx, app, launchPermission) {
				return nil, errors.New("reopening requires launch permission")
			}
			c.actor = fmt.Sprintf("conversation/%d/%s", sdk.CallerFrom(ctx).AgentID, sdk.CallerFrom(ctx).ThreadID)
			return a.operatorChange(app, app.CurrentProject(), op, c)
		}})
	}
	return tools
}
