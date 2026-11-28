package main

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
)

func dockerPublishedPort(t *testing.T, ctx context.Context, container string) string {
	t.Helper()
	out, err := docker(ctx, "port", container, "80/tcp")
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(strings.TrimSpace(strings.Split(out, "\n")[0]))
	if err != nil {
		t.Fatalf("docker port %q: %v", out, err)
	}
	return port
}

// Docker picks a new automatic host port on every start and restart. The
// stored port and URL must follow it, including restarts made outside the app.
func TestDockerPortsAndURLFollowRestarts(t *testing.T) {
	a, db, ctx := sandboxApp(t)
	w := sandboxWorkload(t, a, db, ctx, RunSpec{Ports: []PortSpec{{ContainerPort: 80, Protocol: "tcp"}}})
	t.Cleanup(func() { _ = a.destroyWorkload(context.Background(), nil, db, w.ID, true) })
	check := func(step string, got *Workload) string {
		t.Helper()
		port := dockerPublishedPort(t, ctx, w.ContainerName)
		if got.PublicURL != "http://127.0.0.1:"+port || len(got.Ports) != 1 || got.Ports[0].HostPort == 0 || got.PublicURL != "http://127.0.0.1:"+strconv.Itoa(got.Ports[0].HostPort) {
			t.Fatalf("%s: url %q ports %+v, docker %s", step, got.PublicURL, got.Ports, port)
		}
		return port
	}
	fresh, err := getWorkload(db, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	first := check("create", fresh)
	if _, err := a.stopWorkload(ctx, nil, db, w.ID); err != nil {
		t.Fatal(err)
	}
	started, err := a.startWorkload(ctx, nil, db, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	second := check("start", started)
	restarted, err := a.restartWorkload(ctx, nil, db, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	third := check("restart", restarted)
	if first == second || second == third {
		t.Fatalf("docker kept the port (%s %s %s); test does not prove anything", first, second, third)
	}
	// A restart Docker does on its own (daemon or host restart) is picked up by
	// the next health check.
	if _, err := docker(ctx, "restart", "-t", "0", w.ContainerName); err != nil {
		t.Fatal(err)
	}
	if err := a.probeWorkload(ctx, nil, db, w.ID); err != nil {
		t.Fatal(err)
	}
	probed, _ := getWorkload(db, w.ID)
	if check("outside restart", probed) == third {
		t.Fatal("port did not change")
	}
	var events int
	_ = db.QueryRow(`SELECT COUNT(*) FROM containers_events WHERE workload_id=? AND kind='ports_changed'`, w.ID).Scan(&events)
	if events == 0 {
		t.Fatal("no ports_changed event")
	}
}

// Remote inspect carries the published ports, so the health check needs no
// extra round trip to read them.
func TestDockerRemoteInspectReadsPublishedPorts(t *testing.T) {
	d, platform, _, ctx := remoteTestDocker(t)
	name := "containers-test-remote-ports-" + strings.ToLower(newExecutionID()[4:12])
	if _, err := docker(ctx, "run", "-d", "--name", name, "-p", "127.0.0.1:0:80", "alpine:3.20", "sleep", "300"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = docker(context.Background(), "rm", "-f", name) })
	platform.mu.Lock()
	before := len(platform.commands)
	platform.mu.Unlock()
	state, err := d.Inspect(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := parsePublishedPorts(string(state.portsJSON), []PortSpec{{ContainerPort: 80, Protocol: "tcp", BindAddr: "127.0.0.1"}})
	if err != nil || strconv.Itoa(ports[0].HostPort) != dockerPublishedPort(t, ctx, name) {
		t.Fatalf("ports %+v %v", ports, err)
	}
	platform.mu.Lock()
	after := len(platform.commands)
	platform.mu.Unlock()
	if after-before > 2 {
		t.Fatalf("inspect used %d remote commands", after-before)
	}
}
