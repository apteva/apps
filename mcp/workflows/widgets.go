package main

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type widgetProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type widgetScope struct {
	ids      []string
	names    map[string]string
	list     []widgetProject
	selected string
	global   bool
}

func requestUserID(r *http.Request) int64 {
	raw := strings.TrimSpace(r.Header.Get("X-User-ID"))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get("X-Apteva-User-ID"))
	}
	id, _ := strconv.ParseInt(raw, 10, 64)
	return id
}

// resolveWidgetScope writes the error itself and returns ok=false on failure.
// All projects comes only from the platform list for the installation,
// never from the browser; a project-pinned install sees only its project.
func (a *App) resolveWidgetScope(w http.ResponseWriter, r *http.Request) (*widgetScope, bool) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return nil, false
	}
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope != "" && scope != "global" {
		httpErr(w, http.StatusBadRequest, "scope must be global when provided")
		return nil, false
	}
	if scope == "" {
		pid, err := resolveProjectFromRequest(r)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return nil, false
		}
		return &widgetScope{ids: []string{pid}, names: map[string]string{}, list: []widgetProject{}}, true
	}
	if strings.TrimSpace(r.Header.Get("X-Apteva-Issuer-App")) != "" || strings.TrimSpace(r.Header.Get("X-Apteva-Issuer-Install-ID")) != "" {
		httpErr(w, http.StatusForbidden, "All projects views are unavailable to delegated application users")
		return nil, false
	}
	if requestUserID(r) <= 0 {
		httpErr(w, http.StatusUnauthorized, "authenticated user required")
		return nil, false
	}
	ctx := globalCtx.WithUserSession(r)
	if ctx == nil || ctx.PlatformAPI() == nil {
		httpErr(w, http.StatusServiceUnavailable, "platform unavailable")
		return nil, false
	}
	projects, err := ctx.PlatformAPI().ListProjects()
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "unable to list projects")
		return nil, false
	}
	pinned := strings.TrimSpace(globalCtx.CurrentProject())
	// The proxy authorizes a request with project_id for that project only.
	// Never disclose sibling projects or names through a project-scoped request.
	if routed := strings.TrimSpace(r.Header.Get("X-Apteva-Project-ID")); routed != "" {
		if pinned != "" && pinned != routed {
			httpErr(w, 403, "Project mismatch")
			return nil, false
		}
		pinned = routed
	}
	out := &widgetScope{names: map[string]string{}, ids: []string{}, list: []widgetProject{}, global: true}
	for _, p := range projects {
		id := strings.TrimSpace(p.ID)
		if id == "" || (pinned != "" && id != pinned) {
			continue
		}
		if _, seen := out.names[id]; seen {
			continue
		}
		out.names[id] = p.Name
		out.ids = append(out.ids, id)
		out.list = append(out.list, widgetProject{ID: id, Name: p.Name})
	}
	out.selected = strings.TrimSpace(r.URL.Query().Get("project_id"))
	if out.selected == "" {
		out.selected = strings.TrimSpace(r.URL.Query().Get("selected"))
	}
	if out.selected != "" {
		if _, ok := out.names[out.selected]; !ok {
			httpErr(w, http.StatusForbidden, "project is not visible to this user")
			return nil, false
		}
		out.ids = []string{out.selected}
	}
	return out, true
}

func (s *widgetScope) envelope(body map[string]any) map[string]any {
	if s.global {
		body["projects"] = s.list
		body["selected_project_id"] = s.selected
	}
	return body
}

func inClause(ids []string) (string, []any) {
	marks := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		marks[i], args[i] = "?", id
	}
	return "(" + strings.Join(marks, ",") + ")", args
}

func (a *App) handleWidget(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	scope, ok := a.resolveWidgetScope(w, r)
	if !ok {
		return
	}
	var body map[string]any
	var err error
	switch r.URL.Path {
	case "/widgets/overview":
		body, err = widgetOverview(globalCtx.AppDB(), scope, time.Now().UTC())
	case "/widgets/runs":
		var id int64
		if raw := r.URL.Query().Get("run_id"); raw != "" {
			id, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || id < 1 {
				httpErr(w, 400, "Invalid run ID")
				return
			}
		}
		body, err = widgetRuns(globalCtx.AppDB(), scope, id)
	case "/widgets/upcoming":
		body = widgetUpcoming(r.Context(), globalCtx.WithUserSession(r), scope)
	default:
		http.NotFound(w, r)
		return
	}
	if err == sql.ErrNoRows {
		httpErr(w, 404, "Run not found")
		return
	}
	if err != nil {
		httpErr(w, 500, "Could not load workflow activity")
		return
	}
	httpJSON(w, scope.envelope(body))
}

// Each bar covers one full hour ending relative to the request time. Count
// only completed and failed runs in the success rate, excluding cancellations.
func widgetOverview(db *sql.DB, s *widgetScope, now time.Time) (map[string]any, error) {
	ids, args := inClause(s.ids)
	var active int
	if err := db.QueryRow("SELECT count(*) FROM workflows WHERE status='active' AND project_id IN "+ids, args...).Scan(&active); err != nil {
		return nil, err
	}
	end := now.UTC().Truncate(time.Second).Add(time.Second)
	start := end.Add(-24 * time.Hour)
	rows, err := db.Query(`SELECT (unixepoch(started_at)-?)/3600,status,count(*) FROM workflow_runs
 WHERE project_id IN `+ids+` AND started_at>=? AND started_at<? GROUP BY 1,2`,
		append(append([]any{start.Unix()}, args...), start.Format("2006-01-02T15:04:05"), end.Format("2006-01-02T15:04:05"))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hours := make([]map[string]int, 24)
	for i := range hours {
		hours[i] = map[string]int{}
	}
	for rows.Next() {
		var bucket, count int
		var status string
		if err := rows.Scan(&bucket, &status, &count); err != nil {
			return nil, err
		}
		if bucket < 0 || bucket >= 24 {
			continue
		}
		if status == "pending" || status == "cancelling" {
			status = "running"
		}
		hours[bucket][status] += count
	}
	return map[string]any{"active": active, "hours": hours, "start": start}, rows.Err()
}

type widgetRun struct {
	ID        int64        `json:"id"`
	Project   string       `json:"project_id"`
	Workflow  int64        `json:"workflow_id"`
	Name      string       `json:"name"`
	Version   int          `json:"version"`
	Stage     string       `json:"stage,omitempty"`
	Status    string       `json:"status"`
	Started   string       `json:"started_at"`
	Duration  int64        `json:"duration_ms"`
	Error     string       `json:"error,omitempty"`
	Current   string       `json:"current,omitempty"`
	Truncated bool         `json:"truncated,omitempty"`
	Steps     []widgetStep `json:"steps,omitempty"`
}
type widgetStep struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	App      string `json:"app,omitempty"`
	Status   string `json:"status"`
	Attempt  int    `json:"attempt,omitempty"`
	Duration int64  `json:"duration_ms,omitempty"`
	Error    string `json:"error,omitempty"`
}

// Only the featured run or the requested detail gets a trace. Use separate
// limits so a burst of completions cannot displace an in-flight workflow.
func widgetRuns(db *sql.DB, s *widgetScope, id int64) (map[string]any, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ids, args := inClause(s.ids)
	query := func(where string, values ...any) ([]widgetRun, error) {
		rows, err := tx.Query(`SELECT id,project_id,workflow_id,workflow_name,workflow_version,
  coalesce(stage,''),status,started_at,coalesce(duration_ms,0),coalesce(error,''),coalesce(current_step_id,'')
  FROM workflow_runs WHERE project_id IN `+ids+" AND "+where, append(args, values...)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		runs := []widgetRun{}
		for rows.Next() {
			var run widgetRun
			if err := rows.Scan(&run.ID, &run.Project, &run.Workflow, &run.Name, &run.Version, &run.Stage, &run.Status, &run.Started, &run.Duration, &run.Error, &run.Current); err != nil {
				return nil, err
			}
			if id == 0 {
				run.Error = ""
			}
			runs = append(runs, run)
		}
		return runs, rows.Err()
	}
	if id > 0 {
		matches, err := query("id=?", id)
		if err != nil {
			return nil, err
		}
		if len(matches) == 0 {
			return nil, sql.ErrNoRows
		}
		err = widgetTrace(tx, &matches[0], true)
		return map[string]any{"run": matches[0]}, err
	}
	const running = "status IN ('pending','running','cancelling')"
	live, err := query(running + " ORDER BY started_at DESC,id DESC LIMIT 10")
	if err != nil {
		return nil, err
	}
	if len(live) > 0 {
		if err := widgetTrace(tx, &live[0], false); err != nil {
			return nil, err
		}
	}
	recent, err := query("NOT " + running + " ORDER BY started_at DESC,id DESC LIMIT 8")
	return map[string]any{"live": live, "recent": recent}, err
}

func widgetTrace(tx *sql.Tx, run *widgetRun, detail bool) error {
	// Never send workflow source, stage variables or execution payloads to Home.
	snap, err := dbGetVersion(tx, run.Workflow, run.Version)
	if err != nil {
		return err
	}
	var def *WorkflowDef
	if snap != nil {
		def, _ = ParseDefinition([]byte(snap.Source))
	}
	byID := map[string]StepDef{}
	if def != nil {
		for _, d := range def.Steps {
			byID[d.ID] = d
		}
	}
	add := func(step widgetStep) {
		d := byID[step.ID]
		if step.Kind == "" {
			step.Kind = d.Kind
		}
		switch d.Kind {
		case "function":
			step.App = "functions"
		case "http", "app":
			step.App = d.App
		}
		run.Steps = append(run.Steps, step)
	}
	// Append order preserves branch jumps and distinct retry attempts.
	limit := 100
	if !detail {
		limit = 5
	}
	rows, err := tx.Query(`SELECT * FROM (SELECT id,step_id,step_kind,status,attempt,coalesce(duration_ms,0),coalesce(error,'')
 FROM workflow_step_executions WHERE run_id=? ORDER BY id DESC LIMIT ?) ORDER BY id`, run.ID, limit+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var step widgetStep
		var rowID int64
		if err := rows.Scan(&rowID, &step.ID, &step.Kind, &step.Status, &step.Attempt, &step.Duration, &step.Error); err != nil {
			return err
		}
		if !detail {
			step.Error = ""
		}
		add(step)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(run.Steps) > limit {
		run.Steps = run.Steps[1:]
		run.Truncated = true
	}
	if run.Current == "" || !(run.Status == "running" || run.Status == "cancelling") {
		return nil
	}
	add(widgetStep{ID: run.Current, Status: run.Status})
	if def == nil {
		return nil
	}
	// Do not predict a branch destination. Resume preview on the next visit.
	seen := false
	for _, d := range def.Steps {
		if seen {
			if len(run.Steps) >= limit+1 {
				break
			}
			add(widgetStep{ID: d.ID, Status: "waiting"})
		}
		if d.ID == run.Current {
			seen = true
		}
		if seen && (d.Kind == "branch" || d.OnError != nil) {
			break
		}
	}
	return nil
}
