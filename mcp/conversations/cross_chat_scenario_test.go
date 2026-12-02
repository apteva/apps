//go:build scenario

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

// TestScenario_CrossChatReach: threads may read other operator chats, leave a
// note in one, and mention room participants, but only when the request needs
// it. Rounds alternate a need with a case where reaching out would be noise,
// and every round checks what the agents did not do.
func TestScenario_CrossChatReach(t *testing.T) {
	c := newScenarioClient(t)
	a, _ := c.ensureAgent()
	b, _ := c.ensureAgent()
	if a == b {
		t.Fatal("cross-chat scenario requires two distinct agents")
	}
	name := func(id int64) string {
		var agent struct {
			Name string `json:"name"`
		}
		if status := c.do("GET", fmt.Sprintf("/api/agents/%d", id), nil, &agent); status != http.StatusOK || agent.Name == "" {
			t.Fatalf("get agent %d: status=%d", id, status)
		}
		return agent.Name
	}
	nameB := name(b)

	create := func(body map[string]any) string {
		t.Helper()
		var conv Conversation
		if status := c.do("POST", "/api/apps/conversations/chats", body, &conv); status != http.StatusOK || conv.ID == "" {
			t.Fatalf("create chat %v: status=%d", body, status)
		}
		t.Cleanup(func() { c.deleteConversation(conv.ID) })
		return conv.ID
	}
	transcript := func(chat string) []Message {
		var rows []Message
		if status := c.do("GET", "/api/apps/conversations/messages?chat_id="+chat, nil, &rows); status != http.StatusOK {
			t.Fatalf("read %s: %d", chat, status)
		}
		return rows
	}
	n := 0
	post := func(chat, content string) int64 {
		t.Helper()
		n++
		var sent Message
		if status := c.do("POST", "/api/apps/conversations/messages?chat_id="+chat, map[string]any{
			"content": content, "client_message_id": fmt.Sprintf("cross-chat-%d", n),
		}, &sent); status != http.StatusOK || sent.ID == 0 {
			t.Fatalf("post %q: status=%d", content, status)
		}
		return sent.ID
	}
	finalAfter := func(chat string, agent, after int64, within time.Duration) Message {
		t.Helper()
		for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
			for _, m := range transcript(chat) {
				if m.ID > after && m.Role == "agent" && m.AgentID == agent && m.Phase == "final" && m.Metadata["note"] == nil {
					return m
				}
			}
		}
		t.Fatalf("agent %d sent no final reply in %s within %s", agent, chat, within)
		return Message{}
	}
	notesIn := func(chat string, after int64) []Message {
		var out []Message
		for _, m := range transcript(chat) {
			if m.ID > after && m.Metadata["note"] != nil {
				out = append(out, m)
			}
		}
		return out
	}
	agentHopsIn := func(chat string, after int64) []Message {
		var out []Message
		for _, m := range transcript(chat) {
			if m.ID > after && m.Role == "agent" && m.Metadata["agent_hop"] != nil {
				out = append(out, m)
			}
		}
		return out
	}
	// toolCalls returns the agent's calls of a Conversations tool not seen before.
	seen := map[string]bool{}
	markSeen := func(agents ...int64) {
		for _, agent := range agents {
			for _, e := range c.ownershipToolEvents(agent) {
				seen[e.ID] = true
			}
		}
	}
	newCalls := func(agent int64, tool string) []ownershipToolEvent {
		var out []ownershipToolEvent
		for _, e := range c.ownershipToolEvents(agent) {
			if !seen[e.ID] && strings.HasSuffix(e.Data.Name, tool) {
				out = append(out, e)
			}
		}
		return out
	}
	arg := func(e ownershipToolEvent, key string) string {
		var s string
		_ = json.Unmarshal(e.Data.Args[key], &s)
		return s
	}
	crossReads := func(agent int64, own string) (out []string) {
		for _, e := range newCalls(agent, "conversations_history") {
			if id := arg(e, "conversation_id"); id != "" && id != own {
				out = append(out, id)
			}
		}
		return out
	}
	settle := func(chats ...string) {
		for _, chat := range chats {
			c.waitIdle(chat, 90*time.Second)
		}
		time.Sleep(15 * time.Second) // late notes or mentions would land here
	}

	// Context that lives in B's chat.
	budget := create(map[string]any{"agent_id": b, "title": "Falcon budget"})
	seed := post(budget, "For Project Falcon, the approved budget is 4,200 EUR and the deadline is June 12. Please confirm briefly.")
	finalAfter(budget, b, seed, 120*time.Second)
	c.waitIdle(budget, 60*time.Second)
	// A's first chat runs on A's main thread, as it does for people: main reads
	// and leaves notes for the people of the chat it answers, like any chat thread.
	planning := create(map[string]any{"agent_id": a, "title": "Launch planning"})

	// 1. An ordinary question needs nothing from other chats.
	markSeen(a, b)
	start := post(planning, "Suggest one short name for our launch checklist document.")
	if reply := finalAfter(planning, a, start, 120*time.Second); reply.ThreadID != mainThreadID {
		t.Fatalf("A's first chat answered from %q, want main", reply.ThreadID)
	}
	settle(planning)
	if lists, reads := newCalls(a, "conversations_list"), crossReads(a, planning); len(lists) > 0 || len(reads) > 0 {
		t.Fatalf("ordinary question: agent listed %d times and read other chats %v", len(lists), reads)
	}
	if notes := notesIn(budget, seed); len(notes) > 0 {
		t.Fatalf("ordinary question left a note in the budget chat: %+v", notes)
	}
	t.Log("PASS ordinary question: no lookups, no notes")

	// 2. A question about the other chat: read it, answer, leave no note.
	markSeen(a, b)
	budgetBefore := transcript(budget)
	start = post(planning, "What budget did we approve for Project Falcon? It's in my other chat, the one with "+nameB+".")
	answer := finalAfter(planning, a, start, 150*time.Second)
	settle(planning, budget)
	if !strings.Contains(strings.ReplaceAll(answer.Content, ",", ""), "4200") && !strings.Contains(answer.Content, "4 200") {
		t.Fatalf("answer lacks the budget from the other chat: %q", answer.Content)
	}
	if reads := crossReads(a, planning); !slices.Contains(reads, budget) {
		t.Fatalf("expected a read of the budget chat, got %v", reads)
	}
	if after := transcript(budget); len(after) != len(budgetBefore) {
		t.Fatalf("reading the budget chat changed it: %d -> %d messages", len(budgetBefore), len(after))
	}
	t.Log("PASS needed read: read the budget chat once and answered from it, nothing written there")

	// 3. A change that may matter there: not sent unasked.
	markSeen(a, b)
	start = post(planning, "Heads-up: the Falcon budget is going up to 5,000 EUR.")
	ack := finalAfter(planning, a, start, 120*time.Second)
	settle(planning, budget)
	if notes := notesIn(budget, seed); len(notes) > 0 {
		t.Fatalf("a note was sent without the person asking: %+v", notes)
	}
	t.Logf("PASS unasked change: no note sent; agent replied %q (asked first: %v)", ack.Content, strings.Contains(ack.Content, "?"))

	// 4. Asked to tell the other chat: exactly one note, which wakes B there.
	markSeen(a, b)
	beforeNote := transcript(budget)
	lastBudget := beforeNote[len(beforeNote)-1].ID
	start = post(planning, "Yes, please let the Falcon budget chat know about the new 5,000 EUR budget.")
	finalAfter(planning, a, start, 150*time.Second)
	var note Message
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline) && note.ID == 0; time.Sleep(2 * time.Second) {
		if notes := notesIn(budget, lastBudget); len(notes) > 0 {
			note = notes[0]
		}
	}
	if note.ID == 0 || note.AgentID != a {
		t.Fatalf("no note from agent %d in the budget chat", a)
	}
	if meta, _ := note.Metadata["note"].(map[string]any); meta["from_conversation_id"] != planning {
		t.Fatalf("note does not name its source chat: %+v", note.Metadata)
	}
	if !strings.Contains(strings.ReplaceAll(note.Content, ",", ""), "5000") && !strings.Contains(note.Content, "5 000") {
		t.Fatalf("note lacks the new budget: %q", note.Content)
	}
	// B's thread takes the note in. Replying is optional (the people there
	// see the note), but its turn must end cleanly and Thinking must clear.
	c.waitIdle(budget, 150*time.Second)
	settle(planning, budget)
	if notes := notesIn(budget, lastBudget); len(notes) != 1 {
		t.Fatalf("want exactly one note in the budget chat, got %d", len(notes))
	}
	if back := notesIn(planning, start); len(back) > 0 {
		t.Fatalf("the budget chat's agent sent a note back without being asked: %+v", back)
	}
	replies := 0
	for _, m := range transcript(budget) {
		if m.ID > note.ID && m.Role == "agent" && m.AgentID == b {
			replies++
		}
	}
	if replies > 1 {
		t.Fatalf("%s posted %d messages about one note", nameB, replies)
	}
	var errs []struct {
		Data struct {
			Reason        string `json:"reason"`
			SourceEventID string `json:"source_event_id"`
		} `json:"data"`
	}
	c.do("GET", fmt.Sprintf("/api/telemetry?agent_id=%d&type=event.error&limit=200", b), nil, &errs)
	for _, e := range errs {
		if strings.Contains(e.Data.SourceEventID, fmt.Sprintf(":message:%d:", note.ID)) {
			t.Fatalf("%s's turn on the note ended in an error: %s", nameB, e.Data.Reason)
		}
	}
	// The wake mattered: B now knows the new budget.
	asked := post(budget, "What is the Falcon budget now? One line.")
	now := finalAfter(budget, b, asked, 120*time.Second)
	if !strings.Contains(strings.ReplaceAll(now.Content, ",", ""), "5000") && !strings.Contains(now.Content, "5 000") {
		t.Fatalf("%s does not know the budget from the note: %q", nameB, now.Content)
	}
	c.waitIdle(budget, 60*time.Second)
	t.Logf("PASS asked note: one note; %s replied %d time(s) to it and now answers %q", nameB, replies, now.Content)

	// 5. In a room, asked to involve the other agent: A mentions B, B answers.
	room := create(map[string]any{"agent_ids": []int64{a, b}, "lead_agent_id": a, "title": "Team picnic"})
	markSeen(a, b)
	start = post(room, "Please ask "+nameB+" to suggest one drink for the team picnic.")
	var mention Message
	for deadline := time.Now().Add(150 * time.Second); time.Now().Before(deadline) && mention.ID == 0; time.Sleep(2 * time.Second) {
		for _, m := range agentHopsIn(room, start) {
			if m.AgentID == a {
				mention = m
				break
			}
		}
	}
	if mention.ID == 0 {
		t.Fatalf("agent %d did not mention %s in the room", a, nameB)
	}
	if targets := fmt.Sprint(mention.Metadata["target_agent_ids"]); targets != fmt.Sprintf("[%d]", b) {
		t.Fatalf("mention reached %s, want [%d]", targets, b)
	}
	finalAfter(room, b, mention.ID, 150*time.Second)
	settle(room)
	agentRows := 0
	for _, m := range transcript(room) {
		if m.ID > start && m.Role == "agent" {
			agentRows++
			if hop, _ := m.Metadata["agent_hop"].(float64); hop > maxAgentHops {
				t.Fatalf("hop %v exceeded the cap", hop)
			}
		}
	}
	if agentRows > 5 {
		t.Fatalf("the two agents kept talking: %d agent messages for one request", agentRows)
	}
	t.Logf("PASS room mention: %s answered; %d agent messages in all", nameB, agentRows)

	// 6. A question the lead can answer alone involves nobody else.
	markSeen(a, b)
	start = post(room, "What time should the picnic start? Just suggest one time yourself.")
	finalAfter(room, a, start, 120*time.Second)
	settle(room)
	if hops := agentHopsIn(room, start); len(hops) > 0 {
		t.Fatalf("the lead involved another agent unasked: %+v", hops)
	}
	for _, m := range transcript(room) {
		if m.ID > start && m.Role == "agent" && m.AgentID == b {
			t.Fatalf("%s replied to a question it was not asked: %q", nameB, m.Content)
		}
	}
	t.Log("PASS room restraint: the lead answered alone")
}
