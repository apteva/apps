package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func liveViewRequest(t *testing.T, a *App, user string) *http.Request {
	t.Helper()
	r := callReadTestRequest(t, a, user)
	r.URL.RawQuery = "view=live"
	return r
}

// listedCalls reads /calls as a user, or as the operator when user is empty.
func listedCalls(t *testing.T, a *App, user, query string) []map[string]any {
	t.Helper()
	var identity *phoneIdentity
	if user != "" {
		id := phoneTestIdentity(user)
		identity = &id
	}
	w := phoneTestRequest(a, identity, "GET", "/calls"+query, nil)
	var body struct {
		Calls []map[string]any `json:"calls"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &body); w.Code != 200 || e != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return body.Calls
}

func listedIDs(t *testing.T, a *App, user, query string) []string {
	t.Helper()
	ids := []string{}
	for _, call := range listedCalls(t, a, user, query) {
		ids = append(ids, call["id"].(string))
	}
	slices.Sort(ids)
	return ids
}

func liveViewCall(t *testing.T, a *App, id, status, owner string, placedAgo, endedAgo time.Duration) {
	t.Helper()
	phoneTestCall(t, a, id, status)
	at := func(ago time.Duration) string { return time.Now().Add(-ago).UTC().Format(time.RFC3339Nano) }
	callReadExec(t, a, `UPDATE calls SET placed_at=? WHERE id=?`, at(placedAgo), id)
	if endedAgo > 0 {
		callReadExec(t, a, `UPDATE calls SET ended_at=? WHERE id=?`, at(endedAgo), id)
	}
	if owner != "" {
		callReadExec(t, a, `INSERT INTO telephony_call_owners VALUES(?,'project-a',?,'sales')`, id, phoneTestIdentity(owner).key())
	}
}

func TestLiveCallViewIncludesCurrentAndJustEndedCalls(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	phoneTestPolicy(t, a)
	want := []string{}
	for _, status := range []string{"pending", "initiated", "ringing", "answering", "answered", "in-progress"} {
		liveViewCall(t, a, "live-"+status, status, "alice", time.Minute, 0)
		want = append(want, "live-"+status)
	}
	liveViewCall(t, a, "held", "in-progress", "alice", time.Minute, 0)
	callReadExec(t, a, `UPDATE calls SET hold_state='held' WHERE id='held'`)
	liveViewCall(t, a, "placed-yesterday", "in-progress", "alice", 24*time.Hour, 0)
	for _, status := range []string{"completed", "failed", "no-answer", "busy", "canceled"} {
		liveViewCall(t, a, "ended-"+status, status, "alice", 20*time.Minute, 9*time.Minute)
		want = append(want, "ended-"+status)
	}
	// A long call has just ended: what counts is its end, not its start.
	liveViewCall(t, a, "two-hours", "completed", "alice", 2*time.Hour, time.Second)
	want = append(want, "held", "placed-yesterday", "two-hours")
	liveViewCall(t, a, "ended-earlier", "completed", "alice", 20*time.Minute, 11*time.Minute)
	slices.Sort(want)
	for _, user := range []string{"", "alice", "boss"} {
		if got := listedIDs(t, a, user, "?view=live"); !slices.Equal(got, want) {
			t.Errorf("%q sees\n%v, want\n%v", user, got, want)
		}
	}
	// Clients that do not ask for a view keep the call log.
	for _, query := range []string{"", "?view=history", "?view=unknown"} {
		if got := listedIDs(t, a, "alice", query); len(got) != len(want)+1 || !slices.Contains(got, "ended-earlier") {
			t.Errorf("%q: %v", query, got)
		}
	}
}

func TestLiveCallViewIsNotCutOff(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	phoneTestPolicy(t, a)
	for i := range 205 {
		liveViewCall(t, a, fmt.Sprintf("live-%03d", i), "in-progress", "alice", time.Duration(i)*time.Minute, 0)
	}
	for _, user := range []string{"", "alice", "boss"} {
		if got := listedIDs(t, a, user, "?view=live"); len(got) != 205 {
			t.Errorf("%q sees %d of 205 live calls", user, len(got))
		}
	}
	if got := listedIDs(t, a, "alice", ""); len(got) != 100 {
		t.Errorf("history has %d calls", len(got))
	}
}

func TestLiveCallViewKeepsPermissions(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	phoneTestPolicy(t, a)
	liveViewCall(t, a, "alice-call", "in-progress", "alice", time.Minute, 0)
	liveViewCall(t, a, "bob-call", "in-progress", "bob", time.Minute, 0)
	liveViewCall(t, a, "bob-ended", "completed", "bob", time.Minute, time.Second)
	phoneTestRingOfferCall(t, a, "offered")
	callReadExec(t, a, `UPDATE calls SET project_id='project-b' WHERE id='bob-ended'`)
	for user, want := range map[string][]string{
		"alice": {"alice-call", "offered"},
		"bob":   {"bob-call", "offered"},
		"eve":   {},
		"boss":  {"alice-call", "bob-call", "offered"},
	} {
		if got := listedIDs(t, a, user, "?view=live"); !slices.Equal(got, want) {
			t.Errorf("%s sees %v, want %v", user, got, want)
		}
	}
}

func TestLiveAndHistoryViewsDoNotShareReads(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	phoneTestPolicy(t, a)
	liveViewCall(t, a, "live", "in-progress", "alice", time.Minute, 0)
	liveViewCall(t, a, "old", "completed", "alice", time.Hour, 30*time.Minute)
	for range 2 {
		if got := listedIDs(t, a, "alice", "?view=live"); !slices.Equal(got, []string{"live"}) {
			t.Fatal(got)
		}
		if got := listedIDs(t, a, "alice", ""); !slices.Equal(got, []string{"live", "old"}) {
			t.Fatal(got)
		}
	}
}

func TestLiveCallStreamFollowsOnlyLiveCalls(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	phoneTestPolicy(t, a)
	liveViewCall(t, a, "live", "in-progress", "alice", time.Minute, 0)
	liveViewCall(t, a, "old", "completed", "alice", time.Hour, 30*time.Minute)
	phoneTestRingOfferCall(t, a, "offered")
	live, history := liveViewRequest(t, a, "alice"), callReadTestRequest(t, a, "alice")
	state := func(r *http.Request) [32]byte {
		t.Helper()
		got, e := a.callNotificationSnapshot(r, "project-a")
		if e != nil {
			t.Fatal(e)
		}
		return got
	}
	for _, step := range []struct {
		name, query             string
		liveChanges, logChanges bool
	}{
		{"an old call's recording is stored", `INSERT INTO recordings(id,call_id,project_id,provider,carrier_connection_id,provider_recording_id,storage_status,created_at) VALUES('r','old','project-a','twilio',1,'r','stored','now')`, false, false},
		{"an old call changes", `UPDATE calls SET media_status='error' WHERE id='old'`, false, true},
		{"a live call is held", `UPDATE calls SET hold_state='held' WHERE id='live'`, true, true},
		{"an offer is withdrawn", `UPDATE call_offers SET status='expired' WHERE id='sales-offered'`, true, true},
		{"the same call is offered again", `INSERT INTO call_offers(id,call_id,project_id,destination_id,status,offered_at,expires_at,run_id,kind,position,timeout_sec) VALUES('again','offered','project-a','sales','offered','now','2999-01-01T00:00:00Z','run-offered','browser',2,20)`, true, true},
		{"a live call ends", `UPDATE calls SET status='completed',ended_at='` + time.Now().UTC().Format(time.RFC3339Nano) + `' WHERE id='live'`, true, true},
	} {
		liveBefore, logBefore := state(live), state(history)
		callReadExec(t, a, step.query)
		if got := state(live) != liveBefore; got != step.liveChanges {
			t.Errorf("%s: live screens notified=%v", step.name, got)
		}
		if got := state(history) != logBefore; got != step.logChanges {
			t.Errorf("%s: call logs notified=%v", step.name, got)
		}
	}
}

func TestCallListsLeaveDirectivesToDetails(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	phoneTestPolicy(t, a)
	liveViewCall(t, a, "live", "in-progress", "alice", time.Minute, 0)
	callReadExec(t, a, `UPDATE calls SET directive='Greet the caller' WHERE id='live'`)
	for _, query := range []string{"", "?view=live"} {
		if _, ok := listedCalls(t, a, "alice", query)[0]["directive"]; ok {
			t.Errorf("%q lists directives", query)
		}
	}
	if got := listedCalls(t, a, "alice", "?call_id=live")[0]["directive"]; got != "Greet the caller" {
		t.Errorf("detail directive %v", got)
	}
}

func TestLiveCallViewDoesNotReadHistory(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	plan := func(query string, args ...any) string {
		t.Helper()
		rows, e := a.db().db.Query(`EXPLAIN QUERY PLAN `+query, args...)
		if e != nil {
			t.Fatal(e)
		}
		defer rows.Close()
		plan := ""
		for rows.Next() {
			var x, y, z int
			var detail string
			if e := rows.Scan(&x, &y, &z, &detail); e != nil {
				t.Fatal(e)
			}
			plan += detail + "\n"
		}
		return plan
	}
	check := func(got string, want ...string) {
		t.Helper()
		for _, step := range want {
			if !strings.Contains(got, step) {
				t.Errorf("plan lacks %s:\n%s", step, got)
			}
		}
	}
	// No statistics: installs never run ANALYZE.
	live := plan(`SELECT id FROM `+liveCalls+` WHERE project_id=? AND ingress_path<>'ring_group' ORDER BY placed_at DESC,id DESC LIMIT 200`, liveCallsArgs("project-a", time.Now(), "project-a")...)
	check(live, "idx_calls_live_lifecycle (project_id=?)", "idx_calls_ended (project_id=? AND ended_at>?)", "SEARCH calls USING INDEX sqlite_autoindex_calls_1 (id=?)")
	args := []any{"project-a"}
	for i := range 20 {
		args = append(args, fmt.Sprint(i))
	}
	in := phonePlaceholders(20) + `)`
	check(plan(callReadRows+in+` ORDER BY placed_at DESC,id DESC`, args...), "(id=?)")
	check(plan(callReadOwners+in, args...), "(call_id=?)")
	check(plan(callReadRuns+in, args...), "(call_id=?)")
}
