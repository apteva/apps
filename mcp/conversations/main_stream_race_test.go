package main

import (
	"encoding/json"

	sdk "github.com/apteva/app-sdk"
	"strings"
	"testing"
	"time"
)

// Live 0.42.2 bug (prod, 2026-12-03): main's final conversations_send reaches
// the app as a direct tool call, while Core's telemetry for the same call
// (the last argument chunks, tool.call with the full text, tool.result) comes
// through the platform feed and can land after the send closed main's
// response. Those late events were dropped, so the chat kept the cut-off live
// text above the saved reply, and every snapshot re-sent it for minutes.
func TestMainLateTelemetryAfterFinalSendCompletesStream(t *testing.T) {
	app, ctx, platform := newTestEnv(t)
	mountedCtx = ctx
	app.streamer.telemetryConnected = true
	app.streamer.mainTelemetryConnected = true
	var frames []StreamFrame
	app.streamer.onFrame = func(f StreamFrame) { frames = append(frames, f) }
	routed := mkAgentConversation(t, app, CreateConversationInput{Title: "Incoming Email Triage"})
	postUserMessage(t, app, routed, "List still open conversations")
	if len(platform.trackedEvents) != 1 || platform.trackedEvents[0].ThreadID != mainThreadID {
		t.Fatalf("main deliveries=%+v", platform.trackedEvents)
	}
	inbound, _ := platform.trackedEvents[0].Message.(string)
	received, _ := json.Marshal(map[string]string{"source": "console", "message": coreEventPreview(inbound)})
	now := time.Now()
	app.streamer.Ingest("event.received", routedAgent, mainThreadID, string(received), now)
	app.streamer.Ingest("llm.start", routedAgent, mainThreadID, `{}`, now.Add(time.Millisecond))

	full := "CRM shows 2 open email conversations: #5299, and #5265 — A small request from a student."
	args, _ := json.Marshal(map[string]any{"conversation_id": routed.ID, "phase": "final", "text": full})
	cut := strings.Index(string(args), "A small") + len("A small")
	chunk := func(part string) string {
		raw, _ := json.Marshal(map[string]string{"tool": "conversations_send", "id": "call_1", "chunk": part})
		return string(raw)
	}
	app.streamer.Ingest("llm.tool_chunk", routedAgent, mainThreadID, chunk(string(args[:cut])), now.Add(2*time.Millisecond))

	// The direct tool call wins the race against the rest of the telemetry.
	if _, err := app.toolSend(callerCtxCall(routedAgent, mainThreadID, "call_1"), ctx, map[string]any{
		"conversation_id": routed.ID, "text": full, "phase": "final"}); err != nil {
		t.Fatal(err)
	}
	app.streamer.Ingest("llm.tool_chunk", routedAgent, mainThreadID, chunk(string(args[cut:])), now.Add(3*time.Millisecond))
	call, _ := json.Marshal(map[string]any{"name": "conversations_send", "id": "call_1", "args": json.RawMessage(args)})
	app.streamer.Ingest("tool.call", routedAgent, mainThreadID, string(call), now.Add(4*time.Millisecond))
	app.streamer.Ingest("tool.result", routedAgent, mainThreadID, `{"name":"conversations_send","id":"call_1"}`, now.Add(5*time.Millisecond))

	last, done := "", false
	for _, f := range frames {
		if f.CallID != "call_1" {
			continue
		}
		if f.Done {
			done = true
		} else if f.Text != "" {
			last = f.Text
		}
	}
	if last != full {
		t.Fatalf("live text ended at %q; the saved reply is %q", last, full)
	}
	if !done {
		t.Fatal("the live bubble was never closed")
	}
	for _, f := range app.streamer.snapshot(routed.ID).Frames {
		if f.Text != "" {
			t.Fatalf("snapshots still re-send live text %q", f.Text)
		}
	}
	if ids := app.streamer.activeConversationIDs(); len(ids) != 0 {
		t.Fatalf("Thinking came back after main's final reply: %v", ids)
	}
}

// A chat thread's late telemetry still reaches its conversation after the
// send completed the stream: it must end on the saved text and leave no
// stream state behind for snapshots.
func TestChatThreadLateTelemetryAfterSendLeavesNoStream(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	mountedCtx = ctx
	conv := mkConversation(t, app, 41)
	caller := boundConversationCaller(t, app, conv, 41)
	thread := conversationThreadID(conv.ID)
	var frames []StreamFrame
	app.streamer.onFrame = func(f StreamFrame) { frames = append(frames, f) }
	full := "Both drafts are unsent. I did not edit or send either one."
	args, _ := json.Marshal(map[string]any{"conversation_id": conv.ID, "phase": "final", "text": full})
	cut := strings.Index(string(args), "unsent") + len("unsent")
	chunk := func(part string) string {
		raw, _ := json.Marshal(map[string]string{"tool": "conversations_send", "id": "call_2", "chunk": part})
		return string(raw)
	}
	now := time.Now()
	app.streamer.Ingest("llm.tool_chunk", 41, thread, chunk(string(args[:cut])), now)
	caller = sdk.WithCaller(caller, &sdk.Caller{AgentID: 41, ThreadID: thread, ToolCallID: "call_2", ProjectID: testProject})
	if _, err := app.toolSend(caller, ctx, map[string]any{
		"conversation_id": conv.ID, "text": full, "phase": "final"}); err != nil {
		t.Fatal(err)
	}
	app.streamer.Ingest("llm.tool_chunk", 41, thread, chunk(string(args[cut:])), now.Add(time.Millisecond))
	call, _ := json.Marshal(map[string]any{"name": "conversations_send", "id": "call_2", "args": json.RawMessage(args)})
	app.streamer.Ingest("tool.call", 41, thread, string(call), now.Add(2*time.Millisecond))
	app.streamer.Ingest("tool.result", 41, thread, `{"name":"conversations_send","id":"call_2"}`, now.Add(3*time.Millisecond))

	last := ""
	for _, f := range frames {
		if f.CallID == "call_2" && !f.Done && f.Text != "" {
			last = f.Text
		}
	}
	if last != full {
		t.Fatalf("live text ended at %q; the saved reply is %q", last, full)
	}
	if n := len(frames); n == 0 || !frames[n-1].Done || frames[n-1].CallID != "call_2" {
		t.Fatalf("the last frame does not close the bubble: %+v", frames)
	}
	for _, f := range app.streamer.snapshot(conv.ID).Frames {
		if f.Text != "" {
			t.Fatalf("snapshots still re-send live text %q", f.Text)
		}
	}
}
