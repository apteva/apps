package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// This operator route uses the same project and installation binding as chat.
// Compute owns the deployment record, including deletion and name reuse.
func (a *App) handleDeployment(w http.ResponseWriter, r *http.Request) {
	operator, _ := strconv.ParseInt(r.Header.Get("X-Apteva-Operator-ID"), 10, 64)
	if os.Getenv("APTEVA_APP_TOKEN") == "" || operator <= 0 || r.Header.Get("X-Apteva-Subject-Type") != "" || r.Header.Get("X-Apteva-App-Install-ID") != "" {
		http.Error(w, "a signed-in operator is required", http.StatusForbidden)
		return
	}
	project := projectFromRequest(r)
	if forwarded := r.Header.Get("X-Apteva-Project-ID"); forwarded != "" {
		if project != "" && project != forwarded {
			http.Error(w, "deployment project does not match the authorized project", http.StatusForbidden)
			return
		}
		project = forwarded
	}
	name := r.URL.Query().Get("target")
	if project == "" || !computeTargetName.MatchString(name) {
		http.Error(w, "a project and valid Compute target name are required", http.StatusBadRequest)
		return
	}
	args := map[string]any{"target": name}
	var tool string
	switch r.Method {
	case http.MethodGet:
		tool = "compute_target_get"
	case http.MethodDelete:
		tool = "compute_target_delete"
	case http.MethodPut:
		var spec map[string]any
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		body, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(body, &spec) != nil || spec == nil {
			http.Error(w, "expected a Compute target specification as a JSON object", http.StatusBadRequest)
			return
		}
		if n, ok := spec["name"]; ok && n != name {
			http.Error(w, "target name must match the specification", http.StatusBadRequest)
			return
		}
		spec["name"] = name
		spec["allowed_apps"] = []string{"llm"}
		spec["zero_idle_cost"] = true
		args = map[string]any{"spec": spec}
		tool = "compute_target_apply"
	default:
		w.Header().Set("Allow", "GET, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	app := globalCtx.WithProject(project)
	binding := app.IntegrationFor("compute")
	if binding == nil || binding.InstallID <= 0 {
		http.Error(w, "bind Compute in the LLM installation settings", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(sdk.WithAppInstallation(r.Context(), binding.InstallID), 20*time.Second)
	defer cancel()
	var target struct {
		ID                int64           `json:"id"`
		Name              string          `json:"name"`
		State             string          `json:"state"`
		RequestedRevision string          `json:"requested_revision"`
		DeployedRevision  string          `json:"deployed_revision,omitempty"`
		Retiring          bool            `json:"retiring"`
		Error             string          `json:"error,omitempty"`
		RunningWorkers    *int            `json:"running_workers,omitempty"`
		ObservedAt        int64           `json:"observed_at_ms,omitempty"`
		Scaling           json.RawMessage `json:"scaling,omitempty"`
		Effective         json.RawMessage `json:"effective,omitempty"`
	}
	if err := sdk.CallAppResultContext(ctx, app.PlatformAPI(), "compute", tool, args, &target); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if target.ID <= 0 || target.Name != name || target.State == "" {
		http.Error(w, "Compute returned an invalid target", http.StatusBadGateway)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, target)
}
