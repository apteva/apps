package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

func object(required []string, properties map[string]any) map[string]any {
	schema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func (a *App) tools() []sdk.Tool {
	wake := map[string]any{"io.apteva/wakeOnResult": "always"}
	id := map[string]any{"type": "integer", "description": "Mission id. May be omitted when you lead or judge exactly one open mission."}
	checkFields := map[string]any{
		"check":    map[string]any{"type": "integer", "minimum": 1, "description": "Check number from the brief."},
		"evidence": map[string]any{"type": "string", "description": "What was done and where to verify it."},
		"percent":  map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
		"reason":   map[string]any{"type": "string", "description": "One sentence, required for scoring."},
	}
	checkBatch := map[string]any{"type": "array", "minItems": 1, "maxItems": maxChecks, "items": object([]string{"check"}, maps.Clone(checkFields))}
	checkFields["checks"], checkFields["mission_id"] = checkBatch, id
	tools := []sdk.Tool{
		{
			Name:        "mission_start",
			Description: "Create a new running mission for explicit direct automation only. For saved drafts use mission_launch after operator approval. Start once the operator has agreed an outcome, finite checks or continuous objectives, and the limits. Omit budgets, pace and hard_stop unless the operator requests them. The lead builds and runs the team; the judge decides how far each check is met. The lead defaults to you and the judge defaults to the lead. Reuse a stable idempotency_key on retries.",
			InputSchema: object([]string{"outcome", "checks"}, map[string]any{
				"outcome": map[string]any{"type": "string", "description": "What should be true at the end, in the operator's words."},
				"title":   map[string]any{"type": "string", "description": "Short name shown in lists."},
				"checks": map[string]any{"type": "array", "minItems": 1, "maxItems": maxChecks, "description": "Two to five statements that are plainly true when the mission is done.",
					"items": object([]string{"statement"}, map[string]any{
						"statement": map[string]any{"type": "string"},
						"weight":    map[string]any{"type": "number", "description": "Share of the mission this check stands for. Default 1."},
					})},
				"budget_usd":      map[string]any{"type": "number", "description": "Budget in dollars for the whole team. Only measured on models that report a cost. 0 or omitted means none."},
				"budget_tokens":   map[string]any{"type": "integer", "description": "Budget in tokens for the whole team (input plus output; cached input is not counted). Works on every model, including subscriptions. 0 or omitted means none."},
				"pace_amount":     map[string]any{"type": "number", "description": "How much the team should use per pace window at most, to run at a moderate pace. 0 or omitted means no pace."},
				"pace_unit":       map[string]any{"type": "string", "enum": []string{"tokens", "usd"}, "description": "Default tokens."},
				"pace_window":     map[string]any{"type": "string", "enum": []string{"hour", "day"}, "description": "Default hour."},
				"hard_stop":       map[string]any{"type": "boolean", "description": "Only when explicitly requested, put the mission in Waiting after measured usage reaches a total. Does not interrupt agent calls. Defaults to false."},
				"hours":           map[string]any{"type": "number", "description": "Time limit from now. 0 or omitted means none."},
				"max_agents":      map[string]any{"type": "integer", "description": "Largest team the lead may build. 0 or omitted means no limit from the mission."},
				"approvals":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Actions the team must ask the operator about first."},
				"lead_agent_id":   map[string]any{"type": "integer", "description": "The agent that runs the mission. It must be able to create and manage agents if it needs a team."},
				"judge_agent_id":  map[string]any{"type": "integer", "description": "The agent whose percentages count. Name a different agent from the lead when the mission spends real money or acts outside the platform."},
				"keep_team":       map[string]any{"type": "boolean", "description": "Keep the team's agents after the mission ends (default true). False asks the lead to delete them."},
				"idempotency_key": map[string]any{"type": "string"},
			}), Meta: wake, HandlerCtx: a.toolStart,
		},
		{
			Name:        "mission_get",
			Description: "Read a single mission with the control_revision needed for mission_set_limits and mission_resume. Use mission_list for a project overview. Returns its state, each check with evidence and percent, spend against the limits, recent history and the team. Call it before acting on a mission and whenever you are unsure where it stands.",
			InputSchema: object(nil, map[string]any{"mission_id": id}), HandlerCtx: a.toolGet,
		},
		{
			Name:        "mission_report",
			Description: "Record a completed milestone or a blocker in mission history. This does not send a message or pause the mission. " + communicationGuidance,
			InputSchema: object([]string{"kind", "text"}, map[string]any{
				"mission_id": id,
				"kind":       map[string]any{"type": "string", "enum": []string{"milestone", "blocker"}},
				"text":       map[string]any{"type": "string"},
			}), Meta: wake, HandlerCtx: a.toolReport,
		},
		{
			Name:        "mission_check",
			Description: "Submit all ready evidence in one checks array. The judge may score with percent and reason using existing evidence. For one check the same fields work at top level. A lead who also judges can use mission_finish directly.",
			InputSchema: object(nil, checkFields), Meta: wake, HandlerCtx: a.toolCheck,
		},
		{
			Name:        "mission_finish",
			Description: "Finish when every check is verified at 100%. The judge can include all remaining checks here in one call. Give check number and reason for each, adding evidence only where missing. Percent defaults to 100. A separate judge needs team evidence.",
			InputSchema: object(nil, map[string]any{
				"mission_id": id,
				"summary":    map[string]any{"type": "string", "description": "What was delivered, for the final report."},
				"checks":     checkBatch,
			}), Meta: map[string]any{"io.apteva/wakeOnResult": "on_error"}, HandlerCtx: a.toolFinish,
		},
	}
	addPlanSchema(tools[0].InputSchema)
	for i := range tools {
		switch tools[i].Name {
		case "mission_check", "mission_finish", "mission_report":
			tools[i].InputSchema["properties"].(map[string]any)["round"] = map[string]any{"type": "integer", "description": "Required on reopened missions."}
		}
	}
	preview := tools[0]
	preview.Name = "mission_preview"
	preview.Description = "Save a draft mission. Omit mission_id and draft_revision for a new plan. To replace your draft, use mission_get then pass its mission_id and draft_revision with the full revised plan. Supply outcome and max_agents. Finite requires checks and hours. Continuous requires objectives and allows no deadline. Track usage without limits by default. Omit budgets, pace and hard_stop unless the operator requests them. Preserve agreed limits on revisions. Works in empty projects. Omit lead_agent_id to propose a new Manager. Omit judge_agent_id for lead review. No agents or work start until the operator explicitly asks to launch. Use mission_launch for that request."
	preview.HandlerCtx = a.toolPreview
	preview.Meta = nil
	preview.InputSchema = maps.Clone(tools[0].InputSchema)
	preview.InputSchema["required"] = []string{"outcome", "max_agents"}
	props := maps.Clone(preview.InputSchema["properties"].(map[string]any))
	delete(props, "idempotency_key")
	props["mission_id"] = map[string]any{"type": "integer", "minimum": 1, "description": "Only for revising your existing draft."}
	props["draft_revision"] = map[string]any{"type": "string", "description": "Current draft_revision from mission_get. Required with mission_id."}
	props["hours"] = map[string]any{"type": "number", "exclusiveMinimum": 0, "maximum": 8760}
	props["max_agents"] = map[string]any{"type": "integer", "minimum": 1, "description": "Maximum new specialists, excluding the lead and reviewer. Use 1 for a Manager with one specialist."}
	props["lead_agent_id"] = map[string]any{"type": "integer", "minimum": 1, "description": "Existing running project lead. Omit to propose creating one Manager at launch."}
	props["judge_agent_id"] = map[string]any{"type": "integer", "minimum": 1, "description": "Optional existing running reviewer. Defaults to the lead."}
	preview.InputSchema["properties"] = props
	tools = append(tools, preview, a.listTool(), a.launchTool())
	return append(append(tools, a.controlTools()...), a.ongoingTools()...)
}

func str(args map[string]any, key string) string {
	value, _ := args[key].(string)
	return strings.TrimSpace(value)
}

func num(args map[string]any, key string) (float64, bool) {
	switch value := args[key].(type) {
	case float64:
		return value, true
	case int:
		return float64(value), true
	case int64:
		return float64(value), true
	case json.Number:
		parsed, err := value.Float64()
		return parsed, err == nil
	}
	return 0, false
}

func decode(value any, out any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func caller(ctx context.Context, app *sdk.AppCtx) (int64, string, error) {
	c := sdk.CallerFrom(ctx)
	if c == nil || c.AgentID <= 0 {
		return 0, "", errors.New("trusted agent context required")
	}
	projectID := strings.TrimSpace(c.ProjectID)
	if projectID == "" && app != nil {
		projectID = strings.TrimSpace(app.CurrentProject())
	}
	if projectID == "" {
		return 0, "", errors.New("trusted project context required")
	}
	return c.AgentID, projectID, nil
}

// mission resolves the mission a tool call is about and checks that the
// caller belongs to it.
func (a *App) mission(ctx context.Context, app *sdk.AppCtx, args map[string]any) (*Mission, int64, bool, error) {
	agentID, projectID, err := caller(ctx, app)
	if err != nil {
		return nil, 0, false, err
	}
	var m *Mission
	if raw, ok := num(args, "mission_id"); ok && raw > 0 {
		if m, err = a.store.Get(projectID, int64(raw)); err != nil {
			return nil, 0, false, err
		}
	} else {
		mine, err := a.store.ActiveFor(projectID, agentID)
		if err != nil {
			return nil, 0, false, err
		}
		if len(mine) != 1 {
			return nil, 0, false, fmt.Errorf("pass mission_id: you lead or judge %d open missions", len(mine))
		}
		if m, err = a.store.Get(projectID, mine[0].ID); err != nil {
			return nil, 0, false, err
		}
	}
	if m.Status == statusDraft {
		if agentID != m.CreatedByAgent {
			return nil, 0, false, errors.New("only the author can access this draft without project read access")
		}
		return m, agentID, false, nil
	}
	member, judge := a.onTeam(app, m, agentID)
	if !member {
		return nil, 0, false, fmt.Errorf("you are not on mission %d: only its lead, its judge and agents labelled %s can act on it", m.ID, m.Label)
	}
	// Bring usage up to date, so the budget line in the reply is current.
	if err := a.pass(ctx, app, m.ProjectID, m.ID, refreshAfter); err == nil {
		if fresh, err := a.store.Get(m.ProjectID, m.ID); err == nil {
			m = fresh
		}
	}
	return m, agentID, judge, nil
}

func (a *App) toolStart(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	for _, key := range []string{"mission_id", "draft_revision", "status"} {
		if _, ok := args[key]; ok {
			return nil, errors.New("use mission_preview for drafts and ask the operator to launch them in Missions")
		}
	}
	agentID, projectID, err := caller(ctx, app)
	if err != nil {
		return nil, err
	}
	in, err := missionInput(args, projectID, agentID)
	if err != nil {
		return nil, err
	}
	in.activityTrace = sdk.ActivityTrace(ctx)
	mission, created, err := a.start(app, in)
	if err != nil {
		return nil, err
	}
	next := fmt.Sprintf("The lead (agent %d) has been briefed.", mission.LeadAgentID)
	if mission.LeadAgentID == agentID {
		next = fmt.Sprintf("You lead this mission. Label every agent you create for it with %s.", mission.Label)
	}
	return map[string]any{"mission": mission, "created": created, "next": next, "budget": mission.Budget.Line}, nil
}

func (a *App) toolGet(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	// Reading on behalf of an operator must not run a watch pass or
	// confer any authority to act on this mission.
	if projectReader(ctx, app) {
		raw, ok := num(args, "mission_id")
		if !ok || raw < 1 || float64(int64(raw)) != raw {
			return nil, errors.New("pass a mission_id from mission_list")
		}
		a.watching.Lock()
		defer a.watching.Unlock()
		m, err := a.store.Get(sdk.CallerFrom(ctx).ProjectID, int64(raw))
		if err != nil {
			return nil, err
		}
		return a.bundle(app, m)
	}
	m, _, _, err := a.mission(ctx, app, args)
	if err != nil {
		return nil, err
	}
	return a.bundle(app, m)
}

func (a *App) toolReport(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	m, agentID, _, err := a.mission(ctx, app, args)
	if err != nil {
		return nil, err
	}
	if err := requireRound(m, args); err != nil {
		return nil, err
	}
	kind := str(args, "kind")
	if err := a.report(m, agentID, kind, str(args, "text")); err != nil {
		return nil, err
	}
	out := map[string]any{"mission_id": m.ID, "recorded": kind, "budget": a.budgetLine(m, agentID)}
	if kind == "blocker" {
		out["next"] = communicationGuidance
	}
	return out, nil
}

func (a *App) toolCheck(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	m, agentID, _, err := a.mission(ctx, app, args)
	if err != nil {
		return nil, err
	}
	if err := requireRound(m, args); err != nil {
		return nil, err
	}
	updates, err := parseUpdates(args, false)
	if err != nil {
		return nil, err
	}
	if err = a.reviewChecks(app, m, agentID, updates, nil); err != nil {
		return nil, err
	}
	fresh, err := a.store.Get(m.ProjectID, m.ID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"mission_id": m.ID, "mission_percent": fresh.Percent, "budget": a.budgetLine(fresh, agentID)}
	if _, batch := args["checks"]; !batch {
		check, err := a.store.FindCheck(m.ID, updates[0].Position)
		if err != nil {
			return nil, err
		}
		out["check"] = check
	} else {
		out["updated"] = len(updates)
	}
	if fresh.Percent == 100 {
		out["next"] = "Every check is at 100. The lead can call mission_finish."
	}
	return out, nil
}

func (a *App) toolFinish(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	m, agentID, _, err := a.mission(ctx, app, args)
	if err != nil {
		return nil, err
	}
	if err := requireRound(m, args); err != nil {
		return nil, err
	}
	if agentID != m.LeadAgentID && agentID != m.JudgeAgentID {
		return nil, fmt.Errorf("only the lead (agent %d) or the judge finishes the mission", m.LeadAgentID)
	}
	updates, err := parseUpdates(args, true)
	if err != nil {
		return nil, err
	}
	summary := str(args, "summary")
	if err := a.reviewChecks(app, m, agentID, updates, &summary); err != nil {
		return nil, err
	}
	return map[string]any{"mission_id": m.ID, "status": statusDone, "budget": a.budgetLine(m, agentID)}, nil
}

// budgetLine is the sentence every reply carries, with the caller's own use.
func (a *App) budgetLine(m *Mission, agentID int64) string {
	fresh, err := a.store.Get(m.ProjectID, m.ID)
	if err != nil || fresh.Budget == nil {
		return ""
	}
	line := fresh.Budget.Line
	if usage, err := a.store.usageByAgent(m.ID); err == nil {
		if mine, ok := usage[agentID]; ok && mine.Tokens > 0 {
			line += " You have used " + count(mine.Tokens) + " tokens of it."
		}
	}
	return line
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func missionInput(args map[string]any, projectID string, agentID int64) (CreateInput, error) {
	in := CreateInput{ProjectID: projectID, CreatedByAgent: agentID, Title: str(args, "title"), Outcome: str(args, "outcome"), KeepTeam: true, IdempotencyKey: str(args, "idempotency_key")}
	in.Mode = str(args, "mode")
	if err := decode(args, &in.Plan); err != nil {
		return in, err
	}
	if raw, ok := args["checks"]; ok {
		if err := decode(raw, &in.Checks); err != nil {
			return CreateInput{}, errors.New(`checks must be a list of {"statement": "..."}`)
		}
	}
	if raw, ok := args["approvals"]; ok {
		if err := decode(raw, &in.Approvals); err != nil {
			return CreateInput{}, errors.New("approvals must be a list of actions")
		}
	}
	// Optional limits must not turn into unlimited usage on a parse error.
	for key, dst := range map[string]any{"budget_usd": &in.BudgetUSD, "budget_tokens": &in.Budget.BudgetTokens, "pace_amount": &in.Budget.PaceAmount, "hard_stop": &in.Budget.HardStop} {
		if raw, present := args[key]; present && (raw == nil || decode(raw, dst) != nil) {
			return CreateInput{}, fmt.Errorf("invalid %s", key)
		}
	}
	in.Budget.PaceUnit, in.Budget.PaceWindow = str(args, "pace_unit"), str(args, "pace_window")
	in.Hours, _ = num(args, "hours")
	if value, ok := num(args, "max_agents"); ok {
		in.MaxAgents = int(value)
	}
	in.LeadAgentID = agentID
	if value, ok := num(args, "lead_agent_id"); ok && value > 0 {
		in.LeadAgentID = int64(value)
	}
	if value, ok := num(args, "judge_agent_id"); ok && value > 0 {
		in.JudgeAgentID = int64(value)
	}
	if keep, ok := args["keep_team"].(bool); ok {
		in.KeepTeam = keep
	}
	return in, nil
}
