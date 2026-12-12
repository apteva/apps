package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

var errStaleProposal = errors.New("draft expired or replaced")

// A proposal is an inert project draft. A new revision invalidates stale
// buttons, and the revision also keys the durable mission creation receipt.
type proposal struct {
	Revision string      `json:"revision"`
	Plan     CreateInput `json:"plan"`
	Lead     string      `json:"lead"`
	Judge    string      `json:"judge"`
}

func validateProposal(app *sdk.AppCtx, p *proposal) error {
	in := p.Plan
	if strings.TrimSpace(in.Outcome) == "" || len(in.Checks) == 0 || len(in.Checks) > maxChecks {
		return errors.New("provide an outcome and verifiable checks")
	}
	for _, c := range in.Checks {
		if strings.TrimSpace(c.Statement) == "" || c.Weight < 0 {
			return errors.New("provide valid checks and weights")
		}
	}
	if in.MaxAgents < 2 || in.Hours <= 0 || in.Hours > 8760 || in.BudgetUSD < 0 || in.BudgetUSD == 0 && in.Budget.BudgetTokens <= 0 {
		return errors.New("set a team limit of at least two, a deadline within a year and a token or spending budget")
	}
	if err := in.Budget.clean(); err != nil {
		return err
	}
	if in.LeadAgentID == in.JudgeAgentID {
		return errors.New("choose an independent reviewer")
	}
	agents, err := sdk.ListAgentsVia(app.PlatformAPI(), in.ProjectID)
	if err != nil {
		return err
	}
	p.Lead, p.Judge = "", ""
	for _, ag := range agents {
		if ag.ProjectID != in.ProjectID || ag.Status != "running" {
			continue
		}
		if ag.ID == in.LeadAgentID {
			p.Lead = ag.Name
		}
		if ag.ID == in.JudgeAgentID {
			p.Judge = ag.Name
		}
	}
	if p.Lead == "" || p.Judge == "" {
		return errors.New("both lead and reviewer must be running in this project")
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
	in.IdempotencyKey = ""
	p := proposal{Revision: rand.Text(), Plan: in}
	if err = validateProposal(app, &p); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(p)
	if err != nil || len(raw) > 65536 {
		return nil, errors.New("proposal too large")
	}
	_, err = a.store.db.ExecContext(ctx, `INSERT INTO mission_proposals(project_id,author,revision,plan,created_at) VALUES(?,?,?,?,?) ON CONFLICT(project_id,author) DO UPDATE SET revision=excluded.revision,plan=excluded.plan,created_at=excluded.created_at`, project, id, p.Revision, string(raw), time.Now().Unix())
	if err != nil {
		return nil, err
	}
	app.EmitWithProject("mission.proposed", project, map[string]bool{"pending": true})
	return map[string]any{"proposal": p, "launched": false, "next": "Review the plan in Mission progress. Only the operator can launch this draft."}, nil
}

func (a *App) proposals(w http.ResponseWriter, r *http.Request) {
	app, project, ok := a.project(w, r)
	if !ok {
		return
	}
	h := r.Header
	uid, err := strconv.ParseInt(h.Get("X-User-ID"), 10, 64)
	if err != nil || uid <= 0 || h.Get("X-Apteva-Operator-ID") != h.Get("X-User-ID") || h.Get("X-Apteva-Caller-Agent") != "" || h.Get(sdk.HeaderBoundCallerInstallID) != "" || h.Get("X-Apteva-Issuer-App") != "" || h.Get("X-Apteva-Issuer-Install-ID") != "" || h.Get("X-Apteva-Project-ID") != project || r.URL.Query().Has("project_id") && r.URL.Query().Get("project_id") != project {
		http.Error(w, "operator required", 403)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cutoff := time.Now().Add(-24 * time.Hour).Unix()
	if r.Method == "GET" {
		rows, err := a.store.db.QueryContext(r.Context(), "SELECT plan FROM mission_proposals WHERE project_id=? AND created_at>=? ORDER BY created_at DESC LIMIT 25", project, cutoff)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()
		list := []proposal{}
		for rows.Next() {
			var raw string
			var p proposal
			if rows.Scan(&raw) != nil || json.Unmarshal([]byte(raw), &p) != nil {
				http.Error(w, "invalid draft", 500)
				return
			}
			list = append(list, p)
		}
		if err = rows.Err(); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, list)
		return
	}
	if r.Method != "POST" {
		http.Error(w, "GET or POST", 405)
		return
	}
	var input struct {
		Revision string
		Action   string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil || input.Revision == "" || (input.Action != "launch" && input.Action != "discard") {
		http.Error(w, "invalid review", 400)
		return
	}
	var raw string
	var p proposal
	err = a.store.db.QueryRowContext(r.Context(), "SELECT plan FROM mission_proposals WHERE project_id=? AND revision=? AND created_at>=?", project, input.Revision, cutoff).Scan(&raw)
	if err != nil || json.Unmarshal([]byte(raw), &p) != nil || p.Plan.ProjectID != project {
		http.Error(w, "draft expired or replaced", 409)
		return
	}
	if input.Action == "launch" {
		original := p
		if err = validateProposal(app, &p); err != nil {
			fail(w, err)
			return
		}
		if original.Lead != p.Lead || original.Judge != p.Judge {
			http.Error(w, "team changed, refresh the proposal", 409)
			return
		}
	}
	if input.Action == "discard" {
		result, err := a.store.db.ExecContext(r.Context(), "DELETE FROM mission_proposals WHERE project_id=? AND revision=?", project, p.Revision)
		if err != nil {
			fail(w, err)
			return
		}
		if n, _ := result.RowsAffected(); n != 1 {
			http.Error(w, "draft changed", 409)
			return
		}
		writeJSON(w, 200, map[string]bool{"discarded": true})
		return
	}
	p.Plan.proposalRevision = p.Revision
	p.Plan.IdempotencyKey = "proposal-" + p.Revision
	m, _, err := a.start(app, p.Plan)
	if err != nil {
		if errors.Is(err, errStaleProposal) {
			http.Error(w, err.Error(), 409)
			return
		}
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"mission": m})
}
