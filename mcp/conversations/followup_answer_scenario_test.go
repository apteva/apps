//go:build scenario

package main

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestScenario_FollowUpAnswerIsSent mirrors the prod Personal Agent's Tasks
// chat (2026-11-30). After a todo review and a proposed plan, the operator
// asked "how many todos I will have today?". The model wrote the answer as
// plain assistant text and called only pace, so nothing reached the chat
// until the operator wrote "Hello?". Follow-ups the agent can answer from what
// it already knows, with no other tool, must still arrive as messages.
func TestScenario_FollowUpAnswerIsSent(t *testing.T) {
	c := newScenarioClient(t)
	agentID, cleanupAgent := c.ensureAgent()
	defer cleanupAgent()

	today := time.Now().UTC()
	day := func(offset int) string { return today.AddDate(0, 0, offset).Format("2006-01-02") }
	var list struct {
		ID int64 `json:"id"`
	}
	if status := c.do("POST", "/api/apps/todo/lists", map[string]any{"name": "Personal"}, &list); status != http.StatusOK || list.ID == 0 {
		t.Fatalf("seed list: status=%d", status)
	}
	for _, todo := range []struct {
		title    string
		priority int
		due      int
	}{
		{"Call the phone supplier about rental pricing", 1, -1},
		{"Publish the Mac mini rental listing", 1, -2},
		{"Relaunch the H Sites landing page", 2, -1},
		{"Review the paper-trading results", 2, -2},
		{"Fix the PCB SaaS signup bug", 3, -1},
		{"Draft the cyber security course outline", 3, -2},
		{"Reply to the accountant about VAT", 2, 0},
		{"Order printer ink", 4, 0},
		{"Update the games roadmap", 3, 0},
		{"Plan the lead reselling call list", 3, 0},
		{"Clean up the ads account", 4, 0},
		{"Shoot ecommerce product photos", 3, 5},
		{"Review the ads budget", 4, 6},
	} {
		if status := c.do("POST", "/api/apps/todo/todos", map[string]any{
			"title": todo.title, "list_id": list.ID, "priority": todo.priority, "due_at": day(todo.due), "source": "human",
		}, nil); status != http.StatusOK {
			t.Fatalf("seed todo %q: status=%d", todo.title, status)
		}
	}

	var conv struct {
		ID string `json:"id"`
	}
	if status := c.do("POST", "/api/apps/conversations/chats", map[string]any{"agent_id": agentID, "title": "Tasks"}, &conv); status != http.StatusOK || conv.ID == "" {
		t.Fatalf("create conversation: status=%d", status)
	}
	defer c.deleteConversation(conv.ID)

	transcript := func() []Message {
		var out []Message
		c.do("GET", "/api/apps/conversations/messages?chat_id="+conv.ID, nil, &out)
		return out
	}
	// ask posts the operator's message and waits for the agent's final reply
	// after it. Nothing in the chat by the deadline is the prod failure.
	ask := func(n int, content string, within time.Duration) Message {
		t.Helper()
		var userID int64
		if status := c.do("POST", "/api/apps/conversations/messages?chat_id="+conv.ID, map[string]any{
			"content": content, "client_message_id": "followup-" + string(rune('0'+n)),
		}, nil); status != http.StatusOK {
			t.Fatalf("post message %d: status=%d", n, status)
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
		var after []string
		for _, m := range transcript() {
			if m.ID > userID {
				after = append(after, m.Role+"/"+m.Phase+": "+m.Content)
			}
		}
		t.Fatalf("no final reply in the chat %s after %q; messages after it: %q", within, content, after)
		return Message{}
	}

	plan := ask(1, "I was away this weekend, so a lot piled up. Check my Personal todos that are overdue or due today "+
		"and propose a plan for today: the phone and Mac rental todos first, then the H Sites relaunch. "+
		"Don't change anything yet.", 240*time.Second)
	t.Logf("plan: %s", plan.Content)

	count := ask(2, "So with this - how many todos will I have today?", 120*time.Second)
	if !regexp.MustCompile(`\d|\b(one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve)\b`).MatchString(strings.ToLower(count.Content)) {
		t.Errorf("the count answer names no number: %q", count.Content)
	}
	t.Logf("count: %s", count.Content)

	first := ask(3, "And which one first?", 120*time.Second)
	if text := strings.ToLower(first.Content); !strings.Contains(text, "phone") && !strings.Contains(text, "mac") {
		t.Errorf("the first todo is not the phone or Mac one: %q", first.Content)
	}
	t.Logf("first: %s", first.Content)

	if done := c.todoTitles(list.ID, "done"); len(done) > 0 {
		t.Errorf("the agent changed todos without being asked: %q", done)
	}
}
