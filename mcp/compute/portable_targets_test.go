package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

const (
	portableTarget = "document-render"
	portableInput  = `{"document_id":"doc-42","format":"pdf"}`
	portableResult = `{"artifact":"rendered/doc-42.pdf","format":"pdf"}`
)

type portablePlatform struct {
	runpodTestPlatform
	openTunnel func() int
}

func (p portablePlatform) WhoAmI() (*sdk.InstallIdentity, error) {
	identity, err := p.runpodTestPlatform.WhoAmI()
	identity.Bindings["instances"] = float64(51)
	return identity, err
}

func (p portablePlatform) CallAppResultContext(_ context.Context, app, tool string, args map[string]any, out any) error {
	if app != "instances" || tool != "instance_open_tunnel" || args["id"] != int64(91) || args["target_port"] != 8090 || args["_project_id"] != testProject {
		return fmt.Errorf("unexpected tunnel request: %s %s %v", app, tool, args)
	}
	return mockJSON(out, fmt.Sprintf(`{"id":91,"target_port":8090,"local_host":"127.0.0.1","local_port":%d}`, p.openTunnel()))
}

func runPortableTestApp(t *testing.T, config map[string]string, platform portablePlatform) (*App, *sdk.AppCtx, *tk.EmitRecorder) {
	t.Helper()
	emitter := tk.NewEmitRecorder()
	app := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProject), tk.WithConfig(config), tk.WithPlatform(platform), tk.WithEmitter(emitter))
	return mountPortableTestApp(t, app), app, emitter
}

func mountPortableTestApp(t *testing.T, app *sdk.AppCtx) *App {
	t.Helper()
	a := &App{}
	if err := a.OnMount(app); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.OnUnmount(app); err != nil {
			t.Error(err)
		}
	})
	return a
}

func portableArgs(key string) map[string]any {
	return map[string]any{"kind": "invoke", "target": portableTarget, "input": map[string]any{"document_id": "doc-42", "format": "pdf"},
		"idempotency_key": key, "timeout_s": 120, "wait_ms": 2000}
}

func httpTarget(origin string) string {
	return fmt.Sprintf(`[{"name":"document-render","executor":"http","url":%q,"path":"/render/","allowed_apps":["media"]}]`, origin)
}

func verifyWorkerRequest(t *testing.T, r *http.Request, wantPath, token string) string {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil || string(body) != portableInput || r.Method != http.MethodPost || r.URL.Path != wantPath || r.Header.Get("Content-Type") != "application/json" {
		t.Errorf("unexpected worker request: %s %s %s (%v)", r.Method, r.URL, body, err)
	}
	id := r.Header.Get("X-Apteva-Invocation-ID")
	deadline, err := strconv.ParseInt(r.Header.Get("X-Apteva-Deadline-Ms"), 10, 64)
	if id == "" || r.Header.Get("Idempotency-Key") != id || err != nil || deadline <= time.Now().UnixMilli() {
		t.Error("worker request is missing a stable invocation ID or deadline")
	}
	if r.Header.Get("Authorization") != token {
		t.Error("worker request has incorrect authorization")
	}
	return id
}

func TestPortableInvokeAcrossBackends(t *testing.T) {
	var workerCalls, tunnelCalls, runpodCalls atomic.Int32
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workerCalls.Add(1)
		verifyWorkerRequest(t, r, "/render/", "Bearer test-worker-token")
		_, _ = io.WriteString(w, portableResult)
	}))
	t.Cleanup(worker.Close)
	workerPort := worker.Listener.Addr().(*net.TCPAddr).Port
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	oldPort := closed.Addr().(*net.TCPAddr).Port
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	platform := portablePlatform{
		runpodTestPlatform: runpodTestPlatform{project: testProject, execute: func(_ context.Context, id int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
			runpodCalls.Add(1)
			input, _ := args["input"].(json.RawMessage)
			if id != 41 || tool != "run_endpoint_async" || args["endpointId"] != "render-gpu" || args["_project_id"] != testProject || string(input) != portableInput {
				t.Errorf("unexpected RunPod request: %d %s %v", id, tool, args)
			}
			return runpodReply(200, `{"id":"render-one","status":"COMPLETED","output":`+portableResult+`}`)
		}},
		openTunnel: func() int {
			if tunnelCalls.Add(1) == 1 {
				return oldPort
			}
			return workerPort
		},
	}
	a, app, emitter := runPortableTestApp(t, map[string]string{
		"local_enabled": "false", "worker_credentials": fmt.Sprintf(`{%q:{"render":"test-worker-token"}}`, testProject),
	}, platform)
	targets := []struct{ executor, config string }{
		{httpExecutor, fmt.Sprintf(`[{"name":"document-render","executor":"http","url":%q,"path":"/render/","credential_ref":"render","allowed_apps":["media"]}]`, worker.URL)},
		{instancesExecutor, `[{"name":"document-render","executor":"instances","instance_id":91,"target_port":8090,"path":"/render/","credential_ref":"render","allowed_apps":["media"]}]`},
		{runpodExecutor, `[{"name":"document-render","executor":"runpod","connection_id":41,"endpoint_id":"render-gpu","allowed_apps":["media"]}]`},
	}
	for _, target := range targets {
		app.Config()["targets"] = target.config
		job := submitInvoke(t, a, app, portableArgs(target.executor))
		data, err := a.toolGet(sdk.WithCaller(t.Context(), testOwner), app, map[string]any{"id": job.ID})
		if err != nil {
			t.Fatal(err)
		}
		got := data.(map[string]any)["job"].(*ComputeJob)
		if got.Status != statusOK || got.Executor != target.executor || string(got.Result) != portableResult {
			t.Fatalf("unexpected %s result: %+v", target.executor, got)
		}
		route, err := loadInvocation(app.AppDB(), job.ID)
		if err != nil || (target.executor != runpodExecutor && (route.credentialRef != "render" || route.invocationID == "")) ||
			(target.executor == instancesExecutor && (route.instancesInstallID != 51 || route.instanceID != 91 || route.targetPort != 8090)) {
			t.Fatalf("invalid persisted route: %+v (%v)", route, err)
		}
	}
	if workerCalls.Load() != 2 || tunnelCalls.Load() != 2 || runpodCalls.Load() != 1 || len(emitter.EventsByTopic("compute.completed")) != 3 {
		t.Fatalf("unexpected calls: HTTP=%d tunnel=%d RunPod=%d", workerCalls.Load(), tunnelCalls.Load(), runpodCalls.Load())
	}

	app.Config()["targets"] = targets[1].config
	for _, caller := range []*sdk.Caller{
		{ProjectID: "different-project", AppInstallID: 8, AppName: "media"},
		{ProjectID: testProject, AppInstallID: 9, AppName: "unlisted"},
	} {
		if _, err := a.toolSubmit(sdk.WithCaller(t.Context(), caller), app, portableArgs("unauthorized")); err == nil {
			t.Fatalf("submitting to an unauthorized target succeeded: %+v", caller)
		}
	}
	for _, key := range []string{"url", "instances_install_id", "credential_ref"} {
		args := portableArgs("caller-route")
		args[key] = "caller-supplied route"
		if _, err := a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), app, args); err == nil {
			t.Fatalf("caller supplied routing field %q", key)
		}
	}
}

func TestWorkerRepointPreservesActiveJobAndReplay(t *testing.T) {
	entered := make(chan string, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var originalCalls, replacementCalls atomic.Int32
	original := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if originalCalls.Add(1) == 1 {
			entered <- verifyWorkerRequest(t, r, "/render/", "")
		}
		<-release
		_, _ = io.WriteString(w, portableResult)
	}))
	t.Cleanup(original.Close)
	replacement := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replacementCalls.Add(1)
		verifyWorkerRequest(t, r, "/render/", "")
		_, _ = io.WriteString(w, `{"artifact":"replacement.pdf","format":"pdf"}`)
	}))
	t.Cleanup(replacement.Close)
	a, app, emitter := runPortableTestApp(t, map[string]string{"targets": httpTarget(original.URL)}, portablePlatform{})
	defer unblock()

	args := portableArgs("pinned")
	args["wait_ms"] = 20
	job := submitInvoke(t, a, app, args)
	if job.Status != statusRunning || job.ID == 0 {
		t.Fatalf("wait_ms did not return an active job: %+v", job)
	}
	var workerID string
	select {
	case workerID = <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("original worker did not receive invocation")
	}
	route, err := loadInvocation(app.AppDB(), job.ID)
	if err != nil || route.origin != original.URL || route.invocationID != workerID {
		t.Fatalf("job did not preserve the original route and worker ID: %+v %v", route, err)
	}
	app.Config()["targets"] = httpTarget(replacement.URL)
	if replay := submitInvoke(t, a, app, args); replay.ID != job.ID || replay.CanCancel {
		t.Fatalf("unexpected replay: %+v", replay)
	}
	if _, err := a.toolCancel(sdk.WithCaller(t.Context(), testOwner), app, map[string]any{"id": job.ID}); !errors.Is(err, errWorkerCancellationUnsupported) {
		t.Fatalf("expected unconfirmed worker cancellation to be refused, got %v", err)
	}
	changed := portableArgs("pinned")
	changed["input"] = map[string]any{"document_id": "doc-99"}
	if _, err := a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), app, changed); err == nil {
		t.Fatal("different input reused the active job's key")
	}
	unblock()
	tickInvocations(t, a, app)
	if originalResult := waitStatus(t, app, job.ID, statusOK); string(originalResult.Result) != portableResult {
		t.Fatalf("original worker result was lost: %+v", originalResult)
	}
	if replacementJob := submitInvoke(t, a, app, portableArgs("new-route")); replacementJob.ID == job.ID || string(replacementJob.Result) != `{"artifact":"replacement.pdf","format":"pdf"}` {
		t.Fatalf("fresh key did not invoke the new destination: %+v", replacementJob)
	}
	if originalCalls.Load() != 1 || replacementCalls.Load() != 1 || len(emitter.EventsByTopic("compute.cancelled")) != 0 {
		t.Fatalf("duplicate invocation or false cancellation: %d %d", originalCalls.Load(), replacementCalls.Load())
	}
}

func TestWorkerLostReplyIsNeverReplayed(t *testing.T) {
	var calls atomic.Int32
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		verifyWorkerRequest(t, r, "/render/", "")
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	t.Cleanup(worker.Close)
	a, app, emitter := runPortableTestApp(t, map[string]string{"targets": httpTarget(worker.URL)}, portablePlatform{})
	job := submitInvoke(t, a, app, portableArgs("lost-reply"))
	if job.Status != statusOutcomeUnknown || job.CanCancel {
		t.Fatalf("lost response should leave an unknown worker outcome: %+v", job)
	}
	tickInvocations(t, a, app)
	if replay := submitInvoke(t, a, app, portableArgs("lost-reply")); replay.ID != job.ID || calls.Load() != 1 {
		t.Fatalf("ambiguous request was replayed: %+v (%d calls)", replay, calls.Load())
	}
	if len(emitter.EventsByTopic("compute.outcome_unknown")) != 1 || len(emitter.EventsByTopic("compute.cancelled")) != 0 {
		t.Fatalf("unexpected events: %+v", emitter.Events())
	}
}

func TestUpgradeFrom030ResumesAcceptedRunPodJob(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "compute.db")
	const legacyID int64 = 29
	const key = "legacy-accepted"
	done := time.Now().Add(time.Hour).UnixMilli()
	func() {
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for _, migration := range []string{"001_init.sql", "002_isolated_execution.sql", "003_runpod.sql"} {
			applyComputeMigration(t, db, migration)
		}
		// The v0.3.0 request hash encoded an omitted timeout as zero.
		fingerprint := sha256.Sum256([]byte(`{"target":"document-render","input":` + portableInput + `,"timeout_s":0,"priority":50,"owner_ref":"","resource_class":"default"}`))
		if _, err := db.Exec(`INSERT INTO compute_jobs(id,project_id,owner_app,owner_install_id,submit_key,executor,kind,command,status,phase,target)
			VALUES (?,?,?,?,?,'runpod','invoke','','running','provider_queued',?)`, legacyID, testProject, testOwner.AppName, testOwner.AppInstallID, key, portableTarget); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO compute_invocations(job_id,connection_id,endpoint_id,in_flight_limit,request_hash,input_json,upstream_id,queue_deadline_ms,upstream_expiry_ms)
			VALUES (?,41,'previous-endpoint',1,?,?,'accepted-before-upgrade',?,?)`, legacyID, hex.EncodeToString(fingerprint[:]), portableInput, done, done); err != nil {
			t.Fatal(err)
		}
	}()

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	applyComputeMigration(t, db, "004_worker_routes.sql")
	applyComputeMigration(t, db, "005_managed_targets.sql")
	applyComputeMigration(t, db, "006_direct_invocations.sql")
	applyComputeMigration(t, db, "007_managed_target_name_reuse.sql")
	applyComputeMigration(t, db, "008_private_jobs.sql")
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifyWorkerRequest(t, r, "/render/", "")
		_, _ = io.WriteString(w, portableResult)
	}))
	t.Cleanup(worker.Close)
	var polls atomic.Int32
	platform := runpodTestPlatform{project: testProject, execute: func(_ context.Context, id int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
		if id != 41 || tool != "get_job_status" || args["endpointId"] != "previous-endpoint" || args["jobId"] != "accepted-before-upgrade" {
			t.Errorf("upgrade changed the upstream route or submitted again: %d %s %v", id, tool, args)
			return nil, errors.New("unexpected RunPod call")
		}
		polls.Add(1)
		return runpodReply(200, `{"id":"accepted-before-upgrade","status":"COMPLETED","output":`+portableResult+`}`)
	}}
	manifest := (&App{}).Manifest()
	app := sdk.NewAppCtxForTest(&manifest, db, sdk.Config{"targets": httpTarget(worker.URL)}, platform, nil).WithProject(testProject)
	a := mountPortableTestApp(t, app)
	args := portableArgs(key)
	delete(args, "timeout_s")
	args["wait_ms"] = 0
	if replay := submitInvoke(t, a, app, args); replay.ID != legacyID || replay.Executor != runpodExecutor || replay.Status != statusRunning {
		t.Fatalf("legacy idempotency key did not survive the upgrade: %+v", replay)
	}
	tickInvocations(t, a, app)
	recovered := waitStatus(t, app, legacyID, statusOK)
	route, err := loadInvocation(db, legacyID)
	if err != nil || polls.Load() != 1 || route.upstreamID != "accepted-before-upgrade" || string(recovered.Result) != portableResult {
		t.Fatalf("failed to resume the legacy job: %+v %+v (%v)", recovered, route, err)
	}
	if fresh := submitInvoke(t, a, app, portableArgs("new-after-upgrade")); fresh.ID == legacyID || fresh.Executor != httpExecutor || string(fresh.Result) != portableResult {
		t.Fatalf("new invocation should use the configured HTTP route: %+v", fresh)
	}
}

func applyComputeMigration(t *testing.T, db *sql.DB, filename string) {
	t.Helper()
	migration, err := os.ReadFile(filepath.Join("migrations", filename))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(migration)); err != nil {
		t.Fatalf("%s: %v", filename, err)
	}
}

func TestRepointedTargetUsesSharedCapacityInPriorityOrder(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		_, _ = io.WriteString(w, portableResult)
	}))
	t.Cleanup(worker.Close)
	platform := portablePlatform{runpodTestPlatform: runpodTestPlatform{project: testProject, execute: func(_ context.Context, _ int64, _ string, _ map[string]any) (*sdk.ExecuteResult, error) {
		return runpodReply(200, `{"id":"lower-priority","status":"COMPLETED","output":`+portableResult+`}`)
	}}}
	a, app, _ := runPortableTestApp(t, nil, platform)
	defer unblock()
	req := invokeRequest{Target: portableTarget, Input: map[string]any{"document_id": "doc-42"}, Priority: 80, Timeout: 30}
	low, err := insertInvocation(app, testOwner, invokeTarget{Name: portableTarget, Executor: runpodExecutor, ConnectionID: 41,
		EndpointID: "render-gpu", InFlightLimit: 1, QueueTimeout: 60}, req, "", "")
	if err != nil {
		t.Fatal(err)
	}
	req.Priority = 10
	high, err := insertInvocation(app, testOwner, invokeTarget{Name: portableTarget, Executor: httpExecutor, Origin: worker.URL,
		Path: "/invoke", InFlightLimit: 1, QueueTimeout: 60}, req, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.dispatchInvocations(t.Context(), app); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("higher priority HTTP job did not claim the shared target slot")
	}
	if lowJob, err := getJob(app.AppDB(), testProject, low.ID, 0, false); err != nil || lowJob.Status != statusQueued {
		t.Fatalf("lower priority RunPod job should still be queued: %+v %v", lowJob, err)
	}
	unblock()
	waitStatus(t, app, high.ID, statusOK)
	tickInvocations(t, a, app)
	waitStatus(t, app, low.ID, statusOK)
}

func TestInstancesCancellationWhilePreparingPreventsWorkerRequest(t *testing.T) {
	preparing := make(chan struct{})
	unblockTunnel := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(unblockTunnel) })
	var workerCalls atomic.Int32
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		workerCalls.Add(1)
		_, _ = io.WriteString(w, portableResult)
	}))
	t.Cleanup(worker.Close)
	platform := portablePlatform{openTunnel: func() int {
		close(preparing)
		<-unblockTunnel
		return worker.Listener.Addr().(*net.TCPAddr).Port
	}}
	a, app, events := runPortableTestApp(t, map[string]string{
		"targets": `[{"name":"document-render","executor":"instances","instance_id":91,"target_port":8090,"allowed_apps":["media"]}]`,
	}, platform)
	defer unblock()
	args := portableArgs("cancel-before-post")
	args["wait_ms"] = 0
	job := submitInvoke(t, a, app, args)
	select {
	case <-preparing:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start preparing its tunnel")
	}
	caller := sdk.WithCaller(t.Context(), testOwner)
	if _, err := a.toolCancel(caller, app, map[string]any{"id": job.ID}); err != nil {
		t.Fatal(err)
	}
	unblock()
	tickInvocations(t, a, app)
	tickInvocations(t, a, app)
	waitStatus(t, app, job.ID, statusCancelled)
	if _, err := a.toolCancel(caller, app, map[string]any{"id": job.ID}); err != nil {
		t.Fatal(err)
	}
	if workerCalls.Load() != 0 || len(events.EventsByTopic("compute.cancelled")) != 1 {
		t.Fatalf("cancelled job was sent or emitted duplicate events: %+v", events.Events())
	}
}
