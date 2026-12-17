//go:build scenario

package main

import (
	"os"
	"os/exec"
	"testing"
)

// A real model asks for app views to open beside the chat; the browser driver
// checks what the reader sees.
func TestScenario_AgentOpenedWorkspace(t *testing.T) {
	c := newScenarioClient(t)
	if c.installs["view-fixture"] == 0 {
		t.Fatal("scenario must install the real resource producer")
	}
	command := exec.Command("bun", "frontend/tests/agent-workspace.tier3.ts")
	command.Env = os.Environ()
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		t.Fatalf("agent-opened workspace: %v", err)
	}
}
