package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

var errStaleDraft = errors.New("draft changed or no longer available")

func validateDraft(in *CreateInput) error {
	if err := in.normalizePlan(); err != nil {
		return err
	}
	if strings.TrimSpace(in.Outcome) == "" || len(in.Checks) == 0 && in.Mode != continuous || len(in.Checks) > maxChecks {
		return errors.New("provide an outcome and verifiable checks")
	}
	for _, c := range in.Checks {
		if strings.TrimSpace(c.Statement) == "" || c.Weight < 0 {
			return errors.New("provide valid checks and weights")
		}
	}
	if in.MaxAgents < 1 || in.Hours < 0 || in.Hours == 0 && in.Mode != continuous || in.Hours > 8760 || in.BudgetUSD < 0 {
		return errors.New("set a specialist limit of at least one, a deadline within a year and a nonnegative spending budget if provided")
	}
	if err := in.Budget.clean(in.BudgetUSD); err != nil {
		return err
	}
	return nil
}

// An omitted lead is a proposed Manager, never the calling Helper.
func resolveDraftTeam(app *sdk.AppCtx, m *Mission, managerID int64) error {
	newManager := m.LeadAgentID == 0
	if managerID != 0 {
		if !newManager || managerID < 0 {
			return errors.New("cannot replace the proposed lead")
		}
		m.LeadAgentID = managerID
	}
	if m.JudgeAgentID == 0 {
		m.JudgeAgentID = m.LeadAgentID
	}
	m.LeadName, m.JudgeName = "Manager", "Manager"
	if m.LeadAgentID != 0 || m.JudgeAgentID != 0 {
		agents, err := sdk.ListAgentsVia(app.PlatformAPI(), m.ProjectID)
		if err != nil {
			return err
		}
		names := make(map[int64]string)
		for _, ag := range agents {
			if ag.ProjectID != m.ProjectID || ag.Status != "running" || ag.Paused || ag.ID <= 0 {
				continue
			}
			if ag.ID == managerID && ag.Labels["mission_proposal"] != m.DraftRevision {
				return errors.New("manager does not belong to this draft")
			}
			names[ag.ID] = ag.Name
		}
		if m.LeadAgentID != 0 {
			m.LeadName = names[m.LeadAgentID]
		}
		m.JudgeName = names[m.JudgeAgentID]
		if m.LeadName == "" || m.JudgeName == "" {
			return errors.New("selected agents must be running in this project")
		}
	}
	return nil
}

func (a *App) toolPreview(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	id, project, err := caller(ctx, app)
	if err != nil {
		return nil, err
	}
	if project == "" || app.CurrentProject() != project {
		return nil, errors.New("project mismatch")
	}
	in, err := missionInput(args, project, id)
	if err != nil {
		return nil, err
	}
	// mission_start defaults to its caller, but preview must never do so.
	if _, ok := args["lead_agent_id"]; !ok {
		in.LeadAgentID = 0
	}
	for _, key := range []string{"lead_agent_id", "judge_agent_id", "max_agents"} {
		if _, present := args[key]; present {
			if v, ok := num(args, key); !ok || v <= 0 || v != float64(int64(v)) {
				return nil, errors.New(key + " must be a positive integer or omitted")
			}
		}
	}
	in.IdempotencyKey = ""
	var missionID int64
	if _, ok := args["mission_id"]; ok {
		n, valid := num(args, "mission_id")
		if !valid || n < 1 || n != float64(int64(n)) {
			return nil, errors.New("invalid draft mission_id")
		}
		missionID = int64(n)
	}
	revision := str(args, "draft_revision")
	saved, err := a.saveDraft(ctx, app, missionID, revision, in)
	if err != nil {
		return nil, err
	}
	return map[string]any{"mission": saved, "launched": false, "next": "No agents were created. Show the plan and limits. Wait for explicit approval. When the operator asks to launch in chat, use mission_launch with the exact mission_id and draft_revision. To revise, use mission_preview."}, nil
}

func (a *App) saveDraft(ctx context.Context, app *sdk.AppCtx, missionID int64, revision string, in CreateInput) (*Mission, error) {
	if err := validateDraft(&in); err != nil {
		return nil, err
	}
	if missionID < 0 || in.LeadAgentID < 0 || in.JudgeAgentID < 0 {
		return nil, errors.New("invalid draft or agent ID")
	}
	if missionID > 0 && in.CreatedByAgent == 0 {
		// An operator can revise a plan without changing its original author.
		original, err := a.store.Get(in.ProjectID, missionID)
		if err != nil {
			return nil, err
		}
		in.CreatedByAgent = original.CreatedByAgent
	}
	if (missionID == 0) != (revision == "") {
		return nil, errors.New("provide both mission_id and draft_revision to edit a draft")
	}
	m := &Mission{ID: missionID, ProjectID: in.ProjectID, LeadAgentID: in.LeadAgentID, JudgeAgentID: in.JudgeAgentID, DraftRevision: revision}
	if err := resolveDraftTeam(app, m, 0); err != nil {
		return nil, err
	}
	if raw, err := json.Marshal(in); err != nil || len(raw) > 65536 {
		return nil, errors.New("draft too large")
	}
	return a.store.saveDraft(ctx, m, in)
}

func (s *store) saveDraft(ctx context.Context, m *Mission, in CreateInput) (*Mission, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	revision, now := rand.Text(), nowUTC()
	approvals, _ := json.Marshal(cleanStrings(in.Approvals))
	if in.Title == "" {
		in.Title = fmt.Sprintf("%.80s", in.Outcome)
	}
	topic := "mission.created"
	if m.ID == 0 {
		res, err := tx.Exec(`INSERT INTO missions(project_id,status,created_by_agent,created_at,updated_at,title,outcome,
		lead_agent_id,judge_agent_id,budget_usd,max_agents,approvals_json,keep_team,draft_revision,hours,lead_name,judge_name)
		VALUES(?,'draft',?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, m.ProjectID, in.CreatedByAgent, now, now, in.Title, in.Outcome,
			m.LeadAgentID, m.JudgeAgentID, in.BudgetUSD, in.MaxAgents, string(approvals), in.KeepTeam, revision, in.Hours, m.LeadName, m.JudgeName)
		if err != nil {
			return nil, err
		}
		m.ID, err = res.LastInsertId()
		if err != nil {
			return nil, err
		}
	} else {
		topic = "mission.draft_updated"
		res, err := tx.Exec(`UPDATE missions SET updated_at=?,title=?,outcome=?,lead_agent_id=?,judge_agent_id=?,
		budget_usd=?,max_agents=?,approvals_json=?,keep_team=?,draft_revision=?,hours=?,lead_name=?,judge_name=?
		WHERE project_id=? AND id=? AND status='draft' AND created_by_agent=? AND draft_revision=?`,
			now, in.Title, in.Outcome, m.LeadAgentID, m.JudgeAgentID, in.BudgetUSD, in.MaxAgents, string(approvals), in.KeepTeam,
			revision, in.Hours, m.LeadName, m.JudgeName, m.ProjectID, m.ID, in.CreatedByAgent, m.DraftRevision)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil, errStaleDraft
		}
		if _, err = tx.Exec("DELETE FROM mission_checks WHERE mission_id=?", m.ID); err != nil {
			return nil, err
		}
	}
	if err = savePlan(tx, m.ID, in, false); err != nil {
		return nil, err
	}
	if err = writePlan(tx, m.ID, in.Checks, in.Budget); err != nil {
		return nil, err
	}
	if err = queueEvent(tx, topic, missionEvent{MissionID: m.ID, To: statusDraft}); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	s.notifyPublisher()
	return s.Get(m.ProjectID, m.ID)
}

func draftOperator(r *http.Request, project string) bool {
	h := r.Header
	uid, err := strconv.ParseInt(h.Get("X-User-ID"), 10, 64)
	if err != nil || uid <= 0 || h.Get("X-Apteva-Operator-ID") != h.Get("X-User-ID") || h.Get("X-Apteva-Caller-Agent") != "" || h.Get(sdk.HeaderBoundCallerInstallID) != "" || h.Get("X-Apteva-Issuer-App") != "" || h.Get("X-Apteva-Issuer-Install-ID") != "" || h.Get("X-Apteva-Project-ID") != project || r.URL.Query().Has("project_id") && r.URL.Query().Get("project_id") != project {
		return false
	}
	return true
}

func (a *App) reviewDraft(w http.ResponseWriter, r *http.Request, app *sdk.AppCtx, m *Mission, action string) {
	project := m.ProjectID
	if !draftOperator(r, project) {
		http.Error(w, "operator required", 403)
		return
	}
	var input struct {
		Revision  string `json:"revision"`
		ManagerID int64  `json:"manager_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil || input.Revision == "" {
		http.Error(w, "draft revision required", 400)
		return
	}
	if m.Status != statusDraft || input.Revision != m.DraftRevision {
		http.Error(w, errStaleDraft.Error(), 409)
		return
	}
	if action == "prepare" {
		if m.LeadAgentID != 0 || input.ManagerID != 0 {
			http.Error(w, "invalid manager selection", 400)
			return
		}
		if err := checkDraftTeam(app, m, 0); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]string{"revision": m.DraftRevision})
		return
	}
	var err error
	if action == "launch" {
		m, err = a.launchDraft(r.Context(), app, m, input.ManagerID)
	} else {
		m, err = a.store.transitionDraft(r.Context(), m, false)
	}
	if errors.Is(err, errStaleDraft) {
		http.Error(w, err.Error(), 409)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"mission": m})
}

func checkDraftTeam(app *sdk.AppCtx, m *Mission, managerID int64) error {
	lead, judge := m.LeadName, m.JudgeName
	if err := resolveDraftTeam(app, m, managerID); err != nil {
		return err
	}
	if lead != m.LeadName || judge != m.JudgeName {
		return errors.New("team changed, revise the draft")
	}
	return nil
}

// Both operator surfaces validate the team again immediately before the
// same compare-and-swap. Only the winning transition sends briefings.
func (a *App) launchDraft(ctx context.Context, app *sdk.AppCtx, m *Mission, managerID int64) (*Mission, error) {
	if m.LeadAgentID == 0 && managerID <= 0 {
		return nil, errors.New("create the approved Manager before launch")
	}
	if err := checkDraftTeam(app, m, managerID); err != nil {
		return nil, err
	}
	launched, err := a.store.transitionDraft(ctx, m, true)
	if err != nil {
		return nil, err
	}
	if err = a.briefTeam(app, launched); err != nil {
		return nil, err
	}
	return launched, nil
}

// Compare and transition in one transaction. Only its winner may brief agents.
// Planning time is never charged against the deadline or usage window.
func (s *store) transitionDraft(ctx context.Context, m *Mission, launch bool) (*Mission, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t := time.Now().UTC()
	now := t.Format(time.RFC3339)
	status, finished, deadline, started := statusCancelled, now, "", ""
	if launch {
		status, finished, started = statusRunning, "", now
		if m.Hours > 0 {
			deadline = t.Add(time.Duration(m.Hours * float64(time.Hour))).Format(time.RFC3339)
		}
		if m.Mode == continuous {
			if _, err = tx.Exec("UPDATE missions SET review_due=? WHERE id=?", now, m.ID); err != nil {
				return nil, err
			}
		}
		if m.Predecessor > 0 {
			var ok int
			if tx.QueryRow("SELECT 1 FROM missions WHERE id=? AND project_id=? AND status IN ('done','cancelled','failed')", m.Predecessor, m.ProjectID).Scan(&ok) != nil {
				return nil, errors.New("predecessor is no longer closed")
			}
		}
		if m.Parent > 0 {
			var ok int
			if tx.QueryRow("SELECT 1 FROM missions WHERE id=? AND project_id=? AND status='running' AND mode='continuous'", m.Parent, m.ProjectID).Scan(&ok) != nil {
				return nil, errors.New("parent is not active")
			}
		}
	}
	res, err := tx.Exec(`UPDATE missions SET status=?,draft_revision='',lead_agent_id=?,judge_agent_id=?,deadline_at=?,
		updated_at=?,last_activity_at=?,spend_scanned_at=?,finished_at=?,lead_name='',judge_name=''
		WHERE project_id=? AND id=? AND status='draft' AND draft_revision=?`, status, m.LeadAgentID, m.JudgeAgentID, deadline,
		now, started, started, finished, m.ProjectID, m.ID, m.DraftRevision)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, errStaleDraft
	}
	if launch {
		err = recordStart(tx, m.ID, m.CreatedByAgent, m.Outcome, m.LeadAgentID, "", now, statusDraft)
	} else {
		err = queueEvent(tx, "mission.state_changed", missionEvent{MissionID: m.ID, From: statusDraft, To: statusCancelled})
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	s.notifyPublisher()
	return s.Get(m.ProjectID, m.ID)
}
