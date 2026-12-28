package main

import (
	"context"
	"strings"
	"sync"
	"time"
)

// The device gate admits one action per session. Its cancellation handle
// must remain reachable without taking that gate (stop, close and USB loss).
type sessionAction struct {
	cancel    context.CancelFunc
	rebooting bool
}
type opRegistry struct {
	mu       sync.Mutex
	ops      map[string]*sessionAction
	stopping map[string]int
	closing  map[string]int
}

func newOpRegistry() *opRegistry {
	return &opRegistry{ops: make(map[string]*sessionAction), stopping: make(map[string]int), closing: make(map[string]int)}
}

func (r *opRegistry) track(sid string, cancel context.CancelFunc) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ops[sid] = &sessionAction{cancel: cancel}
	if r.stopping[sid] > 0 {
		cancel()
	}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.ops, sid)
	}
}

// beginReboot covers only the command and readiness checks. A close queued
// during cleanup must also prevent the subsequent reboot from starting.
func (r *opRegistry) beginReboot(sid string) (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	op := r.ops[sid]
	if op == nil || r.stopping[sid] > 0 || r.closing[sid] > 0 {
		return nil, problem("session_stopped", "session ended before reboot")
	}
	op.rebooting = true
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		op.rebooting = false
	}, nil
}

func (r *opRegistry) disconnect(sid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if op := r.ops[sid]; op != nil && !op.rebooting {
		op.cancel()
	}
}

func (r *opRegistry) cancelAll(sid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if op := r.ops[sid]; op != nil {
		op.cancel()
	}
}

// Closing normally waits for the current command. A reboot can hold the
// gate for minutes, so interrupt it just as an explicit stop would.
func (r *opRegistry) ending(sid string, stop bool) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	pending := r.closing
	if stop {
		pending = r.stopping
	}
	pending[sid]++
	if op := r.ops[sid]; op != nil && (stop || op.rebooting) {
		op.cancel()
	}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		pending[sid]--
		if pending[sid] == 0 {
			delete(pending, sid)
		}
	}
}

func (r *opRegistry) isStopping(sid string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopping[sid] > 0 || r.closing[sid] > 0
}

// endReason maps a terminal session status to the reason reported in events.
func endReason(status string) string {
	switch status {
	case "closed", "stopped", "expired", "interrupted", "device_lost":
		return status
	}
	return ""
}

// recordEnd stores when and why a session ended and announces it.
func (e *engine) recordEnd(s Session, status, stopReason, stoppedBy string) {
	reason := endReason(status)
	if reason == "" {
		return
	}
	now := time.Now()
	_, _ = e.db.Exec(`INSERT INTO mobile_session_meta(session_id,ended_at,end_reason,stop_reason,stopped_by) VALUES (?,?,?,?,?)
		ON CONFLICT(session_id) DO UPDATE SET ended_at=excluded.ended_at,end_reason=excluded.end_reason,stop_reason=excluded.stop_reason,stopped_by=excluded.stopped_by`,
		s.ID, now.Unix(), reason, stopReason, stoppedBy)
	started := time.Unix(s.CreatedAt, 0)
	data := sessionEventData(s)
	data["ended_at"] = now.UTC().Format(time.RFC3339)
	data["duration_ms"] = now.Sub(started).Milliseconds()
	data["end_reason"] = reason
	if stopReason != "" {
		data["stop_reason"] = stopReason
	}
	e.events.add(s.ProjectID, "mobile.session.ended", data)
}

func sessionEventData(s Session) map[string]any {
	return map[string]any{"session_id": s.ID, "device_id": s.DeviceID, "caller_ref": s.CallerRef, "started_at": time.Unix(s.CreatedAt, 0).UTC().Format(time.RFC3339)}
}

// stop ends one, a device's, or all of a project's sessions immediately.
func (e *engine) stop(ctx context.Context, pid string, args map[string]any) (any, error) {
	reason := strings.TrimSpace(str(args, "reason"))
	by := strings.TrimSpace(str(args, "stopped_by"))
	if len(reason) > 500 || len(by) > 200 {
		return nil, problem("invalid_argument", "reason or stopped_by too long")
	}
	if by == "" {
		by = "mobile_session"
	}
	var targets []Session
	switch {
	case str(args, "session_id") != "":
		s, err := e.session(pid, str(args, "session_id"))
		if err != nil {
			return nil, err
		}
		targets = []Session{s}
	case str(args, "device_id") != "":
		s, err := e.sessionForDevice(str(args, "device_id"))
		if err == nil && s.ProjectID == pid {
			targets = []Session{s}
		}
	case boolean(args, "all"):
		all, err := e.allActive()
		if err != nil {
			return nil, err
		}
		for _, s := range all {
			if s.ProjectID == pid {
				targets = append(targets, s)
			}
		}
	default:
		return nil, problem("invalid_argument", "stop needs session_id, device_id or all=true")
	}
	stopped := []Session{}
	var firstErr error
	for _, s := range targets {
		fresh, err := e.stopOne(ctx, s, reason, by)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if err == nil {
			stopped = append(stopped, fresh)
		}
	}
	if firstErr != nil && len(stopped) == 0 {
		return nil, firstErr
	}
	return map[string]any{"stopped": stopped, "count": len(stopped)}, nil
}

func (e *engine) stopOne(ctx context.Context, s Session, reason, by string) (Session, error) {
	if s.Status != "active" && s.Status != "opening" && s.Status != "paused" && s.Status != "cleanup_failed" {
		return s, nil // already ended: stopping is idempotent
	}
	defer e.ops.ending(s.ID, true)()
	e.cancelRunsFor(s.ID)
	// Lift any finger the cancelled command left on the screen. This runs
	// beside the lease release; it never blocks a stop on a slow phone.
	release := make(chan struct{})
	go func() {
		defer close(release)
		if s.Device.Driver == "adb" {
			rctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			e.drivers.releaseTouch(rctx, s.Device.UDID)
		}
	}()
	g := e.gate(s.DeviceID)
	g.mu.Lock()
	fresh, err := e.session(s.ProjectID, s.ID)
	if err == nil {
		err = e.finishWait(ctx, fresh, g, "stopped", 5*time.Second, reason, by)
	}
	g.mu.Unlock()
	select {
	case <-release:
	case <-time.After(400 * time.Millisecond):
		// Reported done; the release finishes in the background.
	}
	if err != nil {
		return s, err
	}
	return e.session(s.ProjectID, s.ID)
}

// cancelRunsFor cancels a test run driving session sid, if any.
func (e *engine) cancelRunsFor(sid string) {
	rows, err := e.db.Query(`SELECT id FROM mobile_runs WHERE session_id=? AND status IN ('queued','running')`, sid)
	if err != nil {
		return
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, id := range ids {
		if cancel := e.runs[id]; cancel != nil {
			cancel()
		}
	}
}

// releaseTouch ends any gesture a killed command left half done: it stops
// the platform input tool and Mobile's own input helper, then cancels the
// injected pointer stream.
func (d *drivers) releaseTouch(ctx context.Context, serial string) {
	// The CANCEL must come after the killed helpers have exited: an injection
	// still in flight after it would leave the pointer down again.
	_, _ = d.adb(ctx, serial, "shell", releaseTouchScript)
}

// The bracketed patterns ([c]om, [A]ptevaInput) keep pkill/pgrep from
// matching this script's own shell, whose command line contains the names.
// SIGTERM only: toybox "pkill -9 -f" also kills the calling shell.
const releaseTouchScript = `pkill -f '[c]om.android.commands.input'; pkill -f '[A]ptevaInput'; ` +
	`for i in 1 2 3 4 5 6 7 8 9 10; do pgrep -f '[A]ptevaInput' >/dev/null || pgrep -f '[c]om.android.commands.input' >/dev/null || break; sleep 0.1; done; ` +
	`input motionevent CANCEL 0 0 >/dev/null 2>&1; echo released`
