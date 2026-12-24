package mobile

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
)

// fakeQueue puts `ahead` waiters in front of every new ticket; each Position
// call lets one of them through.
type fakeQueue struct {
	mu      sync.Mutex
	ahead   int
	waiting int
	joinErr error
	joined  []string
	left    []string
	polls   int
}

func (q *fakeQueue) Join(_ context.Context, device string) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.joinErr != nil {
		return "", q.joinErr
	}
	q.joined = append(q.joined, device)
	return "wt_1", nil
}
func (q *fakeQueue) Position(context.Context, string, string) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.polls++
	n := q.ahead
	if q.ahead > 0 {
		q.ahead--
	}
	return n, nil
}
func (q *fakeQueue) Waiting(context.Context, string) (int, error) { return q.waiting, nil }
func (q *fakeQueue) Leave(_ context.Context, _ string, ticket string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.left = append(q.left, ticket)
}

func queuedComputer(t *testing.T, q *fakeQueue, call Caller) *Computer {
	t.Helper()
	c, _ := New(api.SessionTarget{Kind: "mobile", DeviceID: "iphone"}, call)
	c.SetQueue(q)
	c.queuePoll = time.Millisecond
	c.busyRetryDelay = time.Millisecond
	return c
}

func TestQueuedOpenAsksMobileOnlyAtHeadOfLine(t *testing.T) {
	f := &fakeMobile{width: 400, height: 800}
	q := &fakeQueue{ahead: 3}
	opens := 0
	c := queuedComputer(t, q, func(ctx context.Context, tool string, args map[string]any, out any) error {
		if tool == "mobile_session" && args["action"] == "open" {
			opens++
			if q.ahead > 0 {
				t.Fatal("Mobile was asked while others were ahead in line")
			}
		}
		return f.call(ctx, tool, args, out)
	})
	if err := c.OpenSession(api.OpenOptions{WaitSeconds: 5}); err != nil {
		t.Fatal(err)
	}
	if opens != 1 || q.polls != 4 || len(q.joined) != 1 || len(q.left) != 1 {
		t.Fatalf("opens=%d polls=%d joined=%v left=%v", opens, q.polls, q.joined, q.left)
	}
}

func TestOpenWithoutWaitCannotJumpTheLine(t *testing.T) {
	q := &fakeQueue{waiting: 2}
	c := queuedComputer(t, q, func(context.Context, string, map[string]any, any) error {
		t.Fatal("Mobile was asked ahead of waiting callers")
		return nil
	})
	err := c.OpenSession(api.OpenOptions{})
	var failure *StartupError
	if !errors.As(err, &failure) || failure.Code != DeviceBusyCode || failure.WaitingCallers != 2 || !failure.Retryable {
		t.Fatalf("line-jump refusal: %#v", err)
	}
	if len(q.joined) != 0 {
		t.Fatal("an open without wait joined the line")
	}
}

func TestWaitEndsWhileStillInLine(t *testing.T) {
	q := &fakeQueue{ahead: 1 << 30}
	c := queuedComputer(t, q, func(context.Context, string, map[string]any, any) error {
		t.Fatal("Mobile was asked while others were ahead in line")
		return nil
	})
	c.queuePoll = 50 * time.Millisecond
	err := c.OpenSession(api.OpenOptions{WaitSeconds: 1})
	var failure *StartupError
	if !errors.As(err, &failure) || failure.Code != DeviceBusyCode || failure.QueuePosition < 2 || failure.WaitedSeconds != 1 {
		t.Fatalf("still in line: %#v", err)
	}
	if len(q.left) != 1 || c.SessionID() != "" {
		t.Fatalf("ticket not released: left=%v lease=%q", q.left, c.SessionID())
	}
}

func TestHeadOfLineRetriesBusyPhoneAndLeavesOnFailure(t *testing.T) {
	q := &fakeQueue{}
	opens := 0
	cause := errors.New("no matching device; inspect mobile_devices for setup diagnostics")
	c := queuedComputer(t, q, func(_ context.Context, _ string, args map[string]any, _ any) error {
		if args["action"] != "open" {
			return cause
		}
		opens++
		if opens < 3 {
			return errors.New("device already has an exclusive session")
		}
		return cause
	})
	if err := c.OpenSession(api.OpenOptions{WaitSeconds: 5}); !errors.Is(err, cause) || opens != 3 {
		t.Fatalf("opens=%d err=%v", opens, err)
	}
	if len(q.left) != 1 {
		t.Fatalf("ticket not released after failure: %v", q.left)
	}
}

func TestQueueUnavailableFallsBackToRetries(t *testing.T) {
	f := &fakeMobile{width: 400, height: 800}
	q := &fakeQueue{joinErr: errors.New("database is locked")}
	opens := 0
	c := queuedComputer(t, q, func(ctx context.Context, tool string, args map[string]any, out any) error {
		if tool == "mobile_session" && args["action"] == "open" {
			opens++
			if opens < 2 {
				return errors.New("all matching devices are busy")
			}
		}
		return f.call(ctx, tool, args, out)
	})
	if err := c.OpenSession(api.OpenOptions{WaitSeconds: 5}); err != nil || opens != 2 {
		t.Fatalf("opens=%d err=%v", opens, err)
	}
}

func TestSelectorOpenIsNotQueued(t *testing.T) {
	f := &fakeMobile{width: 400, height: 800}
	q := &fakeQueue{waiting: 5, ahead: 5}
	c, _ := New(api.SessionTarget{Kind: "mobile", Platform: "ios"}, f.call)
	c.SetQueue(q)
	if err := c.OpenSession(api.OpenOptions{WaitSeconds: 5}); err != nil {
		t.Fatal(err)
	}
	if len(q.joined) != 0 || q.polls != 0 {
		t.Fatal("selector open used a phone's line")
	}
}

// lapsingQueue refuses the first ticket's check-in, as when it went stale.
type lapsingQueue struct {
	fakeQueue
	lapsed bool
}

func (q *lapsingQueue) Position(ctx context.Context, device, ticket string) (int, error) {
	if !q.lapsed {
		q.lapsed = true
		return 0, ErrTicketLapsed
	}
	return q.fakeQueue.Position(ctx, device, ticket)
}

func TestLapsedTicketRejoinsInsteadOfSkippingTheLine(t *testing.T) {
	f := &fakeMobile{width: 400, height: 800}
	q := &lapsingQueue{fakeQueue: fakeQueue{ahead: 2}}
	opens := 0
	c, _ := New(api.SessionTarget{Kind: "mobile", DeviceID: "iphone"}, func(ctx context.Context, tool string, args map[string]any, out any) error {
		if tool == "mobile_session" && args["action"] == "open" {
			opens++
			if q.ahead > 0 {
				t.Fatal("lapsed waiter skipped the line")
			}
		}
		return f.call(ctx, tool, args, out)
	})
	c.SetQueue(q)
	c.queuePoll = time.Millisecond
	if err := c.OpenSession(api.OpenOptions{WaitSeconds: 5}); err != nil {
		t.Fatal(err)
	}
	if len(q.joined) != 2 || len(q.left) != 2 || opens != 1 || q.left[1] != "wt_1" {
		t.Fatalf("joined=%v left=%v opens=%d", q.joined, q.left, opens)
	}
}

// brokenQueue joins but can never report a position.
type brokenQueue struct{ fakeQueue }

func (q *brokenQueue) Position(context.Context, string, string) (int, error) {
	return 0, errors.New("database is locked")
}

func TestBrokenQueueFallsBackInsteadOfSpinning(t *testing.T) {
	f := &fakeMobile{width: 400, height: 800}
	q := &brokenQueue{}
	c, _ := New(api.SessionTarget{Kind: "mobile", DeviceID: "iphone"}, f.call)
	c.SetQueue(q)
	c.queuePoll = time.Millisecond
	if err := c.OpenSession(api.OpenOptions{WaitSeconds: 5}); err != nil {
		t.Fatal(err)
	}
	if len(q.joined) != 1 || len(q.left) != 1 {
		t.Fatalf("joined=%d left=%d", len(q.joined), len(q.left))
	}
}
