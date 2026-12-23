package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// dialRefusal is an outbound call the project's rules do not allow. Its text is
// shown to the person who dialed.
type dialRefusal struct{ message string }

func (e *dialRefusal) Error() string { return e.message }

// checkDialTarget applies the project's rules to an ordinary outbound call,
// from a person or an AI agent. Forwards and transfers have their own check,
// checkForwardTarget: a caller, not a user, decides when those are dialed.
func (a *App) checkDialTarget(project, to string) error {
	rules, err := a.forwardRules(project)
	if err != nil {
		return fmt.Errorf("load dialing rules: %w", err)
	}
	if rules.BlockPremium {
		if label := premiumRange(to); label != "" {
			return &dialRefusal{fmt.Sprintf("%s is a premium-rate or satellite number (%s). This project does not allow calls to these numbers.", to, label)}
		}
	}
	if code := callingCode(to); len(rules.DialCountryCodes) > 0 && !slices.Contains(rules.DialCountryCodes, code) {
		return &dialRefusal{fmt.Sprintf("Calls to +%s numbers are not allowed in this project.", code)}
	}
	return nil
}

// ─── Calls a minute ────────────────────────────────────────────────────────

// outboundRateError is an outbound call over a per-minute limit. Nothing was
// dialed.
type outboundRateError struct{ message string }

func (e *outboundRateError) Error() string { return e.message }

func projectRateError() error {
	return &outboundRateError{fmt.Sprintf("Outbound call rate limit reached: this project can place %d calls a minute. Try again in a moment.", maxCallsPerMinute())}
}

func dialerRateError(share int) error {
	return &outboundRateError{fmt.Sprintf("Outbound call rate limit reached: you can place %d calls a minute. Try again in a moment.", share)}
}

// maxCallsPerDialer is the most calls one person or agent can place in a
// minute: a third of the project's limit, so that nobody can use all of it.
// Zero is no limit.
func maxCallsPerDialer() int { return (maxCallsPerMinute() + 2) / 3 }

// maxCallsPerAgent keeps a limit the operator set fully available to one agent:
// it is how a calling campaign gets its rate.
func maxCallsPerAgent() int {
	if strings.TrimSpace(os.Getenv("TELEPHONY_MAX_CALLS_PER_MINUTE")) != "" {
		return maxCallsPerMinute()
	}
	return maxCallsPerDialer()
}

// userDialRate counts the calls each application user placed in the last
// minute.
type userDialRate struct {
	mu     sync.Mutex
	recent map[string][]time.Time
}

// take counts one call, or reports that the user is at the limit. undo gives
// it back when the call was not placed.
func (r *userDialRate) take(project string, user phoneIdentity, limit int, now time.Time) (undo func(), ok bool) {
	if limit <= 0 {
		return func() {}, true
	}
	key, since := project+"\x00"+user.key(), now.Add(-time.Minute)
	old := func(at time.Time) bool { return !at.After(since) }
	r.mu.Lock()
	defer r.mu.Unlock()
	for other, calls := range r.recent {
		if old(calls[len(calls)-1]) {
			delete(r.recent, other)
		}
	}
	calls := slices.DeleteFunc(r.recent[key], old)
	if len(calls) >= limit {
		r.recent[key] = calls
		return nil, false
	}
	if r.recent == nil {
		r.recent = map[string][]time.Time{}
	}
	r.recent[key] = append(calls, now)
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		calls := r.recent[key]
		if i := slices.Index(calls, now); i >= 0 {
			calls = slices.Delete(calls, i, i+1)
		}
		if len(calls) == 0 {
			delete(r.recent, key)
		} else {
			r.recent[key] = calls
		}
	}, true
}

// ─── What an application user may choose for a call ────────────────────────

// mayControlRecording reports whether the user could also stop the recording
// of a call on this destination once it runs.
func (p *phonePrincipal) mayControlRecording(destination string) bool {
	return p.RecordingScope && (destination == "" || p.forAction("call.recording.control").Destinations[destination])
}

// userMachineDetection is the answering machine detection of a user's call:
// what they asked for, up to what the project turned on. Carriers charge for
// it, more for premium.
func (a *App) userMachineDetection(project, requested string) (string, error) {
	mode, err := normalizeMachineDetection(requested)
	if err != nil || mode == machineDetectionOff {
		return requested, err
	}
	settings, err := a.db().outboundSettings(project)
	if err != nil {
		return "", fmt.Errorf("load outbound settings: %w", err)
	}
	if settings.MachineDetection == machineDetectionPremium || settings.MachineDetection == mode {
		return mode, nil
	}
	return "", nil // the project's own setting
}

// ─── Agents and the project's safety settings ──────────────────────────────

// callThreadRefusedTools change what the whole project may do or spend. The
// AI on a call hears a stranger, so it may never use them.
var callThreadRefusedTools = map[string]bool{
	"telephony_forwarding_rules_set":        true,
	"telephony_recording_settings_set":      true,
	"telephony_routes_set_recording_policy": true,
	"telephony_outbound_settings_set":       true,
	"telephony_numbers_purchase":            true,
}

// isCallThread reports whether the agent thread is the AI on a phone call, or
// the helper Core runs tools in for it ("execution-" and a hash of its ID).
func (a *App) isCallThread(caller *sdk.Caller) (bool, error) {
	if caller == nil || caller.AgentID == 0 {
		return false, nil
	}
	if strings.HasPrefix(caller.ThreadID, "tel-") {
		return true, nil
	}
	if !strings.HasPrefix(caller.ThreadID, "execution-") {
		return false, nil
	}
	// A helper can outlive its call for a while.
	since := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	rows, err := a.db().db.Query(`SELECT thread_id FROM calls WHERE agent_id=? AND placed_at>=? AND thread_id LIKE 'tel-%'
		UNION SELECT h.thread_id FROM ai_handoff_attempts h JOIN calls c ON c.id=h.call_id WHERE c.agent_id=? AND c.placed_at>=?`, caller.AgentID, since, caller.AgentID, since)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var thread string
		if err = rows.Scan(&thread); err != nil {
			return false, err
		}
		hash := sha256.Sum256([]byte(thread))
		if caller.ThreadID == fmt.Sprintf("execution-%x", hash[:10]) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (a *App) refuseCallThread(c context.Context, tool string) string {
	if !callThreadRefusedTools[tool] {
		return ""
	}
	onCall, err := a.isCallThread(sdk.CallerFrom(c))
	if err != nil {
		return "check calling thread: " + err.Error()
	}
	if onCall {
		return tool + " cannot be used during a phone call"
	}
	return ""
}

const agentLoosensRules = "an agent can make these rules stricter, not looser; a person can change them in the Telephony panel under Routing, Advanced flows, Outside numbers, Forwarding rules"

// rulesLoosened reports whether next allows a call that previous refused.
// lines are the project's own numbers.
func (a *App) rulesLoosened(project string, previous, next forwardRules, lines []string) bool {
	if previous.BlockPremium && !next.BlockPremium {
		return true
	}
	// An empty effective list allows any country in both rules.
	wider := func(before, after []string) bool {
		if len(before) == 0 || slices.Contains(before, forwardAnyCountry) {
			return false
		}
		return len(after) == 0 || slices.ContainsFunc(after, func(code string) bool { return !slices.Contains(before, code) })
	}
	return wider(a.forwardAllowedCodes(project, previous, lines), a.forwardAllowedCodes(project, next, lines)) ||
		wider(previous.DialCountryCodes, next.DialCountryCodes)
}
