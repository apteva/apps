package main

import (
	"context"
	"errors"
	"fmt"

	sdk "github.com/apteva/app-sdk"
)

const projectRead = "missions.read_project"

// Project-wide reads are opt-in, even on installs whose default is allow.
// The gateway supplies both the caller and the grants for this installation.
// Neither a thread name nor absence from the agent directory proves identity.
func projectReader(ctx context.Context, app *sdk.AppCtx) bool {
	return conversationGrant(ctx, app, projectRead)
}

func conversationGrant(ctx context.Context, app *sdk.AppCtx, permission string) bool {
	c := sdk.CallerFrom(ctx)
	if c == nil || app == nil || c.AgentID <= 0 || c.AppInstallID != 0 || c.SubjectID != "" || c.SubjectType != "" || c.ThreadID == "main" || c.ProjectID == "" || c.ProjectID != app.CurrentProject() || c.ThreadRole != "conversation" || c.ThreadID == "" {
		return false
	}
	for _, g := range c.Grants {
		if g.Permission == permission && g.Effect == "allow" && g.Resource == "*" {
			return c.Allows(permission, "*")
		}
	}
	return false
}

func (a *App) listTool() sdk.Tool {
	return sdk.Tool{
		Name:        "mission_list",
		Description: "List missions in this project, including missions led by other agents. Use for questions about what missions exist. Requires an explicit project read grant in a conversation. Omit status for all states. Pass next_before_id back as before_id for the next page.",
		InputSchema: object(nil, map[string]any{
			"status":    map[string]any{"type": "string", "enum": []string{"all", "open", statusDraft, statusRunning, statusPaused, statusWaiting, statusDone, statusFailed, statusCancelled}, "description": "Use draft for unlaunched plans. Open includes running, paused and waiting."},
			"mode":      options("finite", "continuous"),
			"before_id": map[string]any{"type": "integer", "minimum": 1},
		}),
		HandlerCtx: a.toolList,
	}
}

type missionSummary struct {
	Parent      int64  `json:"parent_mission_id,omitempty"`
	Predecessor int64  `json:"predecessor_mission_id,omitempty"`
	Revision    int    `json:"agreement_revision"`
	VerifiedAt  string `json:"verified_at,omitempty"`
	Mode        string `json:"mode"`
	Health      string `json:"health,omitempty"`
	Due         string `json:"next_review_at,omitempty"`
	Freshness   string `json:"freshness,omitempty"`
	Round       int    `json:"round"`
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	Lead        int64  `json:"lead_agent_id"`
	Judge       int64  `json:"judge_agent_id"`
	Percent     int    `json:"percent"`
	Updated     string `json:"updated_at"`
}
type missionPage struct {
	Missions     []missionSummary `json:"missions"`
	NextBeforeID int64            `json:"next_before_id,omitempty"`
}

func (a *App) toolList(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	if !projectReader(ctx, app) {
		return nil, errors.New("listing all missions requires an explicit missions.read_project grant for this agent in a conversation")
	}
	project := sdk.CallerFrom(ctx).ProjectID
	query := "SELECT " + missionColumns + " FROM missions WHERE project_id=?"
	values := []any{project}
	if mode, ok := args["mode"]; ok {
		if mode != "finite" && mode != continuous {
			return nil, errors.New("invalid mission mode")
		}
		query += " AND mode=?"
		values = append(values, mode)
	}
	if raw, ok := args["status"]; ok {
		switch raw {
		case "all":
		case "open":
			query += " AND status IN ('running','paused','waiting')"
		case statusDraft, statusRunning, statusPaused, statusWaiting, statusDone, statusFailed, statusCancelled:
			query += " AND status=?"
			values = append(values, raw)
		default:
			return nil, errors.New("invalid mission status")
		}
	}
	if _, ok := args["before_id"]; ok {
		id, valid := num(args, "before_id")
		if !valid || id < 1 || float64(int64(id)) != id {
			return nil, errors.New("before_id must be a positive integer")
		}
		query += " AND id<?"
		values = append(values, int64(id))
	}
	const size = 25
	rows, err := a.store.db.QueryContext(ctx, query+" ORDER BY id DESC LIMIT ?", append(values, size+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := missionPage{Missions: []missionSummary{}}
	for rows.Next() {
		if len(page.Missions) == size {
			page.NextBeforeID = page.Missions[size-1].ID
			break
		}
		v, err := scanMission(rows)
		if err != nil {
			return nil, err
		}
		page.Missions = append(page.Missions, missionSummary{Parent: v.Parent, Predecessor: v.Predecessor, Revision: v.Revision, VerifiedAt: v.VerifiedAt, ID: v.ID, Title: v.Title, Status: v.Status, Lead: v.LeadAgentID, Judge: v.JudgeAgentID, Updated: v.UpdatedAt, Mode: v.Mode, Health: v.Health, Due: v.Due, Freshness: v.Freshness, Round: v.Round})
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range page.Missions {
		m := &page.Missions[i]
		if m.Mode == continuous {
			continue
		}
		if m.Percent, err = a.store.percent(m.ID); err != nil {
			return nil, fmt.Errorf("read mission progress: %w", err)
		}
	}
	return page, nil
}
