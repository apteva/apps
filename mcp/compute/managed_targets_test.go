package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func managementCatalog() []sdk.RuntimeCatalogIntegrationTool {
	var tools []sdk.RuntimeCatalogIntegrationTool
	for _, name := range []string{"list_endpoints", "get_endpoint", "list_endpoint_workers", "create_endpoint", "update_endpoint", "delete_endpoint"} {
		tools = append(tools, sdk.RuntimeCatalogIntegrationTool{Name: name, InputSchema: map[string]any{"properties": map[string]any{"workers": true, "scaling": true, "env": true, "ports": true, "type": true, "flashboot": true}}})
	}
	return tools
}

func managedFixtureSpec(connection int64, image string) managedSpec {
	return managedSpec{Name: "sample-worker", Executor: "runpod", ConnectionID: connection, Image: image, GPUPool: "AMPERE_16",
		MaxWorkers: 1, IdleTimeout: 30, Timeout: 120, AllowedApps: []string{"media"}}
}

func managedConfig(project string, spec managedSpec) map[string]string {
	image, _, _ := strings.Cut(spec.Image, "@")
	policy := managedPolicy{
		Managers: []string{"media"}, Connections: []int64{spec.ConnectionID}, ImagePrefixes: []string{image + "@"}, GPUPools: []string{spec.GPUPool},
		MaxWorkers: 1, MaxTargets: 1,
	}
	if spec.Serving != nil {
		policy.DirectOperations = []string{spec.Serving.Operation, runpodDirectOperation}
		policy.ArtifactPrefixes = []string{"https://assets.example.com/models/"}
		policy.ConfigKeys = []string{"MODEL_VARIANT"}
	}
	raw, _ := json.Marshal(map[string]managedPolicy{project: policy})
	return map[string]string{"managed_target_policy": string(raw), "local_enabled": "false"}
}

func testApplyTarget(t *testing.T, a *App, app *sdk.AppCtx, owner *sdk.Caller, spec managedSpec) managedTarget {
	t.Helper()
	res, err := a.toolTargetApply(sdk.WithCaller(t.Context(), owner), app, map[string]any{"spec": spec})
	if err != nil {
		t.Fatal(err)
	}
	return res.(managedTarget)
}

func tickManaged(t *testing.T, a *App, app *sdk.AppCtx, id int64) managedTarget {
	t.Helper()
	if _, err := app.AppDB().Exec("UPDATE compute_managed_targets SET next_check_ms=0 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatchManagedTargets(t.Context(), app); err != nil {
		t.Fatal(err)
	}
	target, err := scanManaged(app.AppDB().QueryRow(managedSelect+" WHERE id=?", id))
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func managedJSON(value any) (*sdk.ExecuteResult, error) {
	return &sdk.ExecuteResult{Success: true, Status: 200, Data: mustTestJSON(value)}, nil
}

func mustTestJSON(value any) json.RawMessage {
	out, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return out
}

func TestManagedRunPodLostCreateRecoversAndDrains(t *testing.T) {
	spec := managedFixtureSpec(41, "test/worker@sha256:"+strings.Repeat("a", 64))
	config := managedConfig(testProject, spec)
	var endpoint map[string]any
	creates, deletes, updates := 0, 0, 0
	blockReady := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-blockReady:
		default:
			close(blockReady)
		}
	})
	platform := runpodTestPlatform{project: testProject, catalog: managementCatalog(), execute: func(ctx context.Context, id int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
		if id != spec.ConnectionID || args["_project_id"] != testProject {
			t.Errorf("wrong scope for %s", tool)
		}
		switch tool {
		case "create_endpoint":
			creates++
			endpoint = map[string]any{"id": "ep_fixture", "name": args["name"], "type": args["type"], "image": args["image"], "timeout": args["timeout"],
				"workers": args["workers"], "gpu": args["gpu"]}
			return nil, context.DeadlineExceeded
		case "list_endpoints":
			return managedJSON(map[string]any{"endpoints": []any{map[string]any{"name": endpoint["name"], "id": "ep_fixture"}}})
		case "get_endpoint":
			if args["endpointId"] != "ep_fixture" {
				t.Errorf("get contacted unowned endpoint")
			}
			if endpoint == nil {
				return runpodReply(404, `{}`)
			}
			return managedJSON(endpoint)
		case "list_endpoint_workers":
			return runpodReply(200, `{"summary":{"running":0},"workers":[]}`)
		case "update_endpoint":
			updates++
			endpoint["workers"] = args["workers"]
			return managedJSON(endpoint)
		case "delete_endpoint":
			if args["endpointId"] != "ep_fixture" {
				t.Errorf("delete contacted unowned endpoint")
			}
			deletes++
			endpoint = nil
			return runpodReply(204, ``)
		case "run_endpoint_async":
			if args["endpointId"] != "ep_fixture" {
				t.Errorf("job used incorrect endpoint")
			}
			select {
			case <-blockReady:
				return runpodReply(200, `{"id":"invocation","status":"COMPLETED","output":{"hello":true}}`)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			return nil, errors.New("unexpected operation")
		}
	}}
	a, app, _ := newRunPodTestApp(t, config, platform)
	target := testApplyTarget(t, a, app, testOwner, spec)
	if got := tickManaged(t, a, app, target.ID); got.State != "create_unknown" {
		t.Fatalf("lost response: %+v", got)
	}
	if err := a.OnUnmount(app); err != nil {
		t.Fatal(err)
	}
	a = mountPortableTestApp(t, app)
	if got := tickManaged(t, a, app, target.ID); got.providerID != "ep_fixture" || got.State != "verifying" {
		t.Fatalf("restart: %+v", got)
	}
	if got := tickManaged(t, a, app, target.ID); got.State != "ready" || got.DeployedRevision != target.RequestedRevision {
		t.Fatalf("verify: %+v", got)
	}
	if got := testApplyTarget(t, a, app, testOwner, spec); got.ID != target.ID || creates != 1 {
		t.Fatalf("reapply: %+v; creates=%d", got, creates)
	}
	spec.IdleTimeout = 45
	changed := testApplyTarget(t, a, app, testOwner, spec)
	if changed.State != "updating" || changed.DeployedRevision != target.RequestedRevision {
		t.Fatalf("update queued: %+v", changed)
	}
	tickManaged(t, a, app, target.ID)
	if got := tickManaged(t, a, app, target.ID); got.State != "ready" || got.DeployedRevision != changed.RequestedRevision || updates != 1 {
		t.Fatalf("changed revision: %+v, updates=%d", got, updates)
	}
	job := submitInvoke(t, a, app, map[string]any{"kind": "invoke", "target": spec.Name, "input": map[string]any{"test": true}})
	caller := sdk.WithCaller(t.Context(), testOwner)
	if _, err := a.toolTargetDelete(caller, app, map[string]any{"target": spec.Name}); err != nil {
		t.Fatal(err)
	}
	tickManaged(t, a, app, target.ID)
	if deletes != 0 {
		t.Fatal("deleted an endpoint with accepted jobs")
	}
	if _, err := a.toolSubmit(caller, app, map[string]any{"kind": "invoke", "target": spec.Name, "input": map[string]any{}}); err == nil {
		t.Fatal("retiring target accepted another job")
	}
	close(blockReady)
	waitStatus(t, app, job.ID, statusOK)
	tickManaged(t, a, app, target.ID)
	if got := tickManaged(t, a, app, target.ID); got.State != "deleted" || deletes != 1 {
		t.Fatalf("retirement: %+v deletes=%d", got, deletes)
	}
}

func TestManagedTargetPolicyAndManualRoute(t *testing.T) {
	spec := managedFixtureSpec(41, "test/worker@sha256:"+strings.Repeat("a", 64))
	config := managedConfig(testProject, spec)
	config["targets"] = runpodConfig
	app := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProject), tk.WithConfig(config), tk.WithPlatform(runpodTestPlatform{project: testProject, catalog: managementCatalog()}))
	a := mountPortableTestApp(t, app)
	caller := sdk.WithCaller(t.Context(), testOwner)
	manual := spec
	manual.Name = "text-inference"
	if _, err := a.toolTargetApply(caller, app, map[string]any{"spec": manual}); err == nil {
		t.Fatal("managed apply replaced a manually configured route")
	}
	outsider := sdk.WithCaller(t.Context(), &sdk.Caller{ProjectID: testProject, AppInstallID: 9, AppName: "other"})
	if _, err := a.toolTargetApply(outsider, app, map[string]any{"spec": spec}); err == nil {
		t.Fatal("unapproved app managed a target")
	}
	testApplyTarget(t, a, app, testOwner, spec)
	second := spec
	second.Name = "another-worker"
	if _, err := a.toolTargetApply(caller, app, map[string]any{"spec": second}); err == nil {
		t.Fatal("project provisioning limit ignored")
	}
	nonowner := sdk.WithCaller(t.Context(), &sdk.Caller{ProjectID: testProject, AppInstallID: 9, AppName: "media"})
	if _, err := a.toolTargetDelete(nonowner, app, map[string]any{"target": spec.Name}); !errors.Is(err, errNotFound) {
		t.Fatalf("another install could delete the target: %v", err)
	}
}
