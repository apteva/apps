package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

type bootRecoveryRuntime struct {
	mu       sync.Mutex
	adoptErr error
	startErr error
	starts   []ReleaseSpec
}

func (r *bootRecoveryRuntime) Start(spec ReleaseSpec) (*RunningRelease, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts = append(r.starts, spec)
	if r.startErr != nil {
		return nil, r.startErr
	}
	return &RunningRelease{
		ReleaseID: spec.ReleaseID,
		Port:      spec.Port,
		PID:       900000 + int(spec.ReleaseID),
		stopCh:    make(chan struct{}),
	}, nil
}

func (r *bootRecoveryRuntime) Stop(*RunningRelease) error { return nil }

func (r *bootRecoveryRuntime) Adopt(releaseID int64, pid, port int) (*RunningRelease, error) {
	if r.adoptErr != nil {
		return nil, r.adoptErr
	}
	return &RunningRelease{
		ReleaseID: releaseID,
		Port:      port,
		PID:       pid,
		stopCh:    make(chan struct{}),
	}, nil
}

func (r *bootRecoveryRuntime) LogPath(releaseID int64) string {
	return filepath.Join("releases", itoa(int(releaseID)), "runtime.log")
}

func (r *bootRecoveryRuntime) started() []ReleaseSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ReleaseSpec(nil), r.starts...)
}

func TestReconcileReleasesRecoversCurrentOrphanFromExactBuild(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	setBootRecoveryGlobalCtx(t, ctx)

	port := availableTestPort(t)
	runtime := &bootRecoveryRuntime{adoptErr: errors.New("process gone")}
	app := &App{
		dataDir:          writableTempDir(t),
		runtime:          runtime,
		registry:         NewSupervisorRegistry(),
		portRangeStart:   port,
		portRangeEnd:     port,
		autoRestartState: map[int64]autoRestartInfo{},
	}
	d, env := createBootRecoveryDeployment(t, ctx)
	releasedBuild := createBootRecoveryBuild(t, ctx, app.dataDir, d.ID, env.ID, "released")
	newerBuild := createBootRecoveryBuild(t, ctx, app.dataDir, d.ID, env.ID, "not-promoted")
	orphan := createBootRecoveryRelease(t, ctx, d.ID, env.ID, releasedBuild.ID, port)

	if err := app.reconcileReleases(); err != nil {
		t.Fatal(err)
	}

	old, err := dbGetRelease(ctx.AppDB(), orphan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if old.Status != "stopped" || old.Error != "supervisor restarted; process did not survive" {
		t.Fatalf("orphan = %+v", old)
	}
	releases, err := dbListReleasesForEnv(ctx.AppDB(), d.ID, env.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 2 {
		t.Fatalf("got %d releases, want orphan + replacement", len(releases))
	}
	replacement := releases[0]
	if replacement.ID == orphan.ID || replacement.BuildID != releasedBuild.ID || replacement.Status != "starting" {
		t.Fatalf("replacement = %+v, want exact build %d in starting", replacement, releasedBuild.ID)
	}
	if replacement.BuildID == newerBuild.ID {
		t.Fatalf("boot recovery selected newer unpromoted build %d", newerBuild.ID)
	}
	starts := runtime.started()
	if len(starts) != 1 || starts[0].ArtifactDir != releasedBuild.ArtifactPath {
		t.Fatalf("starts = %+v", starts)
	}
	freshEnv, err := dbGetEnvironment(ctx.AppDB(), env.ID)
	if err != nil {
		t.Fatal(err)
	}
	if freshEnv.CurrentReleaseID == nil || *freshEnv.CurrentReleaseID != orphan.ID {
		t.Fatalf("current release changed before health verification: %v", freshEnv.CurrentReleaseID)
	}
	if !hasReleaseEvent(t, ctx, orphan.ID, "boot_recovery_started") {
		t.Fatal("missing boot_recovery_started event")
	}
}

func TestRecoverBootOrphanSkipsStaleNonCurrentRelease(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	setBootRecoveryGlobalCtx(t, ctx)
	runtime := &bootRecoveryRuntime{}
	app := &App{runtime: runtime, registry: NewSupervisorRegistry()}
	d, env := createBootRecoveryDeployment(t, ctx)
	b := createBootRecoveryBuild(t, ctx, t.TempDir(), d.ID, env.ID, "released")
	stale := createBootRecoveryRelease(t, ctx, d.ID, env.ID, b.ID, availableTestPort(t))
	current, err := dbCreateReleaseForEnv(ctx.AppDB(), d.ID, env.ID, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := dbSetEnvironmentCurrentRelease(ctx.AppDB(), env.ID, &current.ID); err != nil {
		t.Fatal(err)
	}

	recovered, err := app.recoverBootOrphan(stale)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != nil || len(runtime.started()) != 0 {
		t.Fatalf("stale release recovered: %+v starts=%+v", recovered, runtime.started())
	}
}

func TestRecoverBootOrphanLeavesStoppedWhenArtifactMissing(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	setBootRecoveryGlobalCtx(t, ctx)
	runtime := &bootRecoveryRuntime{}
	app := &App{runtime: runtime, registry: NewSupervisorRegistry()}
	d, env := createBootRecoveryDeployment(t, ctx)
	b, err := dbCreateBuildForEnv(ctx.AppDB(), d.ID, env.ID, "static", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := dbUpdateBuild(ctx.AppDB(), b.ID, map[string]any{
		"status": "succeeded", "artifact_path": filepath.Join(t.TempDir(), "missing"),
	}); err != nil {
		t.Fatal(err)
	}
	orphan := createBootRecoveryRelease(t, ctx, d.ID, env.ID, b.ID, availableTestPort(t))
	if err := dbUpdateRelease(ctx.AppDB(), orphan.ID, map[string]any{"status": "stopped"}); err != nil {
		t.Fatal(err)
	}
	if err := dbReleasePortLease(ctx.AppDB(), orphan.Port); err != nil {
		t.Fatal(err)
	}

	recovered, err := app.recoverBootOrphan(orphan)
	if err == nil || recovered != nil {
		t.Fatalf("recovered=%+v err=%v, want unavailable-artifact failure", recovered, err)
	}
	if len(runtime.started()) != 0 {
		t.Fatalf("runtime started with missing artifact: %+v", runtime.started())
	}
	if !hasReleaseEvent(t, ctx, orphan.ID, "boot_recovery_failed") {
		t.Fatal("missing boot_recovery_failed event")
	}
}

func TestRecoverBootOrphanKeepsIngressPendingWhenStartFails(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	setBootRecoveryGlobalCtx(t, ctx)
	port := availableTestPort(t)
	runtime := &bootRecoveryRuntime{startErr: errors.New("exec failed")}
	app := &App{
		runtime: runtime, registry: NewSupervisorRegistry(),
		portRangeStart: port, portRangeEnd: port,
	}
	d, env := createBootRecoveryDeployment(t, ctx)
	b := createBootRecoveryBuild(t, ctx, t.TempDir(), d.ID, env.ID, "released")
	orphan := createBootRecoveryRelease(t, ctx, d.ID, env.ID, b.ID, port)
	if err := dbUpdateRelease(ctx.AppDB(), orphan.ID, map[string]any{"status": "stopped"}); err != nil {
		t.Fatal(err)
	}
	if err := dbReleasePortLease(ctx.AppDB(), orphan.Port); err != nil {
		t.Fatal(err)
	}

	recovered, err := app.recoverBootOrphan(orphan)
	if err == nil || recovered != nil {
		t.Fatalf("recovered=%+v err=%v, want start failure", recovered, err)
	}
	releases, err := dbListReleasesForEnv(ctx.AppDB(), d.ID, env.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 2 || releases[0].Status != "failed" {
		t.Fatalf("releases = %+v, want failed replacement", releases)
	}
	freshEnv, err := dbGetEnvironment(ctx.AppDB(), env.ID)
	if err != nil {
		t.Fatal(err)
	}
	if freshEnv.CurrentReleaseID == nil || *freshEnv.CurrentReleaseID != orphan.ID {
		t.Fatalf("current release changed after failed recovery: %v", freshEnv.CurrentReleaseID)
	}
	if !hasReleaseEvent(t, ctx, orphan.ID, "boot_recovery_failed") {
		t.Fatal("missing boot_recovery_failed event")
	}
}

func setBootRecoveryGlobalCtx(t *testing.T, ctx *sdk.AppCtx) {
	t.Helper()
	old := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = old })
}

func createBootRecoveryDeployment(t *testing.T, ctx *sdk.AppCtx) (*Deployment, *DeploymentEnvironment) {
	t.Helper()
	d, err := dbCreateDeployment(ctx.AppDB(), "p1", CreateDeploymentInput{
		Name: "site", SourceKind: "local", SourceRef: "/src", Framework: "static",
	})
	if err != nil {
		t.Fatal(err)
	}
	env, err := dbEnsureProductionEnvironment(ctx.AppDB(), d)
	if err != nil {
		t.Fatal(err)
	}
	return d, env
}

func createBootRecoveryBuild(t *testing.T, ctx *sdk.AppCtx, dataDir string, deploymentID, environmentID int64, marker string) *Build {
	t.Helper()
	b, err := dbCreateBuildForEnv(ctx.AppDB(), deploymentID, environmentID, "static", "")
	if err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(dataDir, "builds", itoa(int(b.ID)), "dist")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "index.html"), []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := dbUpdateBuild(ctx.AppDB(), b.ID, map[string]any{
		"status": "succeeded", "artifact_path": dist,
	}); err != nil {
		t.Fatal(err)
	}
	out, err := dbGetBuild(ctx.AppDB(), b.ID)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func createBootRecoveryRelease(t *testing.T, ctx *sdk.AppCtx, deploymentID, environmentID, buildID int64, port int) *Release {
	t.Helper()
	rel, err := dbCreateReleaseForEnv(ctx.AppDB(), deploymentID, environmentID, buildID)
	if err != nil {
		t.Fatal(err)
	}
	if err := dbUpdateRelease(ctx.AppDB(), rel.ID, map[string]any{
		"status": "live", "port": port, "pid": 899999,
	}); err != nil {
		t.Fatal(err)
	}
	if err := dbSetEnvironmentCurrentRelease(ctx.AppDB(), environmentID, &rel.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := dbAcquirePortLease(ctx.AppDB(), port, rel.ID); err != nil || !ok {
		t.Fatalf("port lease: ok=%v err=%v", ok, err)
	}
	out, err := dbGetRelease(ctx.AppDB(), rel.ID)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func availableTestPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func hasReleaseEvent(t *testing.T, ctx *sdk.AppCtx, releaseID int64, kind string) bool {
	t.Helper()
	var count int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM release_events WHERE release_id = ? AND kind = ?`, releaseID, kind).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count > 0
}

func TestPromotedStagingBuildRecoversWithProductionConfig(t *testing.T) {
	a, ctx, d, prod, _ := auditApp(t)
	db := ctx.AppDB()
	if err := dbUpdateEnvironment(db, prod.ID, map[string]any{"env_json": `{"MODE":"production"}`, "start_cmd": "prod-start"}); err != nil {
		t.Fatal(err)
	}
	stage, err := dbCreateEnvironment(db, d.ID, CreateEnvironmentInput{Name: "staging", EnvJSON: `{"MODE":"staging"}`, StartCmd: "stage-start"})
	if err != nil {
		t.Fatal(err)
	}
	b := createBootRecoveryBuild(t, ctx, a.dataDir, d.ID, stage.ID, "promoted")
	out, err := a.toolPromote(ctx, map[string]any{"_project_id": "p1", "name": d.Name, "source_environment": "staging", "target_environment": "production"})
	if err != nil {
		t.Fatal(err)
	}
	r := out.(map[string]any)["release"].(*Release)
	a.promoteToLive(r.ID, r.PID, r.Port)
	createBootRecoveryBuild(t, ctx, a.dataDir, d.ID, stage.ID, "unapproved")
	// The production release's frozen configuration wins over pending edits.
	if err := dbUpdateEnvironment(db, prod.ID, map[string]any{"start_cmd": "pending-edit"}); err != nil {
		t.Fatal(err)
	}
	restarted := &bootRecoveryRuntime{adoptErr: errors.New("supervisor restarted")}
	next := &App{dataDir: a.dataDir, runtime: restarted, registry: NewSupervisorRegistry(), portRangeStart: r.Port, portRangeEnd: r.Port}
	if err := next.reconcileReleases(); err != nil {
		t.Fatal(err)
	}
	starts := restarted.started()
	if len(starts) != 1 || starts[0].EnvironmentID != prod.ID || starts[0].ArtifactDir != b.ArtifactPath || starts[0].Env["MODE"] != "production" || starts[0].StartCmd != "prod-start" {
		t.Fatalf("recovered %+v", starts)
	}
	fresh, _ := dbGetEnvironment(db, prod.ID)
	if fresh.CurrentReleaseID == nil || *fresh.CurrentReleaseID != r.ID {
		t.Fatalf("premature promotion: %+v", fresh)
	}
}

func TestRecoveryRejectsForeignDeploymentBuild(t *testing.T) {
	a, ctx, d, e, rt := auditApp(t)
	other, err := dbCreateDeployment(ctx.AppDB(), "p2", CreateDeploymentInput{Name: "foreign", SourceKind: "local", SourceRef: "/other"})
	if err != nil {
		t.Fatal(err)
	}
	b := createBootRecoveryBuild(t, ctx, a.dataDir, other.ID, 0, "foreign")
	rel := createBootRecoveryRelease(t, ctx, d.ID, e.ID, b.ID, a.portRangeStart)
	if _, err := a.recoverBootOrphan(rel); err == nil || len(rt.started()) != 0 {
		t.Fatalf("foreign build accepted: %v", err)
	}
}

func healthJSON(t *testing.T, a *App, ctx *sdk.AppCtx, project string) string {
	t.Helper()
	v, err := a.toolHealth(ctx, map[string]any{"_project_id": project})
	if err != nil {
		t.Fatal(err)
	}
	return mustJSON(v.(map[string]any)["unhealthy"])
}

func TestRecoveryHealthBackoffAndStop(t *testing.T) {
	a, ctx, d, e, rt := auditApp(t)
	b := createBootRecoveryBuild(t, ctx, a.dataDir, d.ID, e.ID, "released")
	rel := createBootRecoveryRelease(t, ctx, d.ID, e.ID, b.ID, a.portRangeStart)
	rt.adoptErr = errors.New("gone")
	rt.startErr = errors.New("exec failed")
	if err := a.reconcileReleases(); err != nil {
		t.Fatal(err)
	}
	if got := healthJSON(t, a, ctx, "p1"); !strings.Contains(got, `"status":"stopped"`) || !strings.Contains(got, "exec failed") {
		t.Fatal(got)
	}
	key := autoRestartStateKey(d.ID, e.ID)
	tick := func() {
		t.Helper()
		if err := a.retryRecoveries(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < autoRestartMaxAttempts; i++ {
		tick()
		if n := len(rt.started()); n != i+1 {
			t.Fatalf("premature retry %d", n)
		}
		st := a.autoRestartState[key]
		st.LastAt = time.Now().Add(-(5 * time.Second << i))
		a.autoRestartState[key] = st
		tick()
	}
	tick()
	if got := healthJSON(t, a, ctx, "p1"); !strings.Contains(got, "auto_restart_paused") || !strings.Contains(got, "exec failed") || len(rt.started()) != 4 {
		t.Fatal(got, len(rt.started()))
	}
	if err := a.setIntent(effectiveDeploymentForEnvironment(d, e), "stopped", 0); err != nil {
		t.Fatal(err)
	}
	a.resetAutoRestart(d.ID, e.ID)
	tick()
	if got := healthJSON(t, a, ctx, "p1"); got != "[]" || len(rt.started()) != 4 {
		t.Fatalf("operator stop for %d ignored: %s", rel.ID, got)
	}
}

func TestRetryRecoversStoppedPromotedReleaseAfterUpgrade(t *testing.T) {
	a, ctx, d, prod, rt := auditApp(t)
	db := ctx.AppDB()
	stage, err := dbCreateEnvironment(db, d.ID, CreateEnvironmentInput{Name: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	b := createBootRecoveryBuild(t, ctx, a.dataDir, d.ID, stage.ID, "previous")
	orphan := createBootRecoveryRelease(t, ctx, d.ID, prod.ID, b.ID, a.portRangeStart)
	if err := a.setIntent(effectiveDeploymentForEnvironment(d, prod), "running", orphan.ID); err != nil {
		t.Fatal(err)
	}
	a.markStopped(orphan.ID)
	createBootRecoveryBuild(t, ctx, a.dataDir, d.ID, prod.ID, "never released")
	for range 2 {
		if err := a.retryRecoveries(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	starts := rt.started()
	if len(starts) != 1 || starts[0].ArtifactDir != b.ArtifactPath || starts[0].EnvironmentID != prod.ID {
		t.Fatalf("starts %+v", starts)
	}
	r, err := dbGetRelease(db, starts[0].ReleaseID)
	if err != nil {
		t.Fatal(err)
	}
	a.promoteToLive(r.ID, r.PID, r.Port)
	if got := healthJSON(t, a, ctx, "p1"); got != "[]" {
		t.Fatal(got)
	}
}
