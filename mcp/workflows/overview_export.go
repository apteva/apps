package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

func (a *App) overviewExportRoute() sdk.Route {
	decl := a.Manifest().Provides.AutomationExport()
	if decl == nil {
		panic("workflows automation overview missing from manifest")
	}
	route, err := sdk.AppExportRoute(*decl, readOverviewExport)
	if err != nil {
		panic(err)
	}
	return route
}

// AppExportRoute authenticates the proxy. Use its authorized project, never
// a query parameter or an All projects scope, for both inventory and runs.
func readOverviewExport(r *http.Request) (any, error) {
	project := strings.TrimSpace(r.Header.Get("X-Apteva-Project-ID"))
	if project == "" || r.URL.Query().Get("scope") != "" {
		return nil, sdk.ErrExportAccessDenied
	}
	for _, pid := range r.URL.Query()["project_id"] {
		if pid != project {
			return nil, sdk.ErrExportAccessDenied
		}
	}
	user, err := strconv.ParseInt(r.Header.Get("X-User-ID"), 10, 64)
	operator := r.Header.Get("X-Apteva-Operator-ID") == r.Header.Get("X-User-ID")
	caller, callerErr := strconv.ParseInt(r.Header.Get(sdk.HeaderBoundCallerInstallID), 10, 64)
	bound := callerErr == nil && caller > 0 && r.Header.Get(sdk.HeaderBoundCallerAppName) != ""
	delegated := r.Header.Get("X-Apteva-Issuer-Install-ID") != "" || r.Header.Get("X-Apteva-Issuer-App") != ""
	if err != nil || user <= 0 || (!operator && !bound) || delegated || r.Header.Get("X-Apteva-Caller-Agent") != "" {
		return nil, sdk.ErrExportAccessDenied
	}
	if globalCtx == nil || globalCtx.AppDB() == nil {
		return nil, errors.New("workflows database unavailable")
	}
	if pinned := globalCtx.CurrentProject(); pinned != "" && pinned != project {
		return nil, sdk.ErrExportAccessDenied
	}
	return automationSummary(r.Context(), globalCtx.AppDB(), project)
}

// The SDK allows one row per workflow. Choose the most recently inserted
// live run, including cancellation in progress. For idle workflows prefer
// production, then the first active stage by name, then the current head.
// Limit the inventory before joining source so large projects need only
// one bounded read. COUNT(*) OVER() still counts every enabled workflow.
const overviewSQL = `
WITH live AS (
 SELECT workflow_id, max(id) AS run_id
 FROM workflow_runs
 WHERE project_id=?1 AND status IN ('pending','running','cancelling')
 GROUP BY workflow_id
), inventory AS MATERIALIZED (
 SELECT w.id, w.name, w.trigger_kind, w.version AS head,
        r.id AS run_id, r.current_step_id, count(*) OVER () AS enabled,
        coalesce(r.workflow_version, (
          SELECT s.version FROM workflow_stages s
          WHERE s.workflow_id=w.id AND s.project_id=w.project_id AND s.status='active'
          ORDER BY (s.name='production') DESC, s.name LIMIT 1
        )) AS pinned_version
 FROM workflows w
 LEFT JOIN live ON live.workflow_id=w.id
 LEFT JOIN workflow_runs r ON r.id=live.run_id AND r.project_id=w.project_id
 WHERE w.project_id=?1 AND w.status='active'
 ORDER BY (r.id IS NULL),w.id LIMIT ?2
)
SELECT i.enabled,i.id,i.name,coalesce(i.run_id,0),coalesce(i.current_step_id,''),
       CASE WHEN i.pinned_version IS NULL THEN i.trigger_kind
            ELSE coalesce(v.trigger_kind,'unknown') END,
       coalesce(v.source,'')
FROM inventory i
LEFT JOIN workflow_versions v ON v.workflow_id=i.id AND v.version=coalesce(i.pinned_version,i.head)
ORDER BY (i.run_id IS NULL),i.id`

func automationSummary(ctx context.Context, db *sql.DB, project string) (sdk.SummaryExport, error) {
	overview := &sdk.AutomationOverview{Rows: []sdk.AutomationRow{}}
	summary := sdk.SummaryExport{
		ExportMetadata: sdk.ExportMetadata{Contract: sdk.SummaryExportContract},
		Sections:       []sdk.ExportSection{{ID: "overview", Label: "Workflows", Metrics: []sdk.ExportMetric{{ID: "enabled", Label: "Enabled workflows", Value: 0}}}},
		Automation:     overview,
	}
	rows, err := db.QueryContext(ctx, overviewSQL, project, sdk.AppExportMaxItems)
	if err != nil {
		return summary, err
	}
	defer rows.Close()
	var remaining int
	for rows.Next() {
		var row sdk.AutomationRow
		var id, runID int64
		var current, source string
		if err := rows.Scan(&overview.Enabled, &id, &row.Name, &runID, &current, &row.Trigger, &source); err != nil {
			return summary, err
		}
		if len(overview.Rows) == 0 {
			summary.Sections[0].Metrics[0].Value = overview.Enabled
			base, err := json.Marshal(summary)
			if err != nil {
				return summary, err
			}
			remaining = sdk.AppExportMaxBytes - len(base)
		}
		row.ID = strconv.FormatInt(id, 10)
		if !validTriggerKinds[row.Trigger] {
			row.Trigger = "unknown"
		}
		if runID > 0 {
			row.Running = true
			row.RunID = strconv.FormatInt(runID, 10)
		}
		row.Steps, row.CurrentStep = automationSteps(source, current)
		encoded, err := json.Marshal(row)
		if err != nil {
			return summary, err
		}
		// Keep the full enabled count when the encoded rows exhaust the byte budget.
		remaining -= len(encoded) + 1
		if remaining < 0 {
			break
		}
		overview.Rows = append(overview.Rows, row)
	}
	return summary, rows.Err()
}

// Read only the saved definition. Legacy repositories without a snapshot
// must never trigger a network fetch or substitute today's head for a run.
func automationSteps(source, current string) ([]sdk.AutomationStep, string) {
	def, err := ParseDefinition([]byte(source))
	if err != nil {
		if stepIDRE.MatchString(current) {
			return []sdk.AutomationStep{{ID: current, Kind: "step"}}, current
		}
		return []sdk.AutomationStep{}, ""
	}
	start := 0
	if current != "" {
		i := def.stepIndex(current)
		if i < 0 {
			current = ""
		} else if i >= sdk.AppExportMaxItems {
			start = min(i-sdk.AppExportMaxItems/2, len(def.Steps)-sdk.AppExportMaxItems)
		}
	}
	steps := def.Steps[start:min(start+sdk.AppExportMaxItems, len(def.Steps))]
	out := make([]sdk.AutomationStep, 0, len(steps))
	for _, step := range steps {
		// Allowlist display fields. In particular never forward a URL, tool
		// argument, stage variable, connection configuration or execution error.
		item := sdk.AutomationStep{ID: step.ID, Kind: step.Kind}
		switch step.Kind {
		case "function":
			item.App = "functions"
		case "app", "http":
			if (step.Kind == "app" || step.URL == "") && nameRE.MatchString(step.App) {
				item.App = step.App
			}
		case "integration":
			if step.ConnectionID > 0 && step.ConnectionID <= 9007199254740991 {
				item.ConnectionID = step.ConnectionID
			}
		}
		out = append(out, item)
	}
	return out, current
}
