package main

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

// frameLogger records published frames; waits publish from a timer goroutine.
type frameLogger struct {
	mu     sync.Mutex
	frames []StreamFrame
}

func (l *frameLogger) add(f StreamFrame) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.frames = append(l.frames, f)
}

// last returns the newest progress frame's state, or nil.
func (l *frameLogger) last() *ResponseProgress {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.frames) - 1; i >= 0; i-- {
		if l.frames[i].Progress != nil {
			p := *l.frames[i].Progress
			return &p
		}
	}
	return nil
}

func (l *frameLogger) sawPhase(phase string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, f := range l.frames {
		if f.Progress != nil && f.Progress.Phase == phase {
			return true
		}
	}
	return false
}

// mainWaitEnv opens main's response to a message in the conversation main
// answers, as Core received it at now.
func mainWaitEnv(t *testing.T, grace time.Duration) (app *App, conv *Conversation, log *frameLogger, ingest func(event, data string, at time.Duration), now time.Time) {
	t.Helper()
	app, ctx, platform := newTestEnv(t)
	mountedCtx = ctx
	app.streamer.telemetryConnected = true
	app.streamer.mainTelemetryConnected = true
	app.streamer.waitingGrace = grace
	log = &frameLogger{}
	app.streamer.onFrame = log.add
	conv = mkAgentConversation(t, app, CreateConversationInput{Title: "Management"})
	postUserMessage(t, app, conv, "Now try again we made fixes in the actor")
	if len(platform.trackedEvents) != 1 || platform.trackedEvents[0].ThreadID != mainThreadID {
		t.Fatalf("main deliveries=%+v", platform.trackedEvents)
	}
	inbound, _ := platform.trackedEvents[0].Message.(string)
	received, _ := json.Marshal(map[string]string{"source": "console", "message": coreEventPreview(inbound)})
	now = time.Now()
	ingest = func(event, data string, at time.Duration) {
		app.streamer.Ingest(event, routedAgent, mainThreadID, data, now.Add(at))
	}
	ingest("event.received", string(received), 0)
	ingest("llm.start", `{}`, time.Millisecond)
	if _, err := app.toolSend(callerCtxCall(routedAgent, mainThreadID, "call_ack"), ctx, map[string]any{
		"conversation_id": conv.ID, "text": "Checking the actor's latest revision and rerunning the report, read-only.", "phase": "acknowledgement"}); err != nil {
		t.Fatal(err)
	}
	return app, conv, log, ingest, now
}

func lastUserMessageID(t *testing.T, app *App, conv *Conversation) int64 {
	t.Helper()
	rows, err := app.store.Transcript(conv.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Role == "user" {
			return rows[i].ID
		}
	}
	t.Fatal("no user message")
	return 0
}

// Prod H Sites chat, 2026-12-07: main acknowledged, queued an actor run,
// then paced 75s to let it finish before answering. Every pace ended the
// response, so the chat showed nothing for the wait and nothing live for the
// pass after it. Now the response waits for the timer and the wake pass
// streams into it until the final reply.
func TestMainTimedPaceBeforeFinalWaitsAndWakePassStreams(t *testing.T) {
	app, conv, log, ingest, now := mainWaitEnv(t, 0)
	ingest("tool.call", `{"name":"actors_actors_run","id":"call_run","args":{"actor_id":"33"}}`, 10*time.Millisecond)
	ingest("tool.result", `{"name":"actors_actors_run","id":"call_run","success":true}`, 60*time.Millisecond)
	ingest("llm.start", `{}`, 62*time.Millisecond)
	ingest("tool.call", `{"name":"pace","id":"call_pace","args":{"sleep":"75s"}}`, 1500*time.Millisecond)
	ingest("tool.result", `{"name":"pace","id":"call_pace","success":true}`, 1502*time.Millisecond)
	// Core settles the message's event when main paces; the reply is still owed.
	settled, _ := json.Marshal(map[string]any{"source_event_id": fmt.Sprintf("conversation:%s:message:%d:agent:%d", conv.ID, lastUserMessageID(t, app, conv), routedAgent)})
	ingest("event.settled", string(settled), 1503*time.Millisecond)

	p := log.last()
	if p == nil || p.Phase != "waiting" {
		t.Fatalf("progress after a timed pace before the final = %+v, want waiting", p)
	}
	if want := now.Add(1500 * time.Millisecond).Add(75 * time.Second); !p.WakeAt.Equal(want) {
		t.Fatalf("wake_at=%s, want %s", p.WakeAt, want)
	}
	if snap := app.streamer.snapshot(conv.ID).Frames; len(snap) != 1 || snap[0].Progress == nil || snap[0].Progress.Phase != "waiting" {
		t.Fatalf("a reload must show the wait: %+v", snap)
	}
	if app.streamer.responseActive(conv.ID, routedAgent) {
		t.Fatal("a waiting response must not hold new messages in the queue")
	}
	if ids := app.streamer.activeConversationIDs(); len(ids) != 0 {
		t.Fatalf("a sleeping agent is not working: active=%v", ids)
	}
	if chat, _ := app.streamer.mainResponseChat(routedAgent); chat != conv.ID {
		t.Fatalf("main's wake pass must still belong to the chat, got %q", chat)
	}

	// Core's timer wakes main (no event.received): the pass shows live.
	ingest("llm.start", `{}`, 76500*time.Millisecond)
	if p := log.last(); p.Phase != "continuing" || !p.WakeAt.IsZero() {
		t.Fatalf("after the wake progress=%+v, want continuing without wake_at", p)
	}
	ingest("tool.call", `{"name":"actors_actors_run_get","id":"call_get","args":{"id":"9770"}}`, 78*time.Second)
	if p := log.last(); p.Phase != "running" || p.ToolName != "actors_actors_run_get" {
		t.Fatalf("the wake pass's call is not shown running: %+v", p)
	}
	ingest("tool.result", `{"name":"actors_actors_run_get","id":"call_get","success":true}`, 78100*time.Millisecond)
	if _, err := app.toolSend(callerCtxCall(routedAgent, mainThreadID, "call_final"), mountedCtx, map[string]any{
		"conversation_id": conv.ID, "text": "The fix worked. The report on revision 413 completed in full.", "phase": "final"}); err != nil {
		t.Fatal(err)
	}
	if p := log.last(); p.Phase != "idle" {
		t.Fatalf("the final reply did not close the response: %+v", p)
	}
	// Main's pace after its final reply is the end of the turn, not a wait.
	ingest("tool.call", `{"name":"pace","id":"call_pace2","args":{"sleep":"3h"}}`, 85*time.Second)
	if p := log.last(); p.Phase != "idle" {
		t.Fatalf("a pace after the final showed %+v", p)
	}
}

// Progress frames carry wake_at only while waiting and tool_started_at only
// once a tool has started, never a year-one placeholder for an unset time.
func TestProgressFramesOmitUnsetTimes(t *testing.T) {
	_, _, log, ingest, _ := mainWaitEnv(t, 0)
	ingest("tool.call", `{"name":"actors_actors_run","id":"call_run","args":{"actor_id":"33"}}`, 10*time.Millisecond)
	ingest("tool.result", `{"name":"actors_actors_run","id":"call_run","success":true}`, 60*time.Millisecond)
	ingest("llm.start", `{}`, 62*time.Millisecond)
	ingest("tool.call", `{"name":"pace","id":"call_pace","args":{"sleep":"75s"}}`, 1500*time.Millisecond)
	ingest("llm.start", `{}`, 76500*time.Millisecond)

	log.mu.Lock()
	defer log.mu.Unlock()
	toolStarted, waited, ranWithStart := false, false, false
	for _, f := range log.frames {
		if f.Progress == nil {
			continue
		}
		raw, err := json.Marshal(f.Progress)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		_, hasWake := fields["wake_at"]
		_, hasToolStart := fields["tool_started_at"]
		phase := f.Progress.Phase
		if hasWake != (phase == "waiting") {
			t.Errorf("phase %s frame: wake_at present=%v: %s", phase, hasWake, raw)
		}
		waited = waited || phase == "waiting"
		if f.Progress.ToolName != "" {
			toolStarted = true
			ranWithStart = ranWithStart || (phase == "running" && hasToolStart)
		}
		if !toolStarted && hasToolStart {
			t.Errorf("phase %s frame before any tool carries tool_started_at: %s", phase, raw)
		}
	}
	if !waited || !ranWithStart {
		t.Fatalf("expected a waiting frame (%v) and a running frame with its start time (%v)", waited, ranWithStart)
	}
}

// A pace sent alongside the final can reach the app before the final does.
// The final closes the response within the grace, so no wait ever shows.
func TestPaceAlongsideFinalNeverShowsWaiting(t *testing.T) {
	app, conv, log, ingest, _ := mainWaitEnv(t, 40*time.Millisecond)
	ingest("tool.call", `{"name":"pace","id":"call_pace","args":{"sleep":"3h"}}`, 2*time.Second)
	if _, err := app.toolSend(callerCtxCall(routedAgent, mainThreadID, "call_final"), mountedCtx, map[string]any{
		"conversation_id": conv.ID, "text": "Five analytics SOPs, none covers a store.", "phase": "final"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	if log.sawPhase("waiting") {
		t.Fatal("a pace sent with the final flashed the waiting row")
	}
	if p := log.last(); p == nil || p.Phase != "idle" {
		t.Fatalf("progress=%+v, want idle", p)
	}
}

// With no final within the grace, the wait shows.
func TestTimedPaceShowsWaitingAfterGrace(t *testing.T) {
	_, _, log, ingest, _ := mainWaitEnv(t, 30*time.Millisecond)
	ingest("tool.call", `{"name":"pace","id":"call_pace","args":{"rate":"slow"}}`, 2*time.Second)
	if log.sawPhase("waiting") {
		t.Fatal("the wait showed before the grace")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !log.sawPhase("waiting") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !log.sawPhase("waiting") {
		t.Fatal("the wait never showed")
	}
}

// New input before the timer starts a turn about that input: the wait ends
// and the response settles, as every pace did before.
func TestNewInputEndsTheWait(t *testing.T) {
	app, conv, log, ingest, _ := mainWaitEnv(t, 0)
	ingest("tool.call", `{"name":"pace","id":"call_pace","args":{"sleep":"10m"}}`, 2*time.Second)
	if p := log.last(); p.Phase != "waiting" {
		t.Fatalf("progress=%+v, want waiting", p)
	}
	ingest("event.received", `{"source":"webhook","message":"[webhook] order created"}`, 5*time.Second)
	if p := log.last(); p.Phase != "idle" {
		t.Fatalf("new input left the wait open: %+v", p)
	}
	if chat, _ := app.streamer.mainResponseChat(routedAgent); chat != "" {
		t.Fatalf("background work after new input would stream into %q", chat)
	}
	if snap := app.streamer.snapshot(conv.ID).Frames; len(snap) != 0 {
		t.Fatalf("snapshot still carries the response: %+v", snap)
	}
}

// Paces that do not set a timer still end the response at once.
func TestUntimedPaceStillEndsResponse(t *testing.T) {
	for _, args := range []string{`{"clear_wake":"true"}`, `{}`} {
		_, _, log, ingest, _ := mainWaitEnv(t, 0)
		ingest("tool.call", `{"name":"pace","id":"call_pace","args":`+args+`}`, 2*time.Second)
		if p := log.last(); p.Phase != "idle" {
			t.Fatalf("pace %s: progress=%+v, want idle", args, p)
		}
	}
}

// Chat threads wait the same way, after a progress message too.
func TestChatThreadProgressThenTimedPaceWaits(t *testing.T) {
	s := newStreamer(newHub())
	s.telemetryConnected = true
	s.waitingGrace = 0
	log := &frameLogger{}
	s.onFrame = log.add
	chat, thread := "conv-wait", "chat-conv-wait"
	s.emitInboundAck(chat, thread, 41, &Message{ID: 10, Content: "Run the report"})
	start := time.Now()
	s.Ingest("event.received", 41, thread, `{"message":"[chat] Run the report"}`, start)
	s.Ingest("llm.start", 41, thread, `{}`, start.Add(time.Millisecond))
	s.intermediateReply(chat, 41)
	s.Ingest("tool.call", 41, thread, `{"name":"pace","id":"p1","args":{"sleep":"90s"}}`, start.Add(time.Second))
	s.Ingest("tool.result", 41, thread, `{"name":"pace","id":"p1","success":true}`, start.Add(time.Second+time.Millisecond))
	if p := log.last(); p.Phase != "waiting" || !p.WakeAt.Equal(start.Add(91*time.Second)) {
		t.Fatalf("progress=%+v, want waiting until +91s", p)
	}
	s.Ingest("llm.start", 41, thread, `{}`, start.Add(92*time.Second))
	if p := log.last(); p.Phase != "thinking" {
		t.Fatalf("wake pass progress=%+v, want thinking", p)
	}
	s.finishResponse(chat, 41)
	if p := log.last(); p.Phase != "idle" {
		t.Fatalf("progress=%+v, want idle", p)
	}
}
