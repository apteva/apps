package mobile

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

const defaultStartupWindow = 18 * time.Second
const defaultStartupRetryDelay = time.Second

// MaxOpenWaitSeconds caps how long an open may wait for a busy phone.
const MaxOpenWaitSeconds = 300

// DeviceBusyCode is returned when another session holds the phone.
const DeviceBusyCode = "mobile_device_busy"

const defaultBusyRetryDelay = 3 * time.Second
const busyRetryAfterMS = 5000

// busyMarkers match Mobile's refusals when another session holds the phone.
// Mobile's error code does not survive the app-to-app MCP call, so the
// messages are matched; "device_busy" also covers a code-prefixed message.
// Each of these refusals happens before Mobile records a session, so
// retrying the open cannot leave a stray lease on the phone.
var busyMarkers = []string{
	"device_busy",
	"device already has an exclusive session",
	"device already has a reserved lease",
	"another mobile process has reserved this device",
	"all matching devices are busy",
}

// StartupError separates safe-to-retry preparation from a phone or Xcode
// authorization gate. It is only used while opening a lease, never for input.
type StartupError struct {
	Code               string
	Status             string
	Retryable          bool
	UserActionRequired bool
	RetryAfterMS       int
	Message            string
	NextStep           string
	Cause              error
	// WaitedSeconds is how long the open waited for a busy phone.
	WaitedSeconds int
	// QueuePosition is the open's place in the phone's line (1 = next) when
	// its wait ended; 0 when it was not in line.
	QueuePosition int
	// WaitingCallers counts callers already in line when an open that does
	// not wait was refused.
	WaitingCallers int
}

func busyFailure(cause error) *StartupError {
	return &StartupError{Code: DeviceBusyCode, Status: "busy", Retryable: true, RetryAfterMS: busyRetryAfterMS, Message: "The phone is in use by another session; no Computer session has been opened.", NextStep: fmt.Sprintf("Retry browser_session(action=open) after retry_after_ms, or pass wait_seconds (up to %d) so Computer waits for the phone in line.", MaxOpenWaitSeconds), Cause: cause}
}

func (e *StartupError) Error() string { return e.Message }
func (e *StartupError) Unwrap() error { return e.Cause }

func classifyStartup(err error) *StartupError {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	message := strings.ToLower(err.Error())
	for _, marker := range busyMarkers {
		if strings.Contains(message, marker) {
			return busyFailure(err)
		}
	}
	switch {
	case strings.Contains(message, "timed out while enabling automation mode"), strings.Contains(message, "enter iphone passcode"), strings.Contains(message, "passcode for xctest"), strings.Contains(message, "unlock the device"), strings.Contains(message, "unlock the iphone"):
		return &StartupError{Code: "mobile_authorization_required", Status: "needs_user_action", UserActionRequired: true, Message: "Mobile needs authorization on the iPhone before Computer can open a session.", NextStep: "Keep the iPhone unlocked and complete any XCTest / Enable UI Automation passcode prompt directly on the phone, then retry browser_session(action=open).", Cause: err}
	case strings.Contains(message, "developer mode"), strings.Contains(message, "tap trust"), strings.Contains(message, "trust the developer"), strings.Contains(message, "could not sign"), strings.Contains(message, "xcode > settings > accounts"):
		return &StartupError{Code: "mobile_setup_required", Status: "needs_user_action", UserActionRequired: true, Message: "Mobile needs device or Xcode setup before Computer can open a session.", NextStep: "Inspect mobile_setup(action=status) and complete the reported device trust, Developer Mode or Xcode signing step, then retry open.", Cause: err}
	case strings.Contains(message, "setup_in_progress"), strings.Contains(message, "the ios runner is still starting"):
		return &StartupError{Code: "mobile_starting", Status: "starting", Retryable: true, RetryAfterMS: 2000, Message: "Mobile's native runner is still preparing; no Computer session has been opened.", NextStep: "Retry browser_session(action=open) shortly. Keep the phone unlocked; if iOS shows an XCTest / Enable UI Automation passcode prompt, complete it directly on the phone. Preparation may take a few minutes.", Cause: err}
	case strings.Contains(message, "the ios runner stopped while starting"), strings.Contains(message, "the ios runner did not answer within"):
		return &StartupError{Code: "mobile_startup_failed", Status: "needs_user_action", UserActionRequired: true, Message: "Mobile's native runner could not finish starting; no Computer session has been opened.", NextStep: "Inspect Mobile setup and the phone for an XCTest / Enable UI Automation authorization prompt before retrying. If setup is ready and no prompt appears, inspect Xcode's runner diagnostics.", Cause: err}
	}
	return nil
}

// openLease only retries explicit refusals: preparation within the startup
// window, and a busy phone within the caller's wait. A transport error can
// mean a lease was created with a lost reply; never replay that request.
// The windows only decide whether to start another attempt, so an attempt
// in flight is never cut off by them.
//
// With a Queue and an exact device, a waiting open joins the phone's line and
// asks Mobile only once it is at the head, so the oldest waiter gets the phone
// first. An open that does not wait is refused while others are in line.
func (c *Computer) openLease(args map[string]any, out any, wait time.Duration) error {
	window, delay, busyDelay, queuePoll := c.startupWindow, c.startupRetryDelay, c.busyRetryDelay, c.queuePoll
	if window <= 0 {
		window = defaultStartupWindow
	}
	if delay <= 0 {
		delay = defaultStartupRetryDelay
	}
	if busyDelay <= 0 {
		busyDelay = defaultBusyRetryDelay
	}
	if queuePoll <= 0 {
		queuePoll = defaultQueuePoll
	}
	ctx := c.ctx()
	start := time.Now()
	var preparing time.Time // when Mobile first said its runner was starting
	device, ticket, rejoins, listErrors := c.queueDevice(ctx), "", 0, 0
	if device != "" {
		// A single matching phone is opened by id, as the one lined up for.
		args["device_id"] = device
	}
	// caller_ref finds this open's lease if its reply is lost.
	ref := newOpenRef()
	args["caller_ref"] = ref
	// Always give up the current place in line, whichever ticket it is by then.
	defer func() { c.leaveQueue(device, ticket) }()
	if device != "" {
		if wait > 0 {
			// If the waiting list is unavailable, fall back to plain retries.
			if t, err := c.queue.Join(ctx, device); err == nil {
				ticket = t
			}
		} else if n, err := c.queue.Waiting(ctx, device); err == nil && n > 0 {
			return busyInLine(n)
		}
	}
	for {
		if ticket != "" {
			ahead, err := c.queue.Position(ctx, device, ticket)
			if err == nil {
				listErrors = 0
			}
			if err != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil && !errors.Is(err, ErrTicketLapsed) && listErrors < maxQueueErrors {
				// The list could not be read: the ticket still holds its place.
				listErrors++
				elapsed := time.Since(start)
				if elapsed >= wait {
					failure := busyFailure(err)
					failure.WaitedSeconds = int(elapsed.Round(time.Second) / time.Second)
					return failure
				}
				if err := sleepContext(ctx, min(queuePoll, wait-elapsed)); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				// The ticket lapsed: rejoin at the back. If the list stays
				// unavailable, fall back to plain retries.
				lapsed := errors.Is(err, ErrTicketLapsed)
				c.leaveQueue(device, ticket)
				ticket = ""
				if lapsed && rejoins < maxQueueRejoins {
					rejoins++
					if t, joinErr := c.queue.Join(ctx, device); joinErr == nil {
						ticket = t
						continue
					}
				}
			} else if ahead > 0 {
				elapsed := time.Since(start)
				if elapsed >= wait {
					failure := busyFailure(nil)
					failure.WaitedSeconds = int(elapsed.Round(time.Second) / time.Second)
					failure.QueuePosition = ahead + 1
					failure.Message = fmt.Sprintf("Waited %d s in line for the phone (position %d); no Computer session has been opened.", failure.WaitedSeconds, failure.QueuePosition)
					return failure
				}
				if err := sleepContext(ctx, min(queuePoll, wait-elapsed)); err != nil {
					return err
				}
				continue
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := c.invoke(ctx, "mobile_session", args, out)
		if err == nil {
			return nil
		}
		failure := classifyStartup(err)
		if failure == nil && !answeredByMobile(err) {
			c.releaseLostOpen(ref)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if failure == nil {
			return err
		}
		if !failure.Retryable {
			return failure
		}
		next, limit, elapsed := delay, window, time.Since(start)
		if failure.Code == DeviceBusyCode {
			if wait <= 0 {
				return failure
			}
			// Jitter keeps callers waiting on the same phone out of lockstep.
			next, limit = busyDelay+rand.N(busyDelay/2+1), wait
			// Make one last attempt right at the end of the wait.
			if remaining := wait - elapsed; remaining > 0 && next > remaining {
				next = remaining
			}
		}
		spent := elapsed
		if failure.Code != DeviceBusyCode {
			// The preparation window starts when preparation does; time spent
			// waiting for a busy phone does not use it up.
			if preparing.IsZero() {
				preparing = time.Now()
			}
			spent = time.Since(preparing)
		}
		if spent+next > limit {
			if failure.Code == DeviceBusyCode {
				failure.WaitedSeconds = int(elapsed.Round(time.Second) / time.Second)
				failure.Message = fmt.Sprintf("The phone stayed in use by another session for %d s; no Computer session has been opened.", failure.WaitedSeconds)
				if ticket != "" {
					failure.QueuePosition = 1
				}
			}
			return failure
		}
		if err := sleepContext(ctx, next); err != nil {
			return err
		}
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// busyInLine refuses an open that does not wait while others are in line,
// so it cannot take the phone ahead of them. Mobile was not called.
func busyInLine(waiting int) *StartupError {
	failure := busyFailure(nil)
	failure.WaitingCallers = waiting
	failure.Message = fmt.Sprintf("%d caller(s) are already waiting for this phone; no Computer session has been opened.", waiting)
	return failure
}
