package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

type Change struct {
	Policy     *ReviewPolicy `json:"review_policy,omitempty"`
	actor      string
	ID         int64       `json:"mission_id"`
	Action     string      `json:"action"`
	Reason     string      `json:"reason"`
	Token      string      `json:"confirmation,omitempty"`
	Reset      []int       `json:"reset_checks,omitempty"`
	Lead       int64       `json:"lead_agent_id,omitempty"`
	Outcome    string      `json:"outcome,omitempty"`
	Objectives []Objective `json:"objectives,omitempty"`
	Approvals  *[]string   `json:"approvals,omitempty"`
	Interval   *int        `json:"max_interval_minutes,omitempty"`
}
type History struct {
	Actor    string  `json:"actor"`
	Revision int     `json:"revision"`
	Action   string  `json:"action"`
	Reason   string  `json:"reason"`
	At       string  `json:"at"`
	Prior    Mission `json:"prior"`
}

func (s *store) history(b *Bundle) error {
	id := b.Mission.ID
	if b.Mission.Mode == continuous || !open(b.Mission) || b.Mission.Round > 1 {
		rows, err := s.db.Query("SELECT id,status FROM missions WHERE project_id=? AND (plan->>'$.parent_mission_id'=? OR plan->>'$.predecessor_mission_id'=?) ORDER BY id DESC LIMIT 50", b.Mission.ProjectID, id, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var child Relation
			if err = rows.Scan(&child.ID, &child.Status); err != nil {
				return err
			}
			b.Related = append(b.Related, child)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		rows.Close()
	}
	if b.Mission.Mode == continuous {
		if b.Mission.Status == statusRunning && b.Mission.Policy != nil && len(b.Mission.Policy.Events) > 0 {
			if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM mission_subscriptions WHERE mission_id=? AND enabled=1 AND synced=0)", id).Scan(&b.SubscriptionPending); err != nil {
				return err
			}
		}
		if err := s.trends(b); err != nil {
			return err
		}
		rows, err := s.db.Query("SELECT payload FROM mission_reviews WHERE mission_id=? ORDER BY id DESC LIMIT 20", id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw string
			var r Assessment
			if err = rows.Scan(&raw); err != nil {
				return err
			}
			if err = json.Unmarshal([]byte(raw), &r); err != nil {
				return err
			}
			b.Reviews = append(b.Reviews, r)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		rows.Close()
	}
	if b.Mission.Revision <= 1 {
		return nil
	}
	rows, err := s.db.Query("SELECT actor,revision,action,reason,prior,created_at FROM mission_changes WHERE mission_id=? ORDER BY id DESC LIMIT 10", id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var h History
		var raw string
		if err = rows.Scan(&h.Actor, &h.Revision, &h.Action, &h.Reason, &raw, &h.At); err != nil {
			return err
		}
		if err = json.Unmarshal([]byte(raw), &h.Prior); err != nil {
			return err
		}
		b.Changes = append(b.Changes, h)
	}
	return rows.Err()
}

func (a *App) operatorChange(app *sdk.AppCtx, project, operation string, c Change) (any, error) {
	a.watching.Lock()
	defer a.watching.Unlock()
	m, err := a.store.Get(project, c.ID)
	if err != nil {
		return nil, err
	}
	if operation == "review-now" {
		if m.Mode != continuous || m.Status != statusRunning {
			return nil, errors.New("requires a running continuous mission")
		}
		if err = a.overLimit(app, m); err != nil {
			return nil, err
		}
		res, err := a.store.db.Exec("UPDATE missions SET review_due=MIN(review_due,?),last_request_at=? WHERE id=? AND (last_request_at='' OR unixepoch(last_request_at)<=unixepoch()-60)", nowUTC(), nowUTC(), m.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			owner := m.LeadAgentID
			if m.Pending != nil {
				owner = m.JudgeAgentID
			}
			a.tell(app, m, owner, "Operator requests a fresh review now. Read mission_get, check current evidence and use mission_review.")
		}
		return a.store.Get(project, m.ID)
	}
	if strings.TrimSpace(c.Reason) == "" || m.Status == statusDraft {
		return nil, errors.New("a launched mission and reason are required")
	}
	if operation == "change-apply" {
		var existing int64
		var actor, action, reason string
		err := a.store.db.QueryRow("SELECT mission_id,actor,action,reason FROM mission_changes WHERE token=?", c.Token).Scan(&existing, &actor, &action, &reason)
		if err == nil && existing == m.ID && actor == c.actor && action == c.Action && reason == c.Reason {
			return map[string]any{"already_applied": true, "mission": m}, nil
		}
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
	}
	m.Checks, err = a.store.Checks(m.ID)
	if err != nil {
		return nil, err
	}
	next := *m
	next.Revision++
	if c.Action != "amend" && (c.Policy != nil || c.Outcome != "" || c.Interval != nil || c.Approvals != nil || len(c.Objectives) > 0) || c.Action != "reopen" && len(c.Reset) > 0 || c.Lead != 0 && c.Action != "reassign" && c.Action != "reopen" {
		return nil, errors.New("change contains unrelated fields")
	}
	if c.Lead != 0 {
		next.LeadAgentID = c.Lead
		if m.JudgeAgentID == m.LeadAgentID {
			next.JudgeAgentID = c.Lead
		} else if m.JudgeAgentID == c.Lead {
			return nil, errors.New("preserve the independent reviewer")
		}
	}
	switch c.Action {
	case "reopen":
		if m.Status != statusDone || m.Mode != "finite" {
			return nil, errors.New("only completed finite missions can reopen")
		}
		next.Round++
		next.Status = statusRunning
		next.Report = ""
		next.FinishedAt = ""
		if a.overLimit(app, m) != nil {
			next.Status = statusPaused
		}
		if len(c.Reset) == 0 {
			for _, ch := range m.Checks {
				c.Reset = append(c.Reset, ch.Position)
			}
		}
		seen := map[int]bool{}
		for _, p := range c.Reset {
			if p < 1 || p > len(m.Checks) || seen[p] {
				return nil, errors.New("invalid or duplicate check")
			}
			seen[p] = true
		}
	case "amend":
		if !open(m) || m.Mode != continuous {
			return nil, errors.New("only active continuous agreements can be amended")
		}
		if c.Outcome != "" {
			if strings.TrimSpace(c.Outcome) == "" {
				return nil, errors.New("empty outcome")
			}
			next.Outcome = c.Outcome
		}
		if c.Objectives != nil {
			next.Objectives = c.Objectives
		}
		if c.Approvals != nil {
			next.Approvals = cleanStrings(*c.Approvals)
		}
		if c.Policy != nil {
			next.Policy = c.Policy
			// A partial policy replacement must not silently enable recovery.
			if next.Policy.AutoRecovery == nil && m.Policy != nil {
				next.Policy.AutoRecovery = m.Policy.AutoRecovery
			}
		}
		if c.Interval != nil {
			next.MaxInterval = *c.Interval
		}
		in := CreateInput{Mode: continuous, Plan: next.Plan}
		if err := in.normalizePlan(); err != nil {
			return nil, err
		}
	case "reassign":
		if m.Mode != continuous || !open(m) || c.Lead < 1 || c.Lead == m.LeadAgentID {
			return nil, errors.New("choose a different lead on an open continuous mission")
		}
	case "end":
		if !open(m) || m.Mode != continuous {
			return nil, errors.New("only open continuous missions can end")
		}
		next.Status = statusDone
	default:
		return nil, errors.New("choose reopen, amend, reassign or end")
	}
	if c.Action == "reopen" || c.Action == "reassign" {
		if err := resolveDraftTeam(app, &next, 0); err != nil {
			return nil, err
		}
	}
	revision, err := a.store.controlRevision(c.ID)
	if err != nil {
		return nil, err
	}
	provided := c.Token
	c.Token = ""
	key, err := json.Marshal([]any{project, c.actor, m.Revision, revision, m.Status, next.Status, next.LeadName, next.JudgeName, c})
	if err != nil || len(key) > 65536 {
		return nil, errors.New("invalid or oversized change")
	}
	token := fmt.Sprintf("%x", sha256.Sum256(key))
	if operation == "change-preview" {
		return map[string]any{"lead_name": next.LeadName, "reviewer_name": next.JudgeName, "change": c, "confirmation": token, "current": m, "result_status": next.Status, "next": "Show the change and preserved limits. Confirm explicitly before applying. For reopening verify all retained evidence, or reset all checks."}, nil
	}
	if provided != token || operation != "change-apply" {
		return nil, errors.New("change expired or modified, preview again")
	}
	if err := a.store.applyChange(m, &next, c, token); err != nil {
		return nil, err
	}
	a.flushSubscriptions(app)
	fresh, err := a.store.Get(project, c.ID)
	if err != nil {
		return nil, err
	}
	if m.LeadAgentID != fresh.LeadAgentID && open(m) {
		a.tell(app, m, m.LeadAgentID, "Responsibility transferred. Stop work on this mission and retire only its wake commitment.")
	}
	if fresh.Status == statusRunning {
		if err = a.briefTeam(app, fresh); err != nil {
			return nil, err
		}
	}
	if c.Action == "end" {
		msg := "Oversight ended. Stop mission work, retire only this review commitment and leave unrelated wakes intact."
		if !fresh.KeepTeam {
			msg += " Clean up specialists created only for this mission."
		}
		a.tell(app, fresh, fresh.LeadAgentID, msg)
		if fresh.JudgeAgentID != fresh.LeadAgentID {
			a.tell(app, fresh, fresh.JudgeAgentID, "Oversight ended. Stop reviewing this mission.")
		}
	}
	return map[string]any{"applied": true, "mission": fresh}, nil
}

func (s *store) applyChange(m, n *Mission, c Change, token string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := nowUTC()
	prior, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO mission_changes(actor,mission_id,revision,token,action,reason,prior,created_at) VALUES(?,?,?,?,?,?,?,?)", c.actor, m.ID, m.Revision, token, c.Action, c.Reason, string(prior), now); err != nil {
		return err
	}
	topic := "mission.amended"
	switch c.Action {
	case "reopen":
		topic = "mission.reopened"
		for _, p := range c.Reset {
			if _, err = tx.Exec("DELETE FROM mission_evidence WHERE check_id IN (SELECT id FROM mission_checks WHERE mission_id=? AND position=?)", m.ID, p); err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE mission_checks SET percent=0,reason='',judged_by=0,judged_by_operator=0,judged_at='' WHERE mission_id=? AND position=?", m.ID, p); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("UPDATE mission_budgets SET usage_window='' WHERE mission_id=?", m.ID); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE missions SET spend_scanned_at=?,last_activity_at=?,stall_nudges=0 WHERE id=?", now, now, m.ID); err != nil {
			return err
		}
	case "end":
		topic = "mission.ended"
		n.Checkpoints = nil
		n.Recovery = nil
		n.FinalHealth = m.Health
		n.Report = "Oversight ended. Last health: " + m.Health + "\n" + c.Reason
	}
	if n.Mode == continuous {
		n.Due = ""
		if n.Status == statusRunning {
			n.Due = now
		}
		n.Pending = nil
		n.Standing = ""
		if c.Action != "end" {
			n.ReviewState = ReviewState{}
			if c.Action == "reassign" {
				n.Checkpoints = m.Checkpoints
				n.Standing = m.Standing
				if m.Last != nil && m.Last.Next > now && (n.Standing == "" || m.Last.Next < n.Standing) {
					n.Standing = m.Last.Next
				}
			}
		}
	}
	plan, _ := json.Marshal(n.Plan)
	approvals, _ := json.Marshal(n.Approvals)
	state, _ := json.Marshal(n.ReviewState)
	res, err := tx.Exec(`UPDATE missions SET last_request_at='',round=?,agreement_revision=?,lead_agent_id=?,judge_agent_id=?,outcome=?,approvals_json=?,plan=?,review_state=?,review_due=?,review_notice=0,report=?,finished_at=?,updated_at=? WHERE id=? AND agreement_revision=? AND status=?`, n.Round, n.Revision, n.LeadAgentID, n.JudgeAgentID, n.Outcome, string(approvals), string(plan), string(state), n.Due, n.Report, n.FinishedAt, now, m.ID, m.Revision, m.Status)
	if err != nil {
		return err
	}
	if count, _ := res.RowsAffected(); count != 1 {
		return errors.New("stale mission")
	}
	if n.Status == m.Status && n.Mode == continuous {
		if err := syncTargets(tx, m.ID); err != nil {
			return err
		}
	}
	if n.Status != m.Status {
		if err = setStatus(tx, m.ID, n.Status, ""); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("INSERT INTO mission_events(mission_id,kind,body,created_at) VALUES(?,?,?,?)", m.ID, c.Action, c.Reason, now); err != nil {
		return err
	}
	if err = queueEvent(tx, topic, missionEvent{MissionID: m.ID}); err != nil {
		return err
	}
	if n.LeadAgentID != m.LeadAgentID {
		if err = queueEvent(tx, "mission.assigned", missionEvent{MissionID: m.ID, Lead: n.LeadAgentID}); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err == nil {
		s.notifyPublisher()
	}
	return err
}
