package main

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	backends "github.com/apteva/apps/mcp/computer/internal/browser"
)

const (
	// A list is a passive view: it waits only briefly for a session that is
	// running an action, then reports its last known state marked busy.
	sessionSnapshotLockWait = 250 * time.Millisecond
	// Bounds the live URL and tab lookups of one session in a list.
	sessionSnapshotReadTimeout = 3 * time.Second
	sessionSnapshotWorkers     = 8
)

// listProjectSessions lists the caller's own project only. Other projects'
// sessions are never locked or contacted.
func (a *App) listProjectSessions(ctx *sdk.AppCtx) []sessionInfo {
	return a.collectSessions(func(s *session) bool { return projectVisible(ctx, s.projectID) })
}

// listSessions lists every session in this sidecar.
func (a *App) listSessions() []sessionInfo {
	return a.collectSessions(func(*session) bool { return true })
}

func (a *App) collectSessions(include func(*session) bool) []sessionInfo {
	type entry struct {
		id string
		s  *session
	}
	var rows []entry
	a.reg.mu.Lock()
	for id, s := range a.reg.m {
		if include(s) {
			rows = append(rows, entry{id, s})
		}
	}
	a.reg.mu.Unlock()

	infos := make([]sessionInfo, len(rows))
	found := make([]bool, len(rows))
	slots := make(chan struct{}, sessionSnapshotWorkers)
	var wg sync.WaitGroup
	for i, row := range rows {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			infos[i], found[i] = a.snapshotSession(context.Background(), row.id, row.s)
		}()
	}
	wg.Wait()
	out := make([]sessionInfo, 0, len(rows))
	for i := range infos {
		if found[i] {
			out = append(out, infos[i])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OpenedAt > out[j].OpenedAt })
	return out
}

// snapshotSession reads a session without waiting for a running action. The
// second result is false when the session is no longer active.
func (a *App) snapshotSession(ctx context.Context, id string, s *session) (sessionInfo, bool) {
	lockCtx, cancel := context.WithTimeout(ctx, sessionSnapshotLockWait)
	err := a.lockActiveSessionCaller(lockCtx, id, s)
	cancel()
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return s.busyInfo(id), true
	}
	if err != nil {
		return sessionInfo{}, false
	}
	defer s.actionMu.Unlock()
	if binder, ok := s.comp.(interface{ BindRequest(context.Context) func() }); ok {
		readCtx, stop := context.WithTimeout(ctx, sessionSnapshotReadTimeout)
		defer stop()
		defer binder.BindRequest(readCtx)()
	}
	return a.sessionInfo(id, s), true
}

func (s *session) rememberInfo(info sessionInfo) {
	s.infoMu.Lock()
	s.lastInfo = &info
	s.infoMu.Unlock()
}

// busyInfo reports a session without touching its browser.
func (s *session) busyInfo(id string) sessionInfo {
	s.infoMu.Lock()
	var info sessionInfo
	if s.lastInfo != nil {
		info = *s.lastInfo
	} else {
		info = sessionInfo{
			SessionID: id, ProjectID: s.projectID, Backend: s.backend, Status: "active",
			RecordingSupported: recordingSupported(s.backend), RecordingStatus: activeRecordingStatus(s.backend),
			TimeoutSeconds: s.timeout, CurrentURL: s.initialURL,
			OpenedAt: s.openedAt.UTC().Format(time.RFC3339),
		}
	}
	s.infoMu.Unlock()
	info.Busy = true
	info.SessionAgeSeconds = max(0, int(time.Since(s.openedAt).Seconds()))
	info.LastUsedAt = s.usedAt().UTC().Format(time.RFC3339)
	return info
}

// leaseExpired reports whether the provider has already ended the session.
// Mobile leases are renewed while in use, so only the lease itself can say;
// a cloud browser ends a fixed time after it opened. Call with actionMu held.
func (s *session) leaseExpired(now time.Time) bool {
	if s.backend == "mobile" {
		reporter, ok := s.comp.(backends.ProviderSessionStateReporter)
		if !ok {
			return false
		}
		state, err := reporter.ProviderSessionState(context.Background())
		if err != nil {
			return false
		}
		expires, err := time.Parse(time.RFC3339, state.ExpiresAt)
		return err == nil && !now.Before(expires)
	}
	return s.backend != "local" && s.timeout > 0 && !s.openedAt.IsZero() &&
		!now.Before(s.openedAt.Add(time.Duration(s.timeout)*time.Second))
}

// sessionCtx gives background work on a session (reaping, shutdown) that
// session's project, so its events reach the project's panel in a global
// install.
func sessionCtx(ctx *sdk.AppCtx, s *session) *sdk.AppCtx {
	if ctx == nil || s == nil || s.projectID == "" || ctx.CurrentProject() != "" {
		return ctx
	}
	return ctx.WithProject(s.projectID)
}

// privateActionKeys hold what was typed or chosen, or what a page's fields
// contain. The calling agent gets them in its tool result; they never go on
// the event bus, where every subscriber in the project can read them.
var privateActionKeys = []string{
	"value", "texts", "values", "previous_value", "current_value", "rendered_value", "rendered_values",
	"requested_option", "requested_options", "select_control_text", "select_matched", "select_selected", "select_options", "visible_options", "select_error",
	"temporal_value", "temporal_previous_value", "temporal_requested_value", "temporal_normalized_value", "temporal_actual_value",
	"text_value", "text_previous_value", "text_rendered",
	"som", "som_delta", "recovery_targets", "dialogs", "dialog_next_step",
	"steps", // a stopped batch lists each finished step with its values
}

func publicActionEvent(data map[string]any) map[string]any {
	out := make(map[string]any, len(data))
	for key, value := range data {
		out[key] = value
	}
	for _, key := range privateActionKeys {
		delete(out, key)
	}
	return out
}

func textLength(value string) int { return len([]rune(value)) }
