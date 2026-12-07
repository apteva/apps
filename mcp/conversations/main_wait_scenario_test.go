//go:build scenario

package main

import (
	"net/http"
	"testing"
	"time"
)

// TestScenario_MainWaitShowsWaiting guards the prod H Sites chat of
// 2026-12-07 end to end. Main acknowledged a request, started work that runs
// in the background, and paced on a timer to let it finish before answering.
// Every pace ended the response, so the chat showed nothing during the wait
// and nothing live for the pass after it. Here a report that takes 45 seconds
// is asked for in main's chat, and the live frames must show: a waiting row
// with a future wake time, then the wake pass, then the final closing it.
func TestScenario_MainWaitShowsWaiting(t *testing.T) {
	c := newScenarioClient(t)
	agentID, cleanupAgent := c.ensureAgent()
	defer cleanupAgent()
	// Main's model events must reach Conversations for live progress to show.
	t.Log("waiting for the new agent to join app telemetry ownership")
	time.Sleep(65 * time.Second)

	var conv struct {
		ID string `json:"id"`
	}
	if status := c.do("POST", "/api/apps/conversations/chats", map[string]any{"agent_id": agentID, "title": "Weekly numbers"}, &conv); status != http.StatusOK || conv.ID == "" {
		t.Fatalf("create conversation: status=%d", status)
	}
	defer c.do("DELETE", "/api/apps/conversations/chats?id="+conv.ID, nil, nil)
	path := "/api/apps/conversations/messages?chat_id=" + conv.ID

	frames := c.liveFrames(conv.ID)
	defer frames.stop()
	var sent Message
	if status := c.do("POST", path, map[string]any{"content": "Run the weekly sales report and tell me the order count and the revenue.", "client_message_id": "main-wait-1"}, &sent); status != http.StatusOK {
		t.Fatalf("post: status=%d", status)
	}
	var participants struct {
		Agents []AgentModelInfo `json:"agents"`
	}
	c.do("GET", "/api/apps/conversations/participants?id="+conv.ID, nil, &participants)
	if len(participants.Agents) != 1 || participants.Agents[0].ThreadID != mainThreadID {
		t.Fatalf("the agent's first chat should be answered by main: %+v", participants.Agents)
	}

	var reply Message
	for deadline := time.Now().Add(5 * time.Minute); reply.ID == 0 && time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		var rows []Message
		c.do("GET", path, nil, &rows)
		for _, m := range rows {
			if m.Role == "agent" && m.Phase == "final" && m.ID > sent.ID {
				reply = m
			}
		}
	}
	if reply.ID == 0 {
		t.Fatalf("no final reply within 5m; frames: %s", frames.summary())
	}
	repliedAt := time.Now()
	c.waitIdle(conv.ID, 60*time.Second)
	time.Sleep(3 * time.Second)

	frames.mu.Lock()
	var waitedAt time.Time
	var wakeAt, closedAt time.Time
	wakePass, lastPhase := false, ""
	for _, f := range frames.frames {
		p := f.frame.Progress
		if p == nil || f.frame.Snapshot || p.AfterMessageID != sent.ID {
			continue
		}
		lastPhase = p.Phase
		// The final's own idle frame lands with it; one well before it means
		// the response closed while the reply was still owed.
		if p.Phase == "idle" && closedAt.IsZero() && f.at.Before(reply.CreatedAt.Add(-2*time.Second)) {
			closedAt = f.at
		}
		switch {
		case p.Phase == "waiting":
			if waitedAt.IsZero() {
				waitedAt, wakeAt = f.at, p.WakeAt
			}
		case !waitedAt.IsZero() && p.Phase != "idle":
			wakePass = true
		}
	}
	frames.mu.Unlock()
	if !closedAt.IsZero() {
		t.Fatalf("the response closed at %s, %s before the final reply, so the chat showed nothing while the agent waited; frames: %s",
			closedAt.Format("15:04:05.000"), reply.CreatedAt.Sub(closedAt).Round(time.Second), frames.summary())
	}
	if waitedAt.IsZero() {
		t.Fatalf("the agent never paced on a timer before its final, so the scenario checked nothing; frames: %s", frames.summary())
	}
	if !wakeAt.After(waitedAt) {
		t.Fatalf("the waiting row's wake time %s is not after it appeared (%s)", wakeAt, waitedAt)
	}
	if !wakePass {
		t.Fatalf("the pass after the wait did not show live; frames: %s", frames.summary())
	}
	if lastPhase != "idle" {
		t.Fatalf("the final reply left the response %q", lastPhase)
	}
	if !waitedAt.Before(repliedAt) {
		t.Fatal("the wait showed only after the final reply")
	}
	t.Logf("waited at %s until %s, final reply %d (%d chars)", waitedAt.Format("15:04:05"), wakeAt.Format("15:04:05"), reply.ID, len(reply.Content))

	// A fresh connection (a reload) must not bring the wait back.
	reload := c.liveFrames(conv.ID)
	time.Sleep(3 * time.Second)
	reload.stop()
	reload.mu.Lock()
	defer reload.mu.Unlock()
	for _, f := range reload.frames {
		if p := f.frame.Progress; p != nil && p.Phase != "idle" {
			t.Fatalf("a fresh connection shows an open response after the final: %+v", p)
		}
	}
}
