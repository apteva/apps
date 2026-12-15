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
	// Select the same featured mission as the activity card. Read the
	// selection and its weighted checks in one consistent database view.
	tx, err := a.store.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	m, err := scanMission(tx.QueryRowContext(r.Context(), `SELECT `+missionColumns+` FROM missions WHERE project_id=?
 ORDER BY (status IN ('running','waiting','paused')) DESC,activity_revision DESC,id DESC LIMIT 1`, project))
	if err == sql.ErrNoRows {
		return summary, nil
	}
	if err != nil {
		return nil, err
	}
	id, status := m.ID, m.Status
	if m.Mode == continuous {
		summary.Sections = append(summary.Sections, sdk.ExportSection{ID: "overview", Label: "Mission #" + strconv.FormatInt(id, 10) + " · " + m.Health, Status: status})
		return summary, nil
	}
	percent, err := weightedPercent(tx, id)
	if err != nil {
		return nil, err
	}
	summary.Sections = append(summary.Sections, sdk.ExportSection{ID: "overview", Label: "Mission #" + strconv.FormatInt(id, 10), Status: status, Metrics: []sdk.ExportMetric{
		{ID: "percent", Label: "Progress", Value: percent, Unit: "%"},
	}})
	return summary, nil
}
