package mobile

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
)

func TestStartupRetriesPreparationUntilReady(t *testing.T) {
	f := &fakeMobile{width: 400, height: 800}
	opens := 0
	caller := func(ctx context.Context, tool string, args map[string]any, out any) error {
		if tool == "mobile_session" && args["action"] == "open" {
			opens++
			if opens < 3 {
				return errors.New("mobile.mobile_session: the iOS runner is still starting; retry shortly")
			}
		}
		return f.call(ctx, tool, args, out)
	}
	c, _ := New(api.SessionTarget{Kind: "mobile", DeviceID: "iphone"}, caller)
	c.startupRetryDelay = time.Millisecond
	if err := c.OpenSession(api.OpenOptions{}); err != nil {
		t.Fatal(err)
	}
	if opens != 3 || c.SessionID() != "ses_test" {
		t.Fatalf("open attempts=%d, lease=%s", opens, c.SessionID())
	}
}
func TestStartupBudgetReturnsRetryableStateWithoutLease(t *testing.T) {
	opens := 0
	c, _ := New(api.SessionTarget{Kind: "mobile"}, func(context.Context, string, map[string]any, any) error {
		opens++
		return errors.New("setup_in_progress: the iOS runner is still starting")
	})
	c.startupWindow = 15 * time.Millisecond
	c.startupRetryDelay = 3 * time.Millisecond
	err := c.OpenSession(api.OpenOptions{})
	var failure *StartupError
	if !errors.As(err, &failure) || !failure.Retryable || failure.Code != "mobile_starting" || failure.UserActionRequired || failure.RetryAfterMS <= 0 {
		t.Fatalf("preparation error: %#v", err)
	}
	if opens < 2 || c.SessionID() != "" {
		t.Fatalf("attempts=%d, lease=%q", opens, c.SessionID())
	}
}
func TestStartupDoesNotReplayAuthorizationOrUnknownOutcomes(t *testing.T) {
	for _, tc := range []struct {
		message string
		code    string
	}{
		{"Timed out while enabling automation mode.", "mobile_authorization_required"},
		{"unlock the device and keep it unlocked", "mobile_authorization_required"},
		{"enable Developer Mode on the device", "mobile_setup_required"},
		{"the iOS runner stopped while starting", "mobile_startup_failed"},
		{"the iOS runner did not answer within 4 minutes", "mobile_startup_failed"},
		{"platform.apps.call permission denied", ""},
		{"connection reset after request write", ""},
	} {
		t.Run(tc.message, func(t *testing.T) {
			calls := 0
			cause := errors.New(tc.message)
			c, _ := New(api.SessionTarget{Kind: "mobile"}, func(_ context.Context, _ string, args map[string]any, _ any) error {
				if args["action"] == "open" { // checking for a lost lease is not a replay
					calls++
				}
				return cause
			})
			err := c.OpenSession(api.OpenOptions{})
			if calls != 1 || !errors.Is(err, cause) {
				t.Fatalf("calls=%d, cause lost: %v", calls, err)
			}
			var failure *StartupError
			if tc.code == "" {
				if errors.As(err, &failure) {
					t.Fatal("unknown outcome misclassified as preparation")
				}
				return
			}
			if !errors.As(err, &failure) || failure.Code != tc.code || failure.Retryable || !failure.UserActionRequired {
				t.Fatalf("unexpected startup state: %#v", err)
			}
		})
	}
}
func TestStartupCancellationStopsPreparationRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	c, _ := New(api.SessionTarget{Kind: "mobile"}, func(context.Context, string, map[string]any, any) error {
		calls++
		cancel()
		return errors.New("setup_in_progress")
	})
	defer c.BindRequest(ctx)()
	if err := c.OpenSession(api.OpenOptions{}); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("calls=%d, cancellation=%v", calls, err)
	}
	// A request timeout is an unknown open outcome; never retry it as preparation.
	calls = 0
	c, _ = New(api.SessionTarget{Kind: "mobile"}, func(_ context.Context, _ string, args map[string]any, _ any) error {
		if args["action"] == "open" {
			calls++
		}
		return fmt.Errorf("request: %w", context.DeadlineExceeded)
	})
	if err := c.OpenSession(api.OpenOptions{}); !errors.Is(err, context.DeadlineExceeded) || calls != 1 {
		t.Fatalf("calls=%d, timeout=%v", calls, err)
	}
}

// Mobile's busy refusals arrive as plain MCP error text (the device_busy code
// does not survive the app-to-app call), so each message must classify.
var mobileBusyMessages = []string{
	"mobile.mobile_session: device already has an exclusive session (code=-32000)",
	"mobile.mobile_session: device already has a reserved lease; wait for cleanup or inspect session history (code=-32000)",
	"mobile.mobile_session: another Mobile process has reserved this device (code=-32000)",
	"mobile.mobile_session: all matching devices are busy (code=-32000)",
	"device_busy: device already has an exclusive session",
}

func TestBusyOpenFailsAtOnceWithoutWait(t *testing.T) {
	for _, message := range mobileBusyMessages {
		t.Run(message, func(t *testing.T) {
			calls := 0
			c, _ := New(api.SessionTarget{Kind: "mobile", DeviceID: "iphone"}, func(context.Context, string, map[string]any, any) error {
				calls++
				return errors.New(message)
			})
			err := c.OpenSession(api.OpenOptions{})
			var failure *StartupError
			if !errors.As(err, &failure) || failure.Code != DeviceBusyCode || !failure.Retryable || failure.UserActionRequired || failure.RetryAfterMS <= 0 {
				t.Fatalf("busy error: %#v", err)
			}
			if calls != 1 || c.SessionID() != "" {
				t.Fatalf("calls=%d, lease=%q", calls, c.SessionID())
			}
		})
	}
}

func TestBusyOpenWaitsUntilPhoneFrees(t *testing.T) {
	f := &fakeMobile{width: 400, height: 800}
	opens := 0
	caller := func(ctx context.Context, tool string, args map[string]any, out any) error {
		if tool == "mobile_session" && args["action"] == "open" {
			opens++
			if opens < 4 {
				return errors.New("mobile.mobile_session: device already has an exclusive session (code=-32000)")
			}
		}
		return f.call(ctx, tool, args, out)
	}
	c, _ := New(api.SessionTarget{Kind: "mobile", DeviceID: "iphone"}, caller)
	c.busyRetryDelay = time.Millisecond
	if err := c.OpenSession(api.OpenOptions{WaitSeconds: 5}); err != nil {
		t.Fatal(err)
	}
	if opens != 4 || c.SessionID() != "ses_test" {
		t.Fatalf("open attempts=%d, lease=%s", opens, c.SessionID())
	}
}

func TestBusyWaitEndsWithBusyErrorAndNoLease(t *testing.T) {
	opens := 0
	c, _ := New(api.SessionTarget{Kind: "mobile", DeviceID: "iphone"}, func(context.Context, string, map[string]any, any) error {
		opens++
		return errors.New("all matching devices are busy")
	})
	c.busyRetryDelay = 100 * time.Millisecond
	started := time.Now()
	err := c.OpenSession(api.OpenOptions{WaitSeconds: 1})
	var failure *StartupError
	if !errors.As(err, &failure) || failure.Code != DeviceBusyCode || !failure.Retryable || failure.WaitedSeconds != 1 {
		t.Fatalf("busy error after wait: %#v", err)
	}
	if elapsed := time.Since(started); elapsed < time.Second || elapsed > 2*time.Second {
		t.Fatalf("waited %s for a 1 s wait", elapsed)
	}
	if opens < 3 || c.SessionID() != "" {
		t.Fatalf("attempts=%d, lease=%q", opens, c.SessionID())
	}
}

func TestBusyWaitStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	c, _ := New(api.SessionTarget{Kind: "mobile", DeviceID: "iphone"}, func(context.Context, string, map[string]any, any) error {
		calls++
		if calls == 2 {
			cancel()
		}
		return errors.New("device already has an exclusive session")
	})
	c.busyRetryDelay = time.Millisecond
	defer c.BindRequest(ctx)()
	if err := c.OpenSession(api.OpenOptions{WaitSeconds: 60}); !errors.Is(err, context.Canceled) || calls != 2 {
		t.Fatalf("calls=%d, cancellation=%v", calls, err)
	}
}

func TestBusyWaitDoesNotReplayOtherFailures(t *testing.T) {
	// A missing or disallowed phone is not busy; waiting must not retry it.
	calls := 0
	cause := errors.New("mobile.mobile_session: no matching device; inspect mobile_devices for setup diagnostics (code=-32000)")
	c, _ := New(api.SessionTarget{Kind: "mobile", DeviceID: "iphone"}, func(context.Context, string, map[string]any, any) error { calls++; return cause })
	c.busyRetryDelay = time.Millisecond
	if err := c.OpenSession(api.OpenOptions{WaitSeconds: 60}); !errors.Is(err, cause) || calls != 1 {
		t.Fatalf("calls=%d, err=%v", calls, err)
	}
}

func TestWaitSecondsRange(t *testing.T) {
	for _, wait := range []int{-1, MaxOpenWaitSeconds + 1} {
		c, _ := New(api.SessionTarget{Kind: "mobile"}, func(context.Context, string, map[string]any, any) error {
			t.Fatal("open must not be dispatched")
			return nil
		})
		if err := c.OpenSession(api.OpenOptions{WaitSeconds: wait}); err == nil {
			t.Fatalf("wait_seconds=%d accepted", wait)
		}
	}
}
