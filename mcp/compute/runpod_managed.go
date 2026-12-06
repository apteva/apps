package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"

	sdk "github.com/apteva/app-sdk"
)

var runPodManagedID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

type runPodManagedEndpoint struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Type      string            `json:"type"`
	Image     string            `json:"image"`
	Timeout   int               `json:"timeout"`
	Ports     []string          `json:"ports"`
	Env       map[string]string `json:"env"`
	FlashBoot string            `json:"flashboot"`
	Scaling   struct {
		Type         string `json:"type"`
		RequestCount int    `json:"requestCount"`
	} `json:"scaling"`
	Args     string `json:"args"`
	Registry string `json:"registry"`
	Workers  struct {
		Min  *int `json:"min"`
		Max  int  `json:"max"`
		Idle int  `json:"idleTimeout"`
	} `json:"workers"`
	GPU struct {
		Count int      `json:"count"`
		Pools []string `json:"pools"`
	} `json:"gpu"`
	NetworkVolumes []string `json:"networkVolumes"`
	Mounts         struct {
		Network  []json.RawMessage `json:"network"`
		Global   []json.RawMessage `json:"global"`
		External []json.RawMessage `json:"external"`
	} `json:"mounts"`
}

type runPodWorkerObservation struct {
	Summary map[string]int `json:"summary"`
	Workers []struct {
		ID        string `json:"id"`
		Status    string `json:"status"`
		Stale     bool   `json:"isStale"`
		StartedAt string `json:"startedAt"`
	} `json:"workers"`
}

func verifyRunPodManagement(app *sdk.AppCtx, direct bool) error {
	catalog := app.RuntimeAPI()
	if catalog == nil {
		return errors.New("managed targets require the RunPod v2 integration catalog")
	}
	tools, err := catalog.ListRuntimeCatalogIntegrationTools(runpodExecutor)
	if err != nil {
		return errors.New("Compute could not read the RunPod integration catalog")
	}
	required := map[string]bool{"list_endpoints": false, "get_endpoint": false, "list_endpoint_workers": false,
		"create_endpoint": false, "update_endpoint": false, "delete_endpoint": false}
	for _, tool := range tools {
		if _, wanted := required[tool.Name]; !wanted {
			continue
		}
		if tool.Name == "create_endpoint" || tool.Name == "update_endpoint" {
			fields, _ := tool.InputSchema["properties"].(map[string]any)
			if fields["workers"] == nil || fields["scaling"] == nil ||
				(direct && (fields["env"] == nil || fields["ports"] == nil || fields["flashboot"] == nil ||
					(tool.Name == "create_endpoint" && fields["type"] == nil))) {
				continue
			}
		}
		required[tool.Name] = true
	}
	for name, present := range required {
		if !present {
			return fmt.Errorf("active RunPod v2 catalog is missing %s", name)
		}
	}
	return nil
}

func runPodManagedArgs(spec managedSpec) map[string]any {
	args := map[string]any{
		"image":   spec.Image,
		"gpu":     map[string]any{"pools": []string{spec.GPUPool}, "count": 1},
		"workers": map[string]any{"min": 0, "max": spec.MaxWorkers, "idleTimeout": spec.IdleTimeout},
		"scaling": map[string]any{"type": "QUEUE_DELAY", "queueDelay": 1},
		"timeout": spec.Timeout * 1000,
	}
	if spec.Mode == "direct" {
		args["scaling"] = map[string]any{"type": spec.scaler(), "requestCount": 1}
		args["ports"] = spec.servingPorts()
		args["env"] = spec.servingEnvironment()
		args["flashboot"] = spec.flashBootMode()
	}
	return args
}

func runPodMatchesSpec(endpoint runPodManagedEndpoint, spec managedSpec) bool {
	matches := endpoint.Type == spec.providerType() && endpoint.Image == spec.Image && endpoint.Timeout == spec.Timeout*1000 &&
		endpoint.Workers.Min != nil && *endpoint.Workers.Min == 0 && endpoint.Workers.Max == spec.MaxWorkers && endpoint.Workers.Idle == spec.IdleTimeout &&
		endpoint.GPU.Count == 1 && slices.Equal(endpoint.GPU.Pools, []string{spec.GPUPool}) &&
		len(endpoint.NetworkVolumes)+len(endpoint.Mounts.Network)+len(endpoint.Mounts.Global)+len(endpoint.Mounts.External) == 0
	if !matches || spec.Mode != "direct" {
		return matches
	}
	ports := slices.Clone(endpoint.Ports)
	slices.Sort(ports)
	return spec.Serving != nil && endpoint.Args == "" && endpoint.Registry == "" &&
		endpoint.Scaling.Type == spec.scaler() && endpoint.Scaling.RequestCount == 1 &&
		endpoint.FlashBoot == spec.flashBootMode() && slices.Equal(ports, spec.servingPorts()) &&
		maps.Equal(endpoint.Env, spec.servingEnvironment())
}

type managementError struct{ status int }

func (err managementError) Error() string {
	if err.status == 0 {
		return "RunPod management response was unconfirmed"
	}
	return fmt.Sprintf("RunPod management API returned HTTP %d", err.status)
}
func managementStatus(err error) int {
	var failure managementError
	if errors.As(err, &failure) {
		return failure.status
	}
	return 0
}

func runPodManage(ctx context.Context, app *sdk.AppCtx, target managedTarget, operation string, args map[string]any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	args["_project_id"] = target.project
	result, err := sdk.ExecuteIntegrationToolContext(ctx, app.PlatformAPI(), target.connection, operation, args)
	if err != nil || result == nil {
		return managementError{}
	}
	if !result.Success || result.Status < 200 || result.Status >= 300 {
		return managementError{result.Status}
	}
	if out != nil && json.Unmarshal(result.Data, out) != nil {
		return managementError{}
	}
	return nil
}

func confirmOwnedEndpoint(ctx context.Context, app *sdk.AppCtx, target managedTarget) (runPodManagedEndpoint, error) {
	var endpoint runPodManagedEndpoint
	err := runPodManage(ctx, app, target, "get_endpoint", map[string]any{"endpointId": target.providerID}, &endpoint)
	if err == nil && (endpoint.ID != target.providerID || endpoint.Name != target.providerName) {
		err = errors.New("RunPod endpoint identity does not match the recorded owner")
	}
	return endpoint, err
}

func runPodTargetRejected(err error) bool {
	switch managementStatus(err) {
	case 400, 401, 403, 404, 405, 413, 422:
		return true
	}
	return false
}
