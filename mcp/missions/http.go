package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// The routes below serve the operator's page. The app is installed per
// project, so the project comes from the installation, not from the request.

func (a *App) project(w http.ResponseWriter, r *http.Request) (*sdk.AppCtx, string, bool) {
	if a.store == nil || a.ctx == nil {
		http.Error(w, "Missions is not ready", http.StatusServiceUnavailable)
		return nil, "", false
	}
	projectID := strings.TrimSpace(a.ctx.CurrentProject())
	if projectID == "" {
		projectID = strings.TrimSpace(r.URL.Query().Get("project_id"))
	}
	if projectID == "" {
		http.Error(w, "project required", http.StatusBadRequest)
		return nil, "", false
	}
	return a.ctx.WithProject(projectID), projectID, true
}

func fail(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, errNotFound) {
		status = http.StatusNotFound
	}
	writeJSON(w, status, map[string]any{"error": err.Error()})
}

func (a *App) handleAgents(w http.ResponseWriter, r *http.Request) {
	app, projectID, ok := a.project(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	agents, err := sdk.ListAgentsVia(app.PlatformAPI(), projectID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	type row struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	out := []row{}
	for _, agent := range agents {
		out = append(out, row{ID: agent.ID, Name: agent.Name, Status: agent.Status})
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}

func (a *App) handleMissions(w http.ResponseWriter, r *http.Request) {
	app, projectID, ok := a.project(w, r)
	if !ok {
		return
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/missions"), "/")
	if path == "" {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Cache-Control", "no-store")
			var statuses []string
			if raw := strings.TrimSpace(r.URL.Query().Get("status")); raw != "" {
				statuses = cleanStrings(strings.Split(raw, ","))
			}
			missions, err := a.store.List(projectID, statuses, 100)
			if err != nil {
				fail(w, err)
				return
			}
			if !draftOperator(r, projectID) {
				missions = slices.DeleteFunc(missions, func(m *Mission) bool { return m.Status == statusDraft })
			}
			writeJSON(w, http.StatusOK, map[string]any{"missions": missions})
		case http.MethodPost:
			var body struct {
				Plan
				Mode         string       `json:"mode"`
				Status       string       `json:"status"`
				MissionID    int64        `json:"mission_id"`
				Revision     string       `json:"draft_revision"`
				Title        string       `json:"title"`
				Outcome      string       `json:"outcome"`
				Checks       []CheckInput `json:"checks"`
				LeadAgentID  int64        `json:"lead_agent_id"`
				JudgeAgentID int64        `json:"judge_agent_id"`
				BudgetUSD    float64      `json:"budget_usd"`
				BudgetTokens int64        `json:"budget_tokens"`
				PaceAmount   float64      `json:"pace_amount"`
				PaceUnit     string       `json:"pace_unit"`
				PaceWindow   string       `json:"pace_window"`
				HardStop     bool         `json:"hard_stop"`
				Hours        float64      `json:"hours"`
				MaxAgents    int          `json:"max_agents"`
				Approvals    []string     `json:"approvals"`
				KeepTeam     *bool        `json:"keep_team"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
				fail(w, errors.New("invalid JSON"))
				return
			}
			in := CreateInput{Plan: body.Plan, Mode: body.Mode, ProjectID: projectID, Title: body.Title, Outcome: body.Outcome, Checks: body.Checks,
				LeadAgentID: body.LeadAgentID, JudgeAgentID: body.JudgeAgentID, BudgetUSD: body.BudgetUSD, Hours: body.Hours,
				Budget:    BudgetInput{BudgetTokens: body.BudgetTokens, PaceAmount: body.PaceAmount, PaceUnit: body.PaceUnit, PaceWindow: body.PaceWindow, HardStop: body.HardStop},
				MaxAgents: body.MaxAgents, Approvals: body.Approvals, KeepTeam: body.KeepTeam == nil || *body.KeepTeam}
			if body.Status == statusDraft {
				if !draftOperator(r, projectID) {
					http.Error(w, "operator required", 403)
					return
				}
				m, err := a.saveDraft(r.Context(), app, body.MissionID, body.Revision, in)
				if err != nil {
					fail(w, err)
					return
				}
				writeJSON(w, 200, map[string]any{"mission": m})
				return
			}
			if body.Status != "" && body.Status != statusRunning || body.MissionID != 0 || body.Revision != "" {
				fail(w, errors.New("invalid mission creation request"))
				return
			}
			mission, _, err := a.start(app, in)
			if err != nil {
				fail(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"mission": mission})
		default:
			http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
		}
		return
	}
	parts := strings.Split(path, "/")
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 || len(parts) > 2 {
		http.NotFound(w, r)
		return
	}
	mission, err := a.store.Get(projectID, id)
	if err != nil {
		fail(w, err)
		return
	}
	if mission.Status == statusDraft {
		w.Header().Set("Cache-Control", "no-store")
		if !draftOperator(r, projectID) {
			http.Error(w, "operator required", 403)
			return
		}
	}
	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		bundle, err := a.bundle(app, mission)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, bundle)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if parts[1] == "launch" || parts[1] == "prepare" || parts[1] == "discard" {
		a.reviewDraft(w, r, app, mission, parts[1])
		return
	}
	if parts[1] == "change-preview" || parts[1] == "change-apply" || parts[1] == "review-now" {
		if !draftOperator(r, projectID) {
			http.Error(w, "operator required", 403)
			return
		}
		var input Change
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&input) != nil {
			http.Error(w, "invalid change", 400)
			return
		}
		input.ID = id
		input.actor = "operator/" + r.Header.Get("X-User-ID")
		out, err := a.operatorChange(app, projectID, parts[1], input)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, out)
		return
	}
	if parts[1] == "recovery" && !draftOperator(r, projectID) {
		http.Error(w, "operator required", http.StatusForbidden)
		return
	}
	var body controlBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		fail(w, errors.New("invalid JSON"))
		return
	}
	action := parts[1]
	if action == "verdict" {
		if mission.Round > 1 && body.Round != mission.Round {
			fail(w, errors.New("stale round"))
			return
		}
		// The operator overrules the judge on one check.
		if body.Percent == nil {
			fail(w, errors.New("percent is required"))
			return
		}
		err = a.reviewChecks(app, mission, 0, []checkUpdate{{Position: body.Check, Percent: body.Percent, Reason: body.Reason}}, nil)
		if err != nil {
			fail(w, err)
			return
		}
	} else if err := a.control(app, mission, action, body); err != nil {
		fail(w, err)
		return
	}
	fresh, err := a.store.Get(projectID, id)
	if err != nil {
		fail(w, err)
		return
	}
	bundle, err := a.bundle(app, fresh)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bundle)
}
