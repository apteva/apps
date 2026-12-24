package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/apteva/app-sdk"
	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
)

func TestInputErrorsSayWhetherAnythingWasSent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		action  api.Action
		reply   error
		rotate  bool
		notSent bool
	}{
		{name: "off-screen click", action: api.Action{Type: "click", X: 5000, Y: 1}, notSent: true},
		{name: "missing app id", action: api.Action{Type: "launch_app"}, notSent: true},
		{name: "unsupported key", action: api.Action{Type: "key", Key: "tab"}, notSent: true},
		{name: "stale dimensions", action: api.Action{Type: "click", X: 1, Y: 1}, rotate: true, notSent: true},
		{name: "refused text", action: api.Action{Type: "type", Text: "é"}, reply: errors.New("mobile.mobile_action: ADB typing supports printable ASCII excluding %. (code=-32000)"), notSent: true},
		{name: "lost response", action: api.Action{Type: "click", X: 1, Y: 1}, reply: errors.New("connection reset after request write")},
		{name: "timeout", action: api.Action{Type: "type", Text: "hi"}, reply: context.DeadlineExceeded},
		{name: "phone rejected the command", action: api.Action{Type: "type", Text: "hi"}, reply: errors.New("mobile.mobile_action: Android rejected the action (code=-32000)")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, f := openFake(t)
			c.call = func(ctx context.Context, tool string, args map[string]any, out any) error {
				if tool == "mobile_action" && tc.reply != nil {
					return tc.reply
				}
				return f.call(ctx, tool, args, out)
			}
			if tc.rotate {
				f.width, f.height = 800, 400
			}
			err := c.ExecuteAction(tc.action)
			if err == nil || api.InputNotDispatched(err) != tc.notSent {
				t.Fatalf("notSent=%v, want %v: %v", api.InputNotDispatched(err), tc.notSent, err)
			}
		})
	}
	// An expired lease must still end the session, not read as a retryable input.
	c, _ := openFake(t)
	c.lease.ExpiresAt = 1
	if err := c.ExecuteAction(api.Action{Type: "home"}); !errors.Is(err, api.ErrSessionExpired) || api.InputNotDispatched(err) {
		t.Fatalf("expired lease: %v", err)
	}
}

func TestStaleCoordinatesStayRejectedUntilANewScreenshot(t *testing.T) {
	c, f := openFake(t)
	f.width, f.height = 800, 400
	click := api.Action{Type: "click", X: 100, Y: 100}
	for range 2 {
		if err := c.ExecuteAction(click); err == nil || !strings.Contains(err.Error(), "dimensions changed") {
			t.Fatalf("stale click: %v", err)
		}
	}
	if _, err := c.Screenshot(); err != nil {
		t.Fatal(err)
	}
	if err := c.ExecuteAction(click); err != nil {
		t.Fatal(err)
	}
}

func TestPlainScrollNeedsNoExtraCapture(t *testing.T) {
	c, f := openFake(t)
	n := len(f.tool)
	if err := c.ExecuteAction(api.Action{Type: "scroll", Direction: "down"}); err != nil {
		t.Fatal(err)
	}
	if got := f.tool[n:]; !slices.Equal(got, []string{"mobile_action"}) {
		t.Fatalf("calls=%v", got)
	}
}

func card(inner string) string {
	return `<hierarchy><node package="com.example" class="android.widget.FrameLayout" enabled="true" bounds="[0,0][100,200]">` +
		`<node package="com.example" class="android.view.View" content-desc="Post by Ana" clickable="true" enabled="true" bounds="[0,20][100,180]">` +
		`<node package="com.example" class="android.widget.TextView" text="Ana Lopez" enabled="true" bounds="[5,25][60,45]"/>` + inner + `</node></node></hierarchy>`
}

func TestNativeTapNeverLandsOnAnotherControl(t *testing.T) {
	button := func(name, bounds string) string {
		return fmt.Sprintf(`<node package="com.example" class="android.widget.Button" content-desc="%s" clickable="true" enabled="true" bounds="%s"/>`, name, bounds)
	}
	for _, tc := range []struct {
		name, screen, target string
		x, y                 float64 // pixels; 0,0 means refused
	}{
		{"nothing in the way keeps the centre", card(""), "Ana Lopez", 50, 100},
		{"uses the matched text when the centre is another control", card(button("Delete", "[30,80][70,120]")), "Ana Lopez", 32.5, 35},
		{"avoids a control over part of the text", card(button("Delete", "[30,25][100,180]")), "Ana Lopez", 17.5, 35},
		{"refuses a fully covered text", card(button("Delete", "[0,20][100,170]")), "Ana Lopez", 0, 0},
		{"finds a free part of the matched card itself", card(button("Photo", "[0,60][100,180]")), "Post by Ana", 50, 40},
		{"same button exposed twice", card(button("inner", "[0,20][100,180]")), "Post by Ana", 50, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := &fakeDevice{screens: []string{tc.screen}}
			_, err := dev.computer(t).NativeGuarded("native_tap", "com.example", []string{"Ana Lopez"}, tc.target, "", nil, 0)
			if tc.x == 0 {
				if err == nil || errors.Is(err, ErrNativeTargetAbsent) || len(dev.taps) != 0 {
					t.Fatalf("err=%v taps=%v", err, dev.taps)
				}
				return
			}
			if err != nil || len(dev.taps) != 1 || dev.taps[0]["x"] != tc.x/100 || dev.taps[0]["y"] != tc.y/200 {
				t.Fatalf("err=%v taps=%v, want pixel %v,%v", err, dev.taps, tc.x, tc.y)
			}
		})
	}
}

const landscape = `<hierarchy><node package="com.example" class="android.widget.FrameLayout" enabled="true" bounds="[0,0][800,400]"><node package="com.example" class="android.widget.Button" text="Not now" clickable="true" enabled="true" bounds="[600,100][800,200]"/></node></hierarchy>`

// rotated is an Android session opened in portrait on a phone now in landscape.
func rotated(t *testing.T, f *fakeMobile) (*Computer, *[]map[string]any) {
	t.Helper()
	var taps []map[string]any
	c, _ := New(api.SessionTarget{}, func(ctx context.Context, tool string, args map[string]any, out any) error {
		if tool == "mobile_observe" && args["source"] == true {
			b, _ := json.Marshal(sdk.MCPResult{StructuredContent: map[string]any{"source": landscape}})
			return json.Unmarshal(b, out)
		}
		if tool == "mobile_action" {
			taps = append(taps, args)
		}
		return f.call(ctx, tool, args, out)
	})
	c.lease = lease{ID: "s", Status: "active", ExpiresAt: time.Now().Add(time.Hour).Unix(), Device: device{Platform: "android", Driver: "adb", Capabilities: []string{"source", "source_only", "selection_state"}}}
	c.display = api.DisplaySize{Width: 400, Height: 800}
	c.observed = c.display
	return c, &taps
}

func TestNativeActionsFollowARotation(t *testing.T) {
	c, taps := rotated(t, &fakeMobile{width: 800, height: 400})
	if _, err := c.NativeGuarded("native_tap_if_present", "com.example", []string{"Not now"}, "Not now", "", nil, 0); err != nil {
		t.Fatal(err)
	}
	if len(*taps) != 1 || (*taps)[0]["x"] != 0.875 || (*taps)[0]["y"] != 0.375 {
		t.Fatalf("taps=%v", *taps)
	}
	// The caller has not seen the new layout, so its old coordinates stay stale.
	if err := c.ExecuteAction(api.Action{Type: "click", X: 10, Y: 10}); err == nil || !strings.Contains(err.Error(), "dimensions changed") {
		t.Fatalf("old coordinates accepted: %v", err)
	}

	// A capture that still disagrees is its own error, never an absent marker.
	c, taps = rotated(t, &fakeMobile{width: 400, height: 800})
	_, err := c.NativeGuarded("native_tap_if_present", "com.example", []string{"Not now"}, "Not now", "", nil, 0)
	if !errors.Is(err, ErrNativeGeometry) || errors.Is(err, ErrNativeScreenMarkerAbsent) || len(*taps) != 0 {
		t.Fatalf("err=%v taps=%v", err, *taps)
	}
}

func TestPreparationWindowStartsWhenPreparationDoes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		opens := 0
		c, _ := New(api.SessionTarget{DeviceID: "iphone"}, func(context.Context, string, map[string]any, any) error {
			opens++
			if opens == 1 {
				return errors.New("device already has an exclusive session")
			}
			return errors.New("the iOS runner is still starting")
		})
		c.SetQueue(&fakeQueue{ahead: 30})
		started := time.Now()
		err := c.OpenSession(api.OpenOptions{WaitSeconds: 300})
		var failure *StartupError
		if !errors.As(err, &failure) || failure.Code != "mobile_starting" || opens < 15 || time.Since(started) > 60*time.Second {
			t.Fatalf("opens=%d after %s: %v", opens, time.Since(started), err)
		}
	})
}

type flakyQueue struct {
	fakeQueue
	fails int
}

func (q *flakyQueue) Position(ctx context.Context, device, ticket string) (int, error) {
	if q.fails > 0 {
		q.fails--
		return 0, errors.New("database is locked")
	}
	return q.fakeQueue.Position(ctx, device, ticket)
}

func TestFailedQueueReadKeepsThePlaceInLine(t *testing.T) {
	f := &fakeMobile{width: 400, height: 800}
	q := &flakyQueue{fakeQueue: fakeQueue{ahead: 2}, fails: 3}
	c := queuedComputer(t, &q.fakeQueue, f.call)
	c.SetQueue(q)
	if err := c.OpenSession(api.OpenOptions{WaitSeconds: 5}); err != nil {
		t.Fatal(err)
	}
	if len(q.joined) != 1 || q.ahead != 0 {
		t.Fatalf("joined=%v ahead=%d", q.joined, q.ahead)
	}
}

func TestSelectorOpenLinesUpWhenOnePhoneMatches(t *testing.T) {
	phone := func(id, state string) map[string]any {
		return map[string]any{"id": id, "platform": "ios", "state": state}
	}
	for _, tc := range []struct {
		name    string
		devices []any
		refused bool
	}{
		{"one usable match", []any{phone("iphone", "busy"), phone("old", "offline")}, true},
		{"several matches", []any{phone("iphone", "busy"), phone("other", "ready")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeMobile{width: 400, height: 800}
			c, _ := New(api.SessionTarget{Kind: "mobile", Platform: "ios"}, func(ctx context.Context, tool string, args map[string]any, out any) error {
				if tool == "mobile_devices" {
					b, _ := json.Marshal(map[string]any{"devices": tc.devices})
					return json.Unmarshal(b, out)
				}
				return f.call(ctx, tool, args, out)
			})
			c.SetQueue(&fakeQueue{waiting: 1})
			err := c.OpenSession(api.OpenOptions{})
			var failure *StartupError
			if refused := errors.As(err, &failure) && failure.WaitingCallers == 1; refused != tc.refused || (refused && len(f.calls) != 0) {
				t.Fatalf("refused=%v calls=%d err=%v", refused, len(f.calls), err)
			}
		})
	}
}

func TestLostOpenReplyReleasesItsLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		ref, lists := "", 0
		var closed []any
		c, _ := New(api.SessionTarget{DeviceID: "iphone"}, func(callCtx context.Context, _ string, args map[string]any, out any) error {
			if err := callCtx.Err(); err != nil {
				return err
			}
			switch args["action"] {
			case "open":
				ref, _ = args["caller_ref"].(string)
				cancel() // Mobile keeps going; its reply never arrives
				return context.Canceled
			case "list":
				lists++
				sessions := []any{map[string]any{"id": "ses_other", "status": "active", "caller_ref": "someone-else"}}
				if lists > 1 { // the lease only shows up later
					sessions = append(sessions, map[string]any{"id": "ses_lost", "status": "active", "caller_ref": ref})
				}
				b, _ := json.Marshal(map[string]any{"sessions": sessions})
				return json.Unmarshal(b, out)
			case "close":
				closed = append(closed, args["session_id"])
			}
			return nil
		})
		defer c.BindRequest(ctx)()
		if err := c.OpenSession(api.OpenOptions{}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if ref == "" || len(closed) != 1 || closed[0] != "ses_lost" || lists != 2 {
			t.Fatalf("ref=%q closed=%v lists=%d", ref, closed, lists)
		}
	})
}

func TestNativeWaitOutlastsAnotherAppInFront(t *testing.T) {
	launcher := strings.ReplaceAll(androidFixture("me"), "com.example", "com.launcher")
	dev := &fakeDevice{screens: []string{launcher, launcher, androidFixture("me")}}
	if _, err := dev.computer(t).NativeGuarded("native_wait", "com.example", []string{"Edit profile"}, "", "", nil, 5000); err != nil {
		t.Fatal(err)
	}
	// Only a wait tolerates it; a tap still refuses at once.
	dev = &fakeDevice{screens: []string{launcher, androidFixture("me")}}
	if _, err := dev.computer(t).NativeGuarded("native_tap_if_present", "com.example", []string{"Edit profile"}, "Edit profile", "", nil, 0); !errors.Is(err, ErrNativeForeground) || len(dev.taps) != 0 {
		t.Fatalf("err=%v taps=%d", err, len(dev.taps))
	}
}

func TestIOSGuardsShareTheTargetsScreenRead(t *testing.T) {
	screen := func(account string) string {
		return `<XCUIElementTypeApplication name="App" width="400" height="800"><XCUIElementTypeStaticText name="account" value="` + account + `" enabled="true" visible="true"/><XCUIElementTypeStaticText name="city" value="Paris" enabled="true" visible="true"/><XCUIElementTypeButton label="Send" enabled="true" visible="true" x="0" y="0" width="10" height="10"/></XCUIElementTypeApplication>`
	}
	for _, account := range []string{"me", "other"} {
		reads, taps := 0, 0
		c, _ := New(api.SessionTarget{}, func(_ context.Context, tool string, _ map[string]any, out any) error {
			if tool == "mobile_observe" {
				reads++
				*out.(*sdk.MCPResult) = sdk.MCPResult{StructuredContent: map[string]any{"source": screen(account)}}
			} else {
				taps++
			}
			return nil
		})
		c.lease = lease{ID: "s", ExpiresAt: time.Now().Add(time.Hour).Unix(), Device: device{Platform: "ios", Driver: "xctest", Capabilities: []string{"source", "elements"}}}
		_, err := c.NativeGuarded("native_tap", "App", []string{"Send"}, "Send", "", map[string]string{"account": "me", "city": "Paris"}, 0)
		if ok := account == "me"; (err == nil) != ok || (taps == 1) != ok || reads != 1 {
			t.Fatalf("%s: err=%v taps=%d reads=%d", account, err, taps, reads)
		}
	}
}

// The reaper reads the lease state while an action renews it.
func TestLeaseStateIsSafeDuringARunningAction(t *testing.T) {
	c, f := openFake(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			c.setLease(lease{ID: "ses_test", Status: "active", ExpiresAt: time.Now().Add(time.Minute).Unix()})
			if err := c.ensureLease(); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	reads := 0
	for running := true; running; reads++ {
		select {
		case <-done:
			running = false
		default:
		}
		state, err := c.ProviderSessionState(context.Background())
		if err != nil || state.Status != "active" || state.ExpiresAt == "" || c.SessionID() == "" {
			t.Fatalf("state=%+v err=%v", state, err)
		}
	}
	n := len(f.calls)
	if _, err := c.ProviderSessionState(context.Background()); err != nil || len(f.calls) != n || f.renews != 200 {
		t.Fatalf("state read contacted Mobile: calls %d -> %d, renews=%d", n, len(f.calls), f.renews)
	}
}
