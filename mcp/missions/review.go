package main

import (
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

type checkUpdate struct {
	Position int    `json:"check"`
	Evidence string `json:"evidence"`
	Percent  *int   `json:"percent"`
	Reason   string `json:"reason"`
}

func parseUpdates(args map[string]any, finishing bool) ([]checkUpdate, error) {
	raw, batch := args["checks"]
	if batch || finishing {
		for _, key := range []string{"check", "evidence", "percent", "reason"} {
			if _, exists := args[key]; exists {
				return nil, fmt.Errorf("put %s inside checks", key)
			}
		}
	}
	if !batch {
		if finishing {
			return nil, nil
		}
		raw = []any{args}
	}
	var updates []checkUpdate
	if err := decode(raw, &updates); err != nil || len(updates) == 0 || len(updates) > maxChecks {
		return nil, fmt.Errorf("expected 1 to %d checks with integer check numbers and optional integer percentages", maxChecks)
	}
	if finishing {
		for i := range updates {
			if updates[i].Percent == nil {
				full := 100
				updates[i].Percent = &full
			}
		}
	}
	return updates, nil
}

// A non-nil summary requests completion, including the legacy finish without
// updates. Serialize with holds, operator overrides and other submissions.
func (a *App) reviewChecks(app *sdk.AppCtx, m *Mission, actor int64, updates []checkUpdate, summary *string) error {
	a.watching.Lock()
	defer a.watching.Unlock()
	round, revision := m.Round, m.Revision
	m, err := a.store.Get(m.ProjectID, m.ID)
	if err != nil {
		return err
	}
	if m.Round != round || m.Revision != revision {
		return errors.New("mission changed, read it again")
	}
	if m.Mode == continuous {
		return errors.New("use mission_review for continuous work, only the operator may end it")
	}
	if !open(m) {
		return fmt.Errorf("mission %d is already %s", m.ID, m.Status)
	}
	if summary != nil && m.Status != statusRunning {
		return fmt.Errorf("mission %d is %s (%s); only the operator can resume it", m.ID, m.Status, m.WaitingReason)
	}
	checks, err := a.store.Checks(m.ID)
	if err != nil {
		return err
	}
	byNumber := map[int]*Check{}
	for i := range checks {
		byNumber[checks[i].Position] = &checks[i]
	}
	operator := actor == 0
	var lines, notices []string
	kind := "evidence"
	for i := range updates {
		u := &updates[i]
		c := byNumber[u.Position]
		if c == nil {
			return fmt.Errorf("unknown or repeated check %d", u.Position)
		}
		delete(byNumber, u.Position)
		u.Evidence = strings.TrimSpace(u.Evidence)
		u.Reason = strings.TrimSpace(u.Reason)
		if u.Percent == nil && (u.Evidence == "" || u.Reason != "") {
			return errors.New("pass evidence, or as the judge pass percent with a reason")
		}
		if u.Percent != nil {
			if !operator && actor != m.JudgeAgentID {
				return fmt.Errorf("only the judge (agent %d) sets a check's percent; submit evidence instead", m.JudgeAgentID)
			}
			if *u.Percent < 0 || *u.Percent > 100 || u.Reason == "" {
				return errors.New("scoring requires percent from 0 to 100 and a reason")
			}
			if *u.Percent == 100 {
				if len(c.Evidence) == 0 && u.Evidence == "" {
					return fmt.Errorf("check %d has no evidence", c.Position)
				}
				if !operator && m.JudgeAgentID != m.LeadAgentID {
					independent := false
					for _, e := range c.Evidence {
						if e.AgentID != actor {
							independent = true
							break
						}
					}
					if !independent {
						return fmt.Errorf("check %d only has the judge's own evidence; team evidence required", c.Position)
					}
				}
			}
			c.Percent = *u.Percent
			kind = "verdict"
			line := fmt.Sprintf("check %d is now at %d%%: %s", c.Position, c.Percent, u.Reason)
			if operator {
				line = "Operator override: " + line
			}
			lines = append(lines, line)
			if actor != m.LeadAgentID {
				notices = append(notices, line)
			}
		} else {
			lines = append(lines, fmt.Sprintf("Check %d: %s", c.Position, u.Evidence))
			if actor != m.JudgeAgentID {
				notices = append(notices, fmt.Sprintf("check %d has new evidence", c.Position))
			}
		}
	}
	body := strings.Join(lines, "\n")
	if summary != nil {
		var unmet []string
		for _, c := range checks {
			if c.Percent < 100 {
				unmet = append(unmet, fmt.Sprintf("%d (%d%%)", c.Position, c.Percent))
			}
		}
		if len(unmet) > 0 {
			return fmt.Errorf("not finished: check(s) %s are below 100", strings.Join(unmet, ", "))
		}
		kind, body = "finished", strings.TrimSpace(*summary)
	}
	if err := a.store.saveReview(m, actor, updates, kind, body); err != nil {
		return err
	}
	if summary != nil {
		m.Status = statusDone
		a.afterEnd(app, m, actor, body)
	} else if len(notices) > 0 {
		target := m.LeadAgentID
		if kind == "evidence" {
			target = m.JudgeAgentID
			notices = append(notices, "Verify with mission_get. Reuse recorded evidence when scoring.")
		}
		a.tell(app, m, target, strings.Join(notices, ". "))
	}
	return nil
}

// Store the entire review, history entry and AppBus updates together. A failed
// finish must never leave a subset of checks approved or wake another agent.
func (s *store) saveReview(m *Mission, actor int64, updates []checkUpdate, kind, body string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := nowUTC()
	for _, u := range updates {
		if u.Evidence != "" {
			if _, err = tx.Exec("INSERT INTO mission_evidence (mission_id,check_id,agent_id,body,created_at) SELECT mission_id,id,?,?,? FROM mission_checks WHERE mission_id=? AND position=?", actor, u.Evidence, now, m.ID, u.Position); err != nil {
				return err
			}
		}
		if u.Percent != nil {
			if _, err = tx.Exec("UPDATE mission_checks SET percent=?,reason=?,judged_by=?,judged_by_operator=?,judged_at=? WHERE mission_id=? AND position=?", *u.Percent, u.Reason, actor, b2i(actor == 0), now, m.ID, u.Position); err != nil {
				return err
			}
		}
	}
	percent, err := weightedPercent(tx, m.ID)
	if err != nil {
		return err
	}
	if percent != m.Percent {
		if err = queueEvent(tx, "mission.progress", missionEvent{MissionID: m.ID, Percent: &percent}); err != nil {
			return err
		}
	}
	if kind == "finished" {
		if err = setStatus(tx, m.ID, statusDone, ""); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("INSERT INTO mission_events (mission_id,kind,agent_id,body,percent,spent_usd,created_at) VALUES (?,?,?,?,?,?,?)", m.ID, kind, actor, body, percent, m.SpentUSD, now); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE missions SET updated_at=?,last_activity_at=?,stall_nudges=0 WHERE id=?", now, now, m.ID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.notifyPublisher()
	return nil
}
