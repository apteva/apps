package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// This state lives in review_state with the outstanding obligation. It is
// independent of business health and never changes the agent's Core timer.
type ReviewRecovery struct {
	Due      string `json:"due_at"`
	Owner    int64  `json:"agent_id"`
	Attempts int    `json:"attempts"`
	Last     string `json:"last_attempt_at"`
	Next     string `json:"next_attempt_at,omitempty"`
}

func (p *ReviewPolicy) recoveryEnabled() bool {
	return p == nil || p.AutoRecovery == nil || *p.AutoRecovery
}

// A review containing only stale or missing readings documents a blocker.
// An actual observation can restore coverage even when performance is poor.
func (m *Mission) reviewCovered(now time.Time) bool {
	due, err := time.Parse(time.RFC3339, m.Due)
	if err != nil || !due.After(now) || m.Pending != nil || m.Last == nil || m.Freshness != "current" || m.staleSource(now) {
		return false
	}
	for _, observation := range m.Last.Observations {
		if observation.Health != unknown {
			return true
		}
	}
	return false
}

func recordReviewEvent(tx *sql.Tx, id int64, kind, message, at string) error {
	if _, err := tx.Exec("INSERT INTO mission_events(mission_id,kind,body,created_at) VALUES(?,?,?,?)", id, kind, message, at); err != nil {
		return err
	}
	return queueEvent(tx, "mission."+kind, missionEvent{MissionID: id})
}

// Called by the operator under watching. Changing the switch preserves
// the review, deadlines, outstanding verification and retry count.
func (s *store) setRecovery(m *Mission, enabled *bool) error {
	if m.Mode != continuous || !open(m) || enabled == nil {
		return errors.New("auto_recovery must be true or false on an open continuous mission")
	}
	if *enabled == m.Policy.recoveryEnabled() {
		return nil
	}
	if m.Policy == nil {
		m.Policy = &ReviewPolicy{}
	}
	m.Policy.AutoRecovery = enabled
	raw, err := json.Marshal(m.Plan)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE missions SET plan=?,updated_at=? WHERE id=?", string(raw), nowUTC(), m.ID); err != nil {
		return err
	}
	message := "Automatic review recovery disabled."
	if *enabled {
		message = "Automatic review recovery enabled."
	}
	if err = recordReviewEvent(tx, m.ID, "review_recovery_changed", message, nowUTC()); err != nil {
		return err
	}
	if err = tx.Commit(); err == nil {
		s.notifyPublisher()
	}
	return err
}

const reviewWake = "Review overdue. Read mission_get first. If this review is still due, check current evidence and submit mission_review with a future next_review_at. Check existing receipts before acting. Never repeat completed actions or bypass approvals. Report blockers. Read mission_commitments. " + wakeGuidance
const verifyWake = "Review overdue. Read mission_get. If verification is still pending, check the evidence and verify or reject the exact pending request with mission_review. Do not repeat completed actions."

func (a *App) checkOverdue(app *sdk.AppCtx, m *Mission, team []Member, now time.Time) error {
	if m.Mode != continuous || m.Status != statusRunning || m.Notice >= 2 {
		return nil
	}
	owner, when := m.LeadAgentID, m.Due
	pending := ""
	message := reviewWake
	if m.Pending != nil {
		pending = m.Pending.Request
		owner, when, message = m.JudgeAgentID, m.Pending.At, verifyWake
	}
	due, err := time.Parse(time.RFC3339, when)
	if err != nil {
		return err
	}
	grace, escalate := m.Policy.thresholds()
	if now.Before(due.Add(grace)) {
		return nil
	}
	at := now.UTC().Format(time.RFC3339)
	stage := 1
	if !now.Before(due.Add(escalate)) {
		stage = 2
		message = "Review still overdue. Notify the operator via an authorized channel if unable to review. Check ownership and access."
	}
	enabled := m.Policy.recoveryEnabled()
	// Do not consume an attempt when no event can be sent. A platform
	// pause is independent of the mission's lifecycle.
	canWake := func(id int64) bool {
		for _, member := range team {
			if member.ID == id {
				return !member.Paused && !member.Missing && member.Status == "running"
			}
		}
		return false
	}
	state := m.ReviewState
	r := state.Recovery
	last := ""
	if r != nil {
		last = r.Last
		snapshot := *r
		r = &snapshot
	}
	start := r == nil
	if start || r.Owner != owner || r.Due != when {
		r = &ReviewRecovery{Due: when, Owner: owner}
	}
	// Space attempts from actual dispatch. Never replay a backlog of wakes
	// after downtime. Escalation has priority and ends automatic retries.
	attempt := enabled && stage == 1 && canWake(owner) && (r.Attempts == 0 || (r.Next != "" && at >= r.Next))
	if stage == m.Notice && !attempt {
		return nil
	}
	if attempt {
		r.Attempts++
		r.Last, r.Next = at, ""
		if r.Attempts <= 2 {
			delay := []time.Duration{3 * time.Minute, 5 * time.Minute}[r.Attempts-1]
			if next := now.Add(delay); next.Before(due.Add(escalate)) {
				r.Next = next.UTC().Format(time.RFC3339)
			}
		}
		if r.Attempts == 3 {
			message += " Diagnose the remaining blocker and report it once."
		}
		state.Recovery = r
	}
	if stage == 2 && state.Recovery != nil {
		closed := *state.Recovery
		closed.Next = ""
		state.Recovery = &closed
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tx, err := a.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE missions SET review_notice=?,review_state=? WHERE id=? AND status='running'
	 AND agreement_revision=? AND review_due=? AND review_notice=?
	 AND COALESCE(review_state->>'$.review_recovery.last_attempt_at','')=?
	 AND COALESCE(review_state->>'$.pending_review.request_id','')=?
	 AND COALESCE(plan->>'$.review_policy.auto_recovery',1)=?`, stage, string(raw), m.ID, m.Revision, m.Due, m.Notice, last, pending, enabled)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if stage != m.Notice {
		body := "Scheduled review overdue."
		if stage == 2 {
			body = "Review escalated to operator."
		}
		if err = recordReviewEvent(tx, m.ID, "review_overdue", body, at); err != nil {
			return err
		}
	}
	if stage == 2 {
		if err = queueEvent(tx, "mission.review_escalated", missionEvent{MissionID: m.ID}); err != nil {
			return err
		}
	} else if attempt {
		if start {
			if err = recordReviewEvent(tx, m.ID, "review_recovery_started", "Automatic review recovery started.", at); err != nil {
				return err
			}
		}
		if err = recordReviewEvent(tx, m.ID, "review_recovery_attempted", fmt.Sprintf("Review wake attempt %d for agent %d.", r.Attempts, owner), at); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	a.store.notifyPublisher()
	if !enabled {
		return nil
	}
	if attempt || (stage == 2 && canWake(owner)) {
		a.tell(app, m, owner, message)
	}
	if stage == 2 && owner != m.LeadAgentID && canWake(m.LeadAgentID) {
		a.tell(app, m, m.LeadAgentID, message)
	}
	return nil
}
