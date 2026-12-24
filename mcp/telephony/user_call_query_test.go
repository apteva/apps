package main

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestApplicationUserCallCandidatesAgainstBusyProject(t *testing.T) {
	softphoneTestCtx(t)
	app := &App{installID: 42}
	phoneTestPolicy(t, app)
	alice, boss := phoneTestIdentity("alice"), phoneTestIdentity("boss")

	// This mirrors a project with thousands of calls but very few belonging to
	// one adviser. More recent calls for another destination must not hide hers.
	phoneTestCall(t, app, "direct-old", "pending")
	owned := phoneTestCall(t, app, "owned-old", "completed")
	if _, err := app.db().db.Exec(`INSERT INTO telephony_call_owners(call_id,project_id,principal,destination_id) VALUES(?,?,?,?)`, owned.ID, owned.ProjectID, alice.key(), "sales"); err != nil {
		t.Fatal(err)
	}
	supervised := phoneTestCall(t, app, "supervised-old", "completed")
	outbound := phoneTestCall(t, app, "outbound-old", "completed")
	if _, err := app.db().db.Exec(`UPDATE calls SET direction='outbound',from_number='+13502231050' WHERE id=?`, outbound.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3641; i++ {
		row := phoneTestCall(t, app, fmt.Sprintf("hidden-%04d", i), "completed")
		if _, err := app.db().db.Exec(`UPDATE calls SET routing_destination_id='support',placed_at='2099-01-01T00:00:00Z' WHERE id=?`, row.ID); err != nil {
			t.Fatal(err)
		}
	}
	// Create the live offer after populating history so the race-instrumented
	// test cannot consume its short offer lease while inserting fixture rows.
	offered := phoneTestRingOfferCall(t, app, "offered-old")
	if _, err := app.db().db.Exec(`UPDATE calls SET routing_destination_id='support' WHERE id=?`, offered.ID); err != nil {
		t.Fatal(err)
	}
	request := func(identity phoneIdentity) *http.Request {
		r := httptest.NewRequest("GET", "/calls", nil)
		principal, err := app.phonePrincipal("project-a", identity)
		if err != nil {
			t.Fatal(err)
		}
		return withPhonePrincipal(r, principal)
	}
	rows, err := app.recentPhoneCalls(request(alice), "project-a", 100)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.ID] = true
	}
	if len(rows) != 3 || !seen["direct-old"] || !seen["owned-old"] || !seen["offered-old"] {
		t.Fatalf("adviser selection: %v", seen)
	}
	rows, err = app.recentPhoneCalls(request(boss), "project-a", 100)
	if err != nil {
		t.Fatal(err)
	}
	seen = map[string]bool{}
	for _, row := range rows {
		seen[row.ID] = true
	}
	if !seen[supervised.ID] || !seen[outbound.ID] || seen["hidden-0000"] {
		t.Fatalf("supervisor selection: %v", seen)
	}
	// The exact-ID path must still enforce visibility after skipping the list.
	w := phoneTestRequest(app, &alice, "GET", "/calls?call_id=hidden-0000", nil)
	if w.Code != 404 {
		t.Fatalf("hidden detail: %d %s", w.Code, w.Body)
	}
	w = phoneTestRequest(app, &alice, "GET", "/calls?call_id=owned-old", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "owned-old") {
		t.Fatalf("owned detail: %d %s", w.Code, w.Body)
	}
}

func TestApplicationUserCallCandidateQueryUsesIndexes(t *testing.T) {
	softphoneTestCtx(t)
	app := &App{installID: 42}
	phoneTestPolicy(t, app)
	for _, identity := range []phoneIdentity{phoneTestIdentity("alice"), phoneTestIdentity("boss")} {
		principal, err := app.phonePrincipal("project-a", identity)
		if err != nil {
			t.Fatal(err)
		}
		candidates, args := phoneCallCandidates(principal, "project-a")
		args = append(args, "project-a")
		rows, err := app.db().db.Query(`EXPLAIN QUERY PLAN SELECT id FROM calls WHERE id IN (`+candidates+`) AND project_id=? AND ingress_path<>'ring_group' ORDER BY placed_at DESC,id DESC LIMIT 200`, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(plan, "\n")
		if strings.Contains(joined, "SCAN calls") || !strings.Contains(joined, "telephony_call_owners_principal") || !strings.Contains(joined, "idx_call_offers_destination_active") || !strings.Contains(joined, "idx_calls_user_inbound_destination") {
			t.Fatalf("unindexed adviser path for %s:\n%s", identity.SubjectID, joined)
		}
		if principal.Supervisor && (!strings.Contains(joined, "idx_call_owners_destination") || !strings.Contains(joined, "idx_calls_user_outbound_number")) {
			t.Fatalf("unindexed supervisor path:\n%s", joined)
		}
	}
}

// A supervisor's page is looked for among the newest calls first. Whatever the
// person may see, it must be the page that all their candidates would give.
func TestApplicationUserCallsMatchFullCandidateRead(t *testing.T) {
	softphoneTestCtx(t)
	app := &App{installID: 42}
	random := rand.New(rand.NewPCG(42, 85))
	pick := func(values ...string) string { return values[random.IntN(len(values))] }
	destinations := []string{"d1", "d2", "d3", "rare"}
	for _, id := range destinations {
		if _, err := app.saveRoutingDestination("project-a", id, id, "browser", map[string]any{}, true); err != nil {
			t.Fatal(err)
		}
	}
	calls := callReadWalk*2 + 300
	tx, err := app.db().db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	users := []phoneIdentity{phoneTestIdentity("u1"), phoneTestIdentity("u2"), phoneTestIdentity("u3")}
	start, expires := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), ringTime(time.Now().Add(time.Hour))
	for i := range calls {
		id := fmt.Sprintf("call-%05d", random.IntN(90000)*10000+i)
		destination, number := pick("d1", "d2", "d3", ""), pick("+331", "+332")
		if i < 40 || random.IntN(900) == 0 {
			destination, number = "rare", "+339"
		}
		status, project, ingress := "completed", "project-a", "sip_direct"
		if random.IntN(60) == 0 {
			status = pick("pending", "answered", "in-progress")
		}
		if random.IntN(40) == 0 {
			project = "project-b"
		}
		if random.IntN(40) == 0 {
			ingress = "ring_group"
		}
		exec(`INSERT INTO calls(id,thread_id,to_number,from_number,directive,voice,audio_bridge_url,status,placed_at,project_id,direction,peer_kind,ingress_path,callback_secret,carrier_slug,routing_destination_id)
			VALUES(?,?,'',?,'','','',?,?,?,?,?,?,'','telnyx',?)`, id, id, number, status, start.Add(time.Duration(i/3)*time.Second).Format(time.RFC3339), project,
			pick("inbound", "inbound", "outbound"), pick("human", "realtime"), ingress, destination)
		if random.IntN(3) > 0 {
			exec(`INSERT INTO telephony_call_owners VALUES(?,?,?,?)`, id, project, users[random.IntN(3)].key(), pick(destination, "d1", "d2", ""))
		}
		if status == "pending" && random.IntN(2) == 0 {
			exec(`INSERT INTO call_route_executions(id,call_id,project_id,flow_id,flow_version_id,status,current_node_id,started_at) VALUES(?,?,?,'f','v','selected','team','now')`, "exec-"+id, id, project)
			exec(`INSERT INTO call_ring_runs(id,call_id,project_id,node_id,ring_group_id,strategy,status,started_at,deadline_at) VALUES(?,?,?,'team','team','sequential',?,'now',?)`, "run-"+id, id, project, pick("ringing", "ringing", "ended"), expires)
			exec(`INSERT INTO call_offers(id,call_id,project_id,destination_id,status,offered_at,expires_at,run_id,kind,position,timeout_sec) VALUES(?,?,?,?,?,'now',?,?,'browser',0,20)`, "offer-"+id, id, project, pick(destinations...), pick("offered", "offered", "queued"), expires, "run-"+id)
		}
		if status == "in-progress" && random.IntN(2) == 0 {
			exec(`INSERT INTO call_transfers(id,call_id,project_id,source,status,target_kind,target_id,target_name,destinations_json,started_at,expires_at) VALUES(?,?,?,'person',?,'destination','x','x',?,'now',?)`, "transfer-"+id, id, project, pick("ringing", "ringing", "missed"), `["`+pick(destinations...)+`"]`, expires)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	choose := func(values []string) map[string]bool {
		chosen := map[string]bool{}
		for _, value := range values {
			if random.IntN(3) == 0 {
				chosen[value] = true
			}
		}
		return chosen
	}
	db := app.db().db
	read := func(query string, args []any) []callRow {
		t.Helper()
		rows, err := db.Query(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var found []callRow
		for rows.Next() {
			row, err := scanCallList(rows, false)
			if err != nil {
				t.Fatal(err)
			}
			found = append(found, row)
		}
		return found
	}
	same := func(got, want []callRow) bool {
		return slices.EqualFunc(got, want, func(a, b callRow) bool { return a.ID == b.ID })
	}
	fullPages, shortPages, seen := 0, 0, 0
	for trial := range 48 {
		p := &phonePrincipal{Identity: users[random.IntN(3)], Project: "project-a", Revision: int64(trial), Supervisor: trial%5 != 0,
			ListenScope: random.IntN(2) == 0, Destinations: choose(destinations), Numbers: choose([]string{"+331", "+332", "+339"})}
		if trial%4 == 1 {
			// Someone new, whose team has few calls and most of them far back.
			p.Identity = phoneTestIdentity("new")
			p.Destinations, p.Numbers = map[string]bool{"rare": true}, map[string]bool{"+339": true}
		}
		if random.IntN(2) == 0 {
			p.supervision = []phoneResourceGrant{{Principal: p.Identity, Actions: []string{"call.listen"}, Enabled: true}}
		}
		r := withPhonePrincipal(httptest.NewRequest("GET", "/calls", nil), p)
		candidates, args := phoneCallCandidates(p, "project-a")
		all := `SELECT ` + callListColumns + ` FROM calls WHERE id IN (` + candidates + `) AND project_id=? AND ingress_path<>'ring_group'`
		args = append(args, "project-a")

		// One page of candidates, from the top and from further down.
		var beforeAt, beforeID string
		for range 3 {
			where, pageArgs := all, args
			if beforeID != "" {
				where, pageArgs = where+` AND (placed_at,id)<(?,?)`, append(args[:len(args):len(args)], beforeAt, beforeID)
			}
			want := read(where+` ORDER BY placed_at DESC,id DESC LIMIT 200`, pageArgs)
			query, walkArgs, whole, err := recentPhoneCallWalk(db, p, "project-a", callListColumns, beforeAt, beforeID)
			if err != nil {
				t.Fatal(err)
			}
			got := read(query, walkArgs)
			if whole || len(got) == callReadPage {
				fullPages++
				if !same(got, want) {
					t.Fatalf("trial %d: walked page differs for %+v: %d and %d calls", trial, p, len(got), len(want))
				}
			} else {
				shortPages++
				if len(got) > len(want) || !same(got, want[:len(got)]) {
					t.Fatalf("trial %d: short page is not the start of the full one for %+v", trial, p)
				}
			}
			if len(want) == 0 {
				break
			}
			beforeAt, beforeID = want[len(want)/2].PlacedAt, want[len(want)/2].ID
		}

		// The list itself, against every candidate checked one by one.
		every := read(all+` ORDER BY placed_at DESC,id DESC`, args)
		if err := app.attachTransfers("project-a", every); err != nil {
			t.Fatal(err)
		}
		want := app.filterPhoneCalls(r, every)
		want = want[:min(len(want), 100)]
		got, err := app.recentPhoneCalls(r, "project-a", 100)
		if err != nil || !same(got, want) {
			t.Fatalf("trial %d: %d calls, want %d for %+v: %v", trial, len(got), len(want), p, err)
		}
		seen += len(got)
	}
	if fullPages < 20 || shortPages < 10 || seen < 1000 {
		t.Fatalf("not exercised: %d full, %d short, %d calls", fullPages, shortPages, seen)
	}
}

func TestSupervisorCallListDoesNotReadAllHistory(t *testing.T) {
	softphoneTestCtx(t)
	app := &App{installID: 42}
	p := &phonePrincipal{Identity: phoneTestIdentity("boss"), Project: "project-a", Supervisor: true, Destinations: map[string]bool{"d1": true}, Numbers: map[string]bool{"+331": true}}
	query, args, _, err := recentPhoneCallWalk(app.db().db, p, "project-a", callListColumns, "", "")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := app.db().db.Query(`EXPLAIN QUERY PLAN `+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	joined := strings.Join(plan, "\n")
	// Past calls are looked up one by one, never collected first.
	if !strings.HasPrefix(joined, "SEARCH walked USING INDEX idx_calls_read_order") || strings.Contains(joined, "telephony_call_owners_principal") || strings.Contains(joined, "idx_call_owners_destination") || strings.Contains(joined, "idx_calls_user_outbound_number") {
		t.Fatal(joined)
	}
}
