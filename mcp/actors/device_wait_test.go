package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func busyPhoneFake(open func(in map[string]any) map[string]any) *fakePlatform {
	p := mobileFake()
	base := p.readViewsResponse
	p.readViewsResponse = func(tool string, in map[string]any) map[string]any {
		if tool == "computer.browser_open" && open != nil {
			if r := open(in); r != nil {
				return r
			}
		}
		return base(tool, in)
	}
	return p
}

func runMobileFixture(t *testing.T, p *fakePlatform, browser map[string]any, maxSeconds int) map[string]any {
	t.Helper()
	ctx, a := newTestCtx(t, p)
	def := mobileFixture("ctx-phone", "", map[string]any{"action": "open"}, map[string]any{"action": "screenshot"})
	for k, v := range browser {
		def["browser"].(map[string]any)[k] = v
	}
	def["limits"].(map[string]any)["max_duration_seconds"] = maxSeconds
	rec := saveFixtureActor(t, ctx, a, def)
	if _, err := a.toolActorRun(ctx, map[string]any{"actor_id": rec.ID}); err != nil {
		t.Fatal(err)
	}
	run := executeNext(t, ctx, a)
	var locks int
	ctx.AppDB().QueryRow(`SELECT count(*) FROM actors_context_locks`).Scan(&locks)
	if locks != 0 {
		t.Fatalf("leaked %d locks", locks)
	}
	return run
}

func openCalls(p *fakePlatform) []fakeCall {
	var out []fakeCall
	for _, c := range p.calls {
		if c.app == "computer" && c.tool == "browser_open" {
			out = append(out, c)
		}
	}
	return out
}

func TestMobileDeviceWaitSizing(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name      string
		setting   any
		remaining time.Duration
		want      int
	}{
		{"default", nil, 10 * time.Minute, 120},
		{"definition raises", 300, 20 * time.Minute, 300},
		{"definition above max", 900, 20 * time.Minute, 300},
		{"remaining time bounds it", nil, 100 * time.Second, 70},
		{"under margin", nil, 25 * time.Second, 0},
		{"zero fails at once", 0, 10 * time.Minute, 0},
		{"rendered template", "45", 10 * time.Minute, 45},
	} {
		got := mobileDeviceWait(actorBrowser{Backend: "mobile", DeviceWaitSeconds: tc.setting}, now.Add(tc.remaining+500*time.Millisecond))
		if got != tc.want {
			t.Fatalf("%s: wait = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestDeviceWaitSecondsValidation(t *testing.T) {
	for _, tc := range []struct {
		b  actorBrowser
		ok bool
	}{
		{actorBrowser{Backend: "mobile", DeviceWaitSeconds: float64(0)}, true},
		{actorBrowser{Backend: "mobile", DeviceWaitSeconds: float64(300)}, true},
		{actorBrowser{Backend: "mobile", DeviceWaitSeconds: "{{phone_wait}}"}, true},
		{actorBrowser{Backend: "mobile", DeviceWaitSeconds: float64(301)}, false},
		{actorBrowser{Backend: "mobile", DeviceWaitSeconds: 1.5}, false},
		{actorBrowser{Backend: "mobile", DeviceWaitSeconds: float64(-1)}, false},
		{actorBrowser{Backend: "browserbase", DeviceWaitSeconds: float64(60)}, false},
	} {
		if err := validateDeviceWaitSeconds(tc.b); (err == nil) != tc.ok {
			t.Fatalf("%+v: err = %v", tc.b, err)
		}
	}
}

func TestMobileOpenSendsWaitAndCompletes(t *testing.T) {
	p := busyPhoneFake(nil)
	run := runMobileFixture(t, p, nil, 120)
	if run["status"] != "completed" {
		t.Fatalf("run = %v (%v)", run["status"], run["error"])
	}
	opens := openCalls(p)
	if len(opens) != 1 {
		t.Fatalf("opens = %d", len(opens))
	}
	// 120 s run, 30 s margin: about 90 s (the clock has moved a little).
	if w := intFromAny(opens[0].args["wait_seconds"]); w < 85 || w > 90 {
		t.Fatalf("wait_seconds = %v", opens[0].args["wait_seconds"])
	}
}

func TestMobileOpenZeroWaitSendsNone(t *testing.T) {
	p := busyPhoneFake(nil)
	run := runMobileFixture(t, p, map[string]any{"device_wait_seconds": 0}, 120)
	if run["status"] != "completed" {
		t.Fatalf("run = %v (%v)", run["status"], run["error"])
	}
	if _, sent := openCalls(p)[0].args["wait_seconds"]; sent {
		t.Fatalf("device_wait_seconds=0 still sent wait_seconds: %v", openCalls(p)[0].args)
	}
}

func TestMobileOpenBusyFailsWithRealCode(t *testing.T) {
	p := busyPhoneFake(func(in map[string]any) map[string]any {
		return map[string]any{"success": false, "failed": true, "backend": "mobile", "status": "busy", "error_code": "mobile_device_busy", "error": "The phone stayed in use by another session for 90 s; no Computer session has been opened.", "retryable": true, "waited_seconds": 90}
	})
	run := runMobileFixture(t, p, nil, 120)
	msg := stringFromAny(run["error"])
	if run["status"] != "failed" || !strings.Contains(msg, "mobile_device_busy") || !strings.Contains(msg, "in use by another session (waited 90 s)") || strings.Contains(msg, "empty session_id") {
		t.Fatalf("run = %v: %s", run["status"], msg)
	}
	if countCalls(p, "computer", "browser_close") != 0 {
		t.Fatal("busy open left a session to close")
	}
}

func TestMobileOpenOtherStartupResult(t *testing.T) {
	p := busyPhoneFake(func(in map[string]any) map[string]any {
		return map[string]any{"success": false, "error_code": "mobile_authorization_required", "error": "Mobile needs authorization on the iPhone before Computer can open a session.", "next_step": "Keep the iPhone unlocked and complete the passcode prompt."}
	})
	run := runMobileFixture(t, p, nil, 120)
	msg := stringFromAny(run["error"])
	if run["status"] != "failed" || !strings.Contains(msg, "mobile_authorization_required") || !strings.Contains(msg, "needs authorization") || !strings.Contains(msg, "passcode prompt") {
		t.Fatalf("run = %v: %s", run["status"], msg)
	}
}

func TestMobileOpenOlderComputerFallsBack(t *testing.T) {
	p := busyPhoneFake(nil)
	p.openErrors = []error{errors.New("unsupported_argument: browser_session does not support wait_seconds; omit unknown fields and use the published tool schema")}
	run := runMobileFixture(t, p, nil, 120)
	if run["status"] != "completed" {
		t.Fatalf("run = %v (%v)", run["status"], run["error"])
	}
	opens := openCalls(p)
	if len(opens) != 2 {
		t.Fatalf("opens = %d", len(opens))
	}
	if _, sent := opens[0].args["wait_seconds"]; !sent {
		t.Fatal("first open should carry wait_seconds")
	}
	if _, sent := opens[1].args["wait_seconds"]; sent {
		t.Fatal("fallback open should drop wait_seconds")
	}
}

func TestMobileOpenOtherUnsupportedArgumentNotRetried(t *testing.T) {
	p := busyPhoneFake(nil)
	p.openErrors = []error{errors.New("unsupported_argument: browser_session does not support proxy_sticky")}
	run := runMobileFixture(t, p, nil, 120)
	if run["status"] != "failed" || len(openCalls(p)) != 1 {
		t.Fatalf("run = %v, opens = %d", run["status"], len(openCalls(p)))
	}
}
