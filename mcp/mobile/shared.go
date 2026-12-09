package main

import (
	"context"
	"net/http"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// A Mobile install is either project-scoped (a.project set, today's
// behaviour) or shared: installed globally, serving every project, with
// device_projects_json deciding which projects may use which phone.

// toolProject resolves the project an MCP tool call runs for.
func (a *App) toolProject(ctx context.Context, app *sdk.AppCtx) (string, error) {
	pid := app.CurrentProject()
	if !a.global {
		if pid != a.project {
			return "", problem("forbidden", "project does not match this Mobile installation")
		}
		return a.project, nil
	}
	if strings.TrimSpace(pid) == "" {
		return "", problem("forbidden", "a project is required to use a shared Mobile install")
	}
	// The platform-selected project must agree with any project argument.
	if caller := sdk.CallerFrom(ctx); caller != nil && caller.ProjectID != "" && caller.ProjectID != pid {
		return "", problem("forbidden", "project does not match the calling project")
	}
	return pid, nil
}

// requestProject resolves the project of an HTTP route request. A project
// install keeps its original check exactly; a shared install takes the
// project the platform proxy validated and attached (X-Apteva-Project-ID).
func (a *App) requestProject(r *http.Request) (string, error) {
	if !a.global {
		if a.project == "" {
			return "", problem("infrastructure_error", "Mobile is not mounted")
		}
		if pid := r.URL.Query().Get("project_id"); pid != "" && pid != a.project {
			return "", problem("forbidden", "project does not match this Mobile installation")
		}
		return a.project, nil
	}
	pid := strings.TrimSpace(r.Header.Get("X-Apteva-Project-ID"))
	if pid == "" {
		return "", problem("forbidden", "a project is required to use a shared Mobile install")
	}
	if q := r.URL.Query().Get("project_id"); q != "" && q != pid {
		return "", problem("forbidden", "project does not match the calling project")
	}
	return pid, nil
}

// scope prepares a call for one project: on a shared install it records the
// project and attaches the phones it may use. A broken setting fails closed.
func (a *App) scope(ctx context.Context, pid string) (context.Context, error) {
	if !a.global {
		return ctx, nil
	}
	policy, err := a.devicePolicy()
	if err != nil {
		return nil, err
	}
	a.remember(pid)
	return withDeviceAccess(ctx, policy.forProject(pid)), nil
}

func (a *App) devicePolicy() (deviceProjects, error) {
	if a.ctx == nil {
		return deviceProjects{}, nil
	}
	return parseDeviceProjects(a.ctx.Config().Get("device_projects_json"))
}

func (a *App) remember(pid string) {
	if a.ctx == nil || a.ctx.AppDB() == nil {
		return
	}
	a.knownMu.Lock()
	defer a.knownMu.Unlock()
	if a.known[pid] {
		return
	}
	if _, err := a.ctx.AppDB().Exec(`INSERT OR IGNORE INTO mobile_projects(project_id,first_seen_at) VALUES (?,?)`, pid, time.Now().Unix()); err == nil {
		if a.known == nil {
			a.known = map[string]bool{}
		}
		a.known[pid] = true
	}
}

// projects lists the projects background work runs for: the install's own
// project, or every project that has called a shared install.
func (a *App) projects() []string {
	if !a.global {
		return []string{a.project}
	}
	if a.ctx == nil || a.ctx.AppDB() == nil {
		return nil
	}
	rows, err := a.ctx.AppDB().Query(`SELECT project_id FROM mobile_projects ORDER BY first_seen_at`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var pid string
		if rows.Scan(&pid) == nil && pid != "" {
			out = append(out, pid)
		}
	}
	return out
}

// workerContext scopes background work for one project the same way a call
// from that project is scoped.
func (a *App) workerContext(ctx context.Context, pid string) (context.Context, bool) {
	scoped, err := a.scope(ctx, pid)
	return scoped, err == nil
}

// internalTool names engine tools that only the sidecar itself may call.
func internalTool(name string) bool {
	return strings.HasPrefix(name, "mobile_events_")
}
