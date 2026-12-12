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
	// Match the inbox owner/participant policy. A bound caller's installer
	// identity never grants it access to that operator's private chats.
	var open, leads int
	err = a.store.db.QueryRowContext(r.Context(), `SELECT count(*), count(DISTINCT NULLIF(c.lead_agent_id,0))
 FROM conversations c WHERE c.project_id=? AND c.archived_at IS NULL
 AND c.audience='operator' AND c.owner_user_id>=0
 AND (c.owner_user_id=0 OR (? AND (c.owner_user_id=? OR EXISTS (
 SELECT 1 FROM participants p WHERE p.conversation_id=c.id AND p.user_id=?))))`, project, operator && !bound, user, user).Scan(&open, &leads)
	if err != nil {
		return nil, err
	}
	summary.Sections = append(summary.Sections, sdk.ExportSection{ID: "overview", Label: "Conversations", Metrics: []sdk.ExportMetric{
		{ID: "open", Label: "Open chats", Value: open},
		{ID: "leads", Label: "Lead agents", Value: leads},
	}})
	return summary, nil
}
