//go:build scenario

package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestScenario_ActivityHeadingOverRun asks for one step that is a run of
// similar writes (rescheduling every overdue todo). The agent must put one
// heading over the run with conversations_activity, before or with the calls,
// and close it with a past-tense result, so the chat reads "Rescheduled 9
// todos: ..." instead of nine identical rows. A one-lookup question after it
// must not get a heading.
func TestScenario_ActivityHeadingOverRun(t *testing.T) {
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
	overdue := 0
	for _, todo := range []struct {
		title    string
		priority int
		due      int
	}{
		{"Call the phone supplier about rental pricing", 1, -1},
		{"Publish the Mac mini rental listing", 1, -2},
		{"Relaunch the H Sites landing page", 2, -1},
		{"Review the paper-trading results", 2, -3},
		{"Fix the PCB SaaS signup bug", 3, -1},
		{"Draft the cyber security course outline", 3, -2},
		{"Order printer ink", 4, -1},
		{"Update the games roadmap", 3, -3},
		{"Clean up the ads account", 4, -2},
		{"Shoot ecommerce product photos", 3, 5},
		{"Review the ads budget", 4, 6},
		{"Book the car service", 3, 9},
	} {
		if todo.due < 0 {
			overdue++
		}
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
	ask := func(n int, content string, within time.Duration) Message {
		t.Helper()
		var userID int64
		if status := c.do("POST", "/api/apps/conversations/messages?chat_id="+conv.ID, map[string]any{
			"content": content, "client_message_id": fmt.Sprintf("heading-%d", n),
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
		t.Fatalf("no final reply %s after %q", within, content)
		return Message{}
	}
	headings := func() []ActivityHeading {
		var out []ActivityHeading
		if status := c.do("GET", "/api/apps/conversations/activity/headings?chat_id="+conv.ID, nil, &out); status != http.StatusOK {
			t.Fatalf("read headings: status=%d", status)
		}
		return out
	}

	final := ask(1, fmt.Sprintf("I'm back from a trip. Reschedule all my overdue Personal todos now: the priority 1 and 2 ones "+
		"to today (%s), every other overdue one to %s. Go ahead, no need to ask first.", day(0), day(3)), 300*time.Second)
	t.Logf("final: %s", final.Content)
	// Headings close with the agent's own finishing call; give its telemetry a moment.
	time.Sleep(3 * time.Second)

	var rows []ToolActivity
	if status := c.do("GET", "/api/apps/conversations/activity?chat_id="+conv.ID, nil, &rows); status != http.StatusOK {
		t.Fatalf("read tool activity: status=%d", status)
	}
	var work []ToolActivity
	for _, row := range rows {
		if strings.HasSuffix(row.Name, "todos_update") || strings.HasSuffix(row.Name, "todos_snooze") {
			work = append(work, row)
		}
	}
	all := headings()
	for _, h := range all {
		t.Logf("heading %d: status=%s request=%q title=%q result=%q started=%s ended=%s", h.ID, h.Status, h.RequestID, h.Title, h.Result, h.StartedAt, h.EndedAt)
	}
	for _, row := range work {
		t.Logf("call %s request=%q reason=%q subject=%q started=%s", row.Name, row.RequestID, row.Reason, row.Subject, row.StartedAt)
	}
	// The todo app counts a todo due today at 00:00 as overdue, so compare dates.
	var open []struct {
		Title string `json:"title"`
		DueAt string `json:"due_at"`
	}
	if status := c.do("GET", fmt.Sprintf("/api/apps/todo/todos?view=all&list_id=%d", list.ID), nil, &open); status != http.StatusOK {
		t.Fatalf("read todos: status=%d", status)
	}
	for _, todo := range open {
		if len(todo.DueAt) >= 10 && todo.DueAt[:10] < day(0) {
			t.Errorf("still overdue: %q due %s", todo.Title, todo.DueAt)
		}
	}
	if len(work) < overdue {
		t.Fatalf("expected one todo write per overdue todo (%d), got %d", overdue, len(work))
	}
	if len(all) == 0 {
		t.Fatalf("no activity heading over %d todo writes", len(work))
	}

	// The same rule the chat uses: the heading of the call's own response,
	// else one of its thread that was open when the call started.
	parse := func(s string) time.Time { v, _ := time.Parse(time.RFC3339Nano, s); return v }
	claim := func(row ToolActivity) *ActivityHeading {
		for i := range all {
			if all[i].RequestID != "" && all[i].AgentID == row.AgentID && all[i].RequestID == row.RequestID {
				return &all[i]
			}
		}
		var open *ActivityHeading
		started := parse(row.StartedAt)
		for i := range all {
			h := &all[i]
			if h.AgentID != row.AgentID || h.ThreadID != row.ThreadID {
				continue
			}
			slack := time.Duration(0)
			if h.RequestID == "" {
				slack = 2 * time.Second
			}
			if started.Before(parse(h.StartedAt).Add(-slack)) || (h.EndedAt != "" && started.After(parse(h.EndedAt))) {
				continue
			}
			if open == nil || !parse(h.StartedAt).Before(parse(open.StartedAt)) {
				open = h
			}
		}
		return open
	}
	claimed, sameResponse := 0, 0
	used := map[int64]*ActivityHeading{}
	for _, row := range work {
		if h := claim(row); h != nil {
			claimed++
			used[h.ID] = h
			if h.RequestID != "" && h.RequestID == row.RequestID {
				sameResponse++
			}
		}
	}
	t.Logf("%d/%d todo writes under a heading, %d in the heading's own response", claimed, len(work), sameResponse)
	if claimed*5 < len(work)*4 {
		t.Errorf("only %d of %d todo writes are under a heading", claimed, len(work))
	}
	for _, h := range used {
		if strings.TrimSpace(h.Title) == "" {
			t.Errorf("heading %d has no title", h.ID)
		}
		if h.Status != "done" || strings.TrimSpace(h.Result) == "" {
			t.Errorf("heading %d was not closed with a result: status=%s result=%q", h.ID, h.Status, h.Result)
		}
	}

	before := len(all)
	answer := ask(2, "Thanks. What's the title of my highest-priority todo due today?", 150*time.Second)
	t.Logf("answer: %s", answer.Content)
	time.Sleep(3 * time.Second)
	if after := headings(); len(after) != before {
		t.Errorf("a one-lookup question got a heading: %+v", after[before:])
	}
}
