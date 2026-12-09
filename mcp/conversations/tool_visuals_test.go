package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func TestToolVisualsDelegatedReadPermission(t *testing.T) {
	a, _, _ := newTestEnv(t)
	for _, tc := range []struct {
		name    string
		actions []string
		status  int
	}{
		{"explicit permission", []string{"tool_visuals.read"}, http.StatusOK},
		{"chat permission only", []string{"chat.read"}, http.StatusForbidden},
		{"message permission only", []string{"message.read"}, http.StatusForbidden},
		{"no permission", nil, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Exercise the registered route, including its delegated middleware.
			rec := visitorRequest(a, "visuals-visitor", "GET", "/tool-visuals", nil, tc.actions)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if tc.status == http.StatusOK {
				var body map[string]json.RawMessage
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				if _, ok := body["integrations"]; !ok {
					t.Fatalf("missing visual metadata response: %s", rec.Body)
				}
			}
		})
	}
	// Reading visual metadata must not grant access to conversation content.
	if rec := visitorRequest(a, "visuals-visitor", "GET", "/chats", nil, []string{"tool_visuals.read"}); rec.Code != http.StatusForbidden {
		t.Fatalf("visual metadata permission granted chat access: %d %s", rec.Code, rec.Body)
	}
}

// visualRuntimePlatform answers the two catalog calls tool visuals make. The
// embedded nil RuntimeClient satisfies the rest of the interface; any other
// runtime call would panic, which is the point.
type visualRuntimePlatform struct {
	*recordingPlatform
	sdk.RuntimeClient
	apps            []sdk.RuntimeCatalogApp
	appsErr         error
	integrations    []sdk.RuntimeCatalogIntegration
	integrationsErr error
	appProjects     []string
}

func (p *visualRuntimePlatform) ListRuntimeCatalogApps(projectID string) ([]sdk.RuntimeCatalogApp, error) {
	p.appProjects = append(p.appProjects, projectID)
	return p.apps, p.appsErr
}

func (p *visualRuntimePlatform) ListRuntimeCatalogIntegrations() ([]sdk.RuntimeCatalogIntegration, error) {
	return p.integrations, p.integrationsErr
}

func newVisualEnv(t *testing.T) (*App, *visualRuntimePlatform) {
	t.Helper()
	platform := &visualRuntimePlatform{
		recordingPlatform: &recordingPlatform{projects: []sdk.PlatformProject{{ID: testProject, Name: "Project One"}}},
		apps: []sdk.RuntimeCatalogApp{{
			InstallID: 346, Name: "proposals", DisplayName: "Proposals", Status: "running",
			Icon: "/api/apps/proposals/ui/icon.svg?install_id=346&v=0.3.2", IconStyle: "monochrome",
		}},
		integrations: []sdk.RuntimeCatalogIntegration{{Slug: "gmail", Name: "Gmail", Logo: "https://example.test/gmail.svg"}},
	}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProject), tk.WithPlatform(platform))
	app := &App{}
	if err := app.OnMount(ctx); err != nil {
		t.Fatalf("OnMount: %v", err)
	}
	t.Cleanup(func() { _ = app.OnUnmount(ctx) })
	return app, platform
}

type toolVisualsBody struct {
	Integrations []sdk.RuntimeCatalogIntegration `json:"integrations"`
	Apps         []toolVisualApp                 `json:"apps"`
}

func operatorToolVisuals(t *testing.T, a *App) toolVisualsBody {
	t.Helper()
	r := httptest.NewRequest("GET", "/tool-visuals", nil)
	r.Header.Set("X-User-ID", "1")
	r.Header.Set("X-Apteva-Project-ID", testProject)
	rec := httptest.NewRecorder()
	for _, route := range a.HTTPRoutes() {
		if route.Pattern == "/tool-visuals" {
			route.Handler(rec, r)
		}
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var body toolVisualsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Apps == nil || body.Integrations == nil {
		t.Fatalf("both lists must be present, even when empty: %s", rec.Body)
	}
	return body
}

func TestToolVisualsReturnProjectAppsToOperators(t *testing.T) {
	a, platform := newVisualEnv(t)
	body := operatorToolVisuals(t, a)
	if len(body.Integrations) != 1 || body.Integrations[0].Slug != "gmail" {
		t.Fatalf("integrations = %+v", body.Integrations)
	}
	want := toolVisualApp{Name: "proposals", DisplayName: "Proposals", Icon: "/api/apps/proposals/ui/icon.svg?install_id=346&v=0.3.2", IconStyle: "monochrome"}
	if len(body.Apps) != 1 || body.Apps[0] != want {
		t.Fatalf("apps = %+v, want %+v", body.Apps, want)
	}
	if len(platform.appProjects) != 1 || platform.appProjects[0] != testProject {
		t.Fatalf("apps listed for %v, want the request's project", platform.appProjects)
	}
	// Panels open often; the project's list is reused for a minute.
	operatorToolVisuals(t, a)
	if len(platform.appProjects) != 1 {
		t.Fatalf("apps listed %d times, want the cached list", len(platform.appProjects))
	}
}

func TestToolVisualsOneFailingListKeepsTheOther(t *testing.T) {
	a, platform := newVisualEnv(t)
	platform.appsErr = errors.New("insufficient role on project")
	body := operatorToolVisuals(t, a)
	if len(body.Apps) != 0 || len(body.Integrations) != 1 {
		t.Fatalf("failed apps call: %+v", body)
	}
	// A failure is not cached: the next panel tries again.
	platform.appsErr = nil
	if body := operatorToolVisuals(t, a); len(body.Apps) != 1 || len(platform.appProjects) != 2 {
		t.Fatalf("retry after failure: %+v after %d calls", body, len(platform.appProjects))
	}

	a, platform = newVisualEnv(t)
	platform.integrationsErr = errors.New("catalog unavailable")
	if body := operatorToolVisuals(t, a); len(body.Integrations) != 0 || len(body.Apps) != 1 {
		t.Fatalf("failed integrations call: %+v", body)
	}
}

func TestToolVisualsGiveVisitorsNoAppList(t *testing.T) {
	a, platform := newVisualEnv(t)
	rec := visitorRequest(a, "visuals-visitor", "GET", "/tool-visuals", nil, []string{"tool_visuals.read"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var body toolVisualsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Integrations) != 1 || body.Apps == nil || len(body.Apps) != 0 || len(platform.appProjects) != 0 {
		t.Fatalf("visitor got %+v after %d app listings", body, len(platform.appProjects))
	}
}
