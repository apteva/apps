package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type Parameter struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Required bool     `json:"required"`
	Default  any      `json:"default,omitempty"`
	Options  []string `json:"options,omitempty"`
}
type AssignmentConfig struct {
	ControlMode       string              `json:"control_mode,omitempty"`
	ParallelExecution string              `json:"parallel_execution,omitempty"` // sequential (default), auto
	MaxParallelSteps  int                 `json:"max_parallel_steps,omitempty"` // default 4, maximum 8
	WorkerContinuity  string              `json:"worker_continuity,omitempty"`  // auto, per_executor, isolated
	Provider          string              `json:"provider,omitempty"`           // empty: workers follow their agent
	StepProviders     map[string]string   `json:"step_providers,omitempty"`     // step key to provider, overrides Provider
	Roles             map[string]Executor `json:"roles,omitempty"`
	FollowLatest      bool                `json:"follow_latest"`
	Name              string              `json:"name"`
	OwnerAgentID      int64               `json:"owner_agent_id"`
	ExecutionMode     string              `json:"-"`
	Schedule          *Schedule           `json:"schedule,omitempty"`
	ProcedureVersion  int                 `json:"procedure_version"`
	Parameters        map[string]any      `json:"parameters"`
	// Instructions are the operator's standing rules for this assignment
	// (brand, account or calendar rules). Workers follow them on top of the
	// procedure; parameters stay data. Frozen per run with the rest.
	Instructions string `json:"instructions,omitempty"`
}
type Assignment struct {
	ID               string `json:"id"`
	ProcessID        string `json:"process_id"`
	Revision         int    `json:"revision"`
	Status           string `json:"status"`
	SyncPending      bool   `json:"sync_pending"`
	SyncError        string `json:"sync_error"`
	NextRunAt        string `json:"next_run_at"`
	ScheduledVersion int    `json:"scheduled_version"`
	LastScheduleNote string `json:"last_schedule_note"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
	AssignmentConfig
}

func jsonText(v any) string { b, _ := json.Marshal(v); return string(b) }
func params(v map[string]any) map[string]any {
	if v == nil {
		return map[string]any{}
	}
	return v
}
func validateParameters(schema []Parameter, values map[string]any, require bool) (map[string]any, error) {
	result := map[string]any{}
	known := map[string]bool{}
	for _, f := range schema {
		known[f.Key] = true
		v, ok := values[f.Key]
		if !ok || v == nil {
			v = f.Default
		}
		if v == nil || (f.Type == "string" && v == "") {
			if f.Required && require {
				return nil, fmt.Errorf("parameter %s is required", f.Key)
			}
			continue
		}
		valid := false
		switch f.Type {
		case "string":
			_, valid = v.(string)
		case "number":
			_, valid = v.(float64)
		case "boolean":
			_, valid = v.(bool)
		}
		if !valid {
			return nil, fmt.Errorf("parameter %s must be %s", f.Key, f.Type)
		}
		if len(f.Options) > 0 {
			found := false
			for _, option := range f.Options {
				if option == v {
					found = true
				}
			}
			if !found {
				return nil, fmt.Errorf("parameter %s must use an allowed option", f.Key)
			}
		}
		result[f.Key] = v
	}
	for k := range values {
		if !known[k] {
			return nil, fmt.Errorf("unknown parameter %s", k)
		}
	}
	if len(jsonText(result)) > 32000 {
		return nil, errors.New("parameters exceed 32 KB")
	}
	return result, nil
}
func validateSchema(fields []Parameter) error {
	if len(fields) > 50 {
		return errors.New("at most 50 parameters")
	}
	seen := map[string]bool{}
	for _, f := range fields {
		if !regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,63}$`).MatchString(f.Key) || seen[f.Key] {
			return errors.New("parameter keys must be unique identifiers, starting with a letter")
		}
		seen[f.Key] = true
		if f.Type != "string" && f.Type != "number" && f.Type != "boolean" {
			return errors.New("parameter type must be string, number, or boolean")
		}
		if len(f.Options) > 0 && f.Type != "string" {
			return errors.New("options only apply to string parameters")
		}
		if _, e := validateParameters([]Parameter{f}, nil, false); e != nil {
			return e
		}
	}
	return nil
}

const assignmentColumns = `id,process_id,revision,body_json,status,sync_pending,sync_error,next_run_at,scheduled_version,last_schedule_note,created_at,updated_at`

func scanAssignment(row scanner) (Assignment, error) {
	var x Assignment
	var body string
	e := row.Scan(&x.ID, &x.ProcessID, &x.Revision, &body, &x.Status, &x.SyncPending, &x.SyncError, &x.NextRunAt, &x.ScheduledVersion, &x.LastScheduleNote, &x.CreatedAt, &x.UpdatedAt)
	if e == nil {
		e = json.Unmarshal([]byte(body), &x.AssignmentConfig)
	}
	// Legacy assignments may contain an old execution_mode value. It is no
	// longer part of the public model; all assignments execute natively.
	x.ExecutionMode = "agent"
	x.Parameters = params(x.Parameters)
	return x, e
}
func (a *App) assignments(id string) ([]Assignment, error) {
	rows, e := a.db.Query(`SELECT `+assignmentColumns+` FROM process_assignments WHERE process_id=? ORDER BY created_at,id`, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Assignment{}
	for rows.Next() {
		x, e := scanAssignment(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (a *App) assignment(project, process, id string) (Assignment, error) {
	if _, e := a.get(project, process); e != nil {
		return Assignment{}, e
	}
	x, e := scanAssignment(a.db.QueryRow(`SELECT `+assignmentColumns+` FROM process_assignments WHERE process_id=? AND id=?`, process, id))
	if errors.Is(e, sql.ErrNoRows) {
		e = errNotFound
	}
	return x, e
}
func (a *App) assigned(p *Process, x Assignment) (*Process, error) {
	d, e := a.definition(p.ID, x.ProcedureVersion)
	if e != nil {
		return nil, e
	}
	v := *p
	v.Definition = d
	v.Version = x.ProcedureVersion
	v.Assignment = &x
	v.OwnerAgentID = x.OwnerAgentID
	v.ExecutionMode = "agent"
	v.Schedule = x.Schedule
	v.NextRunAt = x.NextRunAt
	v.ScheduledVersion = x.ScheduledVersion
	v.LastScheduleNote = x.LastScheduleNote
	v.SyncPending = x.SyncPending
	v.SyncError = x.SyncError
	if p.Status == "active" {
		v.Status = x.Status
	}
	return &v, nil
}
func (a *App) runDefinition(r Run) (Definition, error) {
	d, e := a.definition(r.ProcessID, r.Version)
	if e == nil {
		d.OwnerAgentID = r.Binding.OwnerAgentID
		d.ExecutionMode = "agent"
		d.Schedule = r.Binding.Schedule
	}
	return d, e
}
func (a *App) saveAssignment(project, process, id string, expected int, c AssignmentConfig) (*Assignment, error) {
	p, e := a.get(project, process)
	if e != nil {
		return nil, e
	}
	if p.Status == "archived" {
		return nil, errors.New("process is archived")
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" || len(c.Name) > 160 {
		return nil, errors.New("assignment name is required (max 160)")
	}
	if c.FollowLatest || c.ProcedureVersion == 0 {
		c.ProcedureVersion = p.Version
	}
	d, e := a.definition(process, c.ProcedureVersion)
	if e != nil {
		return nil, errNotFound
	}
	if c.ExecutionMode == "" {
		c.ExecutionMode = "agent"
	}
	if e = validateExecution(c); e != nil {
		return nil, e
	}
	if c.ParallelExecution == "auto" && c.MaxParallelSteps == 0 {
		// Store the effective limit so later default changes cannot alter a run.
		c.MaxParallelSteps = defaultParallelSteps
	}
	if c.ControlMode == "step_by_step" && len(d.Steps) == 0 {
		return nil, errors.New("step_by_step requires structured steps")
	}
	if c.ParallelExecution == "auto" && len(d.Steps) == 0 {
		return nil, errors.New("parallel_execution requires structured steps")
	}
	if e = d.validate(); e != nil {
		return nil, e
	}
	agent, e := a.ctx.GetAgent(c.OwnerAgentID)
	if e != nil {
		return nil, fmt.Errorf("responsible agent %d is unavailable; choose an accessible agent in this project: %w", c.OwnerAgentID, e)
	}
	if agent.ProjectID != project {
		return nil, errors.New("owner is outside this project")
	}
	if e = a.validateRoles(project, d, c); e != nil {
		return nil, e
	}
	if e = validateWorkerProviders(d, c); e != nil {
		return nil, e
	}
	c.Parameters, e = validateParameters(d.Parameters, c.Parameters, false)
	if e != nil {
		return nil, e
	}
	now := timestamp()
	if id == "" {
		id = newID("assignment-")
		_, e = a.db.Exec(`INSERT INTO process_assignments(id,process_id,body_json,created_at,updated_at) VALUES(?,?,?,?,?)`, id, process, jsonText(c), now, now)
	} else {
		x, e2 := a.assignment(project, process, id)
		if e2 != nil {
			return nil, e2
		}
		if x.Revision != expected {
			return nil, errConflict
		}
		if x.Status == "archived" {
			return nil, errors.New("archived assignments cannot be edited")
		}
		if x.SyncPending || p.SyncPending {
			return nil, errors.New("wait for the assignment to finish synchronizing before editing")
		}
		if x.Status == "active" && p.Status == "active" {
			return a.saveLiveAssignment(p, x, c, now)
		}
		_, e = a.db.Exec(`UPDATE process_assignments SET revision=revision+1,body_json=?,next_run_at='',scheduled_version=0,last_schedule_note='',updated_at=? WHERE id=? AND revision=?`, jsonText(c), now, id, expected)
	}
	if e != nil {
		return nil, e
	}
	x, e := a.assignment(project, process, id)
	return &x, e
}
// saveLiveAssignment edits an active assignment in place: no pause. The change
// must pass the same checks as activation. It applies from the next run; runs
// already started keep the settings they started with. The next run time is
// kept unless the schedule itself changed.
func (a *App) saveLiveAssignment(p *Process, x Assignment, c AssignmentConfig, now string) (*Assignment, error) {
	y := x
	y.AssignmentConfig = c
	if e := a.checkAssignment(p.ProjectID, y); e != nil {
		return nil, fmt.Errorf("active assignment could not run with this change: %w; fix the change or pause the assignment first", e)
	}
	var result sql.Result
	var e error
	if jsonText(x.Schedule) == jsonText(c.Schedule) {
		result, e = a.db.Exec(`UPDATE process_assignments SET revision=revision+1,body_json=?,scheduled_version=CASE WHEN next_run_at<>'' THEN ? ELSE scheduled_version END,updated_at=? WHERE id=? AND revision=? AND status='active' AND sync_pending=0`, jsonText(c), c.ProcedureVersion, now, x.ID, x.Revision)
	} else {
		result, e = a.db.Exec(`UPDATE process_assignments SET revision=revision+1,body_json=?,next_run_at='',scheduled_version=0,last_schedule_note='',updated_at=? WHERE id=? AND revision=? AND status='active' AND sync_pending=0`, jsonText(c), now, x.ID, x.Revision)
	}
	if e != nil {
		return nil, e
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return nil, errConflict
	}
	saved, e := a.assignment(p.ProjectID, p.ID, x.ID)
	if e != nil {
		return nil, e
	}
	v, e := a.assigned(p, saved)
	if e != nil {
		return nil, e
	}
	_ = a.synchronize(v)
	saved, e = a.assignment(p.ProjectID, p.ID, x.ID)
	return &saved, e
}
func (a *App) assignmentStatus(project, process, id, status string) (*Assignment, error) {
	p, e := a.get(project, process)
	if e != nil {
		return nil, e
	}
	x, e := a.assignment(project, process, id)
	if e != nil {
		return nil, e
	}
	if (x.Status == "archived" || p.Status == "archived") && status != "archived" {
		return nil, errors.New("archived assignments cannot reactivate")
	}
	if status == "active" {
		if p.Status != "active" {
			return nil, errors.New("activate the process first")
		}
		if e = a.checkAssignment(project, x); e != nil {
			return nil, e
		}
	}
	_, e = a.db.Exec(`UPDATE process_assignments SET status=?,sync_pending=1,sync_error='',updated_at=? WHERE id=?`, status, timestamp(), id)
	if e != nil {
		return nil, e
	}
	x.Status = status
	v, e := a.assigned(p, x)
	if e != nil {
		return nil, e
	}
	_ = a.synchronize(v)
	x, e = a.assignment(project, process, id)
	return &x, e
}
func (a *App) checkAssignment(project string, x Assignment) error {
	if e := validateExecution(x.AssignmentConfig); e != nil {
		return e
	}
	d, e := a.definition(x.ProcessID, x.ProcedureVersion)
	if e != nil {
		return e
	}
	if e = a.validateRoles(project, d, x.AssignmentConfig); e != nil {
		return e
	}
	if e = a.assignmentParametersReady(d, x); e != nil {
		return e
	}
	agent, e := a.ctx.GetAgent(x.OwnerAgentID)
	if e != nil {
		return e
	}
	if agent.ProjectID != project || strings.TrimSpace(agent.DefaultThreadID) == "" {
		return errors.New("owner needs a default thread in this project")
	}
	return nil
}
func (a *App) synchronizeProcess(p *Process) error {
	xs, e := a.assignments(p.ID)
	if e != nil {
		return e
	}
	var failures []error
	for _, x := range xs {
		v, e := a.assigned(p, x)
		if e == nil {
			e = a.synchronize(v)
		}
		if e != nil {
			failures = append(failures, e)
		}
	}
	e = errors.Join(failures...)
	message := ""
	if e != nil {
		message = e.Error()
	}
	_, saveErr := a.db.Exec(`UPDATE processes SET sync_pending=?,sync_error=? WHERE id=? AND (sync_pending<>? OR sync_error<>?)`, e != nil, message, p.ID, e != nil, message)
	return errors.Join(e, saveErr)
}

// mergeAssignmentChanges applies an update's changed fields onto the saved
// assignment, so callers send only what changes. Top-level fields replace the
// saved ones whole (roles, schedule ...) except parameters, which merge key by
// key; null clears a field or a parameter.
// A full assignment, as the dashboard sends, merges to itself.
func (a *App) mergeAssignmentChanges(project, process, id string, changes []byte) ([]byte, error) {
	current, err := a.assignment(project, process, id)
	if err != nil {
		return nil, err
	}
	base, err := json.Marshal(current.AssignmentConfig)
	if err != nil {
		return nil, err
	}
	merged := map[string]any{}
	if err = json.Unmarshal(base, &merged); err != nil {
		return nil, err
	}
	var patch map[string]any
	if err = json.Unmarshal(changes, &patch); err != nil || patch == nil {
		return nil, errors.New("assignment must be an object of fields to change")
	}
	for k, v := range patch {
		if v == nil {
			delete(merged, k)
			continue
		}
		if k == "parameters" {
			if sent, ok := v.(map[string]any); ok {
				saved, _ := merged[k].(map[string]any)
				merged[k] = mergeParameters(saved, sent)
				continue
			}
		}
		merged[k] = v
	}
	return json.Marshal(merged)
}

// Parameters merge key by key: a sent key sets that value, null removes the
// key, unsent keys stay. Changing one parameter never drops the others.
func mergeParameters(saved, sent map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range saved {
		out[k] = v
	}
	for k, v := range sent {
		if v == nil {
			delete(out, k)
			continue
		}
		out[k] = v
	}
	return out
}
