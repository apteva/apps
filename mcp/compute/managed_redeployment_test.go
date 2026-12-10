package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func TestManagedTargetRedeploysAfterConfirmedDeletion(t *testing.T) {
	for _, test := range []struct {
		name        string
		changedSpec bool
	}{
		{name: "same spec"},
		{name: "changed spec", changedSpec: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			const operation = "render_pdf"
			spec := managedFixtureSpec(41, "test/worker@sha256:"+strings.Repeat("a", 64))
			spec.Mode = "direct"
			spec.Serving = &managedServing{Port: 8080, HealthPort: 8080, HealthPath: "/ready", Operation: operation}
			nextSpec := spec
			newOwner := testOwner
			if test.changedSpec {
				nextSpec.IdleTimeout = 45
				// A currently authorized installation can reuse a deleted name.
				newOwner = &sdk.Caller{ProjectID: testProject, AppName: testOwner.AppName, AppInstallID: testOwner.AppInstallID + 10}
			}

			catalog := append(managementCatalog(), sdk.RuntimeCatalogIntegrationTool{
				Name: operation, InputSchema: map[string]any{
					validatedHostnameCapability: true, "properties": map[string]any{"endpointId": true},
				},
			})
			var mu sync.Mutex
			var creates int
			var requests []string
			endpoints := map[string]map[string]any{}
			var deleteUncertain, deletionConfirmed bool
			platform := runpodTestPlatform{catalog: catalog, execute: func(_ context.Context, _ int64, call string, args map[string]any) (*sdk.ExecuteResult, error) {
				mu.Lock()
				defer mu.Unlock()
				endpoint, _ := args["endpointId"].(string)
				switch call {
				case "create_endpoint":
					creates++
					id := fmt.Sprintf("endpoint-%d", creates)
					args["id"] = id
					endpoints[id] = args
					return managedJSON(args)
				case "get_endpoint":
					if endpoints[endpoint] == nil || (endpoint == "endpoint-1" && deletionConfirmed) {
						return runpodReply(404, `{}`)
					}
					if endpoint == "endpoint-1" && deleteUncertain {
						return runpodReply(503, `{}`)
					}
					return managedJSON(endpoints[endpoint])
				case "delete_endpoint":
					// The provider accepts deletion but the next read is inconclusive.
					deleteUncertain = true
					return runpodReply(204, "")
				case "list_endpoint_workers":
					return runpodReply(200, `{"summary":{"running":0},"workers":[]}`)
				case operation:
					if endpoints[endpoint] == nil || (endpoint == "endpoint-1" && deletionConfirmed) {
						return nil, errors.New("submitted to an absent endpoint")
					}
					requests = append(requests, endpoint)
					return managedJSON(map[string]string{"rendered_by": endpoint})
				default:
					return nil, fmt.Errorf("unexpected RunPod operation %s", call)
				}
			}}
			a, app, _ := newRunPodTestApp(t, managedConfig(testProject, spec), platform)
			firstCaller := sdk.WithCaller(t.Context(), testOwner)
			nextCaller := sdk.WithCaller(t.Context(), newOwner)
			targetArg := map[string]any{"target": spec.Name}
			nextArgs := map[string]any{"spec": nextSpec}
			submit := func(caller context.Context, key, endpoint string) *ComputeJob {
				t.Helper()
				result, err := a.toolSubmit(caller, app, map[string]any{
					"kind": "invoke", "target": spec.Name, "input": map[string]any{"document_id": "doc-42"},
					"idempotency_key": key, "wait_ms": 1000,
				})
				if err != nil {
					t.Fatal(err)
				}
				job := result.(map[string]any)["job"].(*ComputeJob)
				if job.Status != statusOK || string(job.Result) != fmt.Sprintf(`{"rendered_by":%q}`, endpoint) {
					t.Fatalf("unexpected result for %s: %+v", endpoint, job)
				}
				return job
			}

			first := testApplyTarget(t, a, app, testOwner, spec)
			tickManaged(t, a, app, first.ID)
			first = tickManaged(t, a, app, first.ID)
			if first.State != "ready" || first.providerID == "" {
				t.Fatalf("first deployment: %+v", first)
			}
			firstJob := submit(firstCaller, "before-deletion", first.providerID)

			if _, err := a.toolTargetDelete(firstCaller, app, targetArg); err != nil {
				t.Fatal(err)
			}
			if retiring := tickManaged(t, a, app, first.ID); retiring.State != "deleting" {
				t.Fatalf("expected unconfirmed deletion: %+v", retiring)
			}
			if _, err := a.toolTargetApply(firstCaller, app, nextArgs); !errors.Is(err, errTargetRetiring) {
				t.Fatalf("expected name to stay reserved during deletion, got %v", err)
			}
			if _, err := a.toolTargetApply(firstCaller, app, map[string]any{"spec": spec}); !errors.Is(err, errTargetRetiring) {
				t.Fatalf("expected original spec to stay reserved during deletion, got %v", err)
			}
			if unclear := tickManaged(t, a, app, first.ID); unclear.State != "deleting" || unclear.Error == "" {
				t.Fatalf("expected deletion to stay pending after an inconclusive provider read: %+v", unclear)
			}
			if _, err := a.toolTargetApply(firstCaller, app, nextArgs); !errors.Is(err, errTargetRetiring) {
				t.Fatalf("uncertain provider result released the name: %v", err)
			}
			mu.Lock()
			countWhileRetiring := creates
			deletionConfirmed = true
			mu.Unlock()
			if countWhileRetiring != 1 {
				t.Fatalf("provider created %d endpoints while the name was reserved", countWhileRetiring)
			}
			if deleted := tickManaged(t, a, app, first.ID); deleted.State != "deleted" || deleted.providerID != first.providerID {
				t.Fatalf("expected confirmed deletion with original identity: %+v", deleted)
			}
			// Name-based polling can still see the last deletion until the new apply.
			gone, err := a.toolTargetGet(firstCaller, app, targetArg)
			if err != nil || gone.(managedTarget).State != "deleted" {
				t.Fatalf("deletion polling returned %v (%v)", gone, err)
			}

			if test.changedSpec {
				other := spec
				other.Name = "occupy-project-quota"
				filler := testApplyTarget(t, a, app, testOwner, other)
				if _, err := a.toolTargetApply(nextCaller, app, nextArgs); err == nil || !strings.Contains(err.Error(), "target limit") {
					t.Fatalf("reused name bypassed the project quota: %v", err)
				}
				if _, err := a.toolTargetDelete(firstCaller, app, map[string]any{"target": other.Name}); err != nil {
					t.Fatal(err)
				}
				tickManaged(t, a, app, filler.ID)
			}

			type applyResult struct {
				target any
				err    error
			}
			start := make(chan struct{})
			applies := make(chan applyResult, 2)
			for range 2 {
				go func() {
					<-start
					result, err := a.toolTargetApply(nextCaller, app, nextArgs)
					applies <- applyResult{result, err}
				}()
			}
			close(start)
			var next managedTarget
			for range 2 {
				result := <-applies
				if result.err != nil {
					t.Fatal(result.err)
				}
				current := result.target.(managedTarget)
				if current.ID == first.ID || current.State != "pending" || (next.ID != 0 && current.ID != next.ID) {
					t.Fatalf("applies did not converge on one new deployment: %+v, %+v", next, current)
				}
				next = current
			}
			if (next.RequestedRevision != first.RequestedRevision) != test.changedSpec {
				t.Fatalf("unexpected revision after redeploy: %s to %s", first.RequestedRevision, next.RequestedRevision)
			}

			tickManaged(t, a, app, next.ID)
			tickManaged(t, a, app, next.ID)
			result, err := a.toolTargetGet(nextCaller, app, targetArg)
			if err != nil {
				t.Fatal(err)
			}
			ready := result.(managedTarget)
			if ready.ID != next.ID || ready.State != "ready" || ready.providerID == "" || ready.providerID == first.providerID ||
				ready.providerName == first.providerName || ready.DeployedRevision != next.RequestedRevision ||
				ready.Effective == nil || ready.Effective.IdleTimeout != nextSpec.IdleTimeout {
				t.Fatalf("unexpected redeployment: %+v", ready)
			}
			secondJob := submit(nextCaller, "after-deletion", ready.providerID)
			if secondJob.ID == firstJob.ID {
				t.Fatal("new submission reused the historical job ID")
			}
			if replay := submit(firstCaller, "before-deletion", first.providerID); replay.ID != firstJob.ID {
				t.Fatalf("idempotent retry returned job %d, want %d", replay.ID, firstJob.ID)
			}
			original, err := a.toolGet(firstCaller, app, map[string]any{"id": firstJob.ID})
			if err != nil {
				t.Fatal(err)
			}
			job := original.(map[string]any)["job"].(*ComputeJob)
			if string(job.Result) != string(firstJob.Result) || job.Status != statusOK {
				t.Fatalf("original job changed: %+v", job)
			}
			for jobID, expected := range map[int64]managedTarget{firstJob.ID: first, secondJob.ID: ready} {
				var targetID int64
				var endpoint string
				err := app.AppDB().QueryRow(`SELECT managed_target_id,endpoint_id FROM compute_invocations WHERE job_id=?`, jobID).Scan(&targetID, &endpoint)
				if err != nil || targetID != expected.ID || endpoint != expected.providerID {
					t.Fatalf("job %d route = %d / %s (err: %v), want %d / %s", jobID, targetID, endpoint, err, expected.ID, expected.providerID)
				}
			}
			history, err := scanManaged(app.AppDB().QueryRow(managedSelect+` WHERE id=?`, first.ID))
			if err != nil || history.State != "deleted" || history.providerID != first.providerID {
				t.Fatalf("lost deployment history: %+v (%v)", history, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if creates != 2 || len(requests) != 2 || requests[0] != first.providerID || requests[1] != ready.providerID {
				t.Fatalf("provider creates=%d, requests=%v", creates, requests)
			}
		})
	}
}

func TestManagedTargetNameReuseMigrationPreservesInvocationLinks(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:?_pragma=foreign_keys(on)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, migration := range []string{"001_init.sql", "002_isolated_execution.sql", "003_runpod.sql",
		"004_worker_routes.sql", "005_managed_targets.sql", "006_direct_invocations.sql"} {
		applyComputeMigration(t, db, migration)
	}
	spec := managedFixtureSpec(41, "test/worker@sha256:"+strings.Repeat("a", 64))
	if _, err := db.Exec(`INSERT INTO compute_managed_targets
		(id,project_id,name,owner_install_id,connection_id,provider_name,provider_id,requested_spec,requested_revision,state,delete_requested)
		VALUES (10,?,?,7,41,'old-name','old-endpoint',?,'revision','deleted',1)`, testProject, spec.Name, string(mustTestJSON(spec))); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO compute_jobs(id,project_id,executor,kind,command,status,target)
		VALUES (25,?,'runpod','invoke','','ok',?)`, testProject, spec.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO compute_invocations
		(job_id,connection_id,endpoint_id,in_flight_limit,request_hash,queue_deadline_ms,managed_target_id,result_json)
		VALUES (25,41,'old-endpoint',1,'request',0,10,'{"done":true}')`); err != nil {
		t.Fatal(err)
	}

	applyComputeMigration(t, db, "007_managed_target_name_reuse.sql")
	applyComputeMigration(t, db, "008_private_jobs.sql")
	var targetID, fkEnabled int
	var endpoint, result string
	if err := db.QueryRow(`SELECT i.managed_target_id,t.provider_id,i.result_json
		FROM compute_invocations i JOIN compute_managed_targets t ON t.id=i.managed_target_id WHERE i.job_id=25`).Scan(&targetID, &endpoint, &result); err != nil {
		t.Fatal(err)
	}
	if targetID != 10 || endpoint != "old-endpoint" || result != `{"done":true}` {
		t.Fatalf("migration changed the original invocation: %d / %s / %s", targetID, endpoint, result)
	}
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&fkEnabled); err != nil || fkEnabled != 1 {
		t.Fatalf("foreign key enforcement = %d (err: %v)", fkEnabled, err)
	}
	if _, err := db.Exec("UPDATE compute_invocations SET managed_target_id=999 WHERE job_id=25"); err == nil {
		t.Fatal("migration lost managed invocation foreign key enforcement")
	}
	const insert = `INSERT INTO compute_managed_targets
		(project_id,name,owner_install_id,connection_id,provider_name,requested_spec,requested_revision)
		VALUES (?,?,7,41,?,?,'revision')`
	if _, err := db.Exec(insert, testProject, spec.Name, "current-name", string(mustTestJSON(spec))); err != nil {
		t.Fatalf("historical record blocked a new deployment: %v", err)
	}
	if _, err := db.Exec(insert, testProject, spec.Name, "duplicate-name", string(mustTestJSON(spec))); err == nil {
		t.Fatal("database accepted two current deployments for the same project and name")
	}
}
