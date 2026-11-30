package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func headingResult(t *testing.T, out any) string {
	t.Helper()
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("heading result %T %+v", out, out)
	}
	ref, _ := m["activity_id"].(string)
	if !strings.HasPrefix(ref, "act-") {
		t.Fatalf("activity_id=%q", ref)
	}
	return ref
}

func TestActivityHeadingStartFinishAndValidation(t *testing.T) {
	a, sctx, _ := newTestEnv(t)
	conv := mkConversation(t, a, 41)
	boundConversationCaller(t, a, conv, 41)
	thread := conversationThreadID(conv.ID)
	from := callerCtxCall(41, thread, "call-h1")

	for name, args := range map[string]map[string]any{
		"no title":          {"conversation_id": conv.ID},
		"start with done":   {"conversation_id": conv.ID, "title": "Rescheduling 3 todos", "status": "done"},
		"start with result": {"conversation_id": conv.ID, "title": "Rescheduling 3 todos", "result": "Rescheduled"},
	} {
		if _, err := a.toolActivity(from, sctx, args); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}

	feed, cancel := a.hub.subscribeFrames(conv.ID)
	defer cancel()
	out, err := a.toolActivity(from, sctx, map[string]any{"conversation_id": conv.ID, "title": "  Rescheduling   3 todos\nto today "})
	if err != nil {
		t.Fatal(err)
	}
	ref := headingResult(t, out)
	select {
	case f := <-feed:
		if f.ActivityHeading == nil || f.ActivityHeading.Title != "Rescheduling 3 todos to today" || f.ActivityHeading.Status != "running" || f.ActivityHeading.CallID != "call-h1" {
			t.Fatalf("frame %+v", f.ActivityHeading)
		}
	default:
		t.Fatal("no live heading")
	}

	// Only the thread that started it may close it, with a status and a result.
	if _, err := a.toolActivity(callerCtx(41, "other-thread"), sctx, map[string]any{"activity_id": ref, "status": "done", "result": "x"}); err == nil {
		t.Fatal("another thread closed the heading")
	}
	if _, err := a.toolActivity(callerCtx(42, thread), sctx, map[string]any{"activity_id": ref, "status": "done", "result": "x"}); err == nil {
		t.Fatal("another agent closed the heading")
	}
	if _, err := a.toolActivity(from, sctx, map[string]any{"activity_id": ref, "status": "running", "result": "x"}); err == nil {
		t.Fatal("finished with status running")
	}
	if _, err := a.toolActivity(from, sctx, map[string]any{"activity_id": ref, "status": "done"}); err == nil || !strings.Contains(err.Error(), "result required") {
		t.Fatalf("finished without result: %v", err)
	}
	if _, err := a.toolActivity(from, sctx, map[string]any{"activity_id": "act-999", "status": "done", "result": "x"}); err == nil {
		t.Fatal("finished an unknown heading")
	}
	// Without activity_id, a finish closes the thread's open heading.
	if _, err := a.toolActivity(callerCtx(41, thread), sctx, map[string]any{"status": "DONE", "result": "Rescheduled 3 todos to today"}); err != nil {
		t.Fatal(err)
	}
	rows, err := a.store.headings(conv.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	h := rows[0]
	if h.Status != "done" || h.Result != "Rescheduled 3 todos to today" || h.EndedAt == "" || h.Revision != 2 || h.Title != "Rescheduling 3 todos to today" {
		t.Fatalf("finished heading %+v", h)
	}

	// A new heading ends the thread's previous open one.
	first, _ := a.toolActivity(callerCtxCall(41, thread, "call-h2"), sctx, map[string]any{"conversation_id": conv.ID, "title": "Archiving 4 tasks"})
	if _, err := a.toolActivity(callerCtxCall(41, thread, "call-h3"), sctx, map[string]any{"conversation_id": conv.ID, "title": "Reading 5 files"}); err != nil {
		t.Fatal(err)
	}
	rows, _ = a.store.headings(conv.ID)
	statuses := map[string]string{}
	for _, row := range rows {
		statuses[headingRef(row.ID)] = row.Status
	}
	if statuses[headingResult(t, first)] != "ended" || len(rows) != 3 || rows[2].Status != "running" {
		t.Fatalf("headings %+v", rows)
	}

	// The final reply ends whatever the agent left open.
	if _, err := a.toolSend(callerCtx(41, thread), sctx, map[string]any{"conversation_id": conv.ID, "text": "All done.", "phase": "final"}); err != nil {
		t.Fatal(err)
	}
	rows, _ = a.store.headings(conv.ID)
	if rows[2].Status != "ended" || rows[2].EndedAt == "" {
		t.Fatalf("final send left heading open: %+v", rows[2])
	}
	if rows[0].Status != "done" {
		t.Fatalf("final send changed a finished heading: %+v", rows[0])
	}

	// A restart ends headings nobody can close any more.
	if _, err := a.toolActivity(callerCtxCall(41, thread, "call-h4"), sctx, map[string]any{"conversation_id": conv.ID, "title": "Moving 3 todos"}); err != nil {
		t.Fatal(err)
	}
	if err := a.store.interruptToolActivities(); err != nil {
		t.Fatal(err)
	}
	rows, _ = a.store.headings(conv.ID)
	if rows[3].Status != "ended" {
		t.Fatalf("restart left heading open: %+v", rows[3])
	}
}

func TestActivityHeadingStaysInTheCallersConversation(t *testing.T) {
	a, sctx, _ := newTestEnv(t)
	owned := mkConversation(t, a, 41)
	other := mkConversation(t, a, 41)
	thread := conversationThreadID(owned.ID)
	boundConversationCaller(t, a, owned, 41)
	if _, err := a.toolActivity(callerCtx(41, thread), sctx, map[string]any{"conversation_id": other.ID, "title": "Rescheduling 3 todos"}); err == nil {
		t.Fatal("chat thread put a heading in another conversation")
	}
	// Main labels its calls only in the conversation it answers.
	_, err := a.toolActivity(callerCtx(41, mainThreadID), sctx, map[string]any{"conversation_id": other.ID, "title": "Rescheduling 3 todos"})
	if err == nil || !strings.Contains(err.Error(), "only in the conversation it answers") {
		t.Fatalf("main heading outside its conversation: %v", err)
	}
	// Agent 45 has no main conversation elsewhere; main answers this one.
	routed := mkConversation(t, a, 45)
	unrouted := mkConversation(t, a, 45)
	if err := a.store.RecordAgentThread(routed.ID, 45, mainThreadID, "test", "test", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.toolActivity(callerCtxCall(45, mainThreadID, "main-h0"), sctx, map[string]any{"conversation_id": unrouted.ID, "title": "Rescheduling 3 todos"}); err == nil {
		t.Fatal("main put a heading in a conversation it does not answer")
	}
	if _, err := a.toolActivity(callerCtxCall(45, mainThreadID, "main-h1"), sctx, map[string]any{"conversation_id": routed.ID, "title": "Rescheduling 3 todos"}); err != nil {
		t.Fatalf("main heading in its routed conversation: %v", err)
	}
	// Without conversation_id, main's heading goes to the conversation it answers.
	if _, err := a.toolActivity(callerCtxCall(45, mainThreadID, "main-h2"), sctx, map[string]any{"title": "Archiving 4 tasks"}); err != nil {
		t.Fatalf("main heading without conversation_id: %v", err)
	}
	// A chat thread's heading goes to its own conversation.
	if _, err := a.toolActivity(callerCtxCall(41, thread, "chat-h1"), sctx, map[string]any{"title": "Reading 5 files"}); err != nil {
		t.Fatalf("chat heading without conversation_id: %v", err)
	}
	for conv, want := range map[string][]string{routed.ID: {"Rescheduling 3 todos", "Archiving 4 tasks"}, owned.ID: {"Reading 5 files"}, unrouted.ID: nil} {
		rows, _ := a.store.headings(conv)
		var titles []string
		for _, h := range rows {
			titles = append(titles, h.Title)
		}
		if strings.Join(titles, "|") != strings.Join(want, "|") {
			t.Fatalf("headings in %s: %q want %q", conv, titles, want)
		}
	}
}

func TestActivityHeadingLinksCallsFromItsResponse(t *testing.T) {
	a, sctx, _ := newTestEnv(t)
	conv := mkConversation(t, a, 41)
	boundConversationCaller(t, a, conv, 41)
	thread := conversationThreadID(conv.ID)
	now := time.Now().UTC()
	ingest := func(event, body string, ts time.Time) {
		t.Helper()
		if err := a.ingestToolActivity(event, 41, thread, body, ts); err != nil {
			t.Fatal(err)
		}
	}
	// Core reports the heading's call (with its response id) before or after
	// the handler runs; both land on one row.
	ingest("tool.call", `{"id":"h-call","name":"conversations_activity","request_id":"req-9","reason":"Labelling","args":{"conversation_id":"`+conv.ID+`","title":"Rescheduling 3 todos"}}`, now)
	// Until the tool accepts the call it is not a heading: a rejected start never shows.
	ingest("tool.call", `{"id":"h-rejected","name":"conversations_activity","request_id":"req-8","args":{"title":"Never accepted"}}`, now.Add(-time.Second))
	if shown, _ := a.store.headings(conv.ID); len(shown) != 0 {
		t.Fatalf("unaccepted heading calls shown: %+v", shown)
	}
	out, err := a.toolActivity(callerCtxCall(41, thread, "h-call"), sctx, map[string]any{"conversation_id": conv.ID, "title": "Rescheduling 3 todos"})
	if err != nil {
		t.Fatal(err)
	}
	ref := headingResult(t, out)
	for i, title := range []string{"Pay rent", "Call the bank", "Book dentist"} {
		id := []string{"t1", "t2", "t3"}[i]
		ingest("tool.call", `{"id":"`+id+`","name":"todo_update","request_id":"req-9","reason":"Moving to today","args":{"id":`+string(rune('1'+i))+`}}`, now.Add(time.Millisecond))
		ingest("tool.result", `{"id":"`+id+`","result":"{\"id\":`+string(rune('1'+i))+`,\"title\":\"`+title+`\",\"notes\":\"`+strings.Repeat("x", 50)+`"}`, now.Add(time.Second))
	}
	// The finishing call is not a new heading.
	ingest("tool.call", `{"id":"h-done","name":"conversations_activity","request_id":"req-10","args":{"activity_id":"`+ref+`","status":"done","result":"Rescheduled 3 todos"}}`, now.Add(2*time.Second))

	headings, _ := a.store.headings(conv.ID)
	if len(headings) != 1 || headings[0].RequestID != "req-9" || headings[0].CallID != "h-call" || headings[0].Title != "Rescheduling 3 todos" {
		t.Fatalf("headings %+v", headings)
	}
	rows, _ := a.store.toolActivities(conv.ID)
	if len(rows) != 3 {
		t.Fatalf("heading tool drawn as a call row, or calls lost: %+v", rows)
	}
	for i, row := range rows {
		if row.RequestID != "req-9" || row.Subject != []string{"Pay rent", "Call the bank", "Book dentist"}[i] {
			t.Fatalf("row %d: %+v", i, row)
		}
	}

	req := httptest.NewRequest("GET", "/activity/headings?chat_id="+conv.ID, nil)
	authorizeTestRequest(req)
	rec := httptest.NewRecorder()
	a.handleActivityHeadings(rec, req)
	var history []ActivityHeading
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &history) != nil || len(history) != 1 || history[0].RequestID != "req-9" {
		t.Fatalf("history %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("GET", "/activity/headings?chat_id=missing", nil)
	authorizeTestRequest(req)
	rec = httptest.NewRecorder()
	a.handleActivityHeadings(rec, req)
	if rec.Code != 404 {
		t.Fatalf("unknown conversation served headings: %d", rec.Code)
	}
}

func TestActivitySubjectsStayOutOfPublicConversations(t *testing.T) {
	a, _, _ := newTestEnv(t)
	conv := mkConversation(t, a, 41)
	boundConversationCaller(t, a, conv, 41)
	if _, err := a.store.db.Exec("UPDATE conversations SET audience='public' WHERE id=?", conv.ID); err != nil {
		t.Fatal(err)
	}
	thread := conversationThreadID(conv.ID)
	now := time.Now().UTC()
	if err := a.ingestToolActivity("tool.call", 41, thread, `{"id":"p1","name":"crm_lookup","reason":"Looking up the account"}`, now); err != nil {
		t.Fatal(err)
	}
	if err := a.ingestToolActivity("tool.result", 41, thread, `{"id":"p1","result":"{\"name\":\"Jane Customer\"}"}`, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	rows, _ := a.store.toolActivities(conv.ID)
	if len(rows) != 1 || rows[0].Subject != "" {
		t.Fatalf("public conversation stored a result subject: %+v", rows)
	}
}

func TestResultSubject(t *testing.T) {
	long := strings.Repeat("é", 130)
	for in, want := range map[string]string{
		`{"id":4,"title":"Pay  rent\n","name":"todo"}`:        "Pay rent",
		`{"id":4,"name":"invoices.pdf"}`:                      "invoices.pdf",
		`{"subject":"Quarterly report"}`:                      "Quarterly report",
		`{"name":"ignored","title":"Title wins"}`:             "Title wins",
		`{"title":"Cut short","notes":"this result was trunc`: "Cut short",
		`{"todo":{"title":"nested"},"ok":true}`:               "",
		`{"title":42}`:                                        "",
		`[{"title":"a list"}]`:                                "",
		`plain text result`:                                   "",
		``:                                                    "",
	} {
		if got := resultSubject(in); got != want {
			t.Errorf("resultSubject(%q)=%q want %q", in, got, want)
		}
	}
	if got := resultSubject(`{"title":"` + long + `"}`); len([]rune(got)) > 121 || !strings.HasPrefix(got, "ééé") {
		t.Errorf("long subject not cut: %d runes", len([]rune(got)))
	}
}

func TestActivityHeadingTitleStreamsWhileWritten(t *testing.T) {
	s := newStreamer(newHub())
	var frames []StreamFrame
	s.onFrame = func(f StreamFrame) { frames = append(frames, f) }
	s.resolve = func(int64, string) string { return "conv-h" }
	s.emitAck("conv-h", "chat-conv-h", 41, 70)
	ingest := func(kind, raw string) { s.Ingest(kind, 41, "chat-conv-h", raw, time.Now()) }
	ingest("llm.start", `{}`)
	ingest("llm.tool_chunk", `{"tool":"conversations_activity","id":"h1","chunk":"{\"conversation_id\":\"conv-h\",\"title\":\"Resched"}`)
	ingest("llm.tool_chunk", `{"tool":"conversations_activity","id":"h1","chunk":"uling 3 todos\"}"}`)
	ingest("llm.tool_chunk", `{"tool":"todo_update","id":"t1","chunk":"{\"id\":1"}`)
	var title, call string
	for _, f := range frames {
		if f.Progress != nil && f.Progress.ActivityTitle != "" {
			title, call = f.Progress.ActivityTitle, f.Progress.ActivityCallID
		}
	}
	if title != "Rescheduling 3 todos" || call != "h1" {
		for _, f := range frames {
			if f.Progress != nil {
				t.Logf("frame %+v", *f.Progress)
			}
		}
		t.Fatalf("live title=%q call=%q", title, call)
	}
	last := frames[len(frames)-1].Progress
	if last == nil || last.ToolName == "conversations_activity" {
		t.Fatalf("heading call shown as the call being written: %+v", last)
	}
}

func TestActivityToolIsPreloadedAndTaught(t *testing.T) {
	app := &App{}
	var desc string
	for _, tool := range app.MCPTools() {
		if tool.Name == activityToolName {
			desc = tool.Description
			if tool.Meta != nil {
				t.Fatalf("activity tool must load with the other conversation tools: %+v", tool.Meta)
			}
		}
	}
	for _, fragment := range []string{"3 or more similar", "same response as those calls", "not a reply", "Skip it for one or two calls"} {
		if !strings.Contains(desc, fragment) {
			t.Errorf("activity description missing %q", fragment)
		}
	}
	found := false
	for _, name := range conversationThreadTools {
		found = found || name == "conversations_activity"
	}
	if !found {
		t.Fatal("chat threads do not preload conversations_activity")
	}
	conv := &Conversation{ID: "c1", Title: "Chat"}
	for name, text := range map[string]string{"chat thread": conversationThreadDirective(conv), "main": mainReplyContract(conv)} {
		if !strings.Contains(text, "conversations_activity") {
			t.Errorf("%s instructions do not name conversations_activity", name)
		}
	}
}
