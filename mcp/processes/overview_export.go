package main

import (
	"database/sql"
	"net/http"
	"os"
	"strconv"

	sdk "github.com/apteva/app-sdk"
)

// AppExportRoute authenticates the sidecar request. Only an operator or a
// platform-mediated app call in the same project may read this overview.
func (a *App) overviewExportRoute() sdk.Route {
	for _, decl := range a.Manifest().Provides.Exports {
		if decl.ID != "overview" {
			continue
		}
		route, err := sdk.AppExportRoute(decl, a.readOverviewExport)
		if err != nil {
			panic(err)
		}
		return route
	}
	panic("overview export missing from manifest")
}

func (a *App) readOverviewExport(r *http.Request) (any, error) {
	project := r.Header.Get("X-Apteva-Project-ID")
	if project == "" || (r.URL.Query().Has("project_id") && r.URL.Query().Get("project_id") != project) {
		return nil, sdk.ErrExportAccessDenied
	}
	if pinned := os.Getenv("APTEVA_PROJECT_ID"); pinned != "" && pinned != project {
		return nil, sdk.ErrExportAccessDenied
	}
	user, err := strconv.ParseInt(r.Header.Get("X-User-ID"), 10, 64)
	operator := r.Header.Get("X-Apteva-Operator-ID") == r.Header.Get("X-User-ID")
	caller, callerErr := strconv.ParseInt(r.Header.Get(sdk.HeaderBoundCallerInstallID), 10, 64)
	bound := callerErr == nil && caller > 0 && r.Header.Get(sdk.HeaderBoundCallerAppName) != ""
	delegated := r.Header.Get("X-Apteva-Issuer-Install-ID") != "" || r.Header.Get("X-Apteva-Issuer-App") != ""
	if err != nil || user <= 0 || (!operator && !bound) || delegated || r.Header.Get("X-Apteva-Caller-Agent") != "" {
		return nil, sdk.ErrExportAccessDenied
	}
	summary := sdk.SummaryExport{ExportMetadata: sdk.ExportMetadata{Contract: sdk.SummaryExportContract}, Sections: []sdk.ExportSection{}}
	// Select one workflow consistently, even when parallel runs overlap.
	// Step labels and executor details belong to the full operator view.
	var total, completed int
	var state string
	err = a.db.QueryRowContext(r.Context(), `WITH selected AS (
 SELECT r.id,r.state FROM process_runs r JOIN processes p ON p.id=r.process_id
 WHERE p.project_id=? AND r.workflow=1
 ORDER BY CASE WHEN r.state='running' THEN 0 WHEN r.state IN ('completed','failed','cancelled') THEN 2 ELSE 1 END,
 r.created_at DESC,r.id DESC LIMIT 1)
 SELECT r.state,count(s.id),count(s.id) FILTER(WHERE s.state='completed')
 FROM selected r LEFT JOIN process_step_runs s ON s.run_id=r.id AND s.project_id=? AND s.required=1 GROUP BY r.id,r.state`, project, project).Scan(&state, &total, &completed)
	if err == sql.ErrNoRows {
		return summary, nil
	}
	if err != nil {
		return nil, err
	}
	summary.Sections = append(summary.Sections, sdk.ExportSection{ID: "overview", Label: "Required steps", Status: state, Metrics: []sdk.ExportMetric{
		{ID: "completed", Label: "Completed", Value: completed},
		{ID: "total", Label: "Total", Value: total},
	}})
	return summary, nil
}
