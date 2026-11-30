package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// A health probe whose deadline expires while Docker is still creating the
// helper used to leave it in Created forever: the CLI was killed, the
// removal ran before the create landed, and nothing ever started it.
func TestDockerCancelledHelpersLeaveNothing(t *testing.T) {
	if os.Getenv("RUN_CONTAINERS_TESTS") != "1" {
		t.Skip("set RUN_CONTAINERS_TESTS=1 to run Docker tests")
	}
	ctx := context.Background()
	target := "containers-test-probe-" + strings.ToLower(newExecutionID()[4:12])
	if _, err := docker(ctx, "run", "-d", "--name", target, "alpine:3.20", "sleep", "300"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = docker(context.Background(), "rm", "-f", target) })
	targetID, err := docker(ctx, "inspect", "--format", "{{.Id}}", target)
	if err != nil {
		t.Fatal(err)
	}
	targetID = strings.TrimSpace(targetID)
	// Count only helpers joined to this target: other tests' background
	// probes may run helpers at the same time.
	ours := func() []string {
		out, _ := docker(ctx, "ps", "-a", "--filter", "name=containers-helper-", "-q")
		var mine []string
		for _, id := range strings.Fields(out) {
			mode, err := docker(ctx, "inspect", "--format", "{{.HostConfig.NetworkMode}}", id)
			mode = strings.TrimSpace(mode)
			if err == nil && (mode == "container:"+target || mode == "container:"+targetID) {
				mine = append(mine, id)
			}
		}
		return mine
	}
	for _, ms := range []int{20, 40, 60, 80, 100, 150, 200, 300} {
		for i := 0; i < 4; i++ {
			c, cancel := context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
			_, err := helperContainer(c, nil, 1024, "--network", "container:"+target, "alpine:3.20", "sleep", "2")
			cancel()
			if err == nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("cancelled helper returned %v", err)
			}
		}
	}
	time.Sleep(3 * time.Second) // a create still in flight would show up here
	if left := ours(); len(left) != 0 {
		t.Fatalf("helpers left: %v", left)
	}
	// A helper that finishes normally still returns its output.
	out, err := helperContainer(ctx, nil, 1024, "--network", "container:"+target, "alpine:3.20", "echo", "ok")
	if err != nil || strings.TrimSpace(out) != "ok" {
		t.Fatalf("normal helper = %q %v", out, err)
	}
}
