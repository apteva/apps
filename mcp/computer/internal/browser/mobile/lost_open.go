package mobile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"
)

// defaultLostOpenDelays space the background checks for a lease whose open
// reply was lost: Mobile may still be finishing that open.
var defaultLostOpenDelays = []time.Duration{2 * time.Second, 8 * time.Second, 20 * time.Second, 30 * time.Second}

func newOpenRef() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "computer-open-" + hex.EncodeToString(b)
}

// answeredByMobile reports an error Mobile itself returned. Mobile records no
// usable lease when it refuses an open, so there is nothing to release.
func answeredByMobile(err error) bool {
	return strings.Contains(err.Error(), "mobile.mobile_session:") && strings.Contains(err.Error(), "(code=-32000)")
}

// releaseLostOpen closes the lease an open may have created although its
// reply never arrived. It only touches a session carrying this open's own
// caller_ref, and never opens anything. An unresolved check continues in the
// background, independent of the caller.
func (c *Computer) releaseLostOpen(ref string) {
	call := c.call
	check := func(timeout time.Duration) bool {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return closeByRef(ctx, call, ref)
	}
	if check(5 * time.Second) {
		return
	}
	delays := c.lostOpenDelays
	if delays == nil {
		delays = defaultLostOpenDelays
	}
	go func() {
		for _, delay := range delays {
			time.Sleep(delay)
			if check(15 * time.Second) {
				return
			}
		}
	}()
}

// closeByRef reports whether the open's session was found and is over.
func closeByRef(ctx context.Context, call Caller, ref string) bool {
	var out struct {
		Sessions []struct {
			ID        string `json:"id"`
			Status    string `json:"status"`
			CallerRef string `json:"caller_ref"`
		} `json:"sessions"`
	}
	if err := call(ctx, "mobile_session", map[string]any{"action": "list"}, &out); err != nil {
		return false
	}
	for _, s := range out.Sessions {
		if s.ID == "" || s.CallerRef != ref {
			continue
		}
		switch s.Status {
		case "opening", "active", "paused", "cleanup_failed":
			var closed any
			return call(ctx, "mobile_session", map[string]any{"action": "close", "session_id": s.ID}, &closed) == nil
		}
		return true
	}
	return false
}
