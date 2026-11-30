//go:build scenario

package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestScenario_NewChatGetsNamed: a chat the operator starts without a title
// is called "Chat" until its agent names it after its topic, like a Claude
// Code or Codex session. Both threads that answer chats name them: main for
// the agent's first chat (main routing) and a chat thread for the next one.
// A name the person chose is never changed, even when the topic moves on.
func TestScenario_NewChatGetsNamed(t *testing.T) {
	c := newScenarioClient(t)
	agentID, cleanupAgent := c.ensureAgent()
	defer cleanupAgent()

	type chat struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		TitleSource string `json:"title_source"`
	}
	get := func(id string) chat {
		t.Helper()
		var out chat
		if status := c.do("GET", "/api/apps/conversations/chats?id="+id, nil, &out); status != http.StatusOK {
			t.Fatalf("get chat %s: status=%d", id, status)
		}
		return out
	}
	start := func() string {
		t.Helper()
		var conv chat
		if status := c.do("POST", "/api/apps/conversations/chats", map[string]any{"agent_id": agentID}, &conv); status != http.StatusOK || conv.ID == "" {
			t.Fatalf("start chat: status=%d", status)
		}
		if got := get(conv.ID); got.Title != "Chat" || got.TitleSource != "default" {
			t.Fatalf("a new chat is %q (%s), want Chat (default)", got.Title, got.TitleSource)
		}
		return conv.ID
	}
	ask := func(chatID string, n int, content string, within time.Duration) Message {
		t.Helper()
		if status := c.do("POST", "/api/apps/conversations/messages?chat_id="+chatID, map[string]any{
			"content": content, "client_message_id": fmt.Sprintf("named-%d", n),
		}, nil); status != http.StatusOK {
			t.Fatalf("post message %d: status=%d", n, status)
		}
		var userID int64
		transcript := func() []Message {
			var out []Message
			c.do("GET", "/api/apps/conversations/messages?chat_id="+chatID, nil, &out)
			return out
		}
		for _, m := range transcript() {
			if m.Role == "user" && m.Content == content {
				userID = m.ID
			}
		}
		for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
			for _, m := range transcript() {
				if m.ID > userID && m.Role == "agent" && m.Phase == "final" && m.ComponentKind == "" {
					return m
				}
			}
		}
		t.Fatalf("no final reply within %s to %q", within, content)
		return Message{}
	}
	// The name comes in the same response as the reply; allow for the call
	// landing a moment after the message.
	named := func(chatID string, topicWords ...string) chat {
		t.Helper()
		var got chat
		for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
			if got = get(chatID); got.Title != "Chat" {
				break
			}
		}
		if got.Title == "Chat" {
			t.Fatalf("chat %s still called Chat a minute after the reply", chatID)
		}
		if got.TitleSource != "agent" {
			t.Errorf("chat %s renamed by %q, want agent", chatID, got.TitleSource)
		}
		words := len(strings.Fields(got.Title))
		if words < 1 || words > 8 || len([]rune(got.Title)) > 60 {
			t.Errorf("name %q is not 2-6 words", got.Title)
		}
		lower := strings.ToLower(got.Title)
		fits := false
		for _, w := range topicWords {
			fits = fits || strings.Contains(lower, w)
		}
		if !fits {
			t.Errorf("name %q does not name the topic (%v)", got.Title, topicWords)
		}
		return got
	}

	// The agent's first chat is answered by main.
	first := start()
	defer c.deleteConversation(first)
	reply := ask(first, 1, "I'm planning a long weekend in Lisbon in March. Give me three things to see, briefly.", 180*time.Second)
	if reply.ThreadID != mainThreadID {
		t.Fatalf("the first chat was answered from %q, want main", reply.ThreadID)
	}
	t.Logf("main named its chat %q", named(first, "lisbon").Title)

	// The next chat gets a chat thread of its own.
	second := start()
	defer c.deleteConversation(second)
	reply = ask(second, 2, "I'm renovating my kitchen. Give me three tips for choosing wall tiles, briefly.", 180*time.Second)
	if reply.ThreadID == mainThreadID {
		t.Fatal("the second chat was answered from main, want its own chat thread")
	}
	t.Logf("the chat thread named its chat %q", named(second, "kitchen", "tile").Title)

	// Once the person names it, the agent leaves the name alone, even when
	// the topic changes.
	if status := c.do("PATCH", "/api/apps/conversations/chats?id="+second, map[string]any{"title": "My kitchen"}, nil); status != http.StatusOK {
		t.Fatalf("rename chat: status=%d", status)
	}
	ask(second, 3, "Different question: which houseplant does well in a dark room? One line.", 180*time.Second)
	time.Sleep(15 * time.Second)
	if got := get(second); got.Title != "My kitchen" || got.TitleSource != "operator" {
		t.Fatalf("the person's name became %q (%s)", got.Title, got.TitleSource)
	}
}
