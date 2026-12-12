package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

// The SDK starts the delivery worker in Run. Testkit mounts the app directly.
func flushConversationEvents(t *testing.T, a *App) {
	t.Helper()
	if _, err := a.store.outbox.DeliverPending(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func projectedConversations(t *testing.T, a *App, platform *recordingPlatform) []*sdk.ProjectedActivity {
	t.Helper()
	flushConversationEvents(t, a)
	manifest := a.Manifest()
	if manifest.Provides.ActivityView != "conversation" {
		t.Fatal("missing conversation view")
	}
	var events []*sdk.ProjectedActivity
	for _, e := range platform.appEvents {
		raw, err := json.Marshal(e.Data)
		if err != nil {
			t.Fatal(err)
		}
		projected, err := manifest.Provides.ProjectActivity(manifest.Name, e.Topic, raw)
		if err != nil {
			t.Fatalf("%s: %v", e.Topic, err)
		}
		if projected == nil {
			continue
		}
		if e.ProjectID != testProject || projected.Metadata.Conversation == nil {
			t.Fatalf("scope: %+v", e)
		}
		snapshot := projected.Metadata.Snapshot
		if snapshot == nil || snapshot.Title != "Conversations" || len(snapshot.Items) != 1 || snapshot.Revision <= 0 {
			t.Fatalf("unsafe or missing snapshot: %+v", snapshot)
		}
		b, _ := json.Marshal(projected.Metadata)
		for _, private := range []string{"PRIVATE", "preview", "recipient_user_ids", "conversation_title", "external_sender"} {
			if strings.Contains(string(b), private) || (e.Topic != "conversation.message.created" && strings.Contains(string(raw), private)) {
				t.Fatalf("private field %s in %s", private, e.Topic)
			}
		}
		events = append(events, projected)
	}
	return events
}

func TestProjectActivityChatRoundTrip(t *testing.T) {
	a, ctx, p := newTestEnv(t)
	enableTelegramForTest(t, a, p)
	c := mkConversation(t, a, 41)
	if _, err := a.store.UpdateConversationTitle(c.ID, "PRIVATE title"); err != nil {
		t.Fatal(err)
	}
	bindTelegramForTest(t, a, c, "12345", []int64{12345})
	postUserMessage(t, a, c, "PRIVATE request")
	thread := conversationThreadID(c.ID)
	for n, phase := range []string{"acknowledgement", "progress", "final", "final"} {
		call := sdk.WithActivityTrace(callerCtx(41, thread), fmt.Sprintf("invoke-%d", n))
		if _, err := a.toolSend(call, ctx, map[string]any{
			"conversation_id": c.ID, "phase": phase, "text": "PRIVATE " + phase, "idempotency_key": "turn-" + phase,
		}); err != nil {
			t.Fatal(err)
		}
	}
	got := projectedConversations(t, a, p)
	if len(got) != 2 || got[0].Type != "conversation.routed" || got[1].Type != "conversation.outbound" {
		t.Fatalf("expected exactly one route and one reply: %+v", got)
	}
	if got[0].Metadata.TraceID != "" || got[1].Metadata.TraceID != "invoke-2" {
		t.Fatal("reply must retain the first committed send trace, never a retry", got[0].Metadata.TraceID, got[1].Metadata.TraceID)
	}
	for i, e := range got {
		if e.AgentID != 41 || e.Metadata.Conversation.ConversationID != c.ID ||
			e.Metadata.Snapshot.Revision != int64(i+1) || e.Metadata.Snapshot.Items[0] != []string{"Message routed", "Agent replied"}[i] {
			t.Fatalf("event %d: %+v", i, e)
		}
	}
	var copies int
	if err := a.store.db.QueryRow(`SELECT count(*) FROM deliveries d JOIN messages m ON m.id=d.message_id
		WHERE m.content='PRIVATE final' AND d.status='delivered'`).Scan(&copies); err != nil || copies < 3 {
		t.Fatalf("expected dashboard, owner and Telegram copies: %d %v", copies, err)
	}
}

func TestProjectActivityRequiresReceiptAndCurrentClaim(t *testing.T) {
	a, ctx, p := newTestEnv(t)
	c := mkConversation(t, a, 41)
	p.omitEnsureReceipt = true
	m := decodeMessage(t, postQueueMessage(t, a, c, `{"content":"PRIVATE request"}`))
	if got := projectedConversations(t, a, p); len(got) != 0 {
		t.Fatal("unconfirmed delivery projected")
	}
	p.omitEnsureReceipt = false
	p.duplicateEnsureReceipt = true
	if _, err := a.store.db.Exec(`UPDATE deliveries SET next_attempt_at=CURRENT_TIMESTAMP WHERE message_id=?`, m.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := a.redeliverPending(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := projectedConversations(t, a, p); len(got) != 1 || got[0].Type != "conversation.routed" {
		t.Fatalf("recovered events: %+v", got)
	}

	// The platform may accept just as an operator removes this participant.
	if err := a.store.AddAgentParticipant(c.ID, 43); err != nil {
		t.Fatal(err)
	}
	p.ensureHook = func(r sdk.ThreadEnsureRequest) {
		if r.AgentID == 43 {
			if err := a.store.RemoveAgentParticipant(c.ID, 43); err != nil {
				t.Fatal(err)
			}
		}
	}
	decodeMessage(t, postQueueMessage(t, a, c, `{"content":"PRIVATE cancelled","target_agent_ids":[43]}`))
	if got := projectedConversations(t, a, p); len(got) != 1 {
		t.Fatal("cancelled claim projected")
	}
}

func TestProjectActivityTransferAndArchive(t *testing.T) {
	a, _, p := newTestEnv(t)
	c := mkConversation(t, a, 41)
	patch := func(body string, code int) {
		t.Helper()
		rec := doChats(t, a, "PATCH", "/chats?id="+c.ID, body)
		if rec.Code != code {
			t.Fatalf("%s got %d: %s", body, rec.Code, rec.Body.String())
		}
	}
	patch(`{"lead_agent_id":43}`, 409)
	if err := a.store.AddAgentParticipant(c.ID, 43); err != nil {
		t.Fatal(err)
	}
	patch(`{"lead_agent_id":43}`, 200)
	patch(`{"lead_agent_id":43}`, 200)
	postUserMessage(t, a, c, "PRIVATE after transfer")
	if len(p.ensures) != 1 || p.ensures[0].AgentID != 43 {
		t.Fatalf("new lead did not receive message: %+v", p.ensures)
	}
	patch(`{"archived":true}`, 200)
	patch(`{"archived":true}`, 200)
	patch(`{"lead_agent_id":41}`, 409)
	patch(`{"archived":false}`, 200)
	patch(`{"archived":true}`, 200)
	got := projectedConversations(t, a, p)
	if len(got) != 4 || got[0].PeerID != 41 {
		t.Fatalf("transitions: %+v", got)
	}
	for i, want := range []string{"escalated", "routed", "closed", "closed"} {
		if got[i].Type != "conversation."+want || got[i].AgentID != 43 || got[i].Metadata.Snapshot.Revision != int64(i+1) {
			t.Fatalf("transition %d: %+v", i, got[i])
		}
	}
}

func TestProjectActivityExcludesInternalAndVisitorMessages(t *testing.T) {
	a, ctx, p := newTestEnv(t)
	c := mkConversation(t, a, 41)
	for i, m := range []*Message{
		{Role: "agent", AgentID: 41, Status: "streaming"},
		{Role: "agent", AgentID: 41, Metadata: map[string]any{"note": map[string]any{"from_agent_name": "PRIVATE"}, "agent_hop": 1, "target_agent_ids": []int64{41}}},
		{Role: "user", UserID: 1, Metadata: map[string]any{"intent": messageIntentSoftBreak}},
		{Role: "agent", AgentID: 41, ComponentKind: kindStatus},
		{Role: "agent", AgentID: 41, InboxOnly: true},
	} {
		m.ConversationID = c.ID
		m.Content = fmt.Sprintf("PRIVATE %d", i)
		if _, _, err := a.appendAndDeliver(ctx, c, m); err != nil {
			t.Fatal(err)
		}
	}
	visitor, err := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, Audience: "public", OwnerUserID: -99})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []*Message{{Role: "user", UserID: -99}, {Role: "agent", AgentID: 41}} {
		m.ConversationID = visitor.ID
		m.Content = "PRIVATE visitor"
		if _, _, err := a.appendAndDeliver(ctx, visitor, m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.store.SetConversationArchived(visitor.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := projectedConversations(t, a, p); len(got) != 0 {
		t.Fatalf("unexpected activity: %+v", got)
	}
}
