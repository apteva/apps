package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func dockerCount(t *testing.T, ctx context.Context, filter string) int {
	t.Helper()
	out, err := docker(ctx, "ps", "-aq", "--filter", filter)
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Fields(out))
}

// Env values must reach the container byte for byte, by both routes.
func TestDockerEnvValuesArriveUnchanged(t *testing.T) {
	remote, platform, _, ctx := remoteTestDocker(t)
	env := map[string]string{
		"PLAIN": "s3cret-plain", "QUOTES": `s3cret 'a' "b" $HOME \n # x`, "SPACES": "  s3cret  ", "EMPTY": "",
		"MULTI": "s3cret one\ntwo 'x' $(id)\n", "UTF": "s3cret é日本", "EQUALS": "s3cret=a=b", "LONG": "s3cret" + strings.Repeat("x", 100_000),
	}
	for name, backend := range map[string]DockerBackend{"local": LocalDocker{}, "remote": remote} {
		container := "containers-test-env-" + name + "-" + strings.ToLower(newExecutionID()[4:12])
		t.Cleanup(func() { _, _ = docker(context.Background(), "rm", "-f", container) })
		spec := RunSpec{Image: "alpine:3.20", RestartPolicy: "no", PullPolicy: "missing", Env: env, Command: []string{"sleep", "300"}}
		if _, err := backend.Run(ctx, spec, container, "bridge"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out, err := docker(ctx, "container", "inspect", "--format", "{{json .Config.Env}}", container)
		if err != nil {
			t.Fatal(err)
		}
		var list []string
		if err := json.Unmarshal([]byte(out), &list); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, item := range list {
			key, value, _ := strings.Cut(item, "=")
			got[key] = value
		}
		for key, want := range env {
			if value, ok := got[key]; !ok || value != want {
				t.Errorf("%s: %s = %.80q (set %v), want %.80q", name, key, value, ok, want)
			}
		}
	}
	if strings.Contains(platform.allCommands(), "s3cret") {
		t.Error("env value on the host's command line")
	}
	if left, _ := os.ReadDir("/tmp"); len(left) > 0 {
		for _, f := range left {
			if strings.HasPrefix(f.Name(), "apteva-containers-env-") {
				t.Errorf("left behind: %s", f.Name())
			}
		}
	}
}

func TestDockerInspectManyReportsEachContainer(t *testing.T) {
	remote, _, running, ctx := remoteTestDocker(t)
	stopped := running + "-stopped"
	t.Cleanup(func() { _, _ = docker(context.Background(), "rm", "-f", stopped) })
	if _, err := docker(ctx, "run", "--name", stopped, "alpine:3.20", "true"); err != nil {
		t.Fatal(err)
	}
	missing := running + "-missing"
	for name, backend := range map[string]batchInspector{"local": LocalDocker{}, "remote": remote} {
		res, err := backend.InspectMany(ctx, []string{running, missing, stopped})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s := res.states[running]; s == nil || !s.Running || s.ID == "" {
			t.Errorf("%s running: %+v", name, s)
		}
		if s := res.states[stopped]; s == nil || s.Running {
			t.Errorf("%s stopped: %+v", name, s)
		}
		if !res.missing[missing] || len(res.missing) != 1 {
			t.Errorf("%s missing: %v", name, res.missing)
		}
	}
}

func TestDockerPollChecksRealServices(t *testing.T) {
	a, db, ctx := sandboxApp(t)
	serve := func(bind string) []string {
		return []string{"sh", "-c", "mkdir -p /tmp/w && echo ok > /tmp/w/ok && exec httpd -f -p " + bind + ":8080 -h /tmp/w"}
	}
	create := func(name string, spec RunSpec) *Workload {
		spec.Name, spec.Image = name, "busybox:1.36"
		w := sandboxWorkload(t, a, db, ctx, spec)
		t.Cleanup(func() { _ = a.destroyWorkload(context.Background(), nil, db, w.ID, true) })
		return w
	}
	port := []PortSpec{{ContainerPort: 8080, Protocol: "tcp"}}
	good := create("good", RunSpec{Command: serve("0.0.0.0"), Ports: port, HealthPath: "/ok"})
	bad := create("bad", RunSpec{Command: serve("0.0.0.0"), Ports: port, HealthPath: "/missing"})
	inner := create("inner", RunSpec{Command: serve("127.0.0.1"), Ports: port, HealthPath: "/ok"})
	time.Sleep(time.Second)
	if err := a.pollHealth(ctx, nil, db); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		w    *Workload
		want string
	}{{good, "healthy"}, {bad, "unhealthy"}, {inner, "healthy"}} {
		got, err := getWorkload(db, tc.w.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.HealthStatus != tc.want || got.Status != StatusRunning {
			t.Errorf("%s: %s/%s (%s), want %s", got.Name, got.Status, got.HealthStatus, got.LastError, tc.want)
		}
	}
	// Only the loopback-only service needed a helper, so only it is spaced out.
	if a.polls.healthDue(inner.ID) {
		t.Error("the helper-backed check is not spaced out")
	}
	if !a.polls.healthDue(good.ID) {
		t.Error("a direct check was treated as slow")
	}
}

func TestDockerRemoteHealthUsesTheBridgeAddress(t *testing.T) {
	remote, platform, _, ctx := remoteTestDocker(t)
	name := "containers-test-web-" + strings.ToLower(newExecutionID()[4:12])
	t.Cleanup(func() { _, _ = docker(context.Background(), "rm", "-f", name) })
	if _, err := docker(ctx, "run", "-d", "--name", name, "busybox:1.36", "sh", "-c", "mkdir -p /tmp/w && echo ok > /tmp/w/ok && exec httpd -f -p 8080 -h /tmp/w"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	w := &Workload{ContainerName: name, Ports: []PortSpec{{ContainerPort: 8080, Protocol: "tcp"}}}
	// A helper would need this image; without it the direct route must answer.
	if err := remote.ProbeService(ctx, w, RunSpec{HealthPath: "/ok", Ports: w.Ports}); err != nil {
		t.Fatalf("healthy service: %v", err)
	}
	err := remote.ProbeService(ctx, w, RunSpec{HealthPath: "/missing", Ports: w.Ports})
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("missing page: %v", err)
	}
	if len(platform.commands) == 0 {
		t.Fatal("no remote command")
	}
	if n := dockerCount(t, ctx, "name=containers-health-"); n != 0 {
		t.Fatalf("%d health helpers left", n)
	}
}

func TestDockerVolumeUsageLeavesNoHelper(t *testing.T) {
	remote, _, _, ctx := remoteTestDocker(t)
	volume := "containers-test-usage-" + strings.ToLower(newExecutionID()[4:12])
	t.Cleanup(func() { _, _ = docker(context.Background(), "volume", "rm", "-f", volume) })
	if _, err := docker(ctx, "run", "--rm", "-v", volume+":/v", "alpine:3.20", "dd", "if=/dev/zero", "of=/v/f", "bs=1M", "count=3"); err != nil {
		t.Fatal(err)
	}
	for name, backend := range map[string]DockerBackend{"local": LocalDocker{}, "remote": remote} {
		size, err := backend.VolumeUsage(ctx, volume)
		if err != nil || size < 3<<20 || size > 4<<20 {
			t.Errorf("%s: size=%d err=%v", name, size, err)
		}
	}
	if n := dockerCount(t, ctx, "volume="+volume); n != 0 {
		t.Fatalf("%d helpers left", n)
	}
}

func TestDockerRunFoldersAreRemovedTogether(t *testing.T) {
	remote, platform, container, ctx := remoteTestDocker(t)
	var runs []*Execution
	for i := 0; i < 3; i++ {
		e := remoteRun(t, ctx, remote, container, executionRuntimeSpec{Argv: []string{"true"}, MaxOutputBytes: 1024})
		waitRemote(t, ctx, remote, e)
		runs = append(runs, e)
	}
	before := len(platform.commands)
	if err := remote.RemoveExecutionFolders(ctx, container, "", []string{runs[0].ID, runs[1].ID, runs[2].ID}); err != nil {
		t.Fatal(err)
	}
	if used := len(platform.commands) - before; used > 2 {
		t.Errorf("%d host commands for one clean-up", used)
	}
	for _, e := range runs {
		if _, err := docker(ctx, "exec", container, "test", "!", "-e", executionControlDir(e.ID)); err != nil {
			t.Errorf("folder of %s is still there", e.ID)
		}
	}
}
