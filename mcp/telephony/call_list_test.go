package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

type callListPage struct {
	Calls      []map[string]any `json:"calls"`
	NextCursor *string          `json:"next_cursor"`
}

func callListTestPage(t *testing.T, a *App, identity *phoneIdentity, query string) callListPage {
	t.Helper()
	w := phoneTestRequest(a, identity, "GET", "/calls"+query, nil)
	var page callListPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.NextCursor == nil {
		t.Fatalf("%s: %d %s", query, w.Code, w.Body)
	}
	return page
}

func (p callListPage) ids() string {
	var ids []string
	for _, call := range p.Calls {
		ids = append(ids, call["id"].(string))
	}
	return strings.Join(ids, " ")
}

// callListTestCall stores a call that is minute minutes old, with the given
// columns.
func callListTestCall(t *testing.T, a *App, id, status string, minute int, columns map[string]any) {
	t.Helper()
	phoneTestCall(t, a, id, status)
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC).Add(-time.Duration(minute) * time.Minute).Format(time.RFC3339)
	callReadExec(t, a, `UPDATE calls SET placed_at=?,routing_destination_id='',from_number='+33600000000',to_number='+33100000000' WHERE id=?`, at, id)
	for column, value := range columns {
		callReadExec(t, a, `UPDATE calls SET `+column+`=? WHERE id=?`, value, id)
	}
}

const callListTestTime = "2026-05-01T12:00:00Z"

func callListTestCalls(t *testing.T, a *App) {
	t.Helper()
	for id, name := range map[string]string{"sales": "Sales desk", "elodie": "Élodie Martin", "mobile": "Night phone", "robot": "Reception AI"} {
		if _, err := a.saveRoutingDestination("project-a", id, name, "browser", map[string]any{}, true); err != nil {
			t.Fatal(err)
		}
	}
	answered := map[string]any{"answered_at": callListTestTime, "media_connected_at": callListTestTime}
	with := func(more map[string]any) map[string]any {
		all := map[string]any{}
		for _, columns := range []map[string]any{answered, more} {
			for k, v := range columns {
				all[k] = v
			}
		}
		return all
	}
	callListTestCall(t, a, "ringing", "pending", 1, map[string]any{"routing_destination_id": "sales"})
	callListTestCall(t, a, "talking", "in-progress", 2, with(map[string]any{"from_number": "+33612345678"}))
	callListTestCall(t, a, "person", "completed", 3, with(map[string]any{"routing_destination_id": "sales"}))
	callListTestCall(t, a, "operator", "completed", 4, with(nil))
	callListTestCall(t, a, "ai", "completed", 5, with(map[string]any{"peer_kind": "realtime", "agent_id": 7}))
	callListTestCall(t, a, "named-ai", "completed", 6, with(map[string]any{"peer_kind": "realtime", "agent_id": 7, "routing_destination_id": "robot"}))
	callListTestCall(t, a, "outside", "completed", 7, with(map[string]any{"peer_kind": "external", "routing_destination_id": "mobile"}))
	callListTestCall(t, a, "missed", "canceled", 8, map[string]any{"routing_destination_id": "sales"})
	// The line was answered to play the queue's music; nobody took the call.
	callListTestCall(t, a, "left-queue", "completed", 9, map[string]any{"answered_at": callListTestTime})
	callListTestCall(t, a, "failed", "failed", 10, nil)
	callListTestCall(t, a, "dialled", "completed", 11, map[string]any{"direction": "outbound", "answered_at": callListTestTime, "to_number": "+442071234567"})
	callListTestCall(t, a, "no-answer", "no-answer", 12, map[string]any{"direction": "outbound"})
	callListTestCall(t, a, "leg", "completed", 13, map[string]any{"ingress_path": "ring_group", "from_number": "+33612345678"})
	callListTestCall(t, a, "foreign", "completed", 14, map[string]any{"project_id": "project-b", "from_number": "+33612345678"})
	for call, destination := range map[string]string{"talking": "elodie", "person": "elodie", "dialled": "", "no-answer": "elodie"} {
		callReadExec(t, a, `INSERT INTO telephony_call_owners VALUES(?,'project-a',?,?)`, call, phoneTestIdentity("alice").key(), destination)
	}
}

func TestCallListFiltersAndSearch(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	callListTestCalls(t, a)
	for _, test := range []struct{ query, want string }{
		{"", "ringing talking person operator ai named-ai outside missed left-queue failed dialled no-answer"},
		{"?direction=outbound", "dialled no-answer"},
		{"?outcome=live", "ringing talking"},
		{"?outcome=answered", "person operator ai named-ai outside dialled"},
		{"?outcome=missed", "missed left-queue no-answer"},
		{"?outcome=failed", "failed"},
		{"?outcome=missed&direction=inbound", "missed left-queue"},
		{"?q=1234567", "talking dialled"},
		{"?q=" + url.QueryEscape("06 12 34 56"), "talking"},
		{"?q=" + url.QueryEscape("+33 6 12"), "talking"},
		{"?q=" + url.QueryEscape("0044 (20) 7123-4567"), "dialled"},
		{"?q=1234567&direction=inbound", "talking"},
		{"?q=named-ai", "named-ai"},
		{"?q=" + url.QueryEscape("ÉLODIE"), "talking person no-answer"},
		{"?q=desk", "ringing person missed"},
		{"?q=desk&outcome=answered", "person"},
		{"?q=" + url.QueryEscape("%"), ""},
		{"?q=nobody", ""},
		{"?q=foreign", ""},
	} {
		if page := callListTestPage(t, a, nil, test.query); page.ids() != test.want || *page.NextCursor != "" {
			t.Errorf("%q: got %q (next %q), want %q", test.query, page.ids(), *page.NextCursor, test.want)
		}
	}
	for _, query := range []string{"?limit=0", "?limit=201", "?limit=x", "?direction=up", "?outcome=busy", "?cursor=x", "?cursor=W10", "?q=" + strings.Repeat("a", 101)} {
		if w := phoneTestRequest(a, nil, "GET", "/calls"+query, nil); w.Code != 400 {
			t.Errorf("%s: %d", query, w.Code)
		}
	}
}

func TestCallListPagesWithoutGapsOrRepeats(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	var want []string
	for i := range 230 {
		// Calls placed in the same second are ordered by ID.
		id := fmt.Sprintf("call-%03d", 999-i)
		callListTestCall(t, a, id, "completed", i/7, nil)
		want = append(want, id)
	}
	for _, query := range []string{"", "?limit=100", "?limit=7", "?limit=200&outcome=missed", "?limit=23&q=336", "?limit=115"} {
		var got []string
		cursor, pages := "", 0
		for {
			next := query
			if cursor != "" {
				next += map[bool]string{true: "?", false: "&"}[query == ""] + "cursor=" + cursor
			}
			page := callListTestPage(t, a, nil, next)
			got = append(got, strings.Fields(page.ids())...)
			if pages++; pages == 1 {
				// A call that starts while someone reads on does not shift the pages.
				callListTestCall(t, a, "zz-new", "completed", -1, nil)
			}
			if cursor = *page.NextCursor; cursor == "" || pages > 50 {
				break
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: %d calls in %d pages, want %d", query, len(got), pages, len(want))
		}
		callReadExec(t, a, `DELETE FROM calls WHERE id='zz-new'`)
	}
}

func TestCallListTellsOperatorsWhoHandledEachCall(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	phoneTestPolicy(t, a)
	callListTestCalls(t, a)
	want := map[string]string{
		"talking": "person elodie Élodie Martin", "person": "person elodie Élodie Martin", "operator": "person  Operator",
		"ai": "ai 7 AI agent #7", "named-ai": "ai robot Reception AI", "outside": "outside_number mobile Night phone",
		"dialled": "person alice User alice", "no-answer": "person elodie Élodie Martin",
	}
	for _, query := range []string{"", "?view=live", "?limit=50"} {
		for _, call := range callListTestPage(t, a, nil, query).Calls {
			got := ""
			if by, ok := call["handled_by"].(map[string]any); ok {
				got = fmt.Sprint(by["kind"], " ", by["id"], " ", by["name"])
			}
			if got != want[call["id"].(string)] {
				t.Errorf("%q %s: handled by %q, want %q", query, call["id"], got, want[call["id"].(string)])
			}
		}
	}
	// The parameters and the names are for operators only.
	boss := phoneTestIdentity("boss")
	plain := callListTestPage(t, a, &boss, "")
	filtered := callListTestPage(t, a, &boss, "?q=nobody&limit=1&outcome=failed")
	if len(plain.Calls) == 0 || filtered.ids() != plain.ids() || *plain.NextCursor != "" {
		t.Fatalf("application user list changed: %q %q", plain.ids(), filtered.ids())
	}
	for _, call := range plain.Calls {
		if call["handled_by"] != nil {
			t.Fatal("application user told who handled a call", call)
		}
	}
}

func TestCallListSearchReadsOnlyItsIndex(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	rows, err := a.db().db.Query(`EXPLAIN QUERY PLAN SELECT id,placed_at FROM calls INDEXED BY idx_calls_log WHERE project_id=? AND ingress_path<>'ring_group' AND (placed_at,id)<(?,?) AND `+callOutcomeSQL["missed"]+`
		AND (id=? OR instr(from_number,?)>0 OR instr(to_number,?)>0 OR routing_destination_id IN (SELECT value FROM json_each(?))) ORDER BY placed_at DESC,id DESC LIMIT 101`, "p", "x", "x", "x", "1", "1", "[]")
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
	if joined := strings.Join(plan, "\n"); !strings.Contains(joined, "USING COVERING INDEX idx_calls_log (project_id=? AND (placed_at,id)<(?,?))") || strings.Contains(joined, "TEMP B-TREE") {
		t.Fatal(joined)
	}
}
