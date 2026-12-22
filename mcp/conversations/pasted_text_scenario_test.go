//go:build scenario

package main

import (
	"os"
	"os/exec"
	"testing"
)

// A real model answers questions about long pasted text; the browser driver
// pastes it and checks what the person sees.
func TestScenario_PastedText(t *testing.T) {
	newScenarioClient(t)
	command := exec.Command("bun", "frontend/tests/pasted-text.tier3.ts")
	command.Env = os.Environ()
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		t.Fatalf("pasted text: %v", err)
	}
}
