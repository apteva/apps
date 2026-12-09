package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func receiptFor(t *testing.T, app *App, messageID, agentID int64) MessageReceipt {
	t.Helper()
	r, err := app.store.Receipt(messageID, agentID)
	if err != nil || r == nil {
		t.Fatalf("receipt(%d,%d) = %+v err=%v", messageID, agentID, r, err)
	}
	return *r
}

// lifecycle is the platform's callback for an event this app sent.
func lifecycle(t *testing.T, app *App, sourceEventID, kind string, sequence int, at time.Time) {
	t.Helper()
	event := sdk.Event{Event: sdk.AgentEventLifecycleEvent, DeliveryID: fmt.Sprintf("exe_1:%d", sequence), Data: map[string]any{
		"source_event_id": sourceEventID, "execution_id": "exe_1", "thread_id": mainThreadID, "type": kind,
		"reason": "processing_started", "sequence": sequence, "timestamp": at.Format(time.RFC3339Nano)}}
	if err := app.handleAgentEventLifecycle(nil, event); err != nil {
		t.Fatalf("lifecycle %s for %s refused (the platform would retry it forever): %v", kind, sourceEventID, err)
	}
}

func messageEventID(chat string, messageID, agentID int64) string {
	return fmt.Sprintf("conversation:%s:message:%d:agent:%d", chat, messageID, agentID)
}

func nextReceiptFrame(t *testing.T, frames <-chan StreamFrame) MessageReceipt {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case f := <-frames:
			if f.Receipt != nil {
				if !f.Done || f.CallID != "receipt" {
					t.Fatalf("receipt frame %+v must be a done frame with call id receipt (old clients drop it)", f)
				}
				return *f.Receipt
			}
		case <-deadline:
			t.Fatal("no receipt frame")
		}
	}
}

// Sent → delivered when the platform takes the event → read when Core's
// thread starts on it. Each step reaches open clients as a receipt frame.
func TestMessageReceiptsFollowDeliveryAndCoreRead(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	mountedCtx = ctx
	conv := mkConversation(t, app, 41)
	frames, stop := app.hub.subscribeFrames(conv.ID)
	defer stop()

	postUserMessage(t, app, conv, "hello")
	transcript, _ := app.store.Transcript(conv.ID, 0, 10)
	msg := transcript[0]
	delivered := nextReceiptFrame(t, frames)
	if delivered.MessageID != msg.ID || delivered.AgentID != 41 || delivered.State != "delivered" || delivered.DeliveredAt == nil || delivered.ReadAt != nil {
		t.Fatalf("delivered frame = %+v", delivered)
	}

	// Claimed is not read; active is, at Core's time.
	at := time.Now().Add(2 * time.Second).UTC().Truncate(time.Millisecond)
	id := messageEventID(conv.ID, msg.ID, 41)
	lifecycle(t, app, id, sdk.AgentEventClaimed, 1, at.Add(-time.Second))
	if r := receiptFor(t, app, msg.ID, 41); r.State != "delivered" {
		t.Fatalf("claimed marked read: %+v", r)
	}
	lifecycle(t, app, id, sdk.AgentEventActive, 2, at)
	read := nextReceiptFrame(t, frames)
	if read.State != "read" || read.ReadAt == nil || !read.ReadAt.Equal(at) {
		t.Fatalf("read frame = %+v, want read at %s", read, at)
	}
	// Retried and later callbacks never move it.
	lifecycle(t, app, id, sdk.AgentEventActive, 2, at.Add(time.Minute))
	lifecycle(t, app, id, sdk.AgentEventSettled, 3, at.Add(time.Minute))
	if r := receiptFor(t, app, msg.ID, 41); !r.ReadAt.Equal(at) {
		t.Fatalf("read time moved: %+v", r)
	}
	// The app's other events to agents are acknowledged and read nothing.
	for _, other := range []string{
		"conversation:" + conv.ID + ":idle-check:41:20261209",
		"conversation:" + conv.ID + ":dormant:41:2026-12-09T081500",
		"conversation:" + conv.ID + ":worker:7:stopped",
		messageEventID(conv.ID, msg.ID+100, 41),
	} {
		lifecycle(t, app, other, sdk.AgentEventActive, 2, at)
	}

	items, err := app.store.Receipts(conv.ID, 0)
	if err != nil || len(items) != 1 || items[0].State != "read" {
		t.Fatalf("receipts = %+v err=%v", items, err)
	}
}

// Without its active callback (an older server, a callback still queued), the
// settle and then the agent's own reply still mark the message read. Failed deliveries never
// read: they keep their error and retry.
func TestReadFallbacksAndFailedDeliveries(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	mountedCtx = ctx
	conv := mkConversation(t, app, 41)
	user := func(text string) *Message {
		m, _, err := app.store.AppendMessageWithDeliveries(&Message{ConversationID: conv.ID, Role: "user", Content: text}, []string{"agent-inbound:41"})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	first, failed, settled, answered := user("first"), user("failed"), user("settled"), user("answered")
	if _, err := app.store.db.Exec(`UPDATE deliveries SET status='failed' WHERE message_id=?`, failed.ID); err != nil {
		t.Fatal(err)
	}
	if r := receiptFor(t, app, first.ID, 41); r.State != "sent" || r.DeliveredAt != nil {
		t.Fatalf("pending receipt = %+v", r)
	}
	if r := receiptFor(t, app, failed.ID, 41); r.State != "failed" {
		t.Fatalf("failed receipt = %+v", r)
	}

	lifecycle(t, app, messageEventID(conv.ID, settled.ID, 41), sdk.AgentEventSettled, 3, time.Now())
	if r := receiptFor(t, app, settled.ID, 41); r.State != "read" || r.DeliveredAt == nil || r.DeliveredAt.After(*r.ReadAt) {
		t.Fatalf("settled receipt = %+v, want read and delivered no later", r)
	}
	if r := receiptFor(t, app, first.ID, 41); r.State != "sent" {
		t.Fatalf("a settle reads only its own message: %+v", r)
	}

	// The open response to "answered" while Core's receipt is still owed: a
	// reply then is the previous turn's, not a read.
	app.streamer.mu.Lock()
	app.streamer.telemetrySeen[41] = true
	app.streamer.telemetryConnected = true
	app.streamer.mu.Unlock()
	app.streamer.emitInboundAck(conv.ID, conversationThreadID(conv.ID), 41, answered)
	if _, ok := app.streamer.repliedTo(conv.ID, 41); ok {
		t.Fatal("a reply while the receipt is owed counted as read")
	}
	if _, _, err := app.appendAndDeliver(ctx, conv, &Message{ConversationID: conv.ID, Role: "agent", AgentID: 41, Content: "Previous turn"}); err != nil {
		t.Fatal(err)
	}
	if r := receiptFor(t, app, answered.ID, 41); r.State == "read" {
		t.Fatalf("previous turn's reply read the queued message: %+v", r)
	}
	app.streamer.Ingest("event.received", 41, conversationThreadID(conv.ID), `{"message":"[chat] answered","source":"conversations"}`, time.Now())
	if _, _, err := app.appendAndDeliver(ctx, conv, &Message{ConversationID: conv.ID, Role: "agent", AgentID: 41, Content: "On it"}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*Message{first, answered} {
		if r := receiptFor(t, app, m.ID, 41); r.State != "read" {
			t.Fatalf("message %q after the reply = %+v, want read", m.Content, r)
		}
	}
	if r := receiptFor(t, app, failed.ID, 41); r.State != "failed" || r.ReadAt != nil {
		t.Fatalf("failed delivery marked read: %+v", r)
	}
}

func TestReceiptsEndpointReportsInstallSetting(t *testing.T) {
	get := func(app *App, chat string) (int, map[string]any) {
		req := httptest.NewRequest("GET", "/receipts?chat_id="+chat, nil)
		authorizeTestRequest(req)
		rr := httptest.NewRecorder()
		app.handleReceipts(rr, req)
		var body map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &body)
		return rr.Code, body
	}
	app, ctx, _ := newTestEnv(t)
	mountedCtx = ctx
	conv := mkConversation(t, app, 41)
	postUserMessage(t, app, conv, "hello")
	code, body := get(app, conv.ID)
	items, _ := body["items"].([]any)
	if code != 200 || body["enabled"] != true || len(items) != 1 {
		t.Fatalf("default receipts %d %+v", code, body)
	}
	if code, _ := get(app, "conv-missing"); code != 404 {
		t.Fatalf("unknown conversation = %d", code)
	}

	off := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProject), tk.WithPlatform(&recordingPlatform{}), tk.WithConfig(map[string]string{"message_status": "false"}))
	quiet := &App{}
	if err := quiet.OnMount(off); err != nil {
		t.Fatal(err)
	}
	defer quiet.OnUnmount(off)
	conv = mkConversation(t, quiet, 41)
	if code, body := get(quiet, conv.ID); code != 200 || body["enabled"] != false {
		t.Fatalf("turned-off receipts %d %+v", code, body)
	}
}
