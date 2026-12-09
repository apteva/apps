package main

import (
	"net/http"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// toolVisualApp is the public identity of one installed app, enough for a
// tool row to show the app's name and icon.
type toolVisualApp struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name,omitempty"`
	Icon        string `json:"icon,omitempty"`
	IconStyle   string `json:"icon_style,omitempty"`
}

// Every chat panel asks for tool visuals when it opens, so the installed-app
// list is kept for a minute per project.
const toolVisualAppsTTL = time.Minute

type toolVisualAppsEntry struct {
	apps    []toolVisualApp
	expires time.Time
}

type toolVisualAppsCache struct {
	mu      sync.Mutex
	entries map[string]toolVisualAppsEntry
}

func (c *toolVisualAppsCache) get(projectID string, now time.Time) ([]toolVisualApp, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[projectID]
	if !ok || now.After(entry.expires) {
		return nil, false
	}
	return entry.apps, true
}

func (c *toolVisualAppsCache) put(projectID string, apps []toolVisualApp, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]toolVisualAppsEntry{}
	}
	for id, entry := range c.entries {
		if now.After(entry.expires) {
			delete(c.entries, id)
		}
	}
	c.entries[projectID] = toolVisualAppsEntry{apps: apps, expires: now.Add(toolVisualAppsTTL)}
}

// handleToolVisuals gives the tool activity renderer the platform's catalog
// integrations and, for signed-in platform users, the project's installed
// apps. The client's built-in list stays the fallback for both. One failing
// list never empties the other.
func (a *App) handleToolVisuals(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{"integrations": []sdk.RuntimeCatalogIntegration{}, "apps": []toolVisualApp{}}
	var runtime sdk.RuntimeClient
	if ctx := a.appCtx(r); ctx != nil {
		runtime = ctx.RuntimeAPI()
	}
	if runtime == nil {
		writeJSON(w, body)
		return
	}
	// Catalog integrations are globally defined; access is scoped by the app handle.
	if integrations, err := runtime.ListRuntimeCatalogIntegrations(); err == nil && integrations != nil {
		body["integrations"] = integrations
	}
	// Visitors of exported chats get no app list: it would name every app in
	// the project, and its icon URLs need a platform session they don't have.
	if projectID := requestProject(r); projectID != "" && delegatedFrom(r) == nil && requestUser(r) > 0 {
		body["apps"] = a.toolVisualApps(runtime, projectID)
	}
	writeJSON(w, body)
}

func (a *App) toolVisualApps(runtime sdk.RuntimeClient, projectID string) []toolVisualApp {
	now := time.Now()
	if apps, ok := a.toolVisualCache.get(projectID, now); ok {
		return apps
	}
	installed, err := runtime.ListRuntimeCatalogApps(projectID)
	if err != nil {
		return []toolVisualApp{} // not cached, so the next panel retries
	}
	apps := make([]toolVisualApp, 0, len(installed))
	seen := map[string]bool{}
	for _, app := range installed {
		name := strings.TrimSpace(app.Name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		apps = append(apps, toolVisualApp{Name: name, DisplayName: app.DisplayName, Icon: app.Icon, IconStyle: app.IconStyle})
	}
	a.toolVisualCache.put(projectID, apps, now)
	return apps
}
