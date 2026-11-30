package main

import (
	"encoding/json"
	"testing"
	"time"
)

// helperReportEvent is Core's event.received telemetry for a message reaching
// a thread, previewed to 100 bytes.
func helperReportEvent(text string) string {
	if len(text) > 100 {
		text = text[:100] + "..."
	}
	raw, _ := json.Marshal(map[string]string{"source": "bus", "message": text})
	return string(raw)
}

// Prod H Sites 0.39.4: main started a helper for the person's request and
// ended its turn. When the helper finished, main read its result and worked
// on the answer for a while, but the conversation showed nothing between
// "1 helper finished" and the reply. Reading a helper's report is this
// conversation's work: Thinking shows, and main's calls are attributed here.
func TestMainReadingHelperReportShowsThinking(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	mountedCtx = ctx
	routed := mkAgentConversation(t, app, CreateConversationInput{Title: "Management"})
	other := mkAgentConversation(t, app, CreateConversationInput{Title: "Other"})
	postUserMessage(t, app, routed, "Deploy the flexible inbox approvals")
	app.streamer.finishResponse(routed.ID, routedAgent)
	started := time.Now().Add(-3 * time.Minute).UTC().Format(time.RFC3339Nano)
	for _, w := range []ConversationWorker{
		{ConversationID: routed.ID, AgentID: routedAgent, ThreadID: "crm-flexible-approval-deploy", ParentThreadID: mainThreadID, SpawnCallID: "call-deploy", State: "done", StartedAt: started},
		// A helper's own helper reports to that helper, never to main.
		{ConversationID: routed.ID, AgentID: routedAgent, ThreadID: "triage-runtime", ParentThreadID: "crm-flexible-approval-deploy", State: "done", StartedAt: started},
	} {
		if _, err := app.store.saveWorker(w); err != nil {
			t.Fatal(err)
		}
	}
	thinking := func(want bool) {
		t.Helper()
		if got := app.streamer.hasActiveResponse(routed.ID, routedAgent); got != want {
			t.Fatalf("Thinking=%v, want %v", got, want)
		}
		if app.streamer.hasActiveResponse(other.ID, routedAgent) {
			t.Fatal("another conversation got Thinking")
		}
	}
	now := time.Now()
	ingest := func(event, thread, data string) {
		now = now.Add(time.Second)
		app.streamer.Ingest(event, routedAgent, thread, data, now)
	}

	// Background turns and unknown threads never claim the conversation.
	ingest("event.received", mainThreadID, helperReportEvent("[webhook:crm] new lead"))
	ingest("event.received", mainThreadID, helperReportEvent("[thread:someone-else done] finished"))
	ingest("event.received", mainThreadID, helperReportEvent("[thread:triage-runtime done] nested helpers report to their parent"))
	ingest("event.received", mainThreadID, helperReportEvent("[thread:crm-flexible-approval-deploy] started (provider: openai-codex)"))
	thinking(false)

	ingest("event.received", mainThreadID, helperReportEvent("[thread:crm-flexible-approval-deploy done] Triage v13 now requires the original CRM receipt time before taking action, and Recruiting v8 points to the replacement Model Inbox."))
	thinking(true)
	if chat, received := app.streamer.mainResponseChat(routedAgent); chat != routed.ID || !received {
		t.Fatalf("main's turn belongs to %q (received=%v), want %s", chat, received, routed.ID)
	}
	ingest("llm.start", mainThreadID, `{}`)
	thinking(true)
	if got := app.streamer.snapshot(routed.ID); len(got.Frames) != 1 || got.Frames[0].Progress == nil || got.Frames[0].Progress.Phase != "thinking" || got.Frames[0].ThreadID != mainThreadID {
		t.Fatalf("snapshot=%+v, want main thinking", got.Frames)
	}
	// Main's turn ends: Thinking ends with it.
	ingest("tool.call", mainThreadID, `{"name":"pace"}`)
	thinking(false)

	// A message a helper sends main mid-work counts the same way.
	ingest("event.received", mainThreadID, helperReportEvent("[from:crm-flexible-approval-deploy] Triage is done; Recruiting is next."))
	thinking(true)
	ingest("tool.call", mainThreadID, `{"name":"pace"}`)
	thinking(false)
}

// A conversation thread that started helpers shows Thinking when it reads
// their results, even after it replied and paced: its next turn is new work
// for the person.
func TestChatThreadReadingHelperReportShowsThinking(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	mountedCtx = ctx
	mkAgentConversation(t, app, CreateConversationInput{Title: "Main's"})
	conv := mkAgentConversation(t, app, CreateConversationInput{Title: "Kitchen"})
	thread := "chat-" + conv.ID
	if err := app.store.RecordAgentThread(conv.ID, routedAgent, thread, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := app.streamer.resolve(routedAgent, thread); got != conv.ID {
		t.Fatalf("chat thread resolves to %q, want %s", got, conv.ID)
	}
	if _, err := app.store.saveWorker(ConversationWorker{ConversationID: conv.ID, AgentID: routedAgent, ThreadID: "tile-research", ParentThreadID: thread, SpawnCallID: "call-tiles", State: "working", StartedAt: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// The thread replied and paced while the helper kept working.
	app.streamer.Ingest("llm.start", routedAgent, thread, `{}`, now)
	app.streamer.finishResponse(conv.ID, routedAgent)
	app.streamer.Ingest("tool.call", routedAgent, thread, `{"name":"pace"}`, now.Add(time.Second))
	if app.streamer.hasActiveResponse(conv.ID, routedAgent) {
		t.Fatal("setup: response still open")
	}
	app.streamer.Ingest("event.received", routedAgent, thread, helperReportEvent("[thread:tile-research done] Three tile options with prices"), now.Add(time.Minute))
	if !app.streamer.hasActiveResponse(conv.ID, routedAgent) {
		t.Fatal("reading the helper's result showed no Thinking")
	}
	app.streamer.Ingest("tool.call", routedAgent, thread, `{"name":"pace"}`, now.Add(2*time.Minute))
	if app.streamer.hasActiveResponse(conv.ID, routedAgent) {
		t.Fatal("Thinking stayed after the turn ended")
	}
}

func TestHelperReportThread(t *testing.T) {
	for in, want := range map[string]string{
		"[thread:crm-deploy done] result":           "crm-deploy",
		"[thread:crm-deploy done]":                  "crm-deploy",
		"[from:crm-deploy] progress":                "crm-deploy",
		"[thread:crm-deploy] started (provider: x)": "",
		"[from:main] note":                          "",
		"[from:chat-conv-1] note":                   "",
		"[console] [chat] hello":                    "",
		"[thread:a b done] spaced id is not an id":  "",
	} {
		if got := helperReportThread(helperReportEvent(in)); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}
