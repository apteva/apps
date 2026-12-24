package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const callStreamLease = 20 * time.Second
const callStreamHeartbeat = 5 * time.Second

// callStreamRecheck is how soon a stream asks again after an access check that
// could not be completed.
const callStreamRecheck = time.Second
const callStreamLimit = 512
const callProjectStreamLimit = 128

type callChangeHub struct {
	mu          sync.Mutex
	subscribers map[string]map[chan struct{}]struct{}
	count       int
}

func (h *callChangeHub) subscribe(project string) (<-chan struct{}, func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subscribers == nil {
		h.subscribers = map[string]map[chan struct{}]struct{}{}
	}
	group := h.subscribers[project]
	if h.count >= callStreamLimit || len(group) >= callProjectStreamLimit {
		return nil, nil, errors.New("notification capacity reached")
	}
	if group == nil {
		group = map[chan struct{}]struct{}{}
		h.subscribers[project] = group
	}
	ch := make(chan struct{}, 1)
	group[ch] = struct{}{}
	h.count++
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(group, ch)
			h.count--
			if len(group) == 0 {
				delete(h.subscribers, project)
			}
			h.mu.Unlock()
		})
	}, nil
}
func (h *callChangeHub) notify(project string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subscribers[project] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Fingerprint only the visible call/offer state. Unrelated users' changes never
// produce events, and hints carry no call data or global sequence counters.
func (a *App) callNotificationSnapshot(r *http.Request, project string) ([32]byte, error) {
	model, _, err := a.phoneCallRead(r, project, callReadLimit(r), true)
	if err != nil {
		return [32]byte{}, err
	}
	return model.fingerprint, nil
}
func (a *App) callReadFingerprint(checked *http.Request, model callReadModel) ([32]byte, error) {
	type offer struct{ ID, Destination, Kind, Expires string }
	type entry struct {
		ID, Status, Peer, Destination, Media, Hold, Recording, Transfer string
		Offers                                                          []offer
	}
	entries := make([]entry, 0, len(model.rows))
	for _, row := range model.rows {
		e := entry{ID: row.ID, Status: row.Status, Peer: row.PeerKind, Destination: row.RoutingDestinationID, Media: row.MediaStatus, Hold: row.HoldState, Recording: effectiveRecordingControlState(row)}
		offers := model.permissions.offers[row.ID]
		if row.Transfer != nil {
			e.Transfer = row.Transfer.ID
			offers = row.RingOffers
		}
		p := phoneUserFrom(checked)
		for _, o := range offers {
			if p != nil && (!p.Destinations[o.DestinationID] || !a.phoneReadDestination(p, row.ProjectID, o.DestinationID)) {
				continue
			}
			e.Offers = append(e.Offers, offer{o.ID, o.DestinationID, o.Kind, o.ExpiresAt})
		}
		entries = append(entries, e)
	}
	// Grants affect visible controls even if the call rows did not change.
	// Include the authenticated scope so permission changes invalidate hints.
	raw, err := json.Marshal(struct {
		Scope   string
		Entries []entry
	}{callReadScope(checked, model.project, 0, false), entries})
	return sha256.Sum256(raw), err
}

// errCallStreamAccessUnknown means access could not be checked right now, which
// says nothing about whether the user still has it.
var errCallStreamAccessUnknown = errors.New("call access could not be checked")

// recheckCallStream verifies the stream's user again and returns the request
// with their current access.
func (a *App) recheckCallStream(r *http.Request, project string) (*http.Request, error) {
	if original, ok := r.Context().Value(phoneStreamRequestKey{}).(*http.Request); ok {
		checked, status, err := a.authenticateApplicationSession(original)
		if err != nil && status == http.StatusServiceUnavailable {
			return nil, errCallStreamAccessUnknown
		}
		return checked, err
	}
	p := phoneUserFrom(r)
	if p == nil {
		return r, nil
	}
	fresh, err := a.phonePrincipal(project, p.Identity)
	if err != nil {
		if errors.Is(err, errPhoneAccessDenied) {
			return nil, err
		}
		return nil, errCallStreamAccessUnknown
	}
	return withPhonePrincipal(r, fresh.forAction("call.read")), nil
}
func (a *App) handleCallNotifications(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		http.Error(w, "method not allowed", 405)
		return
	}
	project, err := a.panelProject(r)
	if err != nil {
		http.Error(w, "project not allowed", 403)
		return
	}
	if p := phoneUserFrom(r); p != nil {
		leave, ok := a.userStreams.enter(project, p.Identity)
		if !ok {
			http.Error(w, "too many open event streams for this user", 503)
			return
		}
		defer leave()
	}
	changes, close, err := a.callChanges.subscribe(project)
	if err != nil {
		http.Error(w, "notification capacity reached", 503)
		return
	}
	defer close()
	if p := phoneUserFrom(r); p != nil {
		defer a.softphoneStreams.enter(project, p.Identity)()
		// An adviser coming online may be the one a queued caller waits for.
		if ids := phoneGrantKeys(p.forAction("call.answer").Destinations); len(ids) > 0 {
			a.wakeAdviserLines(project, ids, "adviser_online")
		}
	}
	control := http.NewResponseController(w)
	// A slow or abandoned browser must not retain a stream worker indefinitely.
	write := func(payload string) error {
		_ = control.SetWriteDeadline(time.Now().Add(3 * time.Second))
		defer control.SetWriteDeadline(time.Time{})
		if _, e := fmt.Fprint(w, payload); e != nil {
			return e
		}
		return control.Flush()
	}
	send := func(payload string) error { return write("data: " + payload + "\n\n") }
	current, err := a.callNotificationSnapshot(r, project)
	if err != nil {
		http.Error(w, "call state unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	if send(fmt.Sprintf(`{"type":"calls.changed","state":"%x"}`, current)) != nil {
		return
	}
	heartbeat := time.NewTicker(callStreamHeartbeat)
	defer heartbeat.Stop()
	lease := time.NewTimer(callStreamLease)
	defer lease.Stop()
	recheck := time.NewTimer(time.Hour)
	recheck.Stop()
	defer recheck.Stop()
	verified, verifiedPolicy := r, (*phonePolicy)(nil)
	for {
		heartbeatDue := false
		select {
		case <-r.Context().Done():
			return
		case <-lease.C:
			return // reconnect through the gateway with current credentials
		case <-changes:
			// Fixed, bounded coalescing window. Continuous writes cannot keep
			// postponing an offer notification or its authorization check.
			timer := time.NewTimer(20 * time.Millisecond)
		drain:
			for {
				select {
				case <-r.Context().Done():
					timer.Stop()
					return
				case <-lease.C:
					timer.Stop()
					return
				case <-changes:
				case <-timer.C:
					break drain
				}
			}
		case <-heartbeat.C:
			heartbeatDue = true
		case <-recheck.C:
			heartbeatDue = true
		}
		// Most changes concern other people's calls. Compare what the last
		// verified access shows first, and ask the identity provider only when
		// there is something to send, access was edited, or a heartbeat is due.
		// Nothing leaves this stream before that check has passed.
		policy, policyErr := a.cachedPhonePolicy(project)
		if !heartbeatDue && policyErr == nil && policy == verifiedPolicy {
			if seen, e := a.callNotificationSnapshot(verified, project); e == nil && seen == current {
				continue
			}
		}
		checked, err := a.recheckCallStream(r, project)
		if err != nil {
			if errors.Is(err, errCallStreamAccessUnknown) {
				// Access could not be checked. Say nothing and ask again
				// shortly; the stream's own lease still ends it.
				recheck.Reset(callStreamRecheck)
				continue
			}
			_ = send(`{"type":"access.revoked"}`)
			return
		}
		verified, verifiedPolicy = checked, policy
		snapshot, e := a.callNotificationSnapshot(checked, project)
		if e != nil {
			return
		}
		if snapshot != current {
			current = snapshot
			if send(fmt.Sprintf(`{"type":"calls.changed","state":"%x"}`, current)) != nil {
				return
			}
		} else if heartbeatDue {
			if send(`{"type":"heartbeat"}`) != nil {
				return
			}
		}
	}
}

type phoneStreamRequestKey struct{}

func withPhonePrincipal(r *http.Request, p *phonePrincipal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), phonePrincipalKey{}, p))
}
