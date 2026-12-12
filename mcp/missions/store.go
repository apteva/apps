package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	statusDraft     = "draft"
	statusRunning   = "running"
	statusPaused    = "paused"
	statusWaiting   = "waiting"
	statusDone      = "done"
	statusFailed    = "failed"
	statusCancelled = "cancelled"

	// missionLabelKey is the agent label that marks a mission's team. Its
	// value is the mission id.
	missionLabelKey = "mission"

	maxChecks        = 8
	maxEventsInGet   = 60
	defaultStallMins = 20
)

var errNotFound = errors.New("mission not found")

type Mission struct {
	ID             int64    `json:"id"`
	ProjectID      string   `json:"project_id"`
	Title          string   `json:"title"`
	Outcome        string   `json:"outcome"`
	Status         string   `json:"status"`
	DraftRevision  string   `json:"draft_revision,omitempty"`
	Hours          float64  `json:"hours,omitempty"`
	LeadName       string   `json:"lead_name,omitempty"`
	JudgeName      string   `json:"judge_name,omitempty"`
	Checks         []Check  `json:"checks,omitempty"`
	WaitingReason  string   `json:"waiting_reason,omitempty"`
	LeadAgentID    int64    `json:"lead_agent_id"`
	JudgeAgentID   int64    `json:"judge_agent_id"`
	CreatedByAgent int64    `json:"created_by_agent,omitempty"`
	BudgetUSD      float64  `json:"budget_usd"`
	DeadlineAt     string   `json:"deadline_at,omitempty"`
	MaxAgents      int      `json:"max_agents,omitempty"`
	Approvals      []string `json:"approvals"`
	KeepTeam       bool     `json:"keep_team"`
	StallMinutes   int      `json:"stall_minutes"`
	SpentUSD       float64  `json:"spent_usd"`
	SpendKnown     bool     `json:"spend_known"`
	// SpendUnpriced: the team made model calls that reported no cost, so
	// spend is incomplete and a budget cannot be enforced on it.
	SpendUnpriced  bool   `json:"spend_unpriced"`
	SpendScannedAt string `json:"-"`
	LastActivityAt string `json:"last_activity_at,omitempty"`
	StallNudges    int    `json:"-"`
	Report         string `json:"report,omitempty"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
	FinishedAt     string `json:"finished_at,omitempty"`

	Label   string  `json:"label"`
	Percent int     `json:"percent"`
	Budget  *Budget `json:"budget,omitempty"`
}

type Check struct {
	ID               int64      `json:"id"`
	Position         int        `json:"position"`
	Statement        string     `json:"statement"`
	Weight           float64    `json:"weight"`
	Percent          int        `json:"percent"`
	Reason           string     `json:"reason,omitempty"`
	JudgedBy         int64      `json:"judged_by,omitempty"`
	JudgedByOperator bool       `json:"judged_by_operator,omitempty"`
	JudgedAt         string     `json:"judged_at,omitempty"`
	Evidence         []Evidence `json:"evidence"`
}

type Evidence struct {
	ID        int64  `json:"id"`
	AgentID   int64  `json:"agent_id,omitempty"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
}

type Event struct {
	ID        int64   `json:"id"`
	Kind      string  `json:"kind"`
	AgentID   int64   `json:"agent_id,omitempty"`
	Body      string  `json:"body,omitempty"`
	Percent   int     `json:"percent"`
	SpentUSD  float64 `json:"spent_usd"`
	Open      bool    `json:"open,omitempty"`
	CreatedAt string  `json:"created_at"`
}

type CheckInput struct {
	Statement string  `json:"statement"`
	Weight    float64 `json:"weight"`
}

type CreateInput struct {
	activityLead   int64
	activityTrace  string
	ProjectID      string
	Title          string
	Outcome        string
	Checks         []CheckInput
	LeadAgentID    int64
	JudgeAgentID   int64
	CreatedByAgent int64
	BudgetUSD      float64
	Budget         BudgetInput
	Hours          float64
	MaxAgents      int
	Approvals      []string
	KeepTeam       bool
	StallMinutes   int
	IdempotencyKey string
}

type store struct {
	db   *sql.DB
	wake chan struct{}
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }

func missionLabel(id int64) string { return fmt.Sprintf("%s=%d", missionLabelKey, id) }

func cleanStrings(values []string) []string {
	out := []string{}
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func (s *store) Create(in CreateInput) (*Mission, bool, error) {
	in.Outcome = strings.TrimSpace(in.Outcome)
	in.Title = strings.TrimSpace(in.Title)
	if in.Outcome == "" {
		return nil, false, errors.New("outcome is required")
	}
	if in.Title == "" {
		in.Title = in.Outcome
		if len(in.Title) > 80 {
			in.Title = strings.TrimSpace(in.Title[:80]) + "…"
		}
	}
	checks := []CheckInput{}
	for _, check := range in.Checks {
		check.Statement = strings.TrimSpace(check.Statement)
		if check.Statement == "" {
			continue
		}
		if check.Weight <= 0 {
			check.Weight = 1
		}
		checks = append(checks, check)
	}
	if len(checks) == 0 {
		return nil, false, errors.New("at least one check is required: a statement that is plainly true when the mission is done")
	}
	if len(checks) > maxChecks {
		return nil, false, fmt.Errorf("at most %d checks; merge the smaller ones", maxChecks)
	}
	if in.LeadAgentID <= 0 {
		return nil, false, errors.New("a lead agent is required")
	}
	if in.JudgeAgentID <= 0 {
		in.JudgeAgentID = in.LeadAgentID
	}
	if in.BudgetUSD < 0 || in.Hours < 0 || in.MaxAgents < 0 {
		return nil, false, errors.New("limits cannot be negative")
	}
	if err := in.Budget.clean(in.BudgetUSD); err != nil {
		return nil, false, err
	}
	if in.StallMinutes <= 0 {
		in.StallMinutes = defaultStallMins
	}
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	if in.IdempotencyKey != "" {
		var id int64
		err := s.db.QueryRow(`SELECT id FROM missions WHERE project_id=? AND idempotency_key=?`, in.ProjectID, in.IdempotencyKey).Scan(&id)
		if err == nil {
			mission, err := s.Get(in.ProjectID, id)
			return mission, false, err
		}
	}
	now := nowUTC()
	deadline := ""
	if in.Hours > 0 {
		deadline = time.Now().UTC().Add(time.Duration(in.Hours * float64(time.Hour))).Format(time.RFC3339)
	}
	approvals, _ := json.Marshal(cleanStrings(in.Approvals))
	keep := 0
	if in.KeepTeam {
		keep = 1
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO missions (project_id,title,outcome,lead_agent_id,judge_agent_id,created_by_agent,
		budget_usd,deadline_at,max_agents,approvals_json,keep_team,stall_minutes,spend_scanned_at,last_activity_at,idempotency_key,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		in.ProjectID, in.Title, in.Outcome, in.LeadAgentID, in.JudgeAgentID, in.CreatedByAgent,
		in.BudgetUSD, deadline, in.MaxAgents, string(approvals), keep, in.StallMinutes, now, now, in.IdempotencyKey, now, now)
	if err != nil {
		return nil, false, err
	}
	id, _ := res.LastInsertId()
	if err := writePlan(tx, id, checks, in.Budget); err != nil {
		return nil, false, err
	}
	if err := queueEvent(tx, "mission.created", missionEvent{MissionID: id, Lead: in.activityLead, Trace: in.activityTrace}); err != nil {
		return nil, false, err
	}
	if err := recordStart(tx, id, in.CreatedByAgent, in.Outcome, in.activityLead, in.activityTrace, now, ""); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	s.notifyPublisher()
	mission, err := s.Get(in.ProjectID, id)
	return mission, true, err
}

func writePlan(tx *sql.Tx, id int64, checks []CheckInput, budget BudgetInput) error {
	for i, check := range checks {
		if check.Weight == 0 {
			check.Weight = 1
		}
		if _, err := tx.Exec(`INSERT INTO mission_checks (mission_id,position,statement,weight) VALUES (?,?,?,?)`, id, i+1, strings.TrimSpace(check.Statement), check.Weight); err != nil {
			return err
		}
	}
	return writeBudget(tx, id, budget)
}

func recordStart(tx *sql.Tx, id, author int64, outcome string, lead int64, trace, now, from string) error {
	if _, err := tx.Exec(`INSERT INTO mission_events (mission_id,kind,agent_id,body,created_at) VALUES (?,?,?,?,?)`, id, "started", author, outcome, now); err != nil {
		return err
	}
	if err := queueEvent(tx, "mission.assigned", missionEvent{MissionID: id, Lead: lead, Trace: trace}); err != nil {
		return err
	}
	return queueEvent(tx, "mission.state_changed", missionEvent{MissionID: id, From: from, To: statusRunning})
}

const missionColumns = `id,project_id,title,outcome,status,waiting_reason,lead_agent_id,judge_agent_id,created_by_agent,budget_usd,deadline_at,max_agents,approvals_json,keep_team,stall_minutes,spent_usd,spend_known,spend_unpriced,spend_scanned_at,last_activity_at,stall_nudges,report,created_at,updated_at,finished_at,draft_revision,hours,lead_name,judge_name`

type rowScanner interface{ Scan(...any) error }

func scanMission(row rowScanner) (*Mission, error) {
	var m Mission
	var approvals string
	var keep, known, unpriced int
	if err := row.Scan(&m.ID, &m.ProjectID, &m.Title, &m.Outcome, &m.Status, &m.WaitingReason, &m.LeadAgentID, &m.JudgeAgentID, &m.CreatedByAgent,
		&m.BudgetUSD, &m.DeadlineAt, &m.MaxAgents, &approvals, &keep, &m.StallMinutes, &m.SpentUSD, &known, &unpriced, &m.SpendScannedAt, &m.LastActivityAt,
		&m.StallNudges, &m.Report, &m.CreatedAt, &m.UpdatedAt, &m.FinishedAt, &m.DraftRevision, &m.Hours, &m.LeadName, &m.JudgeName); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(approvals), &m.Approvals)
	if m.Approvals == nil {
		m.Approvals = []string{}
	}
	m.KeepTeam, m.SpendKnown, m.SpendUnpriced = keep == 1, known == 1, unpriced == 1
	m.Label = missionLabel(m.ID)
	return &m, nil
}

func (s *store) Get(projectID string, id int64) (*Mission, error) {
	mission, err := scanMission(s.db.QueryRow(`SELECT `+missionColumns+` FROM missions WHERE id=? AND project_id=?`, id, projectID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if mission.Percent, err = s.percent(id); err != nil {
		return nil, err
	}
	mission.Budget, err = s.budget(mission, time.Now())
	return mission, err
}

func (s *store) List(projectID string, statuses []string, limit int) ([]*Mission, error) {
	query := `SELECT ` + missionColumns + ` FROM missions WHERE project_id=?`
	args := []any{projectID}
	if len(statuses) > 0 {
		query += ` AND status IN (` + strings.TrimSuffix(strings.Repeat("?,", len(statuses)), ",") + `)`
		for _, status := range statuses {
			args = append(args, status)
		}
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query += ` ORDER BY CASE status WHEN 'waiting' THEN 0 WHEN 'running' THEN 1 WHEN 'draft' THEN 2 WHEN 'paused' THEN 3 ELSE 4 END, updated_at DESC LIMIT ?`
	rows, err := s.db.Query(query, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	out := []*Mission{}
	for rows.Next() {
		mission, err := scanMission(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, mission)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, mission := range out {
		if mission.Status == statusDraft {
			if mission.Checks, err = s.Checks(mission.ID); err != nil {
				return nil, err
			}
		}
		if mission.Percent, err = s.percent(mission.ID); err != nil {
			return nil, err
		}
		if mission.Budget, err = s.budget(mission, time.Now()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Active lists every mission the watch has to look at, across projects.
func (s *store) Active() ([]*Mission, error) {
	rows, err := s.db.Query(`SELECT ` + missionColumns + ` FROM missions WHERE status IN ('running','paused','waiting')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Mission{}
	for rows.Next() {
		mission, err := scanMission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, mission)
	}
	return out, rows.Err()
}

// percent is the weighted average of the checks, rounded down so a mission
// reads 100 only when every check is at 100.
func (s *store) percent(id int64) (int, error) {
	return weightedPercent(s.db, id)
}

func weightedPercent(db interface{ QueryRow(string, ...any) *sql.Row }, id int64) (int, error) {
	var weighted, total sql.NullFloat64
	if err := db.QueryRow(`SELECT SUM(percent*weight), SUM(weight) FROM mission_checks WHERE mission_id=?`, id).Scan(&weighted, &total); err != nil {
		return 0, err
	}
	if !total.Valid || total.Float64 <= 0 {
		return 0, nil
	}
	return int(math.Floor(weighted.Float64/total.Float64 + 1e-9)), nil
}

func (s *store) Checks(id int64) ([]Check, error) {
	rows, err := s.db.Query(`SELECT id,position,statement,weight,percent,reason,judged_by,judged_by_operator,judged_at FROM mission_checks WHERE mission_id=? ORDER BY position`, id)
	if err != nil {
		return nil, err
	}
	checks := []Check{}
	for rows.Next() {
		var c Check
		var operator int
		if err := rows.Scan(&c.ID, &c.Position, &c.Statement, &c.Weight, &c.Percent, &c.Reason, &c.JudgedBy, &operator, &c.JudgedAt); err != nil {
			rows.Close()
			return nil, err
		}
		c.JudgedByOperator = operator == 1
		c.Evidence = []Evidence{}
		checks = append(checks, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	evidence, err := s.db.Query(`SELECT id,check_id,agent_id,body,created_at FROM mission_evidence WHERE mission_id=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer evidence.Close()
	for evidence.Next() {
		var e Evidence
		var checkID int64
		if err := evidence.Scan(&e.ID, &checkID, &e.AgentID, &e.Body, &e.CreatedAt); err != nil {
			return nil, err
		}
		for i := range checks {
			if checks[i].ID == checkID {
				checks[i].Evidence = append(checks[i].Evidence, e)
			}
		}
	}
	return checks, evidence.Err()
}

// FindCheck accepts a check's position (1, 2, …) as agents see it.
func (s *store) FindCheck(missionID int64, position int) (*Check, error) {
	checks, err := s.Checks(missionID)
	if err != nil {
		return nil, err
	}
	for i := range checks {
		if checks[i].Position == position {
			return &checks[i], nil
		}
	}
	return nil, fmt.Errorf("check %d does not exist; the mission has checks 1 to %d", position, len(checks))
}

func (s *store) Events(id int64, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = maxEventsInGet
	}
	rows, err := s.db.Query(`SELECT id,kind,agent_id,body,percent,spent_usd,open,created_at FROM mission_events WHERE mission_id=? AND (open=1 OR id IN (SELECT id FROM mission_events WHERE mission_id=? ORDER BY id DESC LIMIT ?)) ORDER BY id DESC`, id, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []Event{}
	for rows.Next() {
		var e Event
		var open int
		if err := rows.Scan(&e.ID, &e.Kind, &e.AgentID, &e.Body, &e.Percent, &e.SpentUSD, &open, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Open = open == 1
		events = append(events, e)
	}
	return events, rows.Err()
}

// AddEvent records one line of the mission's history with the percent and
// spend at that moment, so progress against spend can be drawn over time.
func (s *store) AddEvent(m *Mission, kind string, agentID int64, body string, open bool) error {
	percent, err := s.percent(m.ID)
	if err != nil {
		return err
	}
	flag := 0
	if open {
		flag = 1
	}
	now := nowUTC()
	if _, err := s.db.Exec(`INSERT INTO mission_events (mission_id,kind,agent_id,body,percent,spent_usd,open,created_at) VALUES (?,?,?,?,?,?,?,?)`,
		m.ID, kind, agentID, strings.TrimSpace(body), percent, m.SpentUSD, flag, now); err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE missions SET updated_at=? WHERE id=?`, now, m.ID)
	return err
}

// Only the dashboard's combined answer can address all displayed questions.
func (s *store) recordAnswer(m *Mission, questionID, actor int64, answer string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE mission_events SET open=0 WHERE mission_id=? AND kind='question' AND open=1 AND (?=0 OR id=?)`, m.ID, questionID, questionID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("question is not open on this mission")
	}
	now := nowUTC()
	if _, err = tx.Exec(`INSERT INTO mission_events (mission_id,kind,agent_id,body,percent,spent_usd,open,created_at) VALUES (?,'answer',?,?,?,?,0,?)`, m.ID, actor, answer, m.Percent, m.SpentUSD, now); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE missions SET updated_at=? WHERE id=?", now, m.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) CloseQuestions(id int64) error {
	_, err := s.db.Exec(`UPDATE mission_events SET open=0 WHERE mission_id=? AND open=1`, id)
	return err
}

func (s *store) OpenQuestions(id int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM mission_events WHERE mission_id=? AND open=1`, id).Scan(&n)
	return n, err
}

func (s *store) AddEvidence(missionID, checkID, agentID int64, body string) error {
	_, err := s.db.Exec(`INSERT INTO mission_evidence (mission_id,check_id,agent_id,body,created_at) VALUES (?,?,?,?,?)`, missionID, checkID, agentID, strings.TrimSpace(body), nowUTC())
	return err
}

func (s *store) SetVerdict(checkID int64, percent int, reason string, agentID int64, operator bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.QueryRow(`SELECT mission_id FROM mission_checks WHERE id=?`, checkID).Scan(&id); err != nil {
		return err
	}
	before, err := weightedPercent(tx, id)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE mission_checks SET percent=?,reason=?,judged_by=?,judged_by_operator=?,judged_at=? WHERE id=?`,
		percent, strings.TrimSpace(reason), agentID, b2i(operator), nowUTC(), checkID); err != nil {
		return err
	}
	after, err := weightedPercent(tx, id)
	if err != nil {
		return err
	}
	if before != after {
		if err := queueEvent(tx, "mission.progress", missionEvent{MissionID: id, Percent: &after}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if before != after {
		s.notifyPublisher()
	}
	return nil
}

func (s *store) SetStatus(id int64, status, reason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previous string
	if err := tx.QueryRow("SELECT status FROM missions WHERE id=?", id).Scan(&previous); err != nil {
		return err
	}
	finished := ""
	if status == statusDone || status == statusFailed || status == statusCancelled {
		finished = nowUTC()
	}
	if _, err = tx.Exec(`UPDATE missions SET status=?,waiting_reason=?,finished_at=CASE WHEN ?!='' THEN ? ELSE finished_at END,updated_at=? WHERE id=?`,
		status, reason, finished, finished, nowUTC(), id); err != nil {
		return err
	}
	if previous != status {
		if err := queueEvent(tx, "mission.state_changed", missionEvent{MissionID: id, From: previous, To: status}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if previous != status {
		s.notifyPublisher()
	}
	return nil
}

func (s *store) SetReport(id int64, report string) error {
	_, err := s.db.Exec(`UPDATE missions SET report=? WHERE id=?`, report, id)
	return err
}

func (s *store) SetLimits(m *Mission, in BudgetInput) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE missions SET budget_usd=?,deadline_at=?,max_agents=?,updated_at=? WHERE id=?`, m.BudgetUSD, m.DeadlineAt, m.MaxAgents, nowUTC(), m.ID); err != nil {
		return err
	}
	if err = writeBudget(tx, m.ID, in); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) Touch(id int64) error {
	_, err := s.db.Exec(`UPDATE missions SET last_activity_at=?,stall_nudges=0 WHERE id=?`, nowUTC(), id)
	return err
}

func (s *store) SetStallNudges(id int64, n int) error {
	_, err := s.db.Exec(`UPDATE missions SET stall_nudges=? WHERE id=?`, n, id)
	return err
}

// ActiveFor finds the open mission an agent leads or judges, for tools called
// without a mission id.
func (s *store) ActiveFor(projectID string, agentID int64) ([]*Mission, error) {
	rows, err := s.db.Query(`SELECT `+missionColumns+` FROM missions WHERE project_id=? AND status IN ('running','paused','waiting')
		AND (lead_agent_id=? OR judge_agent_id=?) ORDER BY id DESC`, projectID, agentID, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Mission{}
	for rows.Next() {
		mission, err := scanMission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, mission)
	}
	return out, rows.Err()
}

func b2i(v bool) int {
	if v {
		return 1
	}
	return 0
}
