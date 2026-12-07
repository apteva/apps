package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/robfig/cron/v3"
	"strings"
	"time"
)

var errNotFound = errors.New("process not found in this project")
var errConflict = errors.New("procedure changed; reload before saving")
var errProjectNotVisible = errors.New("project is not visible to this Processes installation")

type Schedule struct {
	Kind     string `json:"kind"`
	Every    string `json:"every,omitempty"`
	Cron     string `json:"cron,omitempty"`
	Timezone string `json:"timezone,omitempty"`
}
type SummaryField struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}
type Definition struct {
	SummaryFields        []SummaryField `json:"summary_fields,omitempty"`
	Quality              *QualityConfig `json:"quality,omitempty"`
	Steps                []Step         `json:"steps,omitempty"`
	Parameters           []Parameter    `json:"parameters,omitempty"`
	ExecutionMode        string         `json:"-"`
	Name                 string         `json:"name"`
	Description          string         `json:"description"`
	Instructions         string         `json:"instructions"`
	RequiredInputs       string         `json:"required_inputs"`
	DefaultInputs        string         `json:"default_inputs"`
	CompletionCriteria   string         `json:"completion_criteria"`
	ApprovalRequirements string         `json:"approval_requirements"`
	Category             string         `json:"category,omitempty"`
	Tags                 []string       `json:"tags,omitempty"`
	OwnerAgentID         int64          `json:"owner_agent_id,omitempty"`
	Schedule             *Schedule      `json:"schedule,omitempty"`
}
type Process struct {
	Assignment       *Assignment  `json:"-"`
	Assignments      []Assignment `json:"assignments"`
	NextRunAt        string       `json:"next_run_at,omitempty"`
	ScheduledVersion int          `json:"scheduled_version"`
	LastScheduleNote string       `json:"last_schedule_note,omitempty"`
	ID               string       `json:"id"`
	ProjectID        string       `json:"project_id"`
	Status           string       `json:"status"`
	Version          int          `json:"version"`
	SyncPending      bool         `json:"sync_pending"`
	SyncError        string       `json:"sync_error"`
	CreatedAt        string       `json:"created_at"`
	UpdatedAt        string       `json:"updated_at"`
	Readiness        Readiness    `json:"readiness"`
	Definition
}
type Version struct {
	Version    int        `json:"version"`
	Definition Definition `json:"definition"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  string     `json:"created_at"`
}
type Run struct {
	ControlMode        string           `json:"control_mode"`
	WaitingForAdvance  bool             `json:"waiting_for_advance"`
	EligibleSteps      []WorkerWorkItem `json:"eligible_steps,omitempty"`
	ActiveSteps        []WorkerWorkItem `json:"active_steps,omitempty"`
	TriggerEventID     string           `json:"trigger_event_id,omitempty"`
	Workflow           bool             `json:"workflow"`
	Steps              []StepRun        `json:"steps,omitempty"`
	AssignmentID       string           `json:"assignment_id"`
	AssignmentRevision int              `json:"assignment_revision"`
	Binding            AssignmentConfig `json:"assignment"`
	Overrides          map[string]any   `json:"parameter_overrides"`
	// Backend remains an internal migration discriminator for pre-0.14 rows.
	// The public API has one native execution mode and does not expose it.
	Backend           string `json:"-"`
	State             string `json:"state"`
	Progress          int    `json:"progress"`
	CurrentStep       string `json:"current_step"`
	Result            string `json:"result"`
	Error             string `json:"error"`
	ExecutionID       string `json:"execution_id,omitempty"`
	TargetThreadID    string `json:"target_thread_id,omitempty"`
	DeliveredAt       string `json:"delivered_at,omitempty"`
	DeliveryAttempts  int    `json:"delivery_attempts"`
	NextAttemptAt     string `json:"next_attempt_at,omitempty"`
	ScheduledFor      string `json:"scheduled_for,omitempty"`
	SchedulePaused    bool   `json:"schedule_paused"`
	LifecycleSequence int64  `json:"-"`
	ExecutionState    string `json:"execution_state,omitempty"`

	ID         string `json:"id"`
	ProcessID  string `json:"process_id"`
	Version    int    `json:"version"`
	Kind       string `json:"kind"`
	RequestKey string `json:"request_key"`
	Inputs     string `json:"inputs"`
	// TaskID is retained only for reading pre-0.14 history. New runs never
	// populate it and it is intentionally omitted from the public contract.
	TaskID            string `json:"-"`
	DeliveryWarning   string `json:"delivery_warning"`
	DeliverySuspended bool   `json:"delivery_suspended,omitempty"`
	CreatedAt         string `json:"created_at"`
}

func timestamp() string { return time.Now().UTC().Format(time.RFC3339Nano) }
func newID(prefix string) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b)
}
func (d *Definition) validate() error {
	if len(d.SummaryFields) > 12 {
		return errors.New("at most 12 summary fields")
	}
	seenSummary := map[string]bool{}
	for _, f := range d.SummaryFields {
		if f.Key == "" || len(f.Key) > 64 || f.Label == "" || len(f.Label) > 80 || seenSummary[f.Key] {
			return errors.New("summary fields need unique keys (64 bytes) and labels (80 bytes)")
		}
		seenSummary[f.Key] = true
	}
	if e := validateQuality(d.Quality); e != nil {
		return e
	}
	if e := validateSteps(d.Steps); e != nil {
		return e
	}
	if e := validateSchema(d.Parameters); e != nil {
		return e
	}
	d.Name = strings.TrimSpace(d.Name)
	d.Category = strings.TrimSpace(d.Category)
	if len(d.Category) > 80 {
		return errors.New("category must contain at most 80 characters")
	}
	seenTags := map[string]bool{}
	cleanTags := make([]string, 0, len(d.Tags))
	for _, tag := range d.Tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" || seenTags[tag] {
			continue
		}
		if len(tag) > 40 {
			return errors.New("tags must contain at most 40 characters")
		}
		seenTags[tag] = true
		cleanTags = append(cleanTags, tag)
	}
	if len(cleanTags) > 20 {
		return errors.New("a procedure may have at most 20 tags")
	}
	d.Tags = cleanTags
	d.Instructions = strings.TrimSpace(d.Instructions)
	if d.Name == "" || len(d.Name) > 160 {
		return errors.New("name must contain 1–160 characters")
	}
	if d.Instructions == "" || strings.TrimSpace(d.CompletionCriteria) == "" {
		return errors.New("instructions and completion criteria are required")
	}
	raw, _ := json.Marshal(d)
	if len(raw) > 128*1024 {
		return errors.New("procedure exceeds 128 KB")
	}
	return nil
}

// Execution fields remain readable on historical definitions and are overlaid
// for execution, but new procedure versions never own assignment configuration.
func (d Definition) procedureOnly() Definition {
	d.OwnerAgentID = 0
	d.ExecutionMode = ""
	d.Schedule = nil
	for i := range d.Steps {
		// Layout is a deterministic view of dependency semantics, not procedure
		// data. Keep decoding Position for old versions, but never persist it in
		// a newly created immutable version.
		d.Steps[i].Position = nil
		// Step kinds were a short-lived Processes-specific approval model.
		// Keep decoding old versions, but every newly saved procedure consists
		// solely of generic steps.
		d.Steps[i].Kind = ""
	}
	return d
}
// assignmentInstructionsLimit keeps per-assignment rules short enough to
// travel with every worker claim; longer text belongs in the procedure.
const assignmentInstructionsLimit = 16 * 1024

func validateExecution(c AssignmentConfig) error {
	if len(c.Instructions) > assignmentInstructionsLimit {
		return fmt.Errorf("assignment instructions are %d bytes; keep them under %d (shared rules belong in the procedure)", len(c.Instructions), assignmentInstructionsLimit)
	}
	if _, err := normalizeControlMode(c.ControlMode); err != nil {
		return err
	}
	switch c.ParallelExecution {
	case "", "sequential", "auto":
	default:
		return errors.New("parallel_execution must be sequential or auto")
	}
	if c.ParallelExecution == "auto" && c.WorkerContinuity != "per_executor" {
		return errors.New("parallel_execution auto requires worker_continuity per_executor")
	}
	if c.MaxParallelSteps < 0 || c.MaxParallelSteps > 8 || (c.MaxParallelSteps > 0 && c.ParallelExecution != "auto") {
		return errors.New("max_parallel_steps requires parallel_execution auto and must be between 1 and 8 (omitted defaults to 4)")
	}
	switch c.WorkerContinuity {
	case "", "auto", "per_executor", "isolated":
	default:
		return errors.New("worker_continuity must be auto, per_executor, or isolated")
	}
	if e := validateProviderNames(c); e != nil {
		return e
	}
	if c.OwnerAgentID <= 0 {
		return errors.New("choose an owner agent for this assignment")
	}
	// Ignore legacy execution_mode values during upgrades. Processes has one
	// native execution path now, so old assignments are transparently adopted.
	c.ExecutionMode = "agent"
	if s := c.Schedule; s != nil {
		if s.Timezone == "" {
			s.Timezone = "UTC"
		}
		loc, err := time.LoadLocation(s.Timezone)
		if err != nil {
			return errors.New("invalid IANA timezone")
		}
		switch s.Kind {
		case "interval":
			duration, err := time.ParseDuration(s.Every)
			if err != nil || duration < time.Minute {
				return errors.New("interval must be at least 1m")
			}
		case "cron":
			parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
			schedule, err := parser.Parse(s.Cron)
			if err != nil || schedule.Next(time.Now().In(loc)).IsZero() {
				return errors.New("invalid five-field cron schedule")
			}
		default:
			return errors.New("schedule kind must be interval or cron")
		}
	}
	return nil
}
func (a *App) get(project, id string) (*Process, error) {
	var p Process
	var body string
	err := a.db.QueryRow(`SELECT p.id,p.project_id,p.status,p.current_version,p.sync_pending,p.sync_error,p.created_at,p.updated_at,p.next_run_at,p.scheduled_version,p.last_schedule_note,v.body_json FROM processes p JOIN process_versions v ON v.process_id=p.id AND v.version=p.current_version WHERE p.id=? AND p.project_id=?`, id, project).Scan(&p.ID, &p.ProjectID, &p.Status, &p.Version, &p.SyncPending, &p.SyncError, &p.CreatedAt, &p.UpdatedAt, &p.NextRunAt, &p.ScheduledVersion, &p.LastScheduleNote, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(body), &p.Definition); err != nil {
		return nil, err
	}
	p.Definition = p.Definition.procedureOnly()
	p.ExecutionMode = "agent"
	p.Assignments, err = a.assignments(p.ID)
	if err != nil {
		return nil, err
	}
	for _, x := range p.Assignments {
		if x.SyncPending {
			p.SyncPending = true
			if p.SyncError == "" {
				p.SyncError = x.SyncError
			}
		}
		if x.ID == "assignment-"+p.ID {
			p.NextRunAt = x.NextRunAt
			p.LastScheduleNote = x.LastScheduleNote
		}
	}
	p.Readiness = readiness(p.Definition, p.Status, p.Assignments)
	return &p, nil
}
func (a *App) list(project string) ([]Process, error) {
	rows, err := a.db.Query(`SELECT id FROM processes WHERE project_id=? ORDER BY updated_at DESC,id DESC`, project)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	out := []Process{}
	for _, id := range ids {
		p, e := a.get(project, id)
		if e != nil {
			return nil, e
		}
		out = append(out, *p)
	}
	return out, nil
}
func (a *App) versions(id string) ([]Version, error) {
	rows, err := a.db.Query(`SELECT version,body_json,created_by,created_at FROM process_versions WHERE process_id=? ORDER BY version DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		var v Version
		var body string
		if err = rows.Scan(&v.Version, &body, &v.CreatedBy, &v.CreatedAt); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(body), &v.Definition); err != nil {
			return nil, err
		}
		v.Definition = v.Definition.procedureOnly()
		v.Definition.ExecutionMode = "agent"
		out = append(out, v)
	}
	return out, rows.Err()
}
func (a *App) definition(id string, version int) (Definition, error) {
	var d Definition
	var raw string
	err := a.db.QueryRow(`SELECT body_json FROM process_versions WHERE process_id=? AND version=?`, id, version).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &d)
	}
	d = d.procedureOnly()
	d.ExecutionMode = "agent"
	return d, err
}
func (a *App) save(project, id, actor string, expected int, d Definition) (*Process, error) {
	return a.saveDefinition(project, id, actor, expected, d, false)
}

// The operator UI can explicitly save edits to a published procedure as a
// new draft in one transaction. Existing run definitions remain immutable.
func (a *App) saveDefinition(project, id, actor string, expected int, d Definition, asDraft bool) (*Process, error) {
	d = d.procedureOnly()
	if err := d.validate(); err != nil {
		return nil, err
	}
	var previous *Process
	live := false
	version := 1
	now := timestamp()
	create := id == ""
	if create {
		id = newID("process-")
	} else {
		p, err := a.get(project, id)
		if err != nil {
			return nil, err
		}
		previous = p
		if p.Version != expected {
			return nil, errConflict
		}
		if p.Status == "archived" {
			return nil, errors.New("archived procedures cannot be edited")
		}
		if p.SyncPending {
			return nil, errors.New("wait for the process to finish synchronizing before editing")
		}
		version = p.Version + 1
		live = p.Status == "active" && !asDraft
		if live {
			// Assignments that run the latest version pick this one up on their
			// next run; refuse an edit any of them could not run.
			for _, x := range p.Assignments {
				if x.Status != "active" || !x.FollowLatest {
					continue
				}
				if err := a.validateRoles(project, d, x.AssignmentConfig); err != nil {
					return nil, fmt.Errorf("active assignment %s (%s) could not run this version: %w; fix the assignment first or save as a draft", x.Name, x.ID, err)
				}
				if err := a.assignmentParametersReady(d, x); err != nil {
					return nil, fmt.Errorf("active assignment %s (%s) could not run this version: %w; fix the assignment first or save as a draft", x.Name, x.ID, err)
				}
			}
		}
	}
	body, _ := json.Marshal(d)
	tx, err := a.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if create {
		_, err = tx.Exec(`INSERT INTO processes(id,project_id,created_at,updated_at) VALUES(?,?,?,?)`, id, project, now, now)
	} else {
		var result sql.Result
		if live {
			// The process stays active and its schedules keep their next times;
			// runs already started keep the version they started with.
			result, err = tx.Exec(`UPDATE processes SET current_version=?,updated_at=? WHERE id=? AND project_id=? AND current_version=? AND sync_pending=0 AND status='active'`, version, now, id, project, expected)
		} else {
			result, err = tx.Exec(`UPDATE processes SET current_version=?,status='draft',sync_error='',next_run_at='',scheduled_version=0,last_schedule_note='',updated_at=? WHERE id=? AND project_id=? AND current_version=? AND sync_pending=0 AND status IN ('draft','paused','active')`, version, now, id, project, expected)
		}
		if err == nil {
			var affected int64
			affected, err = result.RowsAffected()
			if err == nil && affected != 1 {
				err = errConflict
			}
		}
	}
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`INSERT INTO process_versions(process_id,version,body_json,created_by,created_at) VALUES(?,?,?,?,?)`, id, version, string(body), actor, now)
	if err != nil {
		return nil, err
	}
	if !create {
		for _, x := range previous.Assignments {
			c := x.AssignmentConfig
			changed := false
			if c.FollowLatest {
				c.ProcedureVersion = version
				changed = true
			}
			if changed && live {
				_, err = tx.Exec(`UPDATE process_assignments SET revision=revision+1,body_json=?,scheduled_version=CASE WHEN next_run_at<>'' THEN ? ELSE scheduled_version END,updated_at=? WHERE id=?`, jsonText(c), version, now, x.ID)
			} else if changed {
				_, err = tx.Exec(`UPDATE process_assignments SET revision=revision+1,body_json=?,next_run_at='',scheduled_version=0,updated_at=? WHERE id=?`, jsonText(c), now, x.ID)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return a.get(project, id)
}
func (a *App) dispatches(id string) ([]Run, error) {
	rows, err := a.db.Query(`SELECT `+runColumns+` FROM process_runs WHERE process_id=? ORDER BY created_at DESC,id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, scanErr := scanRun(rows)
		if scanErr != nil {
			err = scanErr
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (a *App) reserveRun(p *Process, kind, key, inputs string) (Run, error) {
	return a.reserveAssignedRun(p, kind, key, inputs, nil)
}
func (a *App) reserveAssignedRun(p *Process, kind, key, inputs string, overrides map[string]any) (Run, error) {
	if p.Assignment == nil {
		x, e := a.assignment(p.ProjectID, p.ID, "assignment-"+p.ID)
		if e != nil {
			return Run{}, e
		}
		p, e = a.assigned(p, x)
		if e != nil {
			return Run{}, e
		}
	}
	// Preserve legacy default keys; other assignments get independent namespaces.
	if p.Assignment.ID != "assignment-"+p.ID {
		key = p.Assignment.ID + ":" + key
	}
	r, e := scanRun(a.db.QueryRow(`SELECT `+runColumns+` FROM process_runs WHERE process_id=? AND request_key=?`, p.ID, key))
	if e == nil {
		if controlMode(r) != effectiveControlMode(p.Assignment.ControlMode) || r.AssignmentID != p.Assignment.ID || r.Inputs != inputs || r.Kind != kind || jsonText(params(r.Overrides)) != jsonText(params(overrides)) {
			return Run{}, errors.New("idempotency key already used with different input")
		}
		return r, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return Run{}, e
	}
	// A follow_latest assignment may have adopted a version its provider settings no longer fit.
	if e = validateWorkerProviders(p.Definition, p.Assignment.AssignmentConfig); e != nil {
		return Run{}, e
	}
	r, e = a.prepareAssignedRun(p, kind, key, inputs, overrides)
	if e != nil {
		return Run{}, e
	}
	return r, insertProcessRun(a.db, r)
}
func (a *App) prepareAssignedRun(p *Process, kind, key, inputs string, overrides map[string]any) (Run, error) {
	c := p.Assignment.AssignmentConfig
	c.ControlMode = effectiveControlMode(c.ControlMode)
	if e := a.validateRoles(p.ProjectID, p.Definition, c); e != nil {
		return Run{}, e
	}
	c.Roles = resolvedRoles(p.Definition, c)
	values := map[string]any{}
	for k, v := range c.Parameters {
		values[k] = v
	}
	for k, v := range overrides {
		values[k] = v
	}
	var e error
	c.Parameters, e = validateParameters(p.Parameters, values, true)
	if e != nil {
		return Run{}, e
	}
	r := Run{ControlMode: c.ControlMode, ID: newID("run-"), ProcessID: p.ID, Version: p.Version, Kind: kind, RequestKey: key, Inputs: inputs, CreatedAt: timestamp(), Backend: "agent", State: "queued", AssignmentID: p.Assignment.ID, AssignmentRevision: p.Assignment.Revision, Binding: c, Overrides: params(overrides), Workflow: len(p.Steps) > 0}
	return r, nil
}

type runWriter interface {
	Exec(string, ...any) (sql.Result, error)
}

func insertProcessRun(db runWriter, r Run) error {
	_, e := db.Exec(`INSERT INTO process_runs(id,process_id,version,kind,request_key,inputs,created_at,backend,assignment_id,assignment_revision,assignment_json,overrides_json,workflow,trigger_event_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, r.ID, r.ProcessID, r.Version, r.Kind, r.RequestKey, r.Inputs, r.CreatedAt, r.Backend, r.AssignmentID, r.AssignmentRevision, jsonText(r.Binding), jsonText(r.Overrides), r.Workflow, r.TriggerEventID)
	if e != nil {
		return e
	}
	return freezeRunNotes(db, r.ID, r.AssignmentID, r.CreatedAt)
}

const runColumns = `id,process_id,version,kind,request_key,inputs,task_id,delivery_warning,created_at,backend,state,progress,current_step,result,error,execution_id,target_thread_id,delivered_at,delivery_attempts,next_attempt_at,scheduled_for,schedule_paused,lifecycle_sequence,execution_state,assignment_id,assignment_revision,assignment_json,overrides_json,workflow,trigger_event_id,delivery_suspended`

type scanner interface{ Scan(...any) error }

func scanRun(row scanner) (Run, error) {
	var r Run
	var binding, overrides string
	err := row.Scan(&r.ID, &r.ProcessID, &r.Version, &r.Kind, &r.RequestKey, &r.Inputs, &r.TaskID, &r.DeliveryWarning, &r.CreatedAt, &r.Backend, &r.State, &r.Progress, &r.CurrentStep, &r.Result, &r.Error, &r.ExecutionID, &r.TargetThreadID, &r.DeliveredAt, &r.DeliveryAttempts, &r.NextAttemptAt, &r.ScheduledFor, &r.SchedulePaused, &r.LifecycleSequence, &r.ExecutionState, &r.AssignmentID, &r.AssignmentRevision, &binding, &overrides, &r.Workflow, &r.TriggerEventID, &r.DeliverySuspended)
	if err == nil {
		err = json.Unmarshal([]byte(binding), &r.Binding)
	}
	if err == nil {
		err = json.Unmarshal([]byte(overrides), &r.Overrides)
	}
	r.ControlMode = controlMode(r)
	return r, err
}
func (a *App) getRun(project, process, id string) (Run, error) {
	r, err := scanRun(a.db.QueryRow(`SELECT `+runColumns+` FROM process_runs r WHERE process_id=? AND id=?
 AND EXISTS(SELECT 1 FROM processes p WHERE p.id=r.process_id AND p.project_id=?)`, process, id, project))
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return r, err
}
