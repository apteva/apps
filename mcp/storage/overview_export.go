package main

import (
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
	// As in the operator browser, count live logical files across folders.
	// An agent with folder grants must use the caller-filtered file tools.
	var files, size int64
	err = globalCtx.AppReadDB().QueryRowContext(r.Context(), `SELECT count(*),coalesce(sum(size_bytes),0)
 FROM files WHERE project_id=? AND deleted_at IS NULL AND name!='.placeholder'`, project).Scan(&files, &size)
	if err != nil {
		return nil, err
	}
	summary.Sections = append(summary.Sections, sdk.ExportSection{ID: "overview", Label: "Project files", Metrics: []sdk.ExportMetric{
		{ID: "files", Label: "Files", Value: files},
		{ID: "bytes", Label: "Storage used", Unit: "bytes", Value: size},
	}})
	return summary, nil
}
