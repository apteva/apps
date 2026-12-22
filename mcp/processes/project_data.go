package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// The portable form of a project's procedures. Agents are named by the
// project's keys and event sources by app name. Runs, ratings, notes and
// versions stay behind.
type portableProcedures struct {
	Procedures []portableProcedure `json:"procedures"`
	// Skipped names what the source project could not describe portably.
	Skipped []string `json:"skipped,omitempty"`
}
type portableProcedure struct {
	Definition  Definition           `json:"definition"`
	Reviewer    *portableExecutor    `json:"reviewer,omitempty"`
	Assignments []portableAssignment `json:"assignments,omitempty"`
}
type portableAssignment struct {
	Config   AssignmentConfig            `json:"config"`
	Owner    string                      `json:"owner"`
	Roles    map[string]portableExecutor `json:"roles,omitempty"`
	Triggers []portableTrigger           `json:"triggers,omitempty"`
}
type portableExecutor struct {
	Kind  string `json:"kind"`
	Agent string `json:"agent,omitempty"`
}
type portableTrigger struct {
	Name     string            `json:"name"`
	Source   string            `json:"source"`
	Topic    string            `json:"topic"`
	Filters  []EventFilter     `json:"filters,omitempty"`
	Mappings map[string]string `json:"mappings,omitempty"`
}

var _ sdk.ProjectDataApp = (*App)(nil)

func (a *App) ExportProjectData(_ *sdk.AppCtx, in sdk.ProjectDataExport) (any, error) {
	list, err := a.list(in.ProjectID)
	if err != nil {
		return nil, err
	}
	sources := map[int64]string{}
	if found, e := a.eventSources(in.ProjectID); e == nil {
		for _, s := range found {
			sources[s.InstallID] = s.App
		}
	}
	out := portableProcedures{Procedures: []portableProcedure{}}
	names := map[string]int{}
	// Oldest first, so a repeated name keeps its number.
	slices.SortStableFunc(list, func(x, y Process) int { return strings.Compare(x.CreatedAt+x.ID, y.CreatedAt+y.ID) })
	for _, p := range list {
		if p.Status == "archived" {
			continue
		}
		v, skipped, err := a.portable(p, in.Agents, sources)
		if err != nil {
			return nil, err
		}
		v.Definition.Name = uniqueName(names, v.Definition.Name)
		out.Procedures = append(out.Procedures, v)
		out.Skipped = append(out.Skipped, skipped...)
	}
	if len(out.Procedures) == 0 {
		return nil, nil
	}
	return out, nil
}

func uniqueName(seen map[string]int, name string) string {
	seen[name]++
	if n := seen[name]; n > 1 {
		return uniqueName(seen, fmt.Sprintf("%s (%d)", name, n))
	}
	return name
}

func (a *App) portable(p Process, keys map[int64]string, sources map[int64]string) (portableProcedure, []string, error) {
	var skipped []string
	executor := func(x Executor) (portableExecutor, bool) {
		if x.Kind != "agent" {
			return portableExecutor{Kind: x.Kind}, true
		}
		return portableExecutor{Kind: x.Kind, Agent: keys[x.AgentID]}, keys[x.AgentID] != ""
	}
	d, err := a.definition(p.ID, p.Version)
	if err != nil {
		return portableProcedure{}, nil, err
	}
	out := portableProcedure{Definition: d}
	if d.Quality != nil && d.Quality.Reviewer != nil {
		quality := *d.Quality
		if r, ok := executor(*quality.Reviewer); ok {
			out.Reviewer = &r
		} else {
			skipped = append(skipped, d.Name+": its reviewer is not one of this project's agents")
			quality.RequestRating = false
		}
		quality.Reviewer = nil
		out.Definition.Quality = &quality
	}
	names := map[string]int{}
next:
	for _, x := range p.Assignments {
		if x.Status == "archived" {
			continue
		}
		c := x.AssignmentConfig
		label := d.Name + " / " + c.Name
		v := portableAssignment{Owner: keys[c.OwnerAgentID], Roles: map[string]portableExecutor{}}
		if v.Owner == "" {
			skipped = append(skipped, label+": its owner is not one of this project's agents")
			continue
		}
		for role, e := range c.Roles {
			r, ok := executor(e)
			if !ok {
				skipped = append(skipped, label+": "+role+" is not one of this project's agents")
				continue next
			}
			v.Roles[role] = r
		}
		// Only the newest version travels, so every assignment uses it.
		if !c.FollowLatest && c.ProcedureVersion != p.Version {
			skipped = append(skipped, fmt.Sprintf("%s: was fixed to version %d and now uses the newest", label, c.ProcedureVersion))
		}
		c.OwnerAgentID, c.Roles, c.ProcedureVersion = 0, nil, 0
		c.Name = uniqueName(names, c.Name)
		v.Config = c
		triggers, err := a.triggers(p.ProjectID, p.ID, x.ID)
		if err != nil {
			return out, nil, err
		}
		triggerNames := map[string]int{}
		for _, t := range triggers {
			source := sources[t.Config.SourceInstallID]
			if source == "" {
				skipped = append(skipped, label+" / "+t.Config.Name+": its event source is unavailable")
				continue
			}
			v.Triggers = append(v.Triggers, portableTrigger{Name: uniqueName(triggerNames, t.Config.Name), Source: source, Topic: t.Config.Topic, Filters: t.Config.Filters, Mappings: t.Config.Mappings})
		}
		out.Assignments = append(out.Assignments, v)
	}
	return out, skipped, nil
}

type procedureImport struct {
	a       *App
	in      sdk.ProjectDataImport
	sources map[string]int64
	result  sdk.ProjectDataResult
}

// ImportProjectData matches by name. New procedures arrive as drafts, new
// assignments and triggers paused. A changed procedure gets a new version, so
// the previous one stays available.
func (a *App) ImportProjectData(_ *sdk.AppCtx, in sdk.ProjectDataImport) (sdk.ProjectDataResult, error) {
	var data portableProcedures
	if err := json.Unmarshal(in.Data, &data); err != nil {
		return sdk.ProjectDataResult{}, errors.New("the procedures in this package cannot be read")
	}
	m := &procedureImport{a: a, in: in, sources: map[string]int64{}, result: sdk.ProjectDataResult{Changes: []sdk.ProjectDataChange{}, Warnings: data.Skipped}}
	if found, err := a.eventSources(in.ProjectID); err == nil {
		for _, s := range found {
			if m.sources[s.App] == 0 {
				m.sources[s.App] = s.InstallID
			}
		}
	}
	current, err := a.list(in.ProjectID)
	if err != nil {
		return m.result, err
	}
	names := map[string]bool{}
	for _, v := range data.Procedures {
		name := strings.TrimSpace(v.Definition.Name)
		if names[name] {
			return m.result, fmt.Errorf("this package has two procedures named %q", name)
		}
		names[name] = true
		var match *Process
		for i, p := range current {
			if p.Status == "archived" || p.Name != name {
				continue
			}
			if match != nil {
				return m.result, fmt.Errorf("this project has two procedures named %q. Rename one first", name)
			}
			match = &current[i]
		}
		if err := m.procedure(v, match); err != nil {
			return m.result, fmt.Errorf("%s: %w", name, err)
		}
	}
	return m.result, nil
}

func (m *procedureImport) change(action, kind, name string) {
	m.result.Changes = append(m.result.Changes, sdk.ProjectDataChange{Action: action, Kind: kind, Name: name})
}

func (m *procedureImport) executor(x portableExecutor) (Executor, error) {
	if x.Kind != "agent" {
		return Executor{Kind: x.Kind}, nil
	}
	id, ok := m.in.Agents[x.Agent]
	if !ok || id == 0 && !m.in.Preview {
		return Executor{}, fmt.Errorf("unknown agent %q", x.Agent)
	}
	return Executor{Kind: "agent", AgentID: id}, nil
}

func (m *procedureImport) procedure(v portableProcedure, old *Process) error {
	d := v.Definition.procedureOnly()
	if v.Reviewer != nil {
		if d.Quality == nil {
			return errors.New("a reviewer needs quality settings")
		}
		r, err := m.executor(*v.Reviewer)
		if err != nil {
			return err
		}
		quality := *d.Quality
		quality.Reviewer = &r
		d.Quality = &quality
	}
	check := d
	if check.Quality != nil && check.Quality.Reviewer != nil && check.Quality.Reviewer.Kind == "agent" && check.Quality.Reviewer.AgentID == 0 {
		// In a preview this agent does not exist yet.
		quality := *check.Quality
		quality.Reviewer = &Executor{Kind: "agent", AgentID: 1}
		check.Quality = &quality
	}
	if err := check.validate(); err != nil {
		return err
	}
	action, project := "create", m.in.ProjectID
	if old != nil {
		action = "update"
		now, err := m.a.definition(old.ID, old.Version)
		if err != nil {
			return err
		}
		if jsonText(now.procedureOnly()) == jsonText(d) {
			action = "unchanged"
		}
	}
	m.change(action, "procedure", d.Name)
	if !m.in.Preview && action != "unchanged" {
		id, version := "", 0
		if old != nil {
			id, version = old.ID, old.Version
		}
		saved, err := m.a.save(project, id, "package", version, d)
		if err != nil {
			return err
		}
		old = saved
	}
	names := map[string]bool{}
	for _, x := range v.Assignments {
		if names[x.Config.Name] {
			return fmt.Errorf("two assignments are named %q", x.Config.Name)
		}
		names[x.Config.Name] = true
		if err := m.assignment(d, x, old); err != nil {
			return fmt.Errorf("%s: %w", x.Config.Name, err)
		}
	}
	return nil
}

func (m *procedureImport) assignment(d Definition, v portableAssignment, p *Process) error {
	c := v.Config
	owner, err := m.executor(portableExecutor{Kind: "agent", Agent: v.Owner})
	if err != nil {
		return err
	}
	c.OwnerAgentID, c.Roles = owner.AgentID, nil
	for role, x := range v.Roles {
		e, err := m.executor(x)
		if err != nil {
			return err
		}
		if c.Roles == nil {
			c.Roles = map[string]Executor{}
		}
		c.Roles[role] = e
	}
	if _, err = validateParameters(d.Parameters, c.Parameters, false); err != nil {
		return err
	}
	var old *Assignment
	if p != nil {
		c.ProcedureVersion = p.Version
		for i, x := range p.Assignments {
			if x.Status != "archived" && x.Name == c.Name {
				old = &p.Assignments[i]
				break
			}
		}
	}
	action, id, revision := "create", "", 0
	if old != nil {
		action, id, revision = "update", old.ID, old.Revision
		if sameAssignment(old.AssignmentConfig, c) {
			action = "unchanged"
		}
	}
	name := d.Name + " / " + c.Name
	m.change(action, "assignment", name)
	if !m.in.Preview && action != "unchanged" {
		if old, err = m.a.saveAssignment(m.in.ProjectID, p.ID, id, revision, c); err != nil {
			return err
		}
	}
	for _, t := range v.Triggers {
		if err := m.trigger(d, t, p, old, name+" / "+t.Name); err != nil {
			return fmt.Errorf("%s: %w", t.Name, err)
		}
	}
	return nil
}

func sameAssignment(x, y AssignmentConfig) bool {
	if x.FollowLatest && y.FollowLatest {
		x.ProcedureVersion = y.ProcedureVersion
	}
	for _, c := range []*AssignmentConfig{&x, &y} {
		c.Parameters = params(c.Parameters)
		c.ExecutionMode = ""
		if len(c.Roles) == 0 {
			c.Roles = nil
		}
	}
	return jsonText(x) == jsonText(y)
}

func (m *procedureImport) trigger(d Definition, v portableTrigger, p *Process, x *Assignment, name string) error {
	source := m.sources[v.Source]
	if source == 0 {
		m.result.Warnings = append(m.result.Warnings, fmt.Sprintf("%s: skipped because %s is not available here", name, v.Source))
		return nil
	}
	c := TriggerConfig{Name: v.Name, SourceInstallID: source, Topic: v.Topic, Filters: v.Filters, Mappings: v.Mappings}
	if err := validateTrigger(c, d); err != nil {
		return err
	}
	action, id, revision := "create", "", 0
	if p != nil && x != nil {
		existing, err := m.a.triggers(m.in.ProjectID, p.ID, x.ID)
		if err != nil {
			return err
		}
		for _, t := range existing {
			if t.Config.Name != v.Name {
				continue
			}
			action, id, revision = "update", t.ID, t.Revision
			if sameTrigger(t.Config, c) {
				action = "unchanged"
			} else if t.Status != "paused" {
				m.result.Warnings = append(m.result.Warnings, name+": kept as it is because it is active. Pause it and import again to update it")
				action = "unchanged"
			}
			break
		}
	}
	m.change(action, "trigger", name)
	if m.in.Preview || action == "unchanged" {
		return nil
	}
	_, err := m.a.saveTrigger(m.in.ProjectID, p.ID, x.ID, id, revision, c)
	return err
}

func sameTrigger(x, y TriggerConfig) bool {
	for _, c := range []*TriggerConfig{&x, &y} {
		if len(c.Filters) == 0 {
			c.Filters = nil
		}
		if len(c.Mappings) == 0 {
			c.Mappings = nil
		}
	}
	return jsonText(x) == jsonText(y)
}
