package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func v090App(t *testing.T, p sdk.PlatformClient) (*sdk.AppCtx, *sql.DB) {
	t.Helper()
	db := testDB(t)
	m := (&App{}).Manifest()
	return sdk.NewAppCtxForTest(&m, db, sdk.Config{}, p, nil), db
}

func addWorkload(t *testing.T, db *sql.DB, w *Workload) *Workload {
	t.Helper()
	if err := insertWorkload(db, w, nil, nil); err != nil {
		t.Fatal(err)
	}
	return w
}

// stubDockerCLI puts a fake docker first on PATH and returns its call log.
func stubDockerCLI(t *testing.T, body string) func() []string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" | tr '\\n' ' ' >> " + shellQuote(log) + "; echo >> " + shellQuote(log) + "\n" + body
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return func() []string {
		raw, _ := os.ReadFile(log)
		return strings.FieldsFunc(string(raw), func(r rune) bool { return r == '\n' })
	}
}

func finishedRun(t *testing.T, db *sql.DB, w *Workload, id string, ago time.Duration) {
	t.Helper()
	at := time.Now().UTC().Add(-ago).Format(time.RFC3339)
	if _, err := db.Exec(`INSERT INTO containers_executions(id,workload_id,project_id,owner_app_install_id,argv_json,timeout_s,status,output,runtime_container_id,runtime_container_name,finished_at)
		VALUES(?,?,?,1,'["x"]',10,'succeeded','out','abc',?,?)`, id, w.ID, w.ProjectID, w.ContainerName, at); err != nil {
		t.Fatal(err)
	}
}

func TestLostConnectionKeepsWorkloadUsable(t *testing.T) {
	app, db := v090App(t, nil)
	w := addWorkload(t, db, testWorkload("wrk_a", "a", StatusRunning))
	a := &App{backend: fakeDockerBackend{inspectErr: errors.New("ssh: connection timed out")}}
	if err := a.probeWorkload(context.Background(), app, db, w.ID); err == nil {
		t.Fatal("probe hid the failure")
	}
	got, _ := getWorkload(db, w.ID)
	if got.Status != StatusRunning || got.HealthStatus != healthUnreachable || !strings.Contains(got.LastError, "timed out") {
		t.Fatalf("after a lost connection: %+v", got)
	}
	a.backend = fakeDockerBackend{inspectErr: errors.New("Error: No such container: containers-a")}
	_ = a.probeWorkload(context.Background(), app, db, w.ID)
	if got, _ = getWorkload(db, w.ID); got.Status != StatusError {
		t.Fatalf("a missing container must be an error, got %s", got.Status)
	}
}

func TestStoppedContainerDoesNotBlockCleanup(t *testing.T) {
	calls := stubDockerCLI(t, "case \"$*\" in *containers-down*) echo 'container is restarting' >&2; exit 1;; esac\n")
	app, db := v090App(t, nil)
	stopped := addWorkload(t, db, testWorkload("wrk_s", "stopped", StatusStopped))
	broken := addWorkload(t, db, testWorkload("wrk_d", "down", StatusRunning))
	live := addWorkload(t, db, testWorkload("wrk_l", "live", StatusRunning))
	for i := 0; i < cleanupBatch+20; i++ {
		finishedRun(t, db, stopped, fmt.Sprintf("exe_s%d", i), 90*time.Hour)
		finishedRun(t, db, broken, fmt.Sprintf("exe_d%d", i), 80*time.Hour)
	}
	for i := 0; i < 30; i++ {
		finishedRun(t, db, live, fmt.Sprintf("exe_l%d", i), 48*time.Hour)
	}
	finishedRun(t, db, live, "exe_recent", time.Hour)
	a := &App{backend: LocalDocker{}}
	for i := 0; i < 3; i++ {
		if err := retainExecutionLogs(context.Background(), app, a); err != nil {
			t.Fatal(err)
		}
	}
	var output, folders int
	db.QueryRow(`SELECT COUNT(*) FROM containers_executions WHERE output!=''`).Scan(&output)
	db.QueryRow(`SELECT COUNT(*) FROM containers_executions WHERE workload_id='wrk_l' AND runtime_container_name!=''`).Scan(&folders)
	if output != 1 || folders != 1 {
		t.Fatalf("output kept=%d, live folders kept=%d; want only the recent run", output, folders)
	}
	if n := len(calls()); n != 2 {
		t.Fatalf("cleanup used %d docker commands, want 2 (one failure, one batch)", n)
	}
	// Folders are removed once the container runs again.
	if err := updateWorkload(db, stopped.ID, map[string]any{"status": StatusRunning}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		_ = retainExecutionLogs(context.Background(), app, a)
	}
	db.QueryRow(`SELECT COUNT(*) FROM containers_executions WHERE workload_id='wrk_s' AND runtime_container_name!=''`).Scan(&folders)
	if folders != 0 {
		t.Fatalf("%d folders left after restart", folders)
	}
}

// missingEgress answers "no such container" for the egress proxy lookup.
type missingEgress struct{ containersPlatformStub }

func (p *missingEgress) CallAppResult(app, tool string, in map[string]any, out any) error {
	if cmd, _ := in["cmd"].(string); strings.Contains(cmd, "-egress") {
		p.calls = append(p.calls, containersPlatformCall{appName: app, tool: tool, input: in})
		return errors.New("Error: No such container")
	}
	return p.containersPlatformStub.CallAppResult(app, tool, in, out)
}

func TestDestroyDoesNotCleanRunsOneByOne(t *testing.T) {
	p := &missingEgress{}
	app, db := v090App(t, p)
	w := testWorkload("wrk_r", "r", StatusRunning)
	w.HostID, w.InstanceID = 5, 5
	addWorkload(t, db, w)
	for i := 0; i < 200; i++ {
		finishedRun(t, db, w, fmt.Sprintf("exe_%d", i), time.Hour)
	}
	a := &App{backend: fakeDockerBackend{}}
	if err := a.destroyWorkload(context.Background(), app, db, w.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(p.calls) > 8 {
		t.Fatalf("destroy used %d host calls", len(p.calls))
	}
	before := len(p.calls)
	if err := a.destroyWorkload(context.Background(), app, db, w.ID, false); err != nil || len(p.calls) != before {
		t.Fatalf("destroying twice did work again: err=%v calls=%d", err, len(p.calls)-before)
	}
}

func TestRetryAtRunLimitReturnsTheRun(t *testing.T) {
	app, db := v090App(t, nil)
	w := addWorkload(t, db, testWorkload("wrk_i", "i", StatusRunning))
	for i := 0; i < 64; i++ {
		if _, err := db.Exec(`INSERT INTO containers_executions(id,workload_id,owner_app_install_id,argv_json,timeout_s,status,idempotency_key) VALUES(?,?,1,'["x"]',10,'running',?)`, fmt.Sprintf("exe_%d", i), w.ID, fmt.Sprintf("k%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{backend: fakeDockerBackend{}}
	owner := ownerIdentity{InstallID: 1}
	got, err := a.startExecution(context.Background(), app, w, owner, executionInput{Argv: []string{"x"}, IdempotencyKey: "k1"})
	if err != nil || got.ID != "exe_1" {
		t.Fatalf("retry: %+v, %v", got, err)
	}
	if _, err = a.startExecution(context.Background(), app, w, owner, executionInput{Argv: []string{"x"}, IdempotencyKey: "new"}); !errors.Is(err, errConflict) {
		t.Fatalf("a new run at the limit: %v", err)
	}
}

func TestStartupSurvivesFailedSessionCleanup(t *testing.T) {
	stubDockerCLI(t, "case \"$1\" in exec) echo 'exec failed: permission denied' >&2; exit 1;; esac\n")
	app, db := v090App(t, nil)
	w := addWorkload(t, db, testWorkload("wrk_x", "x", StatusRunning))
	finishedRun(t, db, w, "exe_x", time.Hour)
	if _, err := db.Exec(`UPDATE containers_executions SET session_key='s'`); err != nil {
		t.Fatal(err)
	}
	old := globalCtx
	defer func() { globalCtx = old }()
	if err := (&App{backend: LocalDocker{}}).OnMount(app); err != nil {
		t.Fatalf("one container kept the app from starting: %v", err)
	}
}

func TestVolumeUsageUsesACleanedHelper(t *testing.T) {
	calls := stubDockerCLI(t, "case \"$1\" in run) echo 4096;; esac\n")
	size, err := LocalDocker{}.VolumeUsage(context.Background(), "vol")
	if err != nil || size != 4096 {
		t.Fatalf("size=%d err=%v", size, err)
	}
	all := strings.Join(calls(), "\n")
	if !strings.Contains(all, "--name containers-helper-") || !strings.Contains(all, "--network none") || !strings.Contains(all, "rm -f containers-helper-") {
		t.Fatalf("calls:\n%s", all)
	}
}

func TestDockerFailuresAreNotInputErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{
		{errors.New("docker run: invalid reference: port must be free, unique constraint exceeds"), 500},
		{typedInputError(errors.New("bad")), 400},
		{fmt.Errorf("create: %w", inputError{errors.New("image is required")}), 400},
		{fmt.Errorf("%w: busy", errConflict), 409},
		{fmt.Errorf("%w: wrk_1", errWorkloadNotFound), 404},
	} {
		r := httptest.NewRecorder()
		writeResult(r, nil, tc.err)
		if r.Code != tc.code {
			t.Errorf("%v -> HTTP %d, want %d", tc.err, r.Code, tc.code)
		}
	}
	app, db := v090App(t, nil)
	_, _, err := (&App{backend: fakeDockerBackend{}}).prepareWorkload(app, db, RunSpec{Name: "Bad Name", Image: "x"})
	if !isInputError(err) {
		t.Fatalf("a bad name must stay an input error: %v", err)
	}
}

func TestEnvValuesStayOutOfDockerArguments(t *testing.T) {
	env := map[string]string{
		"SIMPLE": "s3cret-one", "SPACED": "  s3cret two # x", "MULTI": "line1\ns3cret-three\n",
		"EMPTY": "", "LONG": strings.Repeat("s3cret-long", 7000),
	}
	spec := RunSpec{Image: "img", RestartPolicy: "no", Env: env, Command: []string{"-e", "SIMPLE=s3cret-one"}}
	args, err := dockerRunArgs(spec, "c", "n")
	if err != nil {
		t.Fatal(err)
	}
	clean, file, exported := splitPrivateEnv(env, args)
	options, command, _ := strings.Cut(strings.Join(clean, "\x01"), "\x01--\x01")
	if strings.Contains(options, "s3cret") {
		t.Fatalf("env value left in options: %.300q", options)
	}
	if !strings.Contains(command, "SIMPLE=s3cret-one") {
		t.Fatal("the container's own command was changed")
	}
	if !strings.Contains(file, "SPACED=  s3cret two # x\n") || !strings.Contains(file, "EMPTY=\n") || strings.Contains(file, "MULTI") {
		t.Fatalf("env file: %.300q", file)
	}
	if exported["MULTI"] != env["MULTI"] || exported["LONG"] != env["LONG"] || len(exported) != 2 {
		t.Fatalf("exported %d values", len(exported))
	}

	p := &containersPlatformStub{}
	app, _ := v090App(t, p)
	if _, err := (&RemoteDocker{app: app, instanceID: 7}).Run(context.Background(), RunSpec{Image: "img", RestartPolicy: "no", Env: env}, "c", "n"); err != nil {
		t.Fatal(err)
	}
	for _, c := range p.calls {
		if cmd, _ := c.input["cmd"].(string); strings.Contains(cmd, "s3cret") {
			t.Fatalf("env value on the host's command line: %.300q", cmd)
		}
	}
}

func TestPollInspectsOnceAndSkipsHelpers(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/bad" {
			w.WriteHeader(503)
		}
	}))
	defer srv.Close()
	_, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	hostPort, _ := strconv.Atoi(port)
	calls := stubDockerCLI(t, `[ "$1 $2" = "container inspect" ] || exit 0
shift 4
code=0
for n in "$@"; do
 case "$n" in *gone) echo "Error response from daemon: No such container: $n" >&2; code=1; continue;; esac
 echo "{\"Id\":\"c\",\"Name\":\"/$n\",\"State\":{\"Status\":\"running\",\"Running\":true,\"ExitCode\":0},\"NetworkSettings\":{\"Ports\":{\"80/tcp\":[{\"HostIp\":\"127.0.0.1\",\"HostPort\":\"`+port+`\"}]},\"Networks\":{}}}"
done
exit $code
`)
	app, db := v090App(t, nil)
	for i := 0; i < 20; i++ {
		w := testWorkload(fmt.Sprintf("wrk_%d", i), fmt.Sprintf("n%d", i), StatusRunning)
		w.ConfigJSON = `{"health_path":"/ok"}`
		if i == 0 {
			w.ConfigJSON = `{"health_path":"/bad"}`
		}
		if err := insertWorkload(db, w, []PortSpec{{Protocol: "tcp", ContainerPort: 80, HostPort: hostPort, BindAddr: "127.0.0.1"}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	addWorkload(t, db, testWorkload("wrk_gone", "gone", StatusRunning))
	a := &App{backend: LocalDocker{}}
	if err := a.pollHealth(context.Background(), app, db); err != nil {
		t.Fatal(err)
	}
	if got := calls(); len(got) != 1 {
		t.Fatalf("poll used %d docker commands, want 1:\n%s", len(got), strings.Join(got, "\n"))
	}
	if hits != 20 {
		t.Fatalf("HTTP checks=%d", hits)
	}
	good, _ := getWorkload(db, "wrk_1")
	bad, _ := getWorkload(db, "wrk_0")
	gone, _ := getWorkload(db, "wrk_gone")
	if good.HealthStatus != "healthy" || good.Status != StatusRunning {
		t.Fatalf("good: %+v", good)
	}
	if bad.HealthStatus != "unhealthy" || bad.Status != StatusRunning || !strings.Contains(bad.LastError, "HTTP 503") {
		t.Fatalf("bad: %+v", bad)
	}
	if gone.Status != StatusError || !strings.Contains(gone.LastError, "no longer exists") {
		t.Fatalf("gone: %+v", gone)
	}
}

func TestPollBacksOffFromASilentHost(t *testing.T) {
	calls := stubDockerCLI(t, "echo 'Cannot connect to the Docker daemon' >&2; exit 1\n")
	app, db := v090App(t, nil)
	for i := 0; i < 5; i++ {
		addWorkload(t, db, testWorkload(fmt.Sprintf("wrk_%d", i), fmt.Sprintf("n%d", i), StatusRunning))
	}
	a := &App{backend: LocalDocker{}}
	for i := 0; i < 3; i++ {
		_ = a.pollHealth(context.Background(), app, db)
	}
	if n := len(calls()); n != 1 {
		t.Fatalf("%d docker commands against a silent host, want 1", n)
	}
	if w, _ := getWorkload(db, "wrk_3"); w.Status != StatusRunning || w.HealthStatus != healthUnreachable {
		t.Fatalf("workload: %+v", w)
	}
}

func TestBatchResultOlderThanAnActionIsDropped(t *testing.T) {
	app, db := v090App(t, nil)
	w := addWorkload(t, db, testWorkload("wrk_z", "z", StatusRunning))
	seen, _ := getWorkload(db, w.ID)
	if err := updateWorkload(db, w.ID, map[string]any{"status": StatusStopped, "desired_status": StatusStopped}); err != nil {
		t.Fatal(err)
	}
	a := &App{backend: fakeDockerBackend{}}
	if err := a.applyProbe(context.Background(), app, db, w.ID, probeInput{state: &ContainerState{ID: "c", Running: true}, seen: seen}); err != nil {
		t.Fatal(err)
	}
	if got, _ := getWorkload(db, w.ID); got.Status != StatusStopped {
		t.Fatalf("an old inspect undid the stop: %s", got.Status)
	}
}

func TestStopReasonSurvivesPolls(t *testing.T) {
	app, db := v090App(t, nil)
	w := addWorkload(t, db, testWorkload("wrk_c", "c", StatusRunning))
	a := &App{backend: fakeDockerBackend{inspectState: &ContainerState{ID: "c", ExitCode: 137}}}
	for i := 0; i < 2; i++ {
		_ = a.pollHealth(context.Background(), app, db)
		got, _ := getWorkload(db, w.ID)
		if got.Status != StatusStopped || !strings.Contains(got.LastError, "code 137") {
			t.Fatalf("poll %d: %+v", i, got)
		}
	}
}

type slowHostPlatform struct {
	containersPlatformStub
	started, release chan struct{}
}

func (p *slowHostPlatform) CallAppResult(app, tool string, in map[string]any, out any) error {
	if tool == "instance_get" {
		close(p.started)
		<-p.release
	}
	return nil
}

func TestSlowHostDoesNotBlockOtherCreates(t *testing.T) {
	p := &slowHostPlatform{started: make(chan struct{}), release: make(chan struct{})}
	app, db := v090App(t, p)
	a := &App{backend: fakeDockerBackend{}}
	slow := make(chan error, 1)
	go func() {
		_, _, err := a.prepareWorkload(app, db, RunSpec{Name: "slow", Image: "x", InstanceID: 9, Ports: []PortSpec{{ContainerPort: 80}}})
		slow <- err
	}()
	<-p.started
	local := make(chan error, 1)
	go func() {
		_, _, err := a.prepareWorkload(app, db, RunSpec{Name: "local", Image: "x", UseLocal: true})
		local <- err
	}()
	select {
	case err := <-local:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a slow host held up a local create")
	}
	close(p.release)
	if err := <-slow; err != nil {
		t.Fatal(err)
	}
}

func TestPruneKeepsWhatIsStillNeeded(t *testing.T) {
	app, db := v090App(t, nil)
	old := time.Now().UTC().AddDate(0, 0, -200).Format(time.RFC3339)
	addWorkload(t, db, testWorkload("wrk_live", "live", StatusRunning))
	addWorkload(t, db, testWorkload("wrk_dead", "dead", StatusDestroyed))
	if err := insertWorkload(db, testWorkload("wrk_vol", "vol", StatusDestroyed), nil, []VolumeSpec{{Name: "data", DockerVolumeName: "v", MountPath: "/d"}}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`UPDATE containers_workloads SET updated_at=?`, `UPDATE containers_events SET created_at=?`} {
		if _, err := db.Exec(q, old); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO containers_executions(id,workload_id,owner_app_install_id,argv_json,timeout_s,status,finished_at) VALUES('exe_old','wrk_live',1,'[]',1,'succeeded',?),('exe_run','wrk_live',1,'[]',1,'running',NULL)`, old); err != nil {
		t.Fatal(err)
	}
	if err := recordEvent(db, "wrk_live", "started", "tool", nil); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	if err := a.pruneRecords(context.Background(), app); err != nil {
		t.Fatal(err)
	}
	var before int
	if err := db.QueryRow(`SELECT COUNT(*) FROM containers_workloads`).Scan(&before); err != nil || before != 3 {
		t.Fatalf("pruned right after a start: %d left, %v", before, err)
	}
	a.polls.lastPrune = time.Now().Add(-2 * pruneInterval)
	if err := a.pruneRecords(context.Background(), app); err != nil {
		t.Fatal(err)
	}
	count := func(q string) (n int) {
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return
	}
	if n := count(`SELECT COUNT(*) FROM containers_events`); n != 1 {
		t.Errorf("events=%d", n)
	}
	if n := count(`SELECT COUNT(*) FROM containers_executions WHERE id='exe_run'`); n != 1 || count(`SELECT COUNT(*) FROM containers_executions`) != 1 {
		t.Error("wrong runs pruned")
	}
	if n := count(`SELECT COUNT(*) FROM containers_workloads WHERE id IN ('wrk_live','wrk_vol')`); n != 2 || count(`SELECT COUNT(*) FROM containers_workloads`) != 2 {
		t.Error("wrong workloads pruned")
	}
}
