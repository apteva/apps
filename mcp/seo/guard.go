package main

import (
	"fmt"
	"net/http"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// A global install serves every project from one database. Project data
// written without a project would land in project_id '' and be visible to
// no one, so in a global install every project-data tool and route requires
// a project. A project install always has one (APTEVA_PROJECT_ID).

// projectFreeTools read install-wide catalogs only.
var projectFreeTools = map[string]bool{
	"search_engines_list": true,
	"providers_list":      true,
	"locations_list":      true,
}

// projectFreeRoutes serve install-wide catalogs, or check the project
// themselves per tool (/tools/call).
var projectFreeRoutes = map[string]bool{
	"/locations":      true,
	"/locations/sync": true,
	"/providers":      true,
	"/tools/call":     true,
}

const missingProjectMessage = "this SEO install is global: pass the project (_project_id, or project_id on HTTP routes)"

func requireProjectForTools(tools []sdk.Tool) []sdk.Tool {
	for i := range tools {
		if projectFreeTools[tools[i].Name] {
			continue
		}
		inner := tools[i].Handler
		name := tools[i].Name
		tools[i].Handler = func(ctx *sdk.AppCtx, args map[string]any) (any, error) {
			if projectScopeFromArgs(ctx, args) == "" {
				return nil, fmt.Errorf("%s: %s", name, missingProjectMessage)
			}
			return inner(ctx, args)
		}
	}
	return tools
}

func requireProjectForRoutes(routes []sdk.Route) []sdk.Route {
	for i := range routes {
		if projectFreeRoutes[routes[i].Pattern] {
			continue
		}
		inner := routes[i].Handler
		routes[i].Handler = func(w http.ResponseWriter, r *http.Request) {
			if strings.TrimSpace(r.URL.Query().Get("project_id")) == "" && projectScope(globalCtx) == "" {
				http.Error(w, missingProjectMessage, http.StatusBadRequest)
				return
			}
			inner(w, r)
		}
	}
	return routes
}
