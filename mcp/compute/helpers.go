package main

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

var envKeyRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func configInt(ctx *sdk.AppCtx, key string, fallback, lower, upper int) int {
	value := intArg(ctx.Config()[key], int64(fallback))
	if value < int64(lower) || value > int64(upper) {
		return fallback
	}
	return int(value)
}

func configBool(ctx *sdk.AppCtx, key string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(ctx.Config()[key])) {
	case "true", "yes", "on", "1":
		return true
	case "false", "no", "off", "0":
		return false
	default:
		return fallback
	}
}

func strArg(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return strings.TrimSpace(s)
}

func intArg(raw any, fallback int64) int64 {
	switch n := raw.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		if n >= math.MinInt64 && n < math.MaxInt64 && n == math.Trunc(n) {
			return int64(n)
		}
	case json.Number:
		if value, err := n.Int64(); err == nil {
			return value
		}
	case string:
		if value, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return value
		}
	}
	return fallback
}

func schemaObject(props map[string]any, required ...string) map[string]any {
	out := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func limitArg(raw any) int {
	value := intArg(raw, 50)
	if value < 1 {
		return 50
	}
	return int(min(200, value))
}

func projectFromRequest(app *sdk.AppCtx, r *http.Request) (string, error) {
	project := strings.TrimSpace(r.Header.Get("X-Apteva-Project-ID"))
	if project == "" {
		project = app.CurrentProject()
	}
	if project == "" {
		return "", errors.New("select a project to view Compute jobs")
	}
	if installed := app.CurrentProject(); installed != "" && installed != project {
		return "", errors.New("request project does not match the Compute installation")
	}
	if query := strings.TrimSpace(r.URL.Query().Get("project_id")); query != "" && query != project {
		return "", errors.New("request project does not match the authorized project")
	}
	return project, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func httpErr(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": message})
}

func emitJob(ctx *sdk.AppCtx, topic string, job *ComputeJob) {
	ctx.EmitWithProject("compute."+topic, job.ProjectID, map[string]any{
		"id": job.ID, "owner_app": job.OwnerApp, "owner_ref": job.OwnerRef, "priority": job.Priority,
		"resource_class": job.ResourceClass, "pool": job.Pool, "host_id": job.HostID, "executor": job.Executor,
		"status": job.Status, "progress_pct": job.ProgressPct, "target": job.Target, "phase": job.Phase,
	})
}
