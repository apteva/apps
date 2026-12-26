package main

// Goals across projects. They live in the '__global__' project next to the
// metrics shared by the All projects Home, and are reached with scope=global.
// Which projects a goal covers is saved with it, so it is measured the same
// way for everyone and with nobody signed in; only viewers who can see every
// covered project get to see the goal.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const maxGoalProjects = 200

var errGoalProjects = errors.New("only goals across projects take project_ids")

// platformSync remembers when the project list was last read, per database.
var platformSync struct {
	sync.Mutex
	db *sql.DB
	at time.Time
}

// syncPlatformProjects copies the platform's project list into the database,
// at most once a minute.
func syncPlatformProjects(app *sdk.AppCtx) error {
	platformSync.Lock()
	defer platformSync.Unlock()
	db := app.AppDB()
	if platformSync.db == db && time.Since(platformSync.at) < 50*time.Second {
		return nil
	}
	api := app.PlatformAPI()
	if api == nil {
		return errors.New("platform unavailable")
	}
	listed, err := api.ListProjects()
	if err != nil {
		return err
	}
	projects := uniqueProjects(listed)
	if len(projects) == 0 {
		return nil // an empty answer never means that every project is gone
	}
	known, err := platformProjects(db)
	if err != nil {
		return err
	}
	same := len(known) == len(projects)
	for _, p := range projects {
		name, ok := known[p.ID]
		same = same && ok && name == p.Name
	}
	if !same {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`DELETE FROM platform_projects`); err != nil {
			return err
		}
		for _, p := range projects {
			if _, err := tx.Exec(`INSERT INTO platform_projects(project_id,name) VALUES(?,?)`, p.ID, p.Name); err != nil {
				return err
			}
		}
		// The set of projects is an input of every goal that covers them all.
		if err := queueFinancial(tx, globalMetricProject); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	platformSync.db, platformSync.at = db, time.Now()
	return nil
}

func platformProjects(db sqlRunner) (map[string]string, error) {
	rows, err := db.Query(`SELECT project_id,name FROM platform_projects`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// goalProjects lists the projects a goal reads: chosen, or all of them.
func goalProjects(db sqlRunner, chosen []string) ([]string, error) {
	if len(chosen) > 0 {
		return chosen, nil
	}
	known, err := platformProjects(db)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(known))
	for id := range known {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return []string{noVisibleProject}, nil
	}
	return ids, nil
}

// targetFilter is what a target reads, for its current period.
func targetFilter(db sqlRunner, project string, t ObjectiveTarget) (Filter, error) {
	f := Filter{ProjectID: project, App: t.Query.App, Topic: t.Query.Topic, Source: t.Query.Source,
		Since: t.PeriodStart, Until: t.PeriodEnd, PeriodEnd: t.PeriodEnd, Where: t.Query.Where}
	if project != globalMetricProject {
		return f, nil
	}
	ids, err := goalProjects(db, t.Projects)
	f.ProjectID, f.ProjectIDs = "", ids
	return f, err
}

// normalizeGoalProjects checks and tidies the projects of a written goal. A
// nil list stays nil: on an update it means unchanged.
func normalizeGoalProjects(project string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return ids, nil
	}
	if project != globalMetricProject {
		return nil, errGoalProjects
	}
	seen := map[string]bool{}
	out := []string{}
	for _, id := range ids {
		if id = strings.TrimSpace(id); id == "" || id == globalMetricProject {
			return nil, errors.New("project_ids must name projects")
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) > maxGoalProjects {
		return nil, errors.New("too many project_ids")
	}
	sort.Strings(out)
	return out, nil
}

// readScope is the project a request works in, or all of the viewer's.
type readScope struct {
	Project string // globalMetricProject for all projects
	Viewer  []globalProject
}

func (s readScope) global() bool { return s.Project == globalMetricProject }

// requestScope resolves scope=global or the request's project, or writes an
// error response.
func requestScope(w http.ResponseWriter, r *http.Request) (readScope, bool) {
	switch r.URL.Query().Get("scope") {
	case "":
		project, ok := requireRequestProject(w, r)
		return readScope{Project: project}, ok
	case "global":
		projects, ok := globalViewerProjects(w, r)
		return readScope{Project: globalMetricProject, Viewer: projects}, ok
	}
	http.Error(w, "scope must be global when provided", http.StatusBadRequest)
	return readScope{}, false
}

// sees reports whether the viewer can see everything a goal covers. Projects
// the platform no longer has cannot be hidden from anyone.
func (s readScope) sees(db sqlRunner, chosen []string) (bool, error) {
	if !s.global() {
		return true, nil
	}
	known, err := platformProjects(db)
	if err != nil {
		return false, err
	}
	visible := map[string]bool{}
	for _, p := range s.Viewer {
		visible[p.ID] = true
	}
	if len(chosen) == 0 {
		for id := range known {
			if !visible[id] {
				return false, nil
			}
		}
		return len(known) > 0, nil
	}
	for _, id := range chosen {
		if _, exists := known[id]; exists && !visible[id] {
			return false, nil
		}
	}
	return true, nil
}

// mayWrite checks the projects a goal is about to cover.
func (s readScope) mayWrite(db sqlRunner, chosen []string) error {
	if !s.global() {
		return nil
	}
	if len(chosen) == 0 {
		if ok, err := s.sees(db, nil); err != nil {
			return err
		} else if !ok {
			return errors.New("you cannot see every project, so choose the projects this goal covers")
		}
		return nil
	}
	visible := map[string]bool{}
	for _, p := range s.Viewer {
		visible[p.ID] = true
	}
	for _, id := range chosen {
		if !visible[id] {
			return errors.New("a chosen project is not visible to you")
		}
	}
	return nil
}

// objectiveScope is requestScope for goals, with the project list up to date.
func objectiveScope(w http.ResponseWriter, r *http.Request) (readScope, bool) {
	scope, ok := requestScope(w, r)
	if ok && scope.global() {
		if err := syncPlatformProjects(globalCtx); err != nil {
			http.Error(w, "unable to list projects", http.StatusServiceUnavailable)
			return scope, false
		}
	}
	return scope, ok
}

func (s readScope) objective(db sqlRunner, id int64) (*Objective, error) {
	o, err := getObjective(db, s.Project, id)
	if err != nil {
		return nil, err
	}
	if ok, err := s.sees(db, o.ProjectIDs); err != nil {
		return nil, err
	} else if !ok {
		return nil, sql.ErrNoRows
	}
	return o, nil
}

// GET /projects — the projects the viewer can combine. Empty where All
// projects does not apply, so the panel can leave the choice out.
func (a *App) handleProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if globalCtx != nil && strings.TrimSpace(globalCtx.CurrentProject()) != "" {
		writeJSON(w, map[string]any{"projects": []globalProject{}})
		return
	}
	projects, ok := globalViewerProjects(w, r)
	if !ok {
		return
	}
	writeJSON(w, map[string]any{"projects": projects})
}

// globalTurn lets the first project of a worker's round also do the work that
// spans projects, instead of repeating it for every project.
type globalTurn struct {
	sync.Mutex
	db *sql.DB
	at time.Time
}

var refreshTurn, periodsTurn globalTurn

func (g *globalTurn) take(db *sql.DB) bool {
	g.Lock()
	defer g.Unlock()
	if g.db == db && time.Since(g.at) < 50*time.Second {
		return false
	}
	g.db, g.at = db, time.Now()
	return true
}

func hasGlobalGoals(db sqlRunner) (bool, error) {
	var found bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM objectives WHERE project_id=? AND status='active')`, globalMetricProject).Scan(&found)
	return found, err
}

// takeInGlobalInputs marks the goals across projects for a refresh when any
// project's data changed since the last round.
func takeInGlobalInputs(db sqlRunner) error {
	_, err := db.Exec(`UPDATE financial_projects SET revision=revision+1,inputs_seen=(SELECT SUM(revision) FROM financial_projects WHERE project_id!=?)
		WHERE project_id=? AND inputs_seen!=(SELECT COALESCE(SUM(revision),0) FROM financial_projects WHERE project_id!=?)`,
		globalMetricProject, globalMetricProject, globalMetricProject)
	return err
}

func (a *App) refreshGlobalGoals(ctx context.Context, app *sdk.AppCtx) error {
	if app.AppDB() == nil || !refreshTurn.take(app.AppDB()) {
		return nil
	}
	db := contextualDB{db: app.AppDB(), ctx: ctx}
	if found, err := hasGlobalGoals(db); err != nil || !found {
		return err
	}
	if err := syncPlatformProjects(app); err != nil {
		return err
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO financial_projects(project_id) VALUES(?)`, globalMetricProject); err != nil {
		return err
	}
	if err := takeInGlobalInputs(db); err != nil {
		return err
	}
	return a.refreshProjectGoals(ctx, app, globalMetricProject)
}

// goalRetentionDays is the shortest event retention among the projects a goal
// reads; 0 keeps events for good.
func goalRetentionDays(db sqlRunner, project string, t ObjectiveTarget) (int, error) {
	ids := []string{project}
	if project == globalMetricProject {
		var err error
		if ids, err = goalProjects(db, t.Projects); err != nil {
			return 0, err
		}
	}
	shortest := 0
	for _, id := range ids {
		policy, err := getRetention(db, id)
		if err != nil {
			return 0, err
		}
		if policy.EventDays > 0 && (shortest == 0 || policy.EventDays < shortest) {
			shortest = policy.EventDays
		}
	}
	return shortest, nil
}

func encodeProjects(ids []string) string {
	if len(ids) == 0 {
		return "[]"
	}
	raw, _ := json.Marshal(ids)
	return string(raw)
}
