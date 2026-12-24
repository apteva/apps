package main

import (
	"strings"
	"testing"

	backends "github.com/apteva/apps/mcp/computer/internal/browser/api"
)

func TestDialogArgsAreExplicitAndInputOnly(t *testing.T) {
	for _, tt := range []struct {
		action string
		args   map[string]any
		ok     bool
	}{
		{"click", map[string]any{"label": 1}, true},
		{"click", map[string]any{"label": 1, "dialog": "accept", "dialog_text": "Ada"}, true},
		{"key", map[string]any{"key": "Enter", "dialog": "dismiss"}, true},
		{"key", map[string]any{"key": "Enter", "dialog": "yes"}, false},
		{"click", map[string]any{"label": 1, "dialog_text": "Ada"}, false},
		{"navigate", map[string]any{"url": "https://example.com", "dialog": "accept"}, false},
	} {
		if err := validateClickTargetArgs(tt.action, tt.args); (err == nil) != tt.ok {
			t.Errorf("%s %v: %v", tt.action, tt.args, err)
		}
	}
}

type dialogComputer struct {
	backends.Computer
	answered []backends.Dialog
}

func (c *dialogComputer) TakeDialogs() []backends.Dialog { return c.answered }

func TestDismissedDialogTellsTheAgentWhatDidNotHappen(t *testing.T) {
	out := map[string]any{}
	mergeDialogs(out, &dialogComputer{})
	if len(out) != 0 {
		t.Fatalf("no dialog, got %v", out)
	}
	mergeDialogs(out, &dialogComputer{answered: []backends.Dialog{{Type: "confirm", Message: "Remove it?", Answer: "dismissed"}}})
	if next, _ := out["dialog_next_step"].(string); !strings.Contains(next, `"Remove it?"`) || !strings.Contains(next, "dialog=accept") || out["dialogs"] == nil {
		t.Fatalf("result %v", out)
	}
	out = map[string]any{}
	mergeDialogs(out, &dialogComputer{answered: []backends.Dialog{{Type: "confirm", Answer: "accepted", Requested: true}, {Type: "confirm", Answer: "dismissed", Requested: true}}})
	if out["dialogs"] == nil || out["dialog_next_step"] != nil {
		t.Fatalf("answers the caller chose need no advice: %v", out)
	}
}
