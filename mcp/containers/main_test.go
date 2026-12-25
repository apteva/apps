package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func TestManifestValid(t *testing.T) {
	m, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	if err := sdk.ValidateManifest(m); err != nil {
		t.Fatalf("validate manifest: %v", err)
	}
	if m.Name != "containers" {
		t.Fatalf("name=%q", m.Name)
	}
	gotScopes := map[string]bool{}
	for _, scope := range m.Scopes {
		gotScopes[string(scope)] = true
	}
	for _, want := range []string{"project", "global"} {
		if !gotScopes[want] {
			t.Fatalf("manifest missing %s scope", want)
		}
	}
}

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	files, err := filepath.Glob("migrations/*.sql")
	if err != nil {
		t.Fatalf("glob migrations: %v", err)
	}
	sort.Strings(files)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read migration %s: %v", file, err)
		}
		if _, err := db.Exec(string(raw)); err != nil {
			t.Fatalf("apply migration %s: %v", file, err)
		}
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestManifestFileValid(t *testing.T) {
	raw, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatalf("read apteva.yaml: %v", err)
	}
	m, err := sdk.ParseManifest(raw)
	if err != nil {
		t.Fatalf("parse apteva.yaml: %v", err)
	}
	if err := sdk.ValidateManifest(m); err != nil {
		t.Fatalf("validate apteva.yaml: %v", err)
	}
	if m.Name != "containers" {
		t.Fatalf("name=%q", m.Name)
	}
	gotScopes := map[string]bool{}
	for _, scope := range m.Scopes {
		gotScopes[string(scope)] = true
	}
	for _, want := range []string{"project", "global"} {
		if !gotScopes[want] {
			t.Fatalf("manifest missing %s scope", want)
		}
	}
}

func TestNormalizeRunSpecDefaults(t *testing.T) {
	spec, err := normalizeRunSpec(RunSpec{
		Name:    "demo-nginx",
		Image:   "nginx:alpine",
		Ports:   []PortSpec{{ContainerPort: 80}},
		Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}},
		Files:   []FileSpec{{Path: "/data/apteva.yaml", Content: "server:\n  registration: locked\n"}},
	})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if spec.RestartPolicy != "unless-stopped" {
		t.Fatalf("restart_policy=%q", spec.RestartPolicy)
	}
	if spec.PullPolicy != "missing" {
		t.Fatalf("pull_policy=%q", spec.PullPolicy)
	}
	if spec.HealthPath != "" {
		t.Fatalf("health_path=%q", spec.HealthPath)
	}
	if spec.Ports[0].BindAddr != "127.0.0.1" || spec.Ports[0].Protocol != "tcp" {
		t.Fatalf("port defaults not applied: %+v", spec.Ports[0])
	}
	if spec.Files[0].Mode != "0600" || spec.Files[0].Path != "/data/apteva.yaml" {
		t.Fatalf("file defaults not applied: %+v", spec.Files[0])
	}
}

func TestNormalizeRunSpecRemoteDefaults(t *testing.T) {
	spec, err := normalizeRunSpec(RunSpec{
		Name:       "demo-nginx",
		Image:      "nginx:alpine",
		InstanceID: 7,
		Ports:      []PortSpec{{ContainerPort: 80}},
	})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if spec.HostID != 7 || spec.InstanceID != 7 {
		t.Fatalf("target ids not normalized: host=%d instance=%d", spec.HostID, spec.InstanceID)
	}
	if spec.Ports[0].BindAddr != "0.0.0.0" {
		t.Fatalf("remote bind_addr=%q, want 0.0.0.0", spec.Ports[0].BindAddr)
	}
}

func TestNormalizeRunSpecRejectsUnsafeInputs(t *testing.T) {
	bad := []RunSpec{
		{Name: "Bad Name", Image: "nginx"},
		{Name: "ok", Image: ""},
		{Name: "ok", Image: "nginx", HostID: -1},
		{Name: "ok", Image: "nginx", HostID: 7, InstanceID: 8},
		{Name: "ok", Image: "nginx", PullPolicy: "sometimes"},
		{Name: "ok", Image: "nginx", Ports: []PortSpec{{ContainerPort: 70000}}},
		{Name: "ok", Image: "nginx", Volumes: []VolumeSpec{{Name: "data", MountPath: "relative"}}},
		{Name: "ok", Image: "nginx", Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}}, Files: []FileSpec{{Path: "relative", Content: "x"}}},
		{Name: "ok", Image: "nginx", Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}}, Files: []FileSpec{{Path: "/etc/apteva.yaml", Content: "x"}}},
		{Name: "ok", Image: "nginx", Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}}, Files: []FileSpec{{Path: "/data/apteva.yaml", Content: "x", ContentBase64: "eA=="}}},
		{Name: "ok", Image: "nginx", Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}}, Files: []FileSpec{{Path: "/data/apteva.yaml", Content: "x", Mode: "9999"}}},
	}
	for _, spec := range bad {
		if _, err := normalizeRunSpec(spec); err == nil {
			t.Fatalf("expected error for %+v", spec)
		}
	}
}

func TestNormalizeRunSpecRejectsDuplicateAndOversizedInputs(t *testing.T) {
	base := RunSpec{Name: "demo", Image: "nginx", Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}}}
	cases := []RunSpec{
		{Name: "demo", Image: "nginx", Resources: ResourceSpec{MemoryMB: -1}},
		{Name: "demo", Image: "nginx", Ports: []PortSpec{{ContainerPort: 80}, {ContainerPort: 80}}},
		{Name: "demo", Image: "nginx", Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}, {Name: "data", MountPath: "/other"}}},
		{Name: "demo", Image: "nginx", Ports: []PortSpec{{ContainerPort: 80, BindAddr: "metadata.internal"}}},
	}
	tooLarge := base
	tooLarge.Files = []FileSpec{{Path: "/data/large", Content: strings.Repeat("x", maxInjectedFileBytes+1)}}
	cases = append(cases, tooLarge)
	tooMany := base
	for i := 0; i <= maxInjectedFiles; i++ {
		tooMany.Files = append(tooMany.Files, FileSpec{Path: fmt.Sprintf("/data/file-%d", i), Content: "x"})
	}
	cases = append(cases, tooMany)
	for i, spec := range cases {
		if _, err := normalizeRunSpec(spec); err == nil {
			t.Fatalf("case %d should fail: %+v", i, spec)
		}
	}
}

func TestExpandBlueprintPreservesTargetAndPullPolicyOverrides(t *testing.T) {
	db := testDB(t)
	if err := seedBlueprints(db); err != nil {
		t.Fatalf("seed blueprints: %v", err)
	}
	app := &App{}
	spec, err := app.expandBlueprint(db, RunSpec{
		Name:          "customer",
		BlueprintSlug: "apteva",
		InstanceID:    9,
		PullPolicy:    "always",
	})
	if err != nil {
		t.Fatalf("expand blueprint: %v", err)
	}
	if spec.HostID != 9 || spec.InstanceID != 9 || spec.PullPolicy != "always" {
		t.Fatalf("blueprint overrides lost: %+v", spec)
	}
}

func TestPrepareWorkloadCanExplicitlyUseLocalInsteadOfDefaultHost(t *testing.T) {
	db := testDB(t)
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, sdk.Config{"default_host_id": "7"}, nil, nil)
	app := &App{backend: fakeDockerBackend{}}
	w, spec, err := app.prepareWorkload(ctx, db, RunSpec{Name: "local", Image: "nginx", UseLocal: true})
	if err != nil {
		t.Fatalf("prepare local workload: %v", err)
	}
	if w.HostID != 0 || w.InstanceID != 0 || spec.HostID != 0 || spec.InstanceID != 0 {
		t.Fatalf("explicit local target replaced by default: workload=%+v spec=%+v", w, spec)
	}
}

func TestDockerRunArgsIncludesPullPolicy(t *testing.T) {
	args, err := dockerRunArgs(RunSpec{
		Name:              "demo",
		Image:             "ghcr.io/apteva/apteva:latest",
		RestartPolicy:     "unless-stopped",
		PullPolicy:        "always",
		Ports:             []PortSpec{{BindAddr: "127.0.0.1", HostPort: 18080, ContainerPort: 5280, Protocol: "tcp"}},
		runtimeWorkloadID: "wrk_demo",
	}, "containers-demo", "containers-demo")
	if err != nil {
		t.Fatalf("docker run args: %v", err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--pull always") {
		t.Fatalf("run args missing pull policy: %v", args)
	}
	if !strings.Contains(joined, "--label com.apteva.workload-id=wrk_demo") {
		t.Fatalf("run args missing ownership label: %v", args)
	}
	if args[len(args)-1] != "ghcr.io/apteva/apteva:latest" {
		t.Fatalf("image should remain final arg: %v", args)
	}
}

func TestNormalizeRunSpecAcceptsBase64FileContent(t *testing.T) {
	spec, err := normalizeRunSpec(RunSpec{
		Name:    "demo",
		Image:   "nginx",
		Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}},
		Files: []FileSpec{{
			Path:          "/data/config.json",
			ContentBase64: base64.StdEncoding.EncodeToString([]byte(`{"ok":true}`)),
			Mode:          "0640",
		}},
	})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	writes, err := resolveFileWrites(RunSpec{
		Name:    spec.Name,
		Image:   spec.Image,
		Volumes: []VolumeSpec{{Name: "data", DockerVolumeName: "containers-demo-data", MountPath: "/data"}},
		Files:   spec.Files,
	})
	if err != nil {
		t.Fatalf("resolve writes: %v", err)
	}
	if len(writes) != 1 || string(writes[0].Content) != `{"ok":true}` || writes[0].RelPath != "config.json" {
		t.Fatalf("unexpected writes: %+v", writes)
	}
}

func TestWorkloadIDArgAcceptsIDAlias(t *testing.T) {
	if got := workloadIDArg(map[string]any{"id": "wrk_alias"}); got != "wrk_alias" {
		t.Fatalf("alias id resolved to %q", got)
	}
	if got := workloadIDArg(map[string]any{"id": "wrk_alias", "workload_id": "wrk_canonical"}); got != "wrk_canonical" {
		t.Fatalf("workload_id should take precedence, got %q", got)
	}
}

func TestWorkloadToolSchemasExposeIDAlias(t *testing.T) {
	tools := (&App{}).MCPTools()
	want := map[string]bool{
		"containers_get":       true,
		"containers_start":     true,
		"containers_stop":      true,
		"containers_restart":   true,
		"containers_destroy":   true,
		"containers_logs":      true,
		"containers_health":    true,
		"containers_usage_get": true,
	}
	for _, tool := range tools {
		if !want[tool.Name] {
			continue
		}
		props, ok := tool.InputSchema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s properties missing from schema: %+v", tool.Name, tool.InputSchema)
		}
		if _, ok := props["workload_id"]; !ok {
			t.Fatalf("%s schema missing workload_id: %+v", tool.Name, props)
		}
		if _, ok := props["id"]; !ok {
			t.Fatalf("%s schema missing id alias: %+v", tool.Name, props)
		}
		delete(want, tool.Name)
	}
	if len(want) > 0 {
		t.Fatalf("missing tools: %+v", want)
	}
}

func TestListWorkloadsHidesDestroyedByDefault(t *testing.T) {
	db := testDB(t)
	running := &Workload{
		ID: "wrk_running", Name: "running", Kind: "container", Image: "nginx:alpine",
		Status: StatusRunning, DesiredStatus: StatusRunning, ContainerName: "containers-running",
		NetworkName: "containers-running", HealthStatus: "healthy", HealthPath: "/",
		ConfigJSON: `{}`, EnvJSON: `{}`, ResourcesJSON: `{}`, RestartPolicy: "unless-stopped",
	}
	destroyed := &Workload{
		ID: "wrk_destroyed", Name: "destroyed", Kind: "container", Image: "nginx:alpine",
		Status: StatusRunning, DesiredStatus: StatusRunning, ContainerName: "containers-destroyed",
		NetworkName: "containers-destroyed", HealthStatus: "healthy", HealthPath: "/",
		ConfigJSON: `{}`, EnvJSON: `{}`, ResourcesJSON: `{}`, RestartPolicy: "unless-stopped",
	}
	if err := insertWorkload(db, running, nil, nil); err != nil {
		t.Fatalf("insert running: %v", err)
	}
	if err := insertWorkload(db, destroyed, nil, nil); err != nil {
		t.Fatalf("insert destroyed: %v", err)
	}
	if err := deleteWorkloadRows(db, destroyed.ID); err != nil {
		t.Fatalf("destroy workload: %v", err)
	}
	rows, err := listWorkloads(db, "")
	if err != nil {
		t.Fatalf("list workloads: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != running.ID {
		t.Fatalf("default list = %+v, want only %s", rows, running.ID)
	}
	destroyedRows, err := listWorkloads(db, StatusDestroyed)
	if err != nil {
		t.Fatalf("list destroyed: %v", err)
	}
	if len(destroyedRows) != 1 || destroyedRows[0].ID != destroyed.ID {
		t.Fatalf("destroyed list = %+v, want only %s", destroyedRows, destroyed.ID)
	}
	if destroyedRows[0].HealthStatus != StatusDestroyed || destroyedRows[0].LastError != "" {
		t.Fatalf("destroyed state not cleaned up: %+v", destroyedRows[0])
	}
}

func TestDestroyedWorkloadNameCanBeReused(t *testing.T) {
	db := testDB(t)
	first := testWorkload("wrk_first", "demo", StatusRunning)
	if err := insertWorkload(db, first, nil, nil); err != nil {
		t.Fatalf("insert first: %v", err)
	}
	if err := deleteWorkloadRows(db, first.ID); err != nil {
		t.Fatalf("destroy first: %v", err)
	}
	second := testWorkload("wrk_second", "demo", StatusRunning)
	if err := insertWorkload(db, second, nil, nil); err != nil {
		t.Fatalf("reuse destroyed name: %v", err)
	}
	third := testWorkload("wrk_third", "demo", StatusRunning)
	if err := insertWorkload(db, third, nil, nil); err == nil {
		t.Fatalf("expected duplicate active name to fail")
	}
}

func TestInsertWorkloadRollsBackOnChildFailure(t *testing.T) {
	db := testDB(t)
	w := testWorkload("wrk_atomic", "atomic", StatusCreating)
	ports := []PortSpec{
		{Protocol: "tcp", ContainerPort: 80, HostPort: 18080, BindAddr: "127.0.0.1"},
		{Protocol: "tcp", ContainerPort: 80, HostPort: 18081, BindAddr: "127.0.0.1"},
	}
	if err := insertWorkload(db, w, ports, nil); err == nil {
		t.Fatal("expected duplicate port insert to fail")
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM containers_workloads WHERE id=?`, w.ID).Scan(&count); err != nil {
		t.Fatalf("count workload: %v", err)
	}
	if count != 0 {
		t.Fatalf("partial workload row remained after rollback: count=%d", count)
	}
}

func TestScrubStoredSecretsRedactsExistingRows(t *testing.T) {
	db := testDB(t)
	w := testWorkload("wrk_secret", "secret", StatusRunning)
	w.ConfigJSON = `{"name":"secret","image":"nginx","env":{"TOKEN":"plain-secret"}}`
	w.EnvJSON = `{"TOKEN":"plain-secret"}`
	if err := insertWorkload(db, w, nil, nil); err != nil {
		t.Fatalf("insert workload: %v", err)
	}
	if err := scrubStoredSecrets(db); err != nil {
		t.Fatalf("scrub secrets: %v", err)
	}
	got, err := getWorkload(db, w.ID)
	if err != nil {
		t.Fatalf("get workload: %v", err)
	}
	if strings.Contains(got.ConfigJSON, "plain-secret") || got.Env["TOKEN"] != redactedValue {
		t.Fatalf("stored environment was not redacted: %+v", got)
	}
}

func TestDestroyDoesNotHideWorkloadWhenDockerCleanupFails(t *testing.T) {
	db := testDB(t)
	w := testWorkload("wrk_running", "demo", StatusRunning)
	if err := insertWorkload(db, w, nil, nil); err != nil {
		t.Fatalf("insert workload: %v", err)
	}
	app := &App{backend: fakeDockerBackend{removeErr: errors.New("docker unavailable")}}
	err := app.destroyWorkload(context.Background(), nil, db, w.ID, false)
	if err == nil {
		t.Fatalf("expected destroy failure")
	}
	got, err := getWorkload(db, w.ID)
	if err != nil {
		t.Fatalf("get workload: %v", err)
	}
	if got.Status != StatusError || !strings.Contains(got.LastError, "docker unavailable") {
		t.Fatalf("workload was not kept visible with error: %+v", got)
	}
	rows, err := listWorkloads(db, "")
	if err != nil {
		t.Fatalf("list workloads: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != w.ID {
		t.Fatalf("failed destroy should remain visible, got %+v", rows)
	}
}

func TestDestroyIgnoresAlreadyMissingDockerResources(t *testing.T) {
	db := testDB(t)
	w := testWorkload("wrk_running", "demo", StatusRunning)
	if err := insertWorkload(db, w, nil, []VolumeSpec{{Name: "data", DockerVolumeName: "containers-demo-data", MountPath: "/data"}}); err != nil {
		t.Fatalf("insert workload: %v", err)
	}
	app := &App{backend: fakeDockerBackend{
		removeErr:        errors.New("docker rm: No such container: containers-demo"),
		removeNetworkErr: errors.New("docker network rm: No such network: containers-demo"),
		removeVolumeErr:  errors.New("docker volume rm: No such volume: containers-demo-data"),
	}}
	if err := app.destroyWorkload(context.Background(), nil, db, w.ID, true); err != nil {
		t.Fatalf("destroy missing resources should succeed: %v", err)
	}
	got, err := getWorkload(db, w.ID)
	if err != nil {
		t.Fatalf("get workload: %v", err)
	}
	if got.Status != StatusDestroyed {
		t.Fatalf("status=%q, want destroyed", got.Status)
	}
}

func TestDockerMissingResourceErrorVariants(t *testing.T) {
	for _, tc := range []struct {
		resource string
		message  string
	}{
		{resource: "container", message: "docker rm: No such container: containers-demo"},
		{resource: "network", message: "Error response from daemon: network containers-demo not found"},
		{resource: "volume", message: "docker volume rm: No such volume: containers-demo-data"},
	} {
		if !isDockerMissingResourceError(errors.New(tc.message), tc.resource) {
			t.Fatalf("did not recognize missing %s error %q", tc.resource, tc.message)
		}
	}
	if isDockerMissingResourceError(errors.New("permission denied"), "network") {
		t.Fatal("unrelated Docker error was treated as a missing resource")
	}
}

func TestHealthPollRetriesErrorWorkloads(t *testing.T) {
	db := testDB(t)
	w := testWorkload("wrk_error", "demo", StatusError)
	if err := insertWorkload(db, w, nil, nil); err != nil {
		t.Fatalf("insert workload: %v", err)
	}
	app := &App{backend: fakeDockerBackend{inspectState: &ContainerState{ID: "cid", Running: true}}}
	if err := app.pollHealth(context.Background(), nil, db); err != nil {
		t.Fatalf("poll health: %v", err)
	}
	got, err := getWorkload(db, w.ID)
	if err != nil {
		t.Fatalf("get workload: %v", err)
	}
	if got.Status != StatusRunning || got.HealthStatus != "running" || got.LastError != "" {
		t.Fatalf("workload did not recover: %+v", got)
	}
}

func TestHealthPollUsesBoundedConcurrency(t *testing.T) {
	db := testDB(t)
	for i := 0; i < 6; i++ {
		w := testWorkload(fmt.Sprintf("wrk_%d", i), fmt.Sprintf("demo-%d", i), StatusRunning)
		if err := insertWorkload(db, w, nil, nil); err != nil {
			t.Fatalf("insert workload %d: %v", i, err)
		}
	}
	tracker := &healthProbeTracker{}
	app := &App{backend: fakeDockerBackend{inspectState: &ContainerState{ID: "cid", Running: true}, probeTracker: tracker}}
	if err := app.pollHealth(context.Background(), nil, db); err != nil {
		t.Fatalf("poll health: %v", err)
	}
	tracker.mu.Lock()
	maxActive := tracker.maxActive
	tracker.mu.Unlock()
	if maxActive < 2 || maxActive > 4 {
		t.Fatalf("health probe concurrency=%d, want 2..4", maxActive)
	}
}

func TestWorkloadUsageMeasuresVolumeStorage(t *testing.T) {
	db := testDB(t)
	w := testWorkload("wrk_usage", "usage", StatusRunning)
	if err := insertWorkload(db, w, nil, []VolumeSpec{
		{Name: "data", DockerVolumeName: "containers-usage-data", MountPath: "/data"},
		{Name: "cache", DockerVolumeName: "containers-usage-cache", MountPath: "/cache"},
	}); err != nil {
		t.Fatalf("insert workload: %v", err)
	}
	app := &App{backend: fakeDockerBackend{volumeUsage: map[string]int64{
		"containers-usage-data":  512,
		"containers-usage-cache": 128,
	}}}
	usage, err := app.workloadUsage(context.Background(), nil, db, w.ID)
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if usage.WorkloadID != w.ID || len(usage.Metrics) != 3 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
	total := usage.Metrics[0]
	if total.FeatureKey != "containers.storage.bytes" || total.Kind != "gauge" || total.Quantity != 640 || total.Source != "docker_volume_total" {
		t.Fatalf("unexpected total metric: %+v", total)
	}
	got, err := getWorkload(db, w.ID)
	if err != nil {
		t.Fatalf("get workload: %v", err)
	}
	sizes := map[string]int64{}
	for _, v := range got.Volumes {
		sizes[v.Name] = v.SizeBytes
	}
	if sizes["data"] != 512 || sizes["cache"] != 128 {
		t.Fatalf("volume sizes not persisted: %+v", sizes)
	}
}

func TestDockerErrorRedactsEnvValues(t *testing.T) {
	err := formatDockerError([]string{"run", "-e", "SECRET=value", "--env", "TOKEN=abc", "--env=PASS=def", "nginx"}, "failed")
	msg := err.Error()
	for _, secret := range []string{"value", "abc", "def"} {
		if strings.Contains(msg, secret) {
			t.Fatalf("secret %q leaked in %q", secret, msg)
		}
	}
	for _, redacted := range []string{"SECRET=<redacted>", "TOKEN=<redacted>", "--env=PASS=<redacted>"} {
		if !strings.Contains(msg, redacted) {
			t.Fatalf("missing redaction %q in %q", redacted, msg)
		}
	}
}

func TestRemoteDockerBootstrapUsesPackageManagersOnly(t *testing.T) {
	if strings.Contains(remoteDockerBootstrapScript, "curl") || strings.Contains(remoteDockerBootstrapScript, "get.docker.com") {
		t.Fatal("remote bootstrap must not execute a mutable downloaded script as root")
	}
	for _, manager := range []string{"apt-get", "dnf", "yum", "apk"} {
		if !strings.Contains(remoteDockerBootstrapScript, manager) {
			t.Fatalf("remote bootstrap missing package manager %q", manager)
		}
	}
}

func TestDockerOutputIsBounded(t *testing.T) {
	buf := newLimitedBuffer(8)
	input := []byte("1234567890")
	n, err := buf.Write(input)
	if err != nil || n != len(input) {
		t.Fatalf("write = %d, %v", n, err)
	}
	if got := buf.String(); got != "12345678\n[output truncated]" {
		t.Fatalf("limited output = %q", got)
	}
	if got := truncateOutput("1234567890", 8); got != "12345678\n[output truncated]" {
		t.Fatalf("remote limited output = %q", got)
	}
}

func TestRemoteDockerUsesInstancesRunCommand(t *testing.T) {
	platform := &containersPlatformStub{}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, nil, sdk.Config{}, platform, nil)
	remote := RemoteDocker{app: ctx, instanceID: 7}
	cid, err := remote.Run(context.Background(), RunSpec{
		Name:          "demo",
		Image:         "nginx:alpine",
		RestartPolicy: "unless-stopped",
		PullPolicy:    "always",
		Ports:         []PortSpec{{BindAddr: "0.0.0.0", HostPort: 8080, ContainerPort: 80, Protocol: "tcp"}},
		Env:           map[string]string{"PORT": "80"},
	}, "containers-demo", "containers-demo")
	if err != nil {
		t.Fatalf("remote run: %v", err)
	}
	if cid != "cid123" {
		t.Fatalf("cid=%q", cid)
	}
	// Setup, private folder, env file upload, docker run, folder removal.
	if len(platform.calls) != 5 {
		t.Fatalf("calls=%d, want 5", len(platform.calls))
	}
	bootstrap := platform.calls[0]
	if bootstrap.appName != "instances" || bootstrap.tool != "instance_run_command" || bootstrap.input["id"] != int64(7) {
		t.Fatalf("unexpected bootstrap call: %+v", bootstrap)
	}
	bootstrapCmd, _ := bootstrap.input["cmd"].(string)
	for _, want := range []string{"command -v docker", "apt-get install -y docker.io", "docker version"} {
		if !strings.Contains(bootstrapCmd, want) {
			t.Fatalf("bootstrap command missing %q in %q", want, bootstrapCmd)
		}
	}
	call := platform.calls[3]
	if call.appName != "instances" || call.tool != "instance_run_command" || call.input["id"] != int64(7) {
		t.Fatalf("unexpected call: %+v", call)
	}
	cmd, _ := call.input["cmd"].(string)
	for _, want := range []string{"'docker' 'run'", "'--pull' 'always'", "'-p' '0.0.0.0:8080:80/tcp'", "'nginx:alpine'"} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("remote docker command missing %q in %q", want, cmd)
		}
	}
}

func TestRemoteDockerWritesVolumeFileWithoutContentInRunCommand(t *testing.T) {
	platform := &containersPlatformStub{}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, nil, sdk.Config{}, platform, nil)
	remote := RemoteDocker{app: ctx, instanceID: 7}
	secret := "super-secret-password"
	if err := remote.WriteVolumeFile(context.Background(), "containers-demo-data", "secrets/password", []byte(secret), "0400"); err != nil {
		t.Fatalf("write volume file: %v", err)
	}
	var runCall containersPlatformCall
	foundUpload := false
	for _, c := range platform.calls {
		if c.tool == "instance_upload_file" {
			foundUpload = true
		}
		cmd, _ := c.input["cmd"].(string)
		if strings.Contains(cmd, "'docker' 'run'") {
			runCall = c
		}
	}
	if !foundUpload || runCall.tool != "instance_run_command" {
		t.Fatalf("missing upload/write calls: %+v", platform.calls)
	}
	cmd, _ := runCall.input["cmd"].(string)
	encoded := base64.StdEncoding.EncodeToString([]byte(secret))
	if strings.Contains(cmd, secret) || strings.Contains(cmd, encoded) {
		t.Fatalf("remote run command leaked file content: %q", cmd)
	}
	for _, want := range []string{"'docker' 'run'", "'containers-demo-data:/target'", "'secrets/password'", "'0400'"} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("remote write command missing %q in %q", want, cmd)
		}
	}
}

func TestRemoteDockerBootstrapFailureStopsDockerCommand(t *testing.T) {
	platform := &containersPlatformStub{failBootstrap: true}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, nil, sdk.Config{}, platform, nil)
	remote := RemoteDocker{app: ctx, instanceID: 7}
	err := remote.Probe(context.Background())
	if err == nil || !strings.Contains(err.Error(), "bootstrap remote docker") {
		t.Fatalf("expected bootstrap error, got %v", err)
	}
	if len(platform.calls) != 1 {
		t.Fatalf("calls=%d, want only bootstrap call", len(platform.calls))
	}
}

func TestPrepareWorkloadStoresRemoteTargetAndPublicURL(t *testing.T) {
	db := testDB(t)
	platform := &containersPlatformStub{publicIPv4: "203.0.113.10"}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, sdk.Config{}, platform, nil)
	app := &App{backend: fakeDockerBackend{}}
	w, spec, err := app.prepareWorkload(ctx, db, RunSpec{
		Name:       "demo",
		Image:      "nginx:alpine",
		HealthPath: "/",
		HostID:     7,
		Ports:      []PortSpec{{ContainerPort: 80, HostPort: 18080}},
	})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if w.HostID != 7 || w.InstanceID != 7 || spec.HostID != 7 || spec.InstanceID != 7 {
		t.Fatalf("remote target not stored: workload=%+v spec=%+v", w, spec)
	}
	if w.PublicURL != "http://203.0.113.10:18080" || w.HealthURL != "http://203.0.113.10:18080/" {
		t.Fatalf("remote urls wrong: public=%q health=%q", w.PublicURL, w.HealthURL)
	}
	got, err := getWorkload(db, w.ID)
	if err != nil {
		t.Fatalf("get workload: %v", err)
	}
	if got.HostID != 7 || got.InstanceID != 7 {
		t.Fatalf("db target not stored: %+v", got)
	}
}

func TestPrepareWorkloadUsesDefaultHostConfig(t *testing.T) {
	db := testDB(t)
	platform := &containersPlatformStub{publicIPv4: "203.0.113.10"}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, sdk.Config{"default_host_id": "7"}, platform, nil)
	app := &App{backend: fakeDockerBackend{}}
	w, spec, err := app.prepareWorkload(ctx, db, RunSpec{
		Name:  "demo",
		Image: "nginx:alpine",
		Ports: []PortSpec{{ContainerPort: 80, HostPort: 18080}},
	})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if w.HostID != 7 || w.InstanceID != 7 || spec.HostID != 7 || spec.InstanceID != 7 {
		t.Fatalf("default target not applied: workload=%+v spec=%+v", w, spec)
	}
	if spec.Ports[0].BindAddr != "0.0.0.0" {
		t.Fatalf("remote default bind_addr=%q", spec.Ports[0].BindAddr)
	}
}

func TestStartRuntimeCleansNetworkAndVolumesWhenRunFails(t *testing.T) {
	db := testDB(t)
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, sdk.Config{}, nil, nil)
	var removedNetworks []string
	var removedVolumes []string
	var removedContainers []string
	app := &App{backend: fakeDockerBackend{
		runErr:            errors.New("docker run: no matching manifest for linux/amd64"),
		removedNetworks:   &removedNetworks,
		removedVolumes:    &removedVolumes,
		removedContainers: &removedContainers,
	}}
	w := &Workload{
		ID:            "w1",
		Name:          "demo",
		Image:         "ghcr.io/apteva/apteva:latest",
		Status:        StatusCreating,
		DesiredStatus: StatusRunning,
		ContainerName: "containers-demo-w1",
		NetworkName:   "containers-demo-w1",
	}
	vols := []VolumeSpec{{Name: "data", DockerVolumeName: "containers-demo-data", MountPath: "/data"}}
	if err := insertWorkload(db, w, nil, vols); err != nil {
		t.Fatalf("insert workload: %v", err)
	}
	err := app.startWorkloadRuntime(context.Background(), ctx, db, w.ID, RunSpec{
		Name:    "demo",
		Image:   "ghcr.io/apteva/apteva:latest",
		Volumes: vols,
	}, w.ContainerName, w.NetworkName)
	if err == nil || !strings.Contains(err.Error(), "no matching manifest") {
		t.Fatalf("expected manifest error, got %v", err)
	}
	if len(removedVolumes) != 1 || removedVolumes[0] != "containers-demo-data" {
		t.Fatalf("removedVolumes=%v", removedVolumes)
	}
	if len(removedNetworks) != 1 || removedNetworks[0] != "containers-demo-w1" {
		t.Fatalf("removedNetworks=%v", removedNetworks)
	}
	if len(removedContainers) != 1 || removedContainers[0] != w.ContainerName {
		t.Fatalf("removedContainers=%v", removedContainers)
	}
	got, err := getWorkload(db, w.ID)
	if err != nil {
		t.Fatalf("get workload: %v", err)
	}
	if got.Status != StatusError {
		t.Fatalf("status=%q, want error", got.Status)
	}
	if got.ContainerID != "" {
		t.Fatalf("container_id=%q, want empty", got.ContainerID)
	}
	if !strings.Contains(got.LastError, "no matching manifest") {
		t.Fatalf("last_error=%q", got.LastError)
	}
}

func TestFailedStartPreservesPreexistingResourcesAndUsesFreshCleanupContext(t *testing.T) {
	db := testDB(t)
	manifest := (&App{}).Manifest()
	appCtx := sdk.NewAppCtxForTest(&manifest, db, sdk.Config{}, nil, nil)
	w := testWorkload("wrk_reuse", "reuse", StatusCreating)
	w.ContainerName = "containers-reuse"
	w.NetworkName = "containers-reuse"
	volumes := []VolumeSpec{{Name: "data", DockerVolumeName: "containers-reuse-data", MountPath: "/data"}}
	if err := insertWorkload(db, w, nil, volumes); err != nil {
		t.Fatalf("insert workload: %v", err)
	}
	var removedNetworks, removedVolumes, removedContainers []string
	var cleanupContextErr error
	app := &App{backend: fakeDockerBackend{
		runErr:            errors.New("run failed"),
		existingNetworks:  map[string]bool{w.NetworkName: true},
		existingVolumes:   map[string]bool{volumes[0].DockerVolumeName: true},
		removedNetworks:   &removedNetworks,
		removedVolumes:    &removedVolumes,
		removedContainers: &removedContainers,
		cleanupContextErr: &cleanupContextErr,
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := app.startWorkloadRuntime(ctx, appCtx, db, w.ID, RunSpec{Name: w.Name, Image: w.Image, Volumes: volumes}, w.ContainerName, w.NetworkName)
	if err == nil {
		t.Fatal("expected start failure")
	}
	if len(removedNetworks) != 0 || len(removedVolumes) != 0 {
		t.Fatalf("preexisting resources were removed: networks=%v volumes=%v", removedNetworks, removedVolumes)
	}
	if cleanupContextErr != nil {
		t.Fatalf("cleanup reused canceled operation context: %v", cleanupContextErr)
	}
}

func TestPrepareWorkloadSanitizesFileContentsFromConfigJSON(t *testing.T) {
	db := testDB(t)
	app := &App{backend: fakeDockerBackend{}}
	w, _, err := app.prepareWorkload(nil, db, RunSpec{
		Name:    "demo",
		Image:   "nginx:alpine",
		Env:     map[string]string{"API_TOKEN": "environment-secret"},
		Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}},
		Files: []FileSpec{{
			Path:    "/data/apteva.yaml",
			Content: "top-secret-config",
			Mode:    "0600",
			Secret:  true,
		}},
	})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if strings.Contains(w.ConfigJSON, "top-secret-config") || strings.Contains(w.ConfigJSON, "environment-secret") || strings.Contains(w.ConfigJSON, "content") {
		t.Fatalf("config_json leaked file content: %s", w.ConfigJSON)
	}
	if w.Env["API_TOKEN"] != redactedValue {
		t.Fatalf("workload response leaked environment: %+v", w.Env)
	}
	if !strings.Contains(w.ConfigJSON, "/data/apteva.yaml") || !strings.Contains(w.ConfigJSON, `"secret":true`) {
		t.Fatalf("config_json missing file metadata: %s", w.ConfigJSON)
	}
	got, err := getWorkload(db, w.ID)
	if err != nil {
		t.Fatalf("get workload: %v", err)
	}
	if strings.Contains(got.ConfigJSON, "top-secret-config") || strings.Contains(got.ConfigJSON, "environment-secret") || strings.Contains(got.ConfigJSON, "content") {
		t.Fatalf("stored config_json leaked file content: %s", got.ConfigJSON)
	}
}

func TestStartRuntimeWritesFilesBeforeRun(t *testing.T) {
	db := testDB(t)
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, sdk.Config{}, nil, nil)
	var ops []string
	var writes []VolumeFileWrite
	app := &App{backend: fakeDockerBackend{ops: &ops, writes: &writes}}
	w := &Workload{
		ID:            "w1",
		Name:          "demo",
		Image:         "nginx:alpine",
		Status:        StatusCreating,
		DesiredStatus: StatusRunning,
		ContainerName: "containers-demo",
		NetworkName:   "containers-demo",
	}
	vols := []VolumeSpec{{Name: "data", DockerVolumeName: "containers-demo-data", MountPath: "/data"}}
	if err := insertWorkload(db, w, nil, vols); err != nil {
		t.Fatalf("insert workload: %v", err)
	}
	err := app.startWorkloadRuntime(context.Background(), ctx, db, w.ID, RunSpec{
		Name:          "demo",
		Image:         "nginx:alpine",
		RestartPolicy: "unless-stopped",
		Volumes:       vols,
		Files: []FileSpec{{
			Path:    "/data/apteva.yaml",
			Content: "server:\n  public_url: https://agent.example.com\n",
			Mode:    "0600",
			Secret:  true,
		}},
	}, w.ContainerName, w.NetworkName)
	if err != nil {
		t.Fatalf("start runtime: %v", err)
	}
	wantOps := []string{
		"network:containers-demo",
		"volume:containers-demo-data",
		"write:containers-demo-data:apteva.yaml",
		"run:containers-demo",
	}
	if strings.Join(ops, "|") != strings.Join(wantOps, "|") {
		t.Fatalf("ops=%#v, want %#v", ops, wantOps)
	}
	if len(writes) != 1 || writes[0].VolumeName != "containers-demo-data" || writes[0].RelPath != "apteva.yaml" || string(writes[0].Content) == "" || writes[0].Mode != "0600" {
		t.Fatalf("unexpected writes: %+v", writes)
	}
}

func TestStartRuntimeCleansNetworkAndVolumesWhenFileWriteFails(t *testing.T) {
	db := testDB(t)
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, sdk.Config{}, nil, nil)
	var ops []string
	var removedNetworks []string
	var removedVolumes []string
	app := &App{backend: fakeDockerBackend{
		writeErr:        errors.New("write failed"),
		ops:             &ops,
		removedNetworks: &removedNetworks,
		removedVolumes:  &removedVolumes,
	}}
	w := &Workload{
		ID:            "w1",
		Name:          "demo",
		Image:         "nginx:alpine",
		Status:        StatusCreating,
		DesiredStatus: StatusRunning,
		ContainerName: "containers-demo",
		NetworkName:   "containers-demo",
	}
	vols := []VolumeSpec{{Name: "data", DockerVolumeName: "containers-demo-data", MountPath: "/data"}}
	if err := insertWorkload(db, w, nil, vols); err != nil {
		t.Fatalf("insert workload: %v", err)
	}
	err := app.startWorkloadRuntime(context.Background(), ctx, db, w.ID, RunSpec{
		Name:          "demo",
		Image:         "nginx:alpine",
		RestartPolicy: "unless-stopped",
		Volumes:       vols,
		Files:         []FileSpec{{Path: "/data/apteva.yaml", Content: "secret-value", Mode: "0600", Secret: true}},
	}, w.ContainerName, w.NetworkName)
	if err == nil || !strings.Contains(err.Error(), "write failed") {
		t.Fatalf("expected write failure, got %v", err)
	}
	if strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("write failure leaked secret content: %v", err)
	}
	if strings.Contains(strings.Join(ops, "|"), "run:") {
		t.Fatalf("run should not happen after write failure: %#v", ops)
	}
	if len(removedVolumes) != 1 || removedVolumes[0] != "containers-demo-data" {
		t.Fatalf("removedVolumes=%v", removedVolumes)
	}
	if len(removedNetworks) != 1 || removedNetworks[0] != "containers-demo" {
		t.Fatalf("removedNetworks=%v", removedNetworks)
	}
}

func TestContainerHostsIncludesInstancesAndDefault(t *testing.T) {
	platform := &containersPlatformStub{instances: []containerHost{
		{ID: 0, Name: "localhost", Provider: "local", Status: "ready", PublicIPv4: "127.0.0.1"},
		{ID: 7, Name: "render-a", Provider: "digitalocean", Status: "ready", PublicIPv4: "203.0.113.10"},
	}}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, nil, sdk.Config{"default_host_id": "7"}, platform, nil)
	hosts, warning := containerHosts(ctx)
	if warning != "" {
		t.Fatalf("warning=%q", warning)
	}
	if len(hosts) != 2 {
		t.Fatalf("hosts=%+v", hosts)
	}
	if hosts[0].ID != 0 || hosts[0].Default {
		t.Fatalf("local host wrong: %+v", hosts[0])
	}
	if hosts[1].ID != 7 || !hosts[1].Default || !strings.Contains(hosts[1].Label, "203.0.113.10") {
		t.Fatalf("remote host wrong: %+v", hosts[1])
	}
}

func testWorkload(id, name, status string) *Workload {
	return &Workload{
		ID: id, Name: name, Kind: "container", Image: "nginx:alpine",
		Status: status, DesiredStatus: StatusRunning, ContainerName: "containers-" + name,
		NetworkName: "containers-" + name, HealthStatus: "unknown", HealthPath: "/",
		ConfigJSON: `{}`, EnvJSON: `{}`, ResourcesJSON: `{}`, RestartPolicy: "unless-stopped",
	}
}

type containersPlatformCall struct {
	appName string
	tool    string
	input   map[string]any
}

type containersPlatformStub struct {
	tk.BasePlatformClient
	calls         []containersPlatformCall
	publicIPv4    string
	failBootstrap bool
	instances     []containerHost
}

func (p *containersPlatformStub) CallAppResult(appName, tool string, input map[string]any, out any) error {
	p.calls = append(p.calls, containersPlatformCall{appName: appName, tool: tool, input: input})
	var raw []byte
	switch tool {
	case "instance_run_command":
		cmd, _ := input["cmd"].(string)
		if p.failBootstrap && strings.Contains(cmd, "command -v docker") {
			raw, _ = json.Marshal(map[string]any{"output": "unsupported host\n", "exit_code": 1, "error": "Process exited with status 1"})
		} else if strings.Contains(cmd, "command -v docker") {
			raw, _ = json.Marshal(map[string]any{"output": "", "exit_code": 0})
		} else {
			raw, _ = json.Marshal(map[string]any{"output": "cid123\n", "exit_code": 0})
		}
	case "instance_upload_file":
		raw, _ = json.Marshal(map[string]any{"bytes_written": 12})
	case "instance_get":
		raw, _ = json.Marshal(map[string]any{"instance": map[string]any{"public_ipv4": p.publicIPv4, "status": "ready"}})
	case "instance_list":
		raw, _ = json.Marshal(map[string]any{"instances": p.instances, "count": len(p.instances)})
	default:
		raw, _ = json.Marshal(map[string]any{})
	}
	return json.Unmarshal(raw, out)
}

type fakeDockerBackend struct {
	removeErr         error
	removeNetworkErr  error
	removeVolumeErr   error
	runErr            error
	writeErr          error
	removedNetworks   *[]string
	removedVolumes    *[]string
	removedContainers *[]string
	cleanupContextErr *error
	existingNetworks  map[string]bool
	existingVolumes   map[string]bool
	inspectState      *ContainerState
	inspectErr        error
	volumeUsage       map[string]int64
	ops               *[]string
	writes            *[]VolumeFileWrite
	probeTracker      *healthProbeTracker
}

type healthProbeTracker struct {
	mu        sync.Mutex
	active    int
	maxActive int
}

func (f fakeDockerBackend) Probe(context.Context) error { return nil }
func (f fakeDockerBackend) EnsureNetwork(_ context.Context, name string) (bool, error) {
	if f.ops != nil {
		*f.ops = append(*f.ops, "network:"+name)
	}
	return !f.existingNetworks[name], nil
}
func (f fakeDockerBackend) EnsureVolume(_ context.Context, name string) (bool, error) {
	if f.ops != nil {
		*f.ops = append(*f.ops, "volume:"+name)
	}
	return !f.existingVolumes[name], nil
}
func (f fakeDockerBackend) WriteVolumeFile(_ context.Context, volumeName, relPath string, content []byte, mode string) error {
	if f.ops != nil {
		*f.ops = append(*f.ops, "write:"+volumeName+":"+relPath)
	}
	if f.writes != nil {
		*f.writes = append(*f.writes, VolumeFileWrite{VolumeName: volumeName, RelPath: relPath, Content: content, Mode: mode})
	}
	return f.writeErr
}
func (f fakeDockerBackend) Run(_ context.Context, _ RunSpec, containerName, _ string) (string, error) {
	if f.ops != nil {
		*f.ops = append(*f.ops, "run:"+containerName)
	}
	if f.runErr != nil {
		return "", f.runErr
	}
	return "cid", nil
}
func (f fakeDockerBackend) Start(context.Context, string) error   { return nil }
func (f fakeDockerBackend) Stop(context.Context, string) error    { return nil }
func (f fakeDockerBackend) Restart(context.Context, string) error { return nil }
func (f fakeDockerBackend) Remove(context.Context, string, bool) error {
	return f.removeErr
}
func (f fakeDockerBackend) RemoveManagedContainer(ctx context.Context, name, _ string) error {
	if f.cleanupContextErr != nil {
		*f.cleanupContextErr = ctx.Err()
	}
	if f.removedContainers != nil {
		*f.removedContainers = append(*f.removedContainers, name)
	}
	return f.removeErr
}
func (f fakeDockerBackend) RemoveNetwork(ctx context.Context, name string) error {
	if f.cleanupContextErr != nil {
		*f.cleanupContextErr = ctx.Err()
	}
	if f.removedNetworks != nil {
		*f.removedNetworks = append(*f.removedNetworks, name)
	}
	return f.removeNetworkErr
}
func (f fakeDockerBackend) RemoveVolume(ctx context.Context, name string) error {
	if f.cleanupContextErr != nil {
		*f.cleanupContextErr = ctx.Err()
	}
	if f.removedVolumes != nil {
		*f.removedVolumes = append(*f.removedVolumes, name)
	}
	return f.removeVolumeErr
}
func (f fakeDockerBackend) VolumeUsage(_ context.Context, name string) (int64, error) {
	if f.volumeUsage != nil {
		return f.volumeUsage[name], nil
	}
	return 0, nil
}
func (f fakeDockerBackend) Logs(context.Context, string, int) (string, error) {
	return "", nil
}
func (f fakeDockerBackend) Inspect(context.Context, string) (*ContainerState, error) {
	if f.probeTracker != nil {
		f.probeTracker.mu.Lock()
		f.probeTracker.active++
		if f.probeTracker.active > f.probeTracker.maxActive {
			f.probeTracker.maxActive = f.probeTracker.active
		}
		f.probeTracker.mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		f.probeTracker.mu.Lock()
		f.probeTracker.active--
		f.probeTracker.mu.Unlock()
	}
	if f.inspectErr != nil {
		return nil, f.inspectErr
	}
	if f.inspectState != nil {
		return f.inspectState, nil
	}
	return &ContainerState{ID: "cid", Running: true}, nil
}
