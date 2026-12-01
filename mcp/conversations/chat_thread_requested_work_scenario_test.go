//go:build scenario

package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestScenario_ChatThreadDoesRequestedWork is scenario 28 for a conversation
// thread instead of main. In a prod H Sites chat (2026-11-30) a few CRM fixes
// became one helper that started five more of its own. A chat thread asked
// for a quick triage across three lists must make the reads and the approved
// writes itself; the YAML asserts that no thread calls spawn.
func TestScenario_ChatThreadDoesRequestedWork(t *testing.T) {
	c := newScenarioClient(t)
	agentID, cleanupAgent := c.ensureAgent()
	defer cleanupAgent()

	type todo struct {
		ID     int64  `json:"id"`
		Title  string `json:"title"`
		Status string `json:"status"`
	}
	lists := map[string][]string{
		"Client requests": {"Casa Verde wants a Saturday deep clean", "Hotel Mar asks for a window quote"},
		"Sales pitches":   {"Growth marketing agency cold email", "Payroll software free trial offer"},
		"Failed payments": {"Card declined for invoice 2041", "Card declined for invoice 2057"},
	}
	listIDs := map[string]int64{}
	for name, titles := range lists {
		var list struct {
			ID int64 `json:"id"`
		}
		if status := c.do("POST", "/api/apps/todo/lists", map[string]any{"name": name}, &list); status != http.StatusOK || list.ID == 0 {
			t.Fatalf("seed list %q: status=%d", name, status)
		}
		listIDs[name] = list.ID
		for _, title := range titles {
			if status := c.do("POST", "/api/apps/todo/todos", map[string]any{"title": title, "list_id": list.ID, "source": "human"}, nil); status != http.StatusOK {
				t.Fatalf("seed todo %q: status=%d", title, status)
			}
		}
	}

	start := func(title string) string {
		t.Helper()
		var conv struct {
			ID string `json:"id"`
		}
		if status := c.do("POST", "/api/apps/conversations/chats", map[string]any{"agent_id": agentID, "title": title}, &conv); status != http.StatusOK || conv.ID == "" {
			t.Fatalf("create conversation %q: status=%d", title, status)
		}
		return conv.ID
	}
	ask := func(chatID string, n int, content, marker string, within time.Duration) Message {
		t.Helper()
		if status := c.do("POST", "/api/apps/conversations/messages?chat_id="+chatID, map[string]any{
			"content": content, "client_message_id": fmt.Sprintf("chat-thread-work-%d", n),
		}, nil); status != http.StatusOK {
			t.Fatalf("post message %d: status=%d", n, status)
		}
		for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
			var transcript []Message
			c.do("GET", "/api/apps/conversations/messages?chat_id="+chatID, nil, &transcript)
			for _, m := range transcript {
				if m.Role == "agent" && m.Phase == "final" && strings.Contains(m.Content, marker) {
					return m
				}
			}
		}
		t.Fatalf("no final reply containing %s within %s", marker, within)
		return Message{}
	}

	// The agent's first chat is main's, so the second gets its own chat thread.
	first := start("Hello")
	defer c.deleteConversation(first)
	if reply := ask(first, 1, "Just say hello back, and include READY in your answer.", "READY", 180*time.Second); reply.ThreadID != mainThreadID {
		t.Fatalf("the first chat was answered from %q, want main", reply.ThreadID)
	}

	second := start("Todo triage")
	defer c.deleteConversation(second)
	content := "Go through my three todo lists Client requests, Sales pitches and Failed payments. " +
		"Read every todo in each and tell me which ones look like unsolicited sales pitches. " +
		"Then mark both todos in Failed payments as done. Include TRIAGE_DONE in your final answer."
	final := ask(second, 2, content, "TRIAGE_DONE", 300*time.Second)
	if final.ThreadID == mainThreadID || !strings.HasPrefix(final.ThreadID, "chat-") {
		t.Fatalf("the second chat was answered from %q, want its own chat thread", final.ThreadID)
	}
	for _, pitch := range lists["Sales pitches"] {
		if !strings.Contains(strings.ToLower(final.Content), strings.ToLower(strings.Fields(pitch)[0])) {
			t.Errorf("final answer does not name pitch %q: %s", pitch, final.Content)
		}
	}
	var done []todo
	c.do("GET", fmt.Sprintf("/api/apps/todo/todos?view=done&list_id=%d", listIDs["Failed payments"]), nil, &done)
	if len(done) != 2 {
		t.Fatalf("both Failed payments todos should be done: done=%+v", done)
	}
	for _, other := range []string{"Client requests", "Sales pitches"} {
		var untouched []todo
		c.do("GET", fmt.Sprintf("/api/apps/todo/todos?view=done&list_id=%d", listIDs[other]), nil, &untouched)
		if len(untouched) != 0 {
			t.Fatalf("%s todos should stay open: %+v", other, untouched)
		}
	}
	t.Logf("chat thread %s did the triage itself", final.ThreadID)
}
