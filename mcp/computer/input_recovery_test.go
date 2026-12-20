package main

import (
	"errors"
	"fmt"
	"testing"

	tk "github.com/apteva/app-sdk/testkit"
	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
)

func TestVerifiedRecoveryRequiresNewEvidenceOnOriginalPage(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml")
	fake := newReadingComp()
	fake.activeTabID = "tab_1"
	app := appWithSession("br_receipt", fake, "local")
	submit := map[string]any{"session_id": "br_receipt", "action": "click", "selector": "#save", "recovery_selector": "#status", "recovery_text": "Saved 42"}
	marker := api.ElementRead{Text: "Saved 42", Visible: true}
	fake.read = api.ElementReadResult{Count: 1, Elements: []api.ElementRead{marker}}
	var repair *actionRecoveryError
	if _, err := app.toolComputerUse(ctx, submit); !errors.As(err, &repair) || repair.details["action_dispatched"] != false || len(fake.actionOnlyCalls) != 0 {
		t.Fatalf("already satisfied marker allowed input: %v", err)
	}
	fake.read.Elements[0].Text = "Pending"
	fake.executeErr = errors.New("response lost")
	_, err := app.toolComputerUse(ctx, submit)
	if !errors.As(err, &repair) || repair.details["retryable"] != false || repair.details["inspection_required"] != true {
		t.Fatalf("missing uncertain state: %v", err)
	}
	verify := repair.details["recovery"].(map[string]any)["arguments"].(map[string]any)
	if stringArg(verify, "recovery_id") == "" || verify["action"] != "verify_input" {
		t.Fatalf("missing verification details: %v", verify)
	}
	fake.executeErr = nil
	mustBlock := func(args map[string]any) {
		t.Helper()
		if out, err := app.toolComputerUse(ctx, args); err == nil {
			t.Fatalf("unproven verification succeeded: %+v", out)
		}
		out, err := app.toolComputerUse(ctx, submit)
		if err != nil || out.(map[string]any)["error_code"] != "inspection_required" || len(fake.actionOnlyCalls) != 1 {
			t.Fatalf("lost write block: %v %v", out, err)
		}
	}
	mustBlock(verify)
	fake.read.Elements[0] = marker
	if _, err := app.toolComputerUse(ctx, map[string]any{"session_id": "br_receipt", "action": "read_element", "selector": "#status"}); err != nil {
		t.Fatal(err)
	}
	mustBlock(map[string]any{"session_id": "br_receipt", "action": "verify_input", "recovery_id": "wrong"})
	verify["recovery_text"] = "Saved 42"
	mustBlock(verify)
	delete(verify, "recovery_text")
	fake.activeTabID = "tab_2"
	mustBlock(verify)
	fake.activeTabID = "tab_1"
	fake.url = "https://app.test/elsewhere"
	mustBlock(verify)
	fake.url = "https://app.test/"
	fake.read.Count = 2
	mustBlock(verify)
	fake.read.Count = 1
	for _, bad := range []api.ElementRead{{Text: marker.Text}, {Text: marker.Text, Visible: true, Truncated: true}, {Text: marker.Text, Visible: true, Redacted: true}, {Text: marker.Text + "0", Visible: true}} {
		fake.read.Elements[0] = bad
		mustBlock(verify)
	}
	fake.read.Elements[0] = marker
	out, err := app.toolComputerUse(ctx, verify)
	if err != nil || out.(map[string]any)["outcome_verified"] != true || fake.gotSelector != "#status" || len(fake.actionOnlyCalls) != 1 {
		t.Fatalf("verification: %v %v", out, err)
	}
	if _, err := app.toolComputerUse(ctx, verify); err == nil {
		t.Fatal("reused a spent recovery ID")
	}
	if _, err := app.toolComputerUse(ctx, map[string]any{"session_id": "br_receipt", "action": "click", "selector": "#next"}); err != nil || len(fake.actionOnlyCalls) != 2 {
		t.Fatalf("next input: %v", err)
	}
}

func TestBatchInputRecoveryNeverReplaysCompletedSteps(t *testing.T) {
	for _, safe := range []bool{false, true} {
		t.Run(fmt.Sprintf("before_input=%t", safe), func(t *testing.T) {
			ctx := tk.NewAppCtx(t, "apteva.yaml")
			fake := newReadingComp()
			fake.activeTabID = "tab_1"
			app := appWithSession("br_batch", fake, "local")
			fake.executeHook = func(act api.Action) error {
				if act.Selector == "#save" {
					err := errors.New("click rejected: test")
					if safe {
						return fmt.Errorf("resolve: %w", api.BeforeInput(err))
					}
					return err
				}
				return nil
			}
			out, err := app.toolComputerUse(ctx, map[string]any{"session_id": "br_batch", "action": "batch", "steps": []any{
				map[string]any{"action": "click", "selector": "#start"},
				map[string]any{"action": "click", "selector": "#save", "recovery_selector": "#status", "recovery_text": "Saved"},
				map[string]any{"action": "click", "selector": "#end"},
			}})
			var repair *actionRecoveryError
			if !errors.As(err, &repair) || repair.details["failed_step"] != 2 || repair.details["completed_steps"] != 1 || repair.details["inspection_required"] != !safe || len(fake.actionOnlyCalls) != 2 {
				t.Fatalf("batch failure: %v %v", out, err)
			}
			if safe {
				if repair.details["failed_action_dispatched"] != false || repair.details["action_dispatched"] != true {
					t.Fatal(repair)
				}
			} else {
				fake.read = api.ElementReadResult{Count: 1, Elements: []api.ElementRead{{Text: "Saved", Visible: true}}}
				verify := repair.details["recovery"].(map[string]any)["arguments"].(map[string]any)
				if _, err := app.toolComputerUse(ctx, verify); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := app.toolComputerUse(ctx, map[string]any{"session_id": "br_batch", "action": "click", "selector": "#next"}); err != nil || len(fake.actionOnlyCalls) != 3 || fake.actionOnlyCalls[2].Selector != "#next" {
				t.Fatalf("continued batch: %v %v", fake.actionOnlyCalls, err)
			}
		})
	}
}
