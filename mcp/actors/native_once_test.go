package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// onceFake is a Mobile session whose Computer also reports extra actions.
func onceFake(extra ...string) *fakePlatform {
	p := nativeFake()
	base := p.readViewsResponse
	p.readViewsResponse = func(tool string, in map[string]any) map[string]any {
		out := base(tool, in)
		if tool == "computer.browser_open" {
			caps := out["capabilities"].(map[string]any)
			caps["actions"] = append(caps["actions"].([]string), extra...)
		}
		return out
	}
	return p
}

func sendTap(extra map[string]any) map[string]any {
	s := map[string]any{"action": "native_tap", "native_app": "com.example", "native_required": []string{"Thread"}, "native_target": "Send", "once_key": "request-1"}
	for k, v := range extra {
		s[k] = v
	}
	return s
}

func runOnce(t *testing.T, p *fakePlatform, def map[string]any, times int) []map[string]any {
	t.Helper()
	ctx, app := newTestCtx(t, p)
	rec := saveFixtureActor(t, ctx, app, def)
	var results []map[string]any
	for i := 0; i < times; i++ {
		if _, err := app.toolActorRun(ctx, map[string]any{"actor_id": rec.ID}); err != nil {
			t.Fatal(err)
		}
		run, err := claimActorRun(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_ = app.executeActorRun(context.Background(), ctx, run)
		result, err := getActorRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, result)
	}
	return results
}

func nativeCalls(p *fakePlatform, action string) []map[string]any {
	var out []map[string]any
	for _, call := range p.callsSnapshot() {
		if call.tool == "computer_use" && call.args["action"] == action {
			out = append(out, call.args)
		}
	}
	return out
}

func TestNativeTapOnceKeyRefusesDuplicate(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "completed", true: "uncertain"}[fail], func(t *testing.T) {
			p := onceFake()
			if fail {
				p.failAction = "native_tap"
			}
			results := runOnce(t, p, mobileFixture("ctx-phone", "", map[string]any{"action": "open"}, sendTap(nil)), 2)
			first, second := results[0], results[1]
			if fail == (first["status"] == "completed") {
				t.Fatalf("first run: %v %v", first["status"], first["error"])
			}
			effects, _ := json.Marshal(mapFromAny(first["output"])["effects"])
			want := map[bool]string{false: `"state":"completed"`, true: `"state":"uncertain"`}[fail]
			if !strings.Contains(string(effects), `"once_key":"request-1"`) || !strings.Contains(string(effects), want) {
				t.Fatalf("first run effects=%s", effects)
			}
			if second["status"] != "failed" || !strings.Contains(stringFromAny(second["error"]), "once_key already reserved") {
				t.Fatalf("second run: %v %v", second["status"], second["error"])
			}
			if mapFromAny(mapFromAny(second["output"])["execution_progress"])["commit_attempted"] != false {
				t.Fatalf("refused duplicate reported a commit: %v", second["output"])
			}
			if taps := nativeCalls(p, "native_tap"); len(taps) != 1 || taps[0]["native_target"] != "Send" {
				t.Fatalf("native taps=%v", taps)
			}
		})
	}
}

func TestNativeTapOnceScopeSharesGuard(t *testing.T) {
	p := onceFake()
	step := sendTap(map[string]any{"once_scope": "send"})
	def := mobileFixture("ctx-phone", "", map[string]any{"action": "open"}, step)
	def["steps"] = nil
	def["operations"] = map[string]any{
		"reply":   map[string]any{"steps": []any{map[string]any{"action": "open"}, step}},
		"message": map[string]any{"steps": []any{map[string]any{"action": "open"}, step}},
	}
	ctx, app := newTestCtx(t, p)
	rec := saveFixtureActor(t, ctx, app, def)
	for i, op := range []string{"reply", "message"} {
		if _, err := app.toolActorRun(ctx, map[string]any{"actor_id": rec.ID, "operation": op}); err != nil {
			t.Fatal(err)
		}
		run := executeNext(t, ctx, app)
		if i == 1 && !strings.Contains(stringFromAny(run["error"]), "once_key already reserved") {
			t.Fatalf("shared scope not enforced: %v", run["error"])
		}
	}
	if taps := nativeCalls(p, "native_tap"); len(taps) != 1 {
		t.Fatalf("native taps=%d", len(taps))
	}
}

func TestNativeListTargetNeedsComputerSupport(t *testing.T) {
	scroll := map[string]any{"action": "native_scroll_to", "native_app": "com.example", "native_required": []string{"Home"}, "native_container": "feed", "native_rows": "items", "native_target": "Ana >> Comment", "max_swipes": 4}
	step := map[string]any{"action": "native_tap", "native_app": "com.example", "native_required": []string{"Home"}, "native_container": "feed", "native_target": "Ana >> Comment"}
	t.Run("forwarded", func(t *testing.T) {
		p := onceFake("native_list_target", "native_scroll_to")
		run := runOnce(t, p, mobileFixture("ctx-phone", "", map[string]any{"action": "open"}, scroll, step), 1)[0]
		scrolls, taps := nativeCalls(p, "native_scroll_to"), nativeCalls(p, "native_tap")
		if run["status"] != "completed" || len(scrolls) != 1 || scrolls[0]["native_rows"] != "items" || scrolls[0]["native_container"] != "feed" {
			t.Fatalf("status=%v error=%v scrolls=%v", run["status"], run["error"], scrolls)
		}
		if len(taps) != 1 || taps[0]["native_container"] != "feed" || taps[0]["native_target"] != "Ana >> Comment" {
			t.Fatalf("taps=%v", taps)
		}
	})
	for name, s := range map[string]map[string]any{"tap": step, "scroll": scroll} {
		t.Run("old Computer "+name, func(t *testing.T) {
			p := onceFake("native_scroll_to")
			run := runOnce(t, p, mobileFixture("ctx-phone", "", map[string]any{"action": "open"}, s), 1)[0]
			if run["status"] == "completed" || !strings.Contains(stringFromAny(run["error"]), "native_list_target") || len(nativeCalls(p, s["action"].(string))) != 0 {
				t.Fatalf("status=%v error=%v", run["status"], run["error"])
			}
		})
	}
}

func TestNativeOnceAndListValidation(t *testing.T) {
	base := map[string]any{"native_app": "com.example", "native_required": []string{"Home"}}
	with := func(extra map[string]any) map[string]any {
		s := map[string]any{}
		for k, v := range base {
			s[k] = v
		}
		for k, v := range extra {
			s[k] = v
		}
		return s
	}
	bad := map[string]map[string]any{
		"once on native_type":       with(map[string]any{"action": "native_type", "native_target": "Box", "text": "hi", "once_key": "k"}),
		"once on tap_if_present":    with(map[string]any{"action": "native_tap_if_present", "native_target": "Send", "once_key": "k"}),
		"optional once tap":         with(map[string]any{"action": "native_tap", "native_target": "Send", "once_key": "k", "optional": true}),
		"blank once key":            with(map[string]any{"action": "native_tap", "native_target": "Send", "once_key": " "}),
		"scope without key":         with(map[string]any{"action": "native_tap", "native_target": "Send", "once_scope": "send"}),
		"container on typing":       with(map[string]any{"action": "native_type", "native_target": "Ana >> Box", "text": "hi", "native_container": "feed"}),
		"container without scoping": with(map[string]any{"action": "native_tap", "native_target": "Comment", "native_container": "feed"}),
		"container with swipes":     with(map[string]any{"action": "native_tap", "native_target": "Ana >> Comment", "native_container": "feed", "max_swipes": 2}),
		"container with direction":  with(map[string]any{"action": "native_tap", "native_target": "Ana >> Comment", "native_container": "feed", "direction": "down"}),
		"rows on a tap":             with(map[string]any{"action": "native_tap", "native_target": "Ana >> Comment", "native_container": "feed", "native_rows": "items"}),
		"scroll rows not items":     with(map[string]any{"action": "native_scroll_to", "native_target": "Ana >> Comment", "native_container": "feed", "native_rows": "clickable"}),
		"scroll items unscoped":     with(map[string]any{"action": "native_scroll_to", "native_target": "Comment", "native_container": "feed", "native_rows": "items"}),
	}
	for name, s := range bad {
		var parsed actorDefinition
		json.Unmarshal(mustJSON(mobileFixture("ctx-phone", "", map[string]any{"action": "open"}, s)), &parsed)
		if err := validateActorDefinition(parsed); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	good := []map[string]any{
		with(map[string]any{"action": "native_tap", "native_target": "Send", "once_key": "{{request_id}}", "once_scope": "send"}),
		with(map[string]any{"action": "native_tap", "native_target": "{{author}} >> Comment", "native_container": "feed"}),
		with(map[string]any{"action": "native_read", "native_target": "Ana >> android.widget.Button", "native_container": "feed", "verified_field": "post"}),
		with(map[string]any{"action": "native_scroll_to", "native_target": "{{author}} >> Comment", "native_container": "feed", "native_rows": "items", "max_swipes": 10}),
	}
	for _, s := range good {
		var parsed actorDefinition
		json.Unmarshal(mustJSON(mobileFixture("ctx-phone", "", map[string]any{"action": "open"}, s)), &parsed)
		if err := validateActorDefinition(parsed); err != nil {
			t.Errorf("%v rejected: %v", s, err)
		}
	}
	// A once-guarded tap is a write, so read-only operations refuse it.
	ro := mobileFixture("ctx-phone", "", map[string]any{"action": "open"}, with(map[string]any{"action": "native_tap", "native_target": "Send", "once_key": "k"}))
	ro["read_only"] = true
	var parsed actorDefinition
	json.Unmarshal(mustJSON(ro), &parsed)
	if err := validateActorDefinition(parsed); err == nil {
		t.Error("read_only accepted a once-guarded tap")
	}
}
