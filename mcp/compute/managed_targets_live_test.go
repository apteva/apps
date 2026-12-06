package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

const localApteva = "http://127.0.0.1:5280"

type liveRunPodPlatform struct {
	mockPlatform
	sdk.RuntimeClient
	token string
}

func liveRequest(ctx context.Context, token, method, path string, body, out any) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
	}
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, localApteva+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("local Apteva %s %s returned HTTP %d", method, path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (p liveRunPodPlatform) WhoAmI() (*sdk.InstallIdentity, error) {
	out := new(sdk.InstallIdentity)
	err := liveRequest(context.Background(), p.token, http.MethodGet, "/api/apps/callback/whoami", nil, out)
	return out, err
}

func (p liveRunPodPlatform) GetConnection(id int64) (*sdk.PlatformConnection, error) {
	out := new(sdk.PlatformConnection)
	err := liveRequest(context.Background(), p.token, http.MethodGet, fmt.Sprintf("/api/apps/callback/connections/%d", id), nil, out)
	return out, err
}

func (p liveRunPodPlatform) ListRuntimeCatalogIntegrationTools(slug string) ([]sdk.RuntimeCatalogIntegrationTool, error) {
	var out []sdk.RuntimeCatalogIntegrationTool
	err := liveRequest(context.Background(), p.token, http.MethodGet, "/api/apps/callback/runtimes/catalog/integrations/"+slug+"/tools", nil, &out)
	return out, err
}

func (p liveRunPodPlatform) ExecuteIntegrationToolContext(ctx context.Context, id int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
	out := new(sdk.ExecuteResult)
	err := liveRequest(ctx, p.token, http.MethodPost, fmt.Sprintf("/api/apps/callback/integrations/%d/execute", id), map[string]any{"tool": tool, "input": args}, out)
	return out, err
}

// This opt-in test uses an existing local Compute installation's RunPod
// binding for authorization. Jobs and target state use a fresh test database.
func TestManagedRunPodLive(t *testing.T) {
	if os.Getenv("COMPUTE_RUNPOD_LIVE") != "1" {
		t.Skip("requires explicit opt-in to a disposable paid worker")
	}
	key, err := os.ReadFile(os.Getenv("COMPUTE_RUNPOD_ADMIN_KEY_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	installID, _ := strconv.ParseInt(os.Getenv("COMPUTE_RUNPOD_INSTALL_ID"), 10, 64)
	connection, _ := strconv.ParseInt(os.Getenv("COMPUTE_RUNPOD_CONNECTION_ID"), 10, 64)
	project := os.Getenv("COMPUTE_RUNPOD_PROJECT")
	spec := managedFixtureSpec(connection, os.Getenv("COMPUTE_RUNPOD_WORKER_IMAGE"))
	if pool := os.Getenv("COMPUTE_RUNPOD_GPU_POOL"); pool != "" {
		spec.GPUPool = pool
	}
	spec.Name = fmt.Sprintf("compute-smoke-%d", time.Now().Unix())
	if operation := os.Getenv("COMPUTE_RUNPOD_DIRECT_OPERATION"); operation != "" {
		spec.Mode = "direct"
		spec.Timeout = 180
		spec.Serving = &managedServing{Port: 5000, HealthPath: "/ping", Operation: operation}
		spec.ZeroIdleCost = true
	}
	if installID <= 0 || connection <= 0 || project == "" || !pinnedImage.MatchString(spec.Image) {
		t.Fatal("supply install, connection, project and digest-pinned image")
	}
	var runtime struct {
		Token string `json:"token"`
	}
	if err := liveRequest(t.Context(), strings.TrimSpace(string(key)), http.MethodPost, fmt.Sprintf("/api/apps/installs/%d/runtime-token", installID), nil, &runtime); err != nil {
		t.Fatal(err)
	}
	platform := liveRunPodPlatform{token: runtime.Token}
	app := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(project), tk.WithConfig(managedConfig(project, spec)), tk.WithPlatform(platform))
	a := &App{}
	if err := a.OnMount(app); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.OnUnmount(app); err != nil {
			t.Error(err)
		}
	})
	// The test database authenticates the synthetic owner at the same tool
	// boundary used by a bound calling installation in a deployed sidecar.
	owner := &sdk.Caller{ProjectID: project, AppName: "media", AppInstallID: 7}
	caller := sdk.WithCaller(context.Background(), owner)
	target := testApplyTarget(t, a, app, owner, spec)
	t.Logf("Disposable target: %s (%s)", target.Name, target.providerName)
	t.Cleanup(func() {
		result, err := a.toolTargetDelete(caller, app, map[string]any{"target": target.Name})
		if err != nil {
			t.Errorf("retire disposable target: %v", err)
			return
		}
		if result.(managedTarget).State == "deleted" {
			return
		}
		until := time.Now().Add(time.Duration(runpodDirectMaxSeconds+60) * time.Second)
		for time.Now().Before(until) {
			_ = a.dispatchInvocations(caller, app)
			if err := a.dispatchManagedTargets(caller, app); err != nil {
				t.Log(err)
			}
			got, err := managedByName(app.AppDB(), project, target.Name)
			if err == nil && got.State == "deleted" {
				t.Logf("Cleanup confirmed removal of %s", got.providerID)
				return
			}
			time.Sleep(time.Second)
		}
		t.Errorf("disposable target %s still needs cleanup", target.providerName)
	})
	waitTarget := func(limit time.Duration, done func(managedTarget) bool) managedTarget {
		t.Helper()
		until := time.Now().Add(limit)
		var got managedTarget
		for time.Now().Before(until) {
			if err := a.dispatchManagedTargets(t.Context(), app); err != nil {
				t.Fatal(err)
			}
			var err error
			got, err = managedByName(app.AppDB(), project, target.Name)
			if err != nil {
				t.Fatal(err)
			}
			if done(got) {
				return got
			}
			if got.State == "failed" {
				t.Fatalf("managed target failed: %s", got.Error)
			}
			time.Sleep(time.Second)
		}
		t.Fatalf("target did not reach expected state: %s (%s)", got.State, got.Error)
		return got
	}
	ready := waitTarget(50*time.Second, func(x managedTarget) bool { return x.State == "ready" })
	t.Logf("Compute verified endpoint %s at the requested revision", ready.providerID)
	if ready.RunningWorkers == nil || *ready.RunningWorkers != 0 || ready.DeployedRevision != target.RequestedRevision {
		t.Fatal("new target should be ready with its requested revision and zero running workers")
	}
	if spec.Mode == "direct" && (ready.Scaling == nil || ready.Scaling.Type != "REQUEST_COUNT" || ready.Scaling.MinWorkers != 0) {
		t.Fatal("direct target did not verify request-based scaling from zero")
	}
	replay := testApplyTarget(t, a, app, owner, spec)
	if replay.ID != target.ID || replay.providerID != ready.providerID {
		t.Fatal("reapply changed the deployment")
	}
	if err := a.OnUnmount(app); err != nil {
		t.Fatal(err)
	}
	a = &App{}
	if err := a.OnMount(app); err != nil {
		t.Fatal(err)
	}
	got := waitTarget(20*time.Second, func(x managedTarget) bool { return x.State == "ready" && x.ObservedAt > ready.ObservedAt })
	if got.providerID != ready.providerID {
		t.Fatal("fresh Compute lifecycle changed the deployment")
	}
	t.Log("Reapply and restart retained the original endpoint")

	submit := func(key string) {
		t.Helper()
		started := time.Now()
		input := map[string]any{"greeting": "world"}
		if spec.Mode == "direct" {
			input = map[string]any{"prompt": "Compute smoke test"}
		}
		data, err := a.toolSubmit(caller, app, map[string]any{"kind": "invoke", "target": spec.Name, "input": input, "idempotency_key": key})
		if err != nil {
			t.Fatal(err)
		}
		id := data.(map[string]any)["job"].(*ComputeJob).ID
		until := time.Now().Add(190 * time.Second)
		for time.Now().Before(until) {
			if err := a.dispatchInvocations(t.Context(), app); err != nil {
				t.Fatal(err)
			}
			reply, err := a.toolGet(caller, app, map[string]any{"id": id})
			if err != nil {
				t.Fatal(err)
			}
			job := reply.(map[string]any)["job"].(*ComputeJob)
			if job.Status == statusOK {
				expected := "hello"
				if spec.Mode == "direct" {
					expected = "compute smoke test"
				}
				if !strings.Contains(strings.ToLower(string(job.Result)), expected) {
					t.Fatalf("worker returned unexpected output: %s", job.Result)
				}
				t.Logf("Compute %s job %d completed in %s", key, id, time.Since(started).Round(time.Millisecond))
				return
			}
			if !activeJob(job.Status) {
				t.Fatalf("Compute job %d %s: %s (HTTP %d, request ID %s)", id, job.Status, job.Error, job.ProviderHTTPStatus, job.ProviderRequestID)
			}
			time.Sleep(time.Second)
		}
		_, _ = a.toolCancel(caller, app, map[string]any{"id": id})
		t.Fatalf("job %d did not finish in the live test budget", id)
	}
	observe := func() runPodWorkerObservation {
		t.Helper()
		var result runPodWorkerObservation
		if err := runPodManage(t.Context(), app, ready, "list_endpoint_workers", map[string]any{"endpointId": ready.providerID}, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	submit("cold")
	first := observe()
	submit("warm")
	second := observe()
	warmID := ""
	for _, x := range first.Workers {
		for _, y := range second.Workers {
			if x.ID != "" && x.ID == y.ID && x.StartedAt != "" && x.StartedAt == y.StartedAt && x.Status == "RUNNING" && y.Status == "RUNNING" {
				warmID = x.ID
			}
		}
	}
	if warmID == "" {
		t.Fatalf("worker identity and start time did not prove warm reuse")
	}
	t.Logf("Both calls used running worker %s with the same start time", warmID)
	stopped := waitTarget(85*time.Second, func(x managedTarget) bool {
		var observation runPodWorkerObservation
		if json.Unmarshal(x.Workers, &observation) != nil || x.ObservedAt <= got.ObservedAt || x.State != "ready" {
			return false
		}
		running, found := observation.Summary["running"]
		return found && running == 0 && observation.Summary["initializing"] == 0 && observation.Summary["unhealthy"] == 0 && observation.Summary["throttled"] == 0
	})
	t.Logf("Compute observed zero running workers at %s", time.UnixMilli(stopped.ObservedAt).UTC())
	for range 3 {
		response, err := a.toolTargetGet(caller, app, map[string]any{"target": target.Name})
		if err != nil {
			t.Fatal(err)
		}
		current := response.(managedTarget)
		if current.State != "ready" || current.RunningWorkers == nil || *current.RunningWorkers != 0 {
			t.Fatalf("unexpected dormant state: %+v", current)
		}
	}
	stillStopped := waitTarget(20*time.Second, func(x managedTarget) bool { return x.ObservedAt > stopped.ObservedAt })
	if stillStopped.State != "ready" || stillStopped.RunningWorkers == nil || *stillStopped.RunningWorkers != 0 {
		t.Fatal("management reads must leave workers dormant")
	}
	if _, err := a.toolTargetDelete(caller, app, map[string]any{"target": target.Name}); err != nil {
		t.Fatal(err)
	}
	waitTarget(60*time.Second, func(x managedTarget) bool { return x.State == "deleted" })
	t.Logf("Confirmed deletion of %s through Compute", ready.providerID)
}
