package main

import (
	"errors"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func openPhoneForRecovery(t *testing.T) (*App, *sdk.AppCtx, *mobilePlatform, func(map[string]any) (map[string]any, error), func() int) {
	t.Helper()
	app, ctx, p := mobileTestApp(t)
	id := openMobileTest(t, app, ctx, map[string]any{"action": "open", "backend": "mobile", "device_id": "iphone-test"})["session_id"]
	use := func(args map[string]any) (map[string]any, error) {
		args["session_id"] = id
		out, err := app.toolComputerUse(ctx, args)
		result, _ := out.(map[string]any)
		return result, err
	}
	inputs := func() int {
		n := 0
		for _, tool := range p.tools {
			if tool == "mobile_action" {
				n++
			}
		}
		return n
	}
	return app, ctx, p, use, inputs
}

func TestRejectedPhoneInputDoesNotBlockTheSession(t *testing.T) {
	_, _, p, use, inputs := openPhoneForRecovery(t)
	for _, bad := range []map[string]any{
		{"action": "click", "coordinate": "5000,10"},
		{"action": "launch_app"},
		{"action": "type", "text": "é"},
	} {
		p.actionErr = errors.New("mobile.mobile_action: ADB typing supports printable ASCII excluding %. (code=-32000)")
		_, err := use(bad)
		var failure *actionRecoveryError
		if !errors.As(err, &failure) || failure.details["error_code"] != "input_not_dispatched" || failure.details["retryable"] != true {
			t.Fatalf("%v: %v", bad, err)
		}
		p.actionErr = nil
		before := inputs()
		if out, err := use(map[string]any{"action": "click", "coordinate": "10,10"}); err != nil || out["error_code"] != nil || inputs() != before+1 {
			t.Fatalf("after %v: %v %v", bad["action"], out, err)
		}
	}
}

func TestUncertainPhoneInputNeedsALookAndAnAnswer(t *testing.T) {
	tap := func() map[string]any { return map[string]any{"action": "click", "coordinate": "10,10"} }
	for _, outcome := range []string{"applied", "not_applied"} {
		t.Run(outcome, func(t *testing.T) {
			app, ctx, p, use, inputs := openPhoneForRecovery(t)
			p.actionErr = errors.New("connection reset after request write")
			_, err := use(tap())
			var failure *actionRecoveryError
			if !errors.As(err, &failure) || failure.details["dispatch_status"] != "unknown" {
				t.Fatalf("not uncertain: %v", err)
			}
			if recovery := failure.details["recovery"].(map[string]any); recovery["arguments"] != nil {
				t.Fatal("the way out was offered before the screen was read again")
			}
			p.actionErr = nil
			sent := inputs()
			// Every input stays blocked, and the refusal does not reveal the id.
			for _, blocked := range []map[string]any{tap(), {"action": "home"}, {"action": "native_tap", "native_app": "App", "native_required": []any{"x"}, "native_target": "x"}} {
				out, err := use(blocked)
				if blocked["action"] == "native_tap" && err != nil {
					continue // this fake phone has no native actions
				}
				if err != nil || out["error_code"] != "inspection_required" || out["recovery"].(map[string]any)["arguments"] != nil {
					t.Fatalf("%v: %v %v", blocked, out, err)
				}
			}
			if _, err := use(map[string]any{"action": "verify_input", "recovery_id": "", "outcome": outcome}); err == nil {
				t.Fatal("acknowledged without looking")
			}
			shot, err := use(map[string]any{"action": "screenshot"})
			if err != nil {
				t.Fatal(err)
			}
			answer := shot["input_recovery"].(map[string]any)["arguments"].(map[string]any)
			if _, err := use(answer); err == nil {
				t.Fatal("acknowledged without an outcome")
			}
			// A look alone does not release the block.
			if out, _ := use(tap()); out["error_code"] != "inspection_required" {
				t.Fatalf("screenshot alone released the block: %v", out)
			}
			answer["outcome"] = outcome
			if out, err := use(answer); err != nil || out["acknowledged"] != true || inputs() != sent {
				t.Fatalf("acknowledge: %v %v", out, err)
			}
			if _, err := use(answer); err == nil {
				t.Fatal("reused a spent recovery id")
			}
			_, err = use(tap())
			if outcome == "not_applied" {
				if err != nil || inputs() != sent+1 {
					t.Fatalf("retry after not_applied: %v", err)
				}
				return
			}
			if !errors.As(err, &failure) || failure.details["error_code"] != "input_already_applied" || inputs() != sent {
				t.Fatalf("an applied input was replayed: %v", err)
			}
			// The next step works, and so does the same tap after another look.
			if _, err := use(map[string]any{"action": "screenshot"}); err != nil {
				t.Fatal(err)
			}
			if _, err := use(tap()); err != nil || inputs() != sent+1 {
				t.Fatalf("deliberate repeat: %v", err)
			}
			_, _ = app, ctx
		})
	}
}

func TestUncertainPhoneInputSurvivesNavigation(t *testing.T) {
	_, _, p, use, _ := openPhoneForRecovery(t)
	p.actionErr = errors.New("connection reset")
	if _, err := use(map[string]any{"action": "home"}); err == nil {
		t.Fatal("expected an uncertain input")
	}
	p.actionErr = nil
	if _, err := use(map[string]any{"action": "navigate", "url": "https://example.com"}); err != nil {
		t.Fatal(err)
	}
	shot, err := use(map[string]any{"action": "screenshot"})
	if err != nil || shot["input_recovery"] == nil {
		t.Fatalf("no way out after navigating: %v %v", shot, err)
	}
}

func TestReadOnlyNativeActionsAreNotInput(t *testing.T) {
	for _, action := range []string{"native_assert", "native_wait", "native_read", "native_read_list", "native_scroll_to"} {
		if navigationMayWrite(action) {
			t.Errorf("%s is blocked as an input", action)
		}
	}
	for _, action := range []string{"native_tap", "native_tap_if_present", "native_type", "native_select", "native_replace", "native_clear", "click", "swipe"} {
		if !navigationMayWrite(action) {
			t.Errorf("%s is not treated as an input", action)
		}
	}
}

func TestSynthesizedDefaultsKeepThePhoneBackend(t *testing.T) {
	app, ctx, _ := mobileTestApp(t)
	out, err := app.toolBrowserSession(ctx, map[string]any{
		"action": "open", "backend": "mobile", "device_id": "iphone-test", "presentation_mode": "fast", "proxy_mode": "auto", "proxy_sticky": "rotating",
		"auto_create_context": false, "timeout": 60, "viewport": map[string]any{"width": 1600, "height": 800},
		"environment": map[string]any{"device_scale_factor": 0.1, "max_touch_points": 1, "mobile": false, "touch": false, "user_agent": "", "locale": "", "timezone": "", "languages": []any{}},
	})
	if err != nil || out.(map[string]any)["backend"] != "mobile" {
		t.Fatalf("out=%v err=%v", out, err)
	}
}
