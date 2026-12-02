package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

)

func mkOwnedConversation(t *testing.T, app *App, agentID, owner int64, title, audience string) *Conversation {
	t.Helper()
	conv, err := app.store.CreateConversation(CreateConversationInput{
		ProjectID: testProject, LeadAgentID: agentID, Title: title, OwnerUserID: owner, Audience: audience,
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	return conv
}

func deliveryTargetsFor(t *testing.T, app *App, messageID int64) []string {
	t.Helper()
	rows, err := app.store.db.Query(`SELECT target FROM deliveries WHERE message_id=? ORDER BY target`, messageID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var target string
		if err := rows.Scan(&target); err != nil {
			t.Fatal(err)
		}
		out = append(out, target)
	}
	return out
}

func appendUserMessage(t *testing.T, app *App, conv *Conversation, text string) {
	t.Helper()
	if _, _, err := app.store.AppendMessageWithDeliveries(&Message{ConversationID: conv.ID, Role: "user", UserID: 1, Content: text, Phase: "final"}, nil); err != nil {
		t.Fatal(err)
	}
}

// A conversation thread reads what everyone in its own conversation can open
// in the app, never a visitor conversation or another person's private chat.
func TestCrossChatReadFollowsWhatPeopleCanOpen(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	mine := mkOwnedConversation(t, app, 41, 1, "Launch plan", "")
	sameOwner := mkOwnedConversation(t, app, 43, 1, "Falcon budget", "")
	otherPerson := mkOwnedConversation(t, app, 43, 2, "Private to person 2", "")
	shared := mkOwnedConversation(t, app, 43, 0, "Backup recovery", "")
	visitor := mkOwnedConversation(t, app, 43, 0, "Site visitor", "public")
	ownOtherPerson := mkOwnedConversation(t, app, 41, 2, "Research for person 2", "")
	added := mkOwnedConversation(t, app, 43, 2, "Person 2 added person 1", "")
	if _, err := app.store.db.Exec(`INSERT INTO participants(conversation_id,user_id) VALUES(?,1)`, added.ID); err != nil {
		t.Fatal(err)
	}
	appendUserMessage(t, app, sameOwner, "Budget is 4,200 EUR.")
	from := boundConversationCaller(t, app, mine, 41)

	for _, readable := range []*Conversation{mine, sameOwner, shared, added} {
		if _, err := app.toolHistory(from, ctx, map[string]any{"conversation_id": readable.ID}); err != nil {
			t.Fatalf("history %q: %v", readable.Title, err)
		}
	}
	for _, hidden := range []*Conversation{otherPerson, visitor, ownOtherPerson} {
		if _, err := app.toolHistory(from, ctx, map[string]any{"conversation_id": hidden.ID}); err == nil {
			t.Fatalf("history %q: want refusal", hidden.Title)
		}
	}
	out, err := app.toolHistory(from, ctx, map[string]any{"conversation_id": sameOwner.ID})
	if err != nil {
		t.Fatal(err)
	}
	read := out.(map[string]any)
	if read["title"] != "Falcon budget" || len(read["messages"].([]Message)) != 1 || read["earlier_messages"] != false {
		t.Fatalf("cross read = %+v", read)
	}

	listed, err := app.toolList(from, ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var own, others []string
	for _, c := range listed.(map[string]any)["conversations"].([]Conversation) {
		own = append(own, c.Title)
	}
	for _, c := range listed.(map[string]any)["other_agent_conversations"].([]otherConversation) {
		others = append(others, c.Title)
		if c.LeadAgentName != "Comms" {
			t.Fatalf("other conversation %q lead name=%q", c.Title, c.LeadAgentName)
		}
	}
	slices.Sort(own)
	slices.Sort(others)
	if strings.Join(own, "|") != "Launch plan" {
		t.Fatalf("own list=%v", own)
	}
	if strings.Join(others, "|") != "Backup recovery|Falcon budget|Person 2 added person 1" {
		t.Fatalf("other list=%v", others)
	}

	// Reading grants no writes.
	if _, err := app.toolSend(from, ctx, map[string]any{"conversation_id": sameOwner.ID, "text": "hi"}); err == nil {
		t.Fatal("a plain message into another conversation must stay refused")
	}
}

// Main writes cards to project-wide topics, so other agents' conversations are
// readable only when everyone can open them. Workers get no cross reads.
func TestCrossChatReadFromMainAndWorkers(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	private := mkOwnedConversation(t, app, 43, 1, "Falcon budget", "")
	shared := mkOwnedConversation(t, app, 43, 0, "Backup recovery", "")
	ownPrivate := mkOwnedConversation(t, app, 41, 2, "Own private", "")
	secondPerson := mkOwnedConversation(t, app, 43, 2, "Second person's chat", "")
	main := callerCtx(41, mainThreadID)
	// Without a conversation to answer, main reads only what the whole project can open.
	if _, err := app.toolHistory(main, ctx, map[string]any{"conversation_id": shared.ID}); err != nil {
		t.Fatalf("main reads a shared conversation: %v", err)
	}
	if _, err := app.toolHistory(main, ctx, map[string]any{"conversation_id": private.ID}); err == nil {
		t.Fatal("main without a conversation must not read another agent's private conversation")
	}
	if _, err := app.toolHistory(main, ctx, map[string]any{"conversation_id": ownPrivate.ID}); err != nil {
		t.Fatalf("main keeps reading its own agent's conversations: %v", err)
	}
	// Main answering person 1's chat reads what a thread of that chat would.
	mainChat := mkOwnedConversation(t, app, 41, 1, "Everyday", "")
	// newTestEnv parks each agent's main binding in another project; move it here.
	if _, err := app.store.db.Exec(`UPDATE conversation_agent_threads SET conversation_id=? WHERE agent_id=41 AND thread_id=?`, mainChat.ID, mainThreadID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolHistory(main, ctx, map[string]any{"conversation_id": private.ID}); err != nil {
		t.Fatalf("main answering person 1 reads person 1's chat with another agent: %v", err)
	}
	if _, err := app.toolHistory(main, ctx, map[string]any{"conversation_id": secondPerson.ID}); err == nil {
		t.Fatal("main answering person 1 must not read person 2's private chat")
	}
	listed, err := app.toolList(main, ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var others []string
	for _, c := range listed.(map[string]any)["other_agent_conversations"].([]otherConversation) {
		others = append(others, c.ID)
	}
	if !slices.Contains(others, private.ID) || !slices.Contains(others, shared.ID) || slices.Contains(others, secondPerson.ID) {
		t.Fatalf("main lists %v, want person 1's and shared chats only", others)
	}
	out, err := app.toolSend(main, ctx, map[string]any{"kind": "note", "conversation_id": private.ID, "text": "Budget is now 5,000 EUR."})
	if err != nil {
		t.Fatalf("main leaves a note in person 1's chat: %v", err)
	}
	if note, _ := app.store.GetMessage(out.(map[string]any)["message_id"].(int64)); noteMetadata(note)["from_conversation_id"] != mainChat.ID {
		t.Fatalf("main's note must name the chat it answers: %+v", note)
	}
	if _, err := app.toolSend(main, ctx, map[string]any{"kind": "note", "conversation_id": secondPerson.ID, "text": "hi"}); err == nil {
		t.Fatal("main answering person 1 must not leave notes in person 2's private chat")
	}
	worker := callerCtx(41, "worker-1")
	if _, err := app.toolHistory(worker, ctx, map[string]any{"conversation_id": shared.ID}); err == nil {
		t.Fatal("a generic worker must not read other agents' conversations")
	}
	listed, err = app.toolList(worker, ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := listed.(map[string]any)["other_agent_conversations"]; ok {
		t.Fatal("workers do not list other agents' conversations")
	}
}

func TestVisitorThreadReadsNothingElse(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	visitor := mkOwnedConversation(t, app, 41, 0, "Site visitor", "public")
	shared := mkOwnedConversation(t, app, 43, 0, "Backup recovery", "")
	from := boundConversationCaller(t, app, visitor, 41)
	if _, err := app.toolList(from, ctx, nil); err == nil {
		t.Fatal("a visitor conversation's thread must not list conversations")
	}
	if _, err := app.toolHistory(from, ctx, map[string]any{"conversation_id": shared.ID}); err == nil {
		t.Fatal("a visitor conversation's thread must not read other conversations")
	}
	if _, err := app.toolSend(from, ctx, map[string]any{"kind": "note", "conversation_id": shared.ID, "text": "hi"}); err == nil {
		t.Fatal("a visitor conversation's thread must not leave notes")
	}
	if !strings.Contains(conversationThreadDirective(visitor), "never read another conversation id") {
		t.Fatal("visitor directive must keep the thread inside its conversation")
	}
	if !strings.Contains(conversationThreadDirective(shared), "ask the person first") {
		t.Fatal("operator directive must teach when to leave a note")
	}
}

func TestCrossReadReturnsLatestPage(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	mine := mkOwnedConversation(t, app, 41, 1, "Mine", "")
	other := mkOwnedConversation(t, app, 43, 1, "Long chat", "")
	for i := 1; i <= 40; i++ {
		appendUserMessage(t, app, other, fmt.Sprintf("message %d", i))
	}
	from := boundConversationCaller(t, app, mine, 41)
	out, err := app.toolHistory(from, ctx, map[string]any{"conversation_id": other.ID})
	if err != nil {
		t.Fatal(err)
	}
	read := out.(map[string]any)
	messages := read["messages"].([]Message)
	if len(messages) != crossReadLimit || messages[0].Content != "message 11" || messages[len(messages)-1].Content != "message 40" || read["earlier_messages"] != true {
		t.Fatalf("latest page: n=%d first=%q last=%q more=%v", len(messages), messages[0].Content, messages[len(messages)-1].Content, read["earlier_messages"])
	}
}

// A note is visible in the other conversation and wakes its lead agent.
func TestNoteWakesTheOtherConversationsAgent(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	mine := mkOwnedConversation(t, app, 41, 1, "Launch plan", "")
	other := mkOwnedConversation(t, app, 43, 1, "Falcon budget", "")
	private := mkOwnedConversation(t, app, 43, 2, "Private", "")
	visitor := mkOwnedConversation(t, app, 43, 0, "Visitor", "public")
	from := boundConversationCaller(t, app, mine, 41)

	out, err := app.toolSend(from, ctx, map[string]any{"kind": "note", "conversation_id": other.ID, "text": "The launch moved to May 4."})
	if err != nil {
		t.Fatalf("note: %v", err)
	}
	receipt := out.(map[string]any)
	if receipt["delivered_to_agent_id"] != int64(43) || receipt["agent_hop"] != 1 {
		t.Fatalf("receipt=%+v", receipt)
	}
	msg, err := app.store.GetMessage(receipt["message_id"].(int64))
	if err != nil {
		t.Fatal(err)
	}
	if msg.ConversationID != other.ID || msg.AgentID != 41 || noteMetadata(msg)["from_conversation_id"] != mine.ID {
		t.Fatalf("note row=%+v", msg)
	}
	if targets := deliveryTargetsFor(t, app, msg.ID); !slices.Contains(targets, "agent-inbound:43") {
		t.Fatalf("note deliveries=%v, want agent-inbound:43", targets)
	}
	event := app.agentEventPayload(other, msg, 43, []int64{43}).(string)
	for _, want := range []string{`[chat] Note from Research (agent 41), sent from conversation "Launch plan" (` + mine.ID + `): The launch moved to May 4.`,
		"[Agent note, hop 1 of 3]", "no person wrote it", "do not repeat it", "otherwise end your turn with pace", "conversation_id=" + mine.ID} {
		if !strings.Contains(event, want) {
			t.Fatalf("note event missing %q:\n%s", want, event)
		}
	}
	if !strings.HasPrefix(event, inboundEventText(msg)) {
		t.Fatal("the acknowledgement preview must match the event's first bytes")
	}
	if _, err := app.toolHistory(from, ctx, map[string]any{"conversation_id": mine.ID}); err != nil {
		t.Fatal(err)
	}
	if mineMessages, _ := app.store.Transcript(mine.ID, 0, 10); len(mineMessages) != 0 {
		t.Fatalf("a note must not post in the sender's conversation: %+v", mineMessages)
	}

	for name, target := range map[string]*Conversation{"own": mine, "private": private, "visitor": visitor} {
		if _, err := app.toolSend(from, ctx, map[string]any{"kind": "note", "conversation_id": target.ID, "text": "x"}); err == nil {
			t.Fatalf("note to %s conversation: want refusal", name)
		}
	}
	if _, err := app.toolSend(from, ctx, map[string]any{"kind": "note", "text": "x"}); err == nil || !strings.Contains(err.Error(), "conversation_id") {
		t.Fatalf("note without a destination: err=%v", err)
	}
}

// Agent-to-agent deliveries stop after maxAgentHops until a person writes.
func TestAgentHopCapResetsWhenAPersonWrites(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	mine := mkOwnedConversation(t, app, 41, 1, "Launch plan", "")
	other := mkOwnedConversation(t, app, 43, 1, "Falcon budget", "")
	appendUserMessage(t, app, mine, "Please coordinate with the budget chat.")
	if _, _, err := app.store.AppendMessageWithDeliveries(&Message{ConversationID: mine.ID, Role: "agent", AgentID: 43, Content: "reply", Phase: "final",
		Metadata: map[string]any{"agent_hop": maxAgentHops, "note": map[string]any{"from_agent_id": 43}}}, nil); err != nil {
		t.Fatal(err)
	}
	from := boundConversationCaller(t, app, mine, 41)
	if _, err := app.toolSend(from, ctx, map[string]any{"kind": "note", "conversation_id": other.ID, "text": "again"}); err == nil || !strings.Contains(err.Error(), "hop 4 of 3") {
		t.Fatalf("over the cap: err=%v", err)
	}
	appendUserMessage(t, app, mine, "Yes, tell them.")
	out, err := app.toolSend(from, ctx, map[string]any{"kind": "note", "conversation_id": other.ID, "text": "again"})
	if err != nil || out.(map[string]any)["agent_hop"] != 1 {
		t.Fatalf("after a person writes: out=%+v err=%v", out, err)
	}
}

func TestRoomAgentMentionsReachOnlyNamedParticipants(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	created := mkOwnedConversation(t, app, 41, 1, "Picnic room", "")
	if err := app.store.AddAgentParticipant(created.ID, 43); err != nil {
		t.Fatal(err)
	}
	room, err := app.store.GetConversation(created.ID)
	if err != nil || room.Kind != "room" {
		t.Fatalf("room=%+v err=%v", room, err)
	}
	appendUserMessage(t, app, room, "Plan a picnic.")
	from := boundConversationCaller(t, app, room, 41)
	send := func(text string) (map[string]any, []string) {
		t.Helper()
		out, err := app.toolSend(from, ctx, map[string]any{"text": text, "idempotency_key": text})
		if err != nil {
			t.Fatalf("send %q: %v", text, err)
		}
		receipt := out.(map[string]any)
		var inbound []string
		for _, target := range deliveryTargetsFor(t, app, receipt["message_id"].(int64)) {
			if strings.HasPrefix(target, "agent-inbound:") {
				inbound = append(inbound, target)
			}
		}
		return receipt, inbound
	}
	if _, inbound := send("I'll handle it myself; Comms can relax."); len(inbound) != 0 {
		t.Fatalf("no mention, deliveries=%v", inbound)
	}
	if _, inbound := send("Note to self, @Research."); len(inbound) != 0 {
		t.Fatalf("self mention, deliveries=%v", inbound)
	}
	receipt, inbound := send("@Comms which drink should we bring?")
	if strings.Join(inbound, ",") != "agent-inbound:43" || fmt.Sprint(receipt["mentioned_agent_ids"]) != "[43]" {
		t.Fatalf("named mention: receipt=%+v deliveries=%v", receipt, inbound)
	}
	msg, _ := app.store.GetMessage(receipt["message_id"].(int64))
	event := app.agentEventPayload(room, msg, 43, []int64{43}).(string)
	for _, want := range []string{"[chat] Research (agent 41) wrote: @Comms which drink", "[Agent message, hop 1 of 3]", "@Research (agent 41)"} {
		if !strings.Contains(event, want) {
			t.Fatalf("mention event missing %q:\n%s", want, event)
		}
	}
	if _, inbound := send("@all hop two"); strings.Join(inbound, ",") != "agent-inbound:43" {
		t.Fatalf("@all from an agent reaches the others only: %v", inbound)
	}
	send("@Comms hop three")
	receipt, inbound = send("@Comms hop four")
	if len(inbound) != 0 || !strings.Contains(fmt.Sprint(receipt["mention_not_delivered"]), "hop 4 of 3") {
		t.Fatalf("over the cap: receipt=%+v deliveries=%v", receipt, inbound)
	}
}

func TestPersonMessagesKeepPlainEventText(t *testing.T) {
	msg := &Message{Role: "user", Content: "hello"}
	if got := inboundEventText(msg); got != "[chat] hello" {
		t.Fatalf("user event text=%q", got)
	}
	if agentMessageGuidance(msg) != "" {
		t.Fatal("a person's message carries no agent guidance")
	}
}
