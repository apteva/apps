package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const continuous = "continuous"
const unknown = "unknown"

// Timing is an agreement with the lead. Only the agent sets an actual wake.
type ReviewPolicy struct {
	AutoRecovery  *bool         `json:"auto_recovery,omitempty"`
	DailyAt       string        `json:"daily_at,omitempty"`
	Events        []ReviewEvent `json:"events,omitempty"`
	Cadence       string        `json:"cadence,omitempty"`
	Timezone      string        `json:"timezone,omitempty"`
	Grace         int           `json:"grace_minutes,omitempty"`
	Escalate      int           `json:"escalate_after_minutes,omitempty"`
	Notifications string        `json:"notifications,omitempty"`
}

func (p *ReviewPolicy) thresholds() (time.Duration, time.Duration) {
	grace, escalate := 2, 15
	if p != nil {
		if p.Grace != 0 {
			grace = p.Grace
		}
		// Preserve existing longer grace policies.
		if grace >= escalate {
			escalate = 120
		}
		if p.Escalate != 0 {
			escalate = p.Escalate
		}
	}
	return time.Duration(grace) * time.Minute, time.Duration(escalate) * time.Minute
}

type Objective struct {
	Aggregation string   `json:"aggregation,omitempty"`
	Measure     string   `json:"measure,omitempty"`
	Filters     string   `json:"filters,omitempty"`
	Lag         int      `json:"max_source_lag_minutes,omitempty"`
	Statement   string   `json:"statement"`
	Source      string   `json:"source,omitempty"`
	Unit        string   `json:"unit,omitempty"`
	Window      string   `json:"window,omitempty"`
	Comparison  string   `json:"comparison,omitempty"`
	Target      *float64 `json:"target,omitempty"`
	Warning     *float64 `json:"warning,omitempty"`
}
type Plan struct {
	Recurring   *RecurringBudget `json:"recurring_budget,omitempty"`
	Policy      *ReviewPolicy    `json:"review_policy,omitempty"`
	Objectives  []Objective      `json:"objectives,omitempty"`
	MaxInterval int              `json:"max_interval_minutes,omitempty"`
	Parent      int64            `json:"parent_mission_id,omitempty"`
	Predecessor int64            `json:"predecessor_mission_id,omitempty"`
}
type Observation struct {
	MetricInputs
	Period     string   `json:"period,omitempty"`
	Objective  int      `json:"objective"`
	Value      *float64 `json:"value,omitempty"`
	Health     string   `json:"health,omitempty"`
	Evidence   string   `json:"evidence"`
	ObservedAt string   `json:"observed_at,omitempty"`
}
type Assessment struct {
	FollowUps    []Checkpoint  `json:"follow_ups,omitempty"`
	Trigger      string        `json:"trigger,omitempty"`
	Corrects     string        `json:"corrects,omitempty"`
	Decisions    []DecisionRef `json:"decisions,omitempty"`
	Request      string        `json:"request_id"`
	Revision     int           `json:"agreement_revision"`
	Summary      string        `json:"summary"`
	Observations []Observation `json:"observations,omitempty"`
	Next         string        `json:"next_review_at,omitempty"`
	Decision     string        `json:"decision,omitempty"`
	For          string        `json:"review_request_id,omitempty"`
	At           string        `json:"recorded_at,omitempty"`
	Health       string        `json:"health,omitempty"`
	Actor        int64         `json:"actor,omitempty"`
}

// References describe the operator conversation. They never authorize an action.
type DecisionRef struct {
	ID      string `json:"reference"`
	Action  string `json:"action"`
	Status  string `json:"status"`
	Receipt string `json:"receipt,omitempty"`
}
type ReviewState struct {
	Recovery      *ReviewRecovery `json:"review_recovery,omitempty"`
	Checkpoints   []Checkpoint    `json:"checkpoints,omitempty"`
	Signal        string          `json:"pending_event,omitempty"`
	NeedsBaseline bool            `json:"needs_baseline,omitempty"`
	FinalHealth   string          `json:"final_health,omitempty"`
	Standing      string          `json:"standing_review_at,omitempty"`
	Last          *Assessment     `json:"last_review,omitempty"`
	Pending       *Assessment     `json:"pending_review,omitempty"`
	VerifiedAt    string          `json:"verified_at,omitempty"`
}

func (m *Mission) refreshHealth(now time.Time) {
	if m.Mode != continuous {
		return
	}
	m.Health = unknown
	m.Freshness = "pending"
	if m.Last != nil {
		m.Health = m.Last.Health
		m.Freshness = "current"
	}
	if m.Status != statusRunning {
		m.Freshness = "suspended"
		if m.FinalHealth != "" {
			m.Health = m.FinalHealth
		}
	}
	if m.Due != "" && m.Status == statusRunning {
		due, _ := time.Parse(time.RFC3339, m.Due)
		if now.After(due) && (m.Last != nil || now.Sub(due) > time.Minute) {
			m.Freshness = "overdue"
		}
	}
	if m.Last != nil && open(m) {
		expires, _ := time.Parse(time.RFC3339, m.Last.Next)
		if now.After(expires) || m.NeedsBaseline || m.staleSource(now) {
			m.Health = unknown
		}
	}
}

// An expired source cannot hide a still-current breach of another objective.
func (m *Mission) staleSource(now time.Time) bool {
	stale := false
	for _, obs := range m.Last.Observations {
		if obs.Health == unknown || obs.Objective < 1 || obs.Objective > len(m.Objectives) {
			continue
		}
		lag := m.Objectives[obs.Objective-1].Lag
		if lag == 0 {
			lag = m.MaxInterval
		}
		at, _ := time.Parse(time.RFC3339, obs.ObservedAt)
		if obs.ObservedAt != "" && lag > 0 && now.Sub(at) > time.Duration(lag)*time.Minute {
			stale = true
		} else if obs.Health == "off_track" {
			return false
		}
	}
	return stale
}

func (in *CreateInput) normalizePlan() error {
	if err := in.Recurring.validate(); err != nil {
		return err
	}
	if in.Mode == "" {
		in.Mode = "finite"
	}
	if in.Parent < 0 || in.Predecessor < 0 || in.Parent != 0 && in.Predecessor != 0 {
		return errors.New("choose one valid mission link")
	}
	if in.Mode == "finite" {
		if len(in.Objectives) > 0 || in.MaxInterval != 0 || in.Policy != nil {
			return errors.New("objectives and review timing require continuous mode")
		}
		return nil
	}
	if in.Mode != continuous || len(in.Objectives) == 0 || len(in.Objectives) > maxChecks || in.MaxInterval < 0 || in.MaxInterval > 525600 || in.Parent != 0 {
		return fmt.Errorf("continuous mode needs 1 to %d objectives, no parent and an optional maximum interval of up to a year", maxChecks)
	}
	if len(in.Checks) != 0 {
		return errors.New("continuous missions use objectives instead of completion checks")
	}
	if p := in.Policy; p != nil {
		if _, err := p.nextDaily(time.Now()); err != nil {
			return err
		}
		if err := validateEvents(p.Events); err != nil {
			return err
		}
		if p.Timezone != "" {
			if _, err := time.LoadLocation(p.Timezone); err != nil {
				return errors.New("use a valid IANA timezone")
			}
		}
		grace, escalate := p.thresholds()
		if grace <= 0 || escalate <= grace || p.Grace > 525600 || p.Escalate > 525600 {
			return errors.New("escalation must follow the review grace period within a year")
		}
	}
	for _, o := range in.Objectives {
		switch o.Aggregation {
		case "":
		case "mean", "sum", "min", "max", "ratio", "percent":
			if o.Target == nil {
				return errors.New("derived metrics require a numeric threshold")
			}
		default:
			return errors.New("unsupported aggregation")
		}
		if o.Lag < 0 || o.Lag > 525600 {
			return errors.New("invalid source freshness limit")
		}
		if strings.TrimSpace(o.Statement) == "" {
			return errors.New("objective statement required")
		}
		switch o.Comparison {
		case "":
			if o.Target != nil || o.Warning != nil {
				return errors.New("numeric targets need a comparison")
			}
		case "gte", "gt", "lte", "lt":
			if o.Target == nil || strings.TrimSpace(o.Source) == "" {
				return errors.New("measured objectives require a target and source")
			}
			if o.Warning != nil && ((o.Comparison[0] == 'g' && *o.Warning < *o.Target) || (o.Comparison[0] == 'l' && *o.Warning > *o.Target)) {
				return errors.New("warning must be on the healthy side of the threshold")
			}
		default:
			return errors.New("invalid comparison")
		}
	}
	return nil
}

func savePlan(tx *sql.Tx, id int64, in CreateInput, active bool) error {
	if in.Parent != 0 || in.Predecessor != 0 {
		source := in.Parent + in.Predecessor
		var mode, status string
		if source == id || tx.QueryRow("SELECT mode,status FROM missions WHERE id=? AND project_id=?", source, in.ProjectID).Scan(&mode, &status) != nil {
			return errors.New("invalid linked mission")
		}
		if in.Parent != 0 && (mode != continuous || status != statusRunning) || in.Predecessor != 0 && status != statusDone && status != statusFailed && status != statusCancelled {
			return errors.New("children need a running continuous parent and follow-ups need a closed predecessor")
		}
	}
	raw, err := json.Marshal(in.Plan)
	if err != nil {
		return err
	}
	due := ""
	if active && in.Mode == continuous {
		due = nowUTC()
	}
	_, err = tx.Exec("UPDATE missions SET mode=?,plan=?,review_due=? WHERE id=?", in.Mode, string(raw), due, id)
	return err
}

// Only the app computes numeric status. Missing readings need a reason and
// cannot count as success. The ordering is independent of objective order.
func (m *Mission) assess(r *Assessment, now time.Time) error {
	next, err := time.Parse(time.RFC3339, r.Next)
	if err != nil || !next.After(now) || next.Sub(now) > 365*24*time.Hour || m.MaxInterval > 0 && next.Sub(now) > time.Duration(m.MaxInterval)*time.Minute {
		return errors.New("provide a future next_review_at within the agreed maximum interval")
	}
	daily, err := m.Policy.nextDaily(now)
	if err != nil {
		return err
	}
	if !daily.IsZero() && next.After(daily) {
		return fmt.Errorf("next_review_at must be at or before the agreed daily checkpoint %s", daily.Format(time.RFC3339))
	}
	if r.Corrects != "" && (m.Last == nil || m.Last.Request != r.Corrects) {
		return errors.New("correction must identify the latest verified assessment")
	}
	for _, d := range r.Decisions {
		if strings.TrimSpace(d.ID) == "" || strings.TrimSpace(d.Action) == "" {
			return errors.New("decision reference and action required")
		}
		switch d.Status {
		case "pending", "denied", "approved", "expired", "executed":
		default:
			return errors.New("invalid decision status")
		}
		if d.Status == "executed" && strings.TrimSpace(d.Receipt) == "" {
			return errors.New("execution receipt required")
		}
	}
	if m.Standing != "" {
		standing, _ := time.Parse(time.RFC3339, m.Standing)
		if !standing.After(now) {
			m.Standing = ""
		} else if next.After(standing) {
			return errors.New("preserve the standing review checkpoint")
		}
	}
	if m.Last != nil {
		prior, _ := time.Parse(time.RFC3339, m.Last.Next)
		if now.Before(prior) && next.Before(prior) && m.Standing == "" {
			m.Standing = m.Last.Next
		}
		if now.Before(prior) && next.After(prior) {
			return errors.New("an early review must preserve the earlier promised checkpoint")
		}
	}
	r.Next = next.UTC().Format(time.RFC3339)
	if m.Standing == r.Next {
		m.Standing = ""
	}
	if len(r.Observations) != len(m.Objectives) {
		return errors.New("report every objective, using unknown where data is missing")
	}
	rank := map[string]int{"on_track": 1, "at_risk": 2, unknown: 3, "off_track": 4}
	seen := map[int]bool{}
	r.Health = "on_track"
	for i := range r.Observations {
		x := &r.Observations[i]
		if x.Objective < 1 || x.Objective > len(m.Objectives) || seen[x.Objective] || strings.TrimSpace(x.Evidence) == "" {
			return errors.New("provide unique objective numbers and evidence or missing-data reasons")
		}
		seen[x.Objective] = true
		o := m.Objectives[x.Objective-1]
		if err := o.calculate(x); err != nil {
			return err
		}
		if o.Lag > 0 && x.ObservedAt == "" && (x.Health != unknown || x.Value != nil) {
			return errors.New("source timestamp required by objective")
		}
		if x.ObservedAt != "" {
			at, err := time.Parse(time.RFC3339, x.ObservedAt)
			if err != nil || at.After(now) {
				return errors.New("invalid source timestamp")
			}
			if m.Last != nil {
				for _, old := range m.Last.Observations {
					if old.Objective == x.Objective && old.ObservedAt != "" {
						previous, _ := time.Parse(time.RFC3339, old.ObservedAt)
						if at.Before(previous) {
							return errors.New("source timestamp regressed")
						}
					}
				}
			}
			x.ObservedAt = at.UTC().Format(time.RFC3339)
			lag := o.Lag
			if lag == 0 {
				lag = m.MaxInterval
			}
			if lag > 0 && now.Sub(at) > time.Duration(lag)*time.Minute {
				x.Health = unknown
				x.Value = nil
			}
		}
		if o.Target != nil {
			if x.Value == nil {
				if x.Health != unknown {
					return errors.New("provide value or unknown")
				}
			} else {
				v, t := *x.Value, *o.Target
				pass := map[string]bool{"gte": v >= t, "gt": v > t, "lte": v <= t, "lt": v < t}[o.Comparison]
				x.Health = "on_track"
				if !pass {
					x.Health = "off_track"
				} else if o.Warning != nil && (o.Comparison[0] == 'g' && v < *o.Warning || o.Comparison[0] == 'l' && v > *o.Warning) {
					x.Health = "at_risk"
				}
			}
		} else if x.Value != nil || rank[x.Health] == 0 {
			return errors.New("qualitative observations require health")
		}
		if rank[x.Health] > rank[r.Health] {
			r.Health = x.Health
		}
	}
	return m.mergeCheckpoints(r, now)
}

func (a *App) submitReview(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	if _, project, err := caller(ctx, app); err != nil || project != app.CurrentProject() {
		return nil, errors.New("scoped agent required")
	}
	if n, ok := num(args, "mission_id"); !ok || n <= 0 || float64(int64(n)) != n {
		return nil, errors.New("valid mission_id required")
	}
	m, actor, _, err := a.mission(ctx, app, args)
	if err != nil {
		return nil, err
	}
	var r Assessment
	if decode(args, &r) != nil || strings.TrimSpace(r.Request) == "" || len(r.Request) > 128 || strings.TrimSpace(r.Summary) == "" {
		return nil, errors.New("request_id and summary required")
	}
	a.watching.Lock()
	defer a.watching.Unlock()
	m, err = a.store.Get(m.ProjectID, m.ID)
	if err != nil {
		return nil, err
	}
	if m.Mode != continuous || m.Status != statusRunning || r.Revision != m.Revision {
		return nil, errors.New("read the current running continuous agreement before reviewing")
	}
	r.Actor = actor
	r.At, r.Health, r.Trigger = "", "", ""
	input, err := json.Marshal(r)
	if err != nil || len(input) > 65536 {
		return nil, errors.New("invalid or oversized review")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(input))
	r.At = nowUTC()
	var prior, storedDigest string
	err = a.store.db.QueryRow("SELECT payload,digest FROM mission_reviews WHERE mission_id=? AND actor=? AND request_id=?", m.ID, actor, r.Request).Scan(&prior, &storedDigest)
	if err == nil {
		var old Assessment
		if json.Unmarshal([]byte(prior), &old) != nil || old.Revision != r.Revision || digest != storedDigest {
			return nil, errors.New("review ID already used")
		}
		return map[string]any{"already_recorded": true, "review": old, "mission": m}, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	if err = a.overLimit(app, m); err != nil {
		return nil, err
	}
	oldHealth := unknown
	if m.Last != nil {
		oldHealth = m.Last.Health
	}
	now := time.Now().UTC()
	if r.Decision != "" {
		if m.JudgeAgentID == m.LeadAgentID || actor != m.JudgeAgentID || m.Pending == nil || m.Pending.Request != r.For || len(r.Observations) != 0 || r.Next != "" || r.Corrects != "" || len(r.Decisions) != 0 || len(r.FollowUps) > 0 {
			return nil, errors.New("only the assigned reviewer may decide the pending review")
		}
		switch r.Decision {
		case "verify":
			if m.Signal == "" {
				m.Due = m.earliest(m.Pending.Next)
			}
			m.Last = m.Pending
			m.VerifiedAt = r.At
			r.Health = m.Pending.Health
		case "reject":
			m.Due = r.At
		default:
			return nil, errors.New("verify or reject the pending review")
		}
		m.Pending = nil
	} else {
		if actor != m.LeadAgentID || r.For != "" || m.Pending != nil {
			return nil, errors.New("lead submission required with no outstanding verdict")
		}
		if err = m.assess(&r, now); err != nil {
			return nil, err
		}
		if m.Signal != "" {
			r.Trigger = m.Signal
			m.Signal = ""
		}
		m.Due = m.earliest(r.Next)
		if m.JudgeAgentID == actor {
			m.Last = &r
			m.VerifiedAt = r.At
		} else {
			m.Pending = &r
		}
	}
	if m.Last != nil && m.Pending == nil && r.Decision != "reject" {
		m.NeedsBaseline = false
	}
	m.Notice = 0
	m.refreshHealth(now)
	if m.Pending != nil || r.Decision == "reject" {
		oldHealth = m.Health
	}
	// Only a committed assessment with continuing coverage resolves the gap.
	// Submission to a separate judge, rejection and replay are not recovery.
	recovered := m.Recovery != nil && r.Decision != "reject" && m.reviewCovered(now)
	if recovered {
		m.Recovery = nil
	}
	if err = a.store.recordAssessment(m, r, oldHealth, digest, recovered); err != nil {
		return nil, err
	}
	if m.Pending != nil {
		a.tell(app, m, m.JudgeAgentID, "Verify the pending review with mission_get and mission_review. Reference its request_id and give a reason.")
	}
	if r.Decision != "" {
		a.tell(app, m, m.LeadAgentID, "Reviewer decision: "+r.Decision+". Read mission_get, follow up and check mission_commitments before choosing pace.")
	}
	return map[string]any{"recorded": true, "mission": m, "next": "Read mission_commitments. " + wakeGuidance}, nil
}

func (s *store) recordAssessment(m *Mission, r Assessment, prior, digest string, recovered bool) error {
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > 65536 {
		return errors.New("review too large")
	}
	state, err := json.Marshal(m.ReviewState)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if m.Pending == nil && r.Decision != "reject" {
		if err = recordPoints(tx, m); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("INSERT INTO mission_reviews(mission_id,revision,actor,request_id,payload,digest) VALUES(?,?,?,?,?,?)", m.ID, m.Revision, r.Actor, r.Request, string(raw), digest); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE missions SET review_due=?,review_state=?,review_notice=0,last_activity_at=?,updated_at=? WHERE id=?", m.Due, string(state), r.At, r.At, m.ID); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO mission_events(mission_id,kind,agent_id,body,created_at) VALUES(?,'review',?,?,?)", m.ID, r.Actor, r.Summary, r.At); err != nil {
		return err
	}
	if err = queueEvent(tx, "mission.reviewed", missionEvent{MissionID: m.ID}); err != nil {
		return err
	}
	if recovered {
		if err = recordReviewEvent(tx, m.ID, "review_recovered", "Review coverage restored.", r.At); err != nil {
			return err
		}
	}
	if prior != m.Health {
		if m.Health == "on_track" && (prior == "off_track" || prior == "at_risk") {
			if err = queueEvent(tx, "mission.recovered", missionEvent{MissionID: m.ID, Health: m.Health}); err != nil {
				return err
			}
		}
		if err = queueEvent(tx, "mission.health_changed", missionEvent{MissionID: m.ID, Health: m.Health}); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err == nil {
		s.notifyPublisher()
	}
	return err
}
