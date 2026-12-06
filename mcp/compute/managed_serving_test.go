package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func TestManagedQueueRevisionSurvivesUpgrade(t *testing.T) {
	// This is the exact canonical representation persisted before v0.7.
	old := `{"name":"sample-worker","executor":"runpod","connection_id":41,"image":"test/worker@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","gpu_pool":"AMPERE_16","max_workers":1,"idle_timeout_s":30,"timeout_s":120,"allowed_apps":["media"]}`
	revision := sha256.Sum256([]byte(old))
	var spec managedSpec
	if err := json.Unmarshal([]byte(old), &spec); err != nil {
		t.Fatal(err)
	}
	spec.Mode, spec.ZeroIdleCost = "queue", true
	a, app, _ := newRunPodTestApp(t, managedConfig(testProject, spec), runpodTestPlatform{})
	_, err := app.AppDB().Exec(`INSERT INTO compute_managed_targets
		(project_id,name,owner_install_id,connection_id,provider_name,provider_id,requested_spec,requested_revision,deployed_spec,deployed_revision,state)
		VALUES (?,?,?,?,?,?,?,?,?,?,'ready')`, testProject, spec.Name, testOwner.AppInstallID, spec.ConnectionID,
		"apteva-old", "legacy", old, hex.EncodeToString(revision[:]), old, hex.EncodeToString(revision[:]))
	if err != nil {
		t.Fatal(err)
	}
	target := testApplyTarget(t, a, app, testOwner, spec)
	if target.providerID != "legacy" || target.State != "ready" || target.DeployedRevision != hex.EncodeToString(revision[:]) {
		t.Fatalf("old queue target changed after replay: %+v", target)
	}
}

func TestManagedRunPodDirectServingAndPinnedOperation(t *testing.T) {
	const operation = "render_pdf"
	spec := managedFixtureSpec(41, "test/worker@sha256:"+strings.Repeat("a", 64))
	spec.Mode = "direct"
	spec.ZeroIdleCost = true
	spec.Serving = &managedServing{Port: 8080, HealthPort: 8081, HealthPath: "/ready", Operation: operation}
	spec.Artifacts = map[string]managedArtifact{"fonts": {URL: "https://assets.example.com/models/fonts.tar.gz", SHA256: strings.Repeat("b", 64)}}
	spec.Config = map[string]string{"MODEL_VARIANT": "compact"}
	spec.FlashBoot = true
	var endpoint map[string]any
	var directCalls atomic.Int32
	catalog := append(managementCatalog(), sdk.RuntimeCatalogIntegrationTool{
		Name: operation, InputSchema: map[string]any{validatedHostnameCapability: true, "properties": map[string]any{"endpointId": true}},
	})
	a, app, _ := newRunPodTestApp(t, managedConfig(testProject, spec), runpodTestPlatform{catalog: catalog, project: testProject,
		execute: func(_ context.Context, id int64, call string, args map[string]any) (*sdk.ExecuteResult, error) {
			if id != spec.ConnectionID || args["_project_id"] != testProject {
				t.Errorf("wrong scope for %s", call)
			}
			switch call {
			case "create_endpoint":
				endpoint = args
				endpoint["id"] = "disposable"
				env := endpoint["env"].(map[string]string)
				if endpoint["type"] != "LOAD_BALANCER" || env["PORT"] != "8080" || env["PORT_HEALTH"] != "8081" ||
					env["HEALTH_CHECK_PATH"] != "/ready" || env["MODEL_VARIANT"] != "compact" ||
					!strings.Contains(env["APTEVA_ARTIFACTS"], spec.Artifacts["fonts"].SHA256) {
					t.Errorf("incomplete serving arguments: %v", endpoint)
				}
				return managedJSON(endpoint)
			case "get_endpoint":
				return managedJSON(endpoint)
			case "list_endpoint_workers":
				return runpodReply(200, `{"summary":{"running":0},"workers":[{"id":"idle","status":"IDLE"}]}`)
			case operation:
				if args["endpointId"] != "disposable" || args["document_id"] != "doc-42" || args["stream"] != nil {
					t.Errorf("unexpected rendering arguments: %v", args)
				}
				if directCalls.Add(1) == 1 {
					return &sdk.ExecuteResult{Status: 200, Success: true, Data: json.RawMessage(`["rendered",{"pages":2}]`)}, nil
				}
				return &sdk.ExecuteResult{Status: 502, Headers: map[string]string{"x-request-id": "render-trace/1"}}, nil
			default:
				return nil, errors.New("unexpected operation")
			}
		},
	})
	caller := sdk.WithCaller(t.Context(), testOwner)
	spec.Serving.Operation = "not_approved"
	if _, err := a.toolTargetApply(caller, app, map[string]any{"spec": spec}); err == nil || !strings.Contains(err.Error(), "approved") {
		t.Fatalf("unapproved operation: %v", err)
	}
	spec.Serving.Operation = runpodDirectOperation
	if _, err := a.toolTargetApply(caller, app, map[string]any{"spec": spec}); err == nil || !strings.Contains(err.Error(), "active integration catalog") {
		t.Fatalf("missing catalog operation: %v", err)
	}
	spec.Serving.Operation = operation
	spec.MinWorkers = 1
	if _, err := a.toolTargetApply(caller, app, map[string]any{"spec": spec}); err == nil {
		t.Fatal("accepted always-on workers")
	}
	spec.MinWorkers = 0
	target := testApplyTarget(t, a, app, testOwner, spec)
	tickManaged(t, a, app, target.ID)
	ready := tickManaged(t, a, app, target.ID)
	if ready.State != "ready" || ready.DeployedRevision != target.RequestedRevision || ready.RunningWorkers == nil ||
		*ready.RunningWorkers != 0 || ready.Scaling.Type != "REQUEST_COUNT" || ready.ObservedAt == 0 {
		t.Fatalf("unexpected direct deployment: %+v", ready)
	}
	if replay := testApplyTarget(t, a, app, testOwner, spec); replay.providerID != ready.providerID {
		t.Fatal("direct reapply changed provider identity")
	}
	args := map[string]any{"kind": "invoke", "target": spec.Name, "input": map[string]any{"document_id": "doc-42", "operation": "other"}}
	if _, err := a.toolSubmit(caller, app, args); err == nil {
		t.Fatal("accepted a caller override of the direct operation")
	}
	args["input"] = map[string]any{"document_id": "doc-42"}
	args["wait_ms"] = 1000
	args["idempotency_key"] = "direct-success"
	job := submitInvoke(t, a, app, args)
	if job.Status != statusOK || string(job.Result) != `["rendered",{"pages":2}]` || job.ProviderHTTPStatus != 200 {
		t.Fatalf("expected unmodified JSON and status: %+v", job)
	}
	stored, err := loadInvocation(app.AppDB(), job.ID)
	if err != nil || stored.operation != operation || stored.endpoint != ready.providerID {
		t.Fatalf("missing snapshotted routing: %+v (%v)", stored, err)
	}
	args["idempotency_key"] = "direct-ambiguous"
	ambiguous := submitInvoke(t, a, app, args)
	if ambiguous.Status != statusOutcomeUnknown || ambiguous.ProviderHTTPStatus != 502 || ambiguous.ProviderRequestID != "render-trace/1" {
		t.Fatalf("expected ambiguous response and diagnostics: %+v", ambiguous)
	}
	if replay := submitInvoke(t, a, app, args); replay.ID != ambiguous.ID || directCalls.Load() != 2 {
		t.Fatalf("replayed upstream work: job=%d calls=%d", replay.ID, directCalls.Load())
	}
}

func TestManagedDirectReadbackDetectsChangedServingSettings(t *testing.T) {
	spec := managedFixtureSpec(41, "test/worker@sha256:"+strings.Repeat("a", 64))
	spec.Mode = "direct"
	spec.Serving = &managedServing{Port: 8080, HealthPort: 8080, HealthPath: "/ready", Operation: "worker_uuid"}
	args := runPodManagedArgs(spec)
	args["type"] = spec.providerType()
	var endpoint runPodManagedEndpoint
	if err := json.Unmarshal(mustTestJSON(args), &endpoint); err != nil || !runPodMatchesSpec(endpoint, spec) {
		t.Fatalf("valid direct endpoint did not match: %+v, %v", endpoint, err)
	}
	endpoint.Env["HEALTH_CHECK_PATH"] = "/wrong"
	if runPodMatchesSpec(endpoint, spec) {
		t.Fatal("accepted modified health configuration")
	}
	endpoint.Env["HEALTH_CHECK_PATH"] = "/ready"
	endpoint.Mounts.Global = []json.RawMessage{json.RawMessage(`{"volumeId":"paid"}`)}
	if runPodMatchesSpec(endpoint, spec) {
		t.Fatal("accepted recurring storage")
	}
}
