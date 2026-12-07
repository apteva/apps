//go:build scenario

package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestScenario_MainReplyLiveTextSettles guards the prod chat of 2026-12-03 end
// to end. In the agent's main chat a long final reply streamed live, then
// landed as a saved message while Core's last stream events for the same call
// were still on their way; main's events were no longer attributed to the
// chat, so the cut-off live text stayed above the saved reply and every
// snapshot re-sent it. Here each round asks for a long reply in main's chat and
// checks what a browser would keep: every live text must end on a saved
// message's text and close, and a fresh connection must carry no live text.
func TestScenario_MainReplyLiveTextSettles(t *testing.T) {
	c := newScenarioClient(t)
	agentID, cleanupAgent := c.ensureAgent()
	defer cleanupAgent()
	// Main's model events must reach Conversations for the live text to show.
	t.Log("waiting for the new agent to join app telemetry ownership")
	time.Sleep(65 * time.Second)

	var conv struct {
		ID string `json:"id"`
	}
	if status := c.do("POST", "/api/apps/conversations/chats", map[string]any{"agent_id": agentID, "title": "Team tips"}, &conv); status != http.StatusOK || conv.ID == "" {
		t.Fatalf("create conversation: status=%d", status)
	}
	defer c.do("DELETE", "/api/apps/conversations/chats?id="+conv.ID, nil, nil)
	path := "/api/apps/conversations/messages?chat_id=" + conv.ID
	rows := func() []Message {
		var out []Message
		c.do("GET", path, nil, &out)
		return out
	}

	frames := c.liveFrames(conv.ID)
	defer frames.stop()
	prompts := []string{
		"Give me 10 numbered tips for running a weekly team meeting, one or two full sentences each.",
		"Now 10 numbered tips for writing clear project updates for clients, one or two full sentences each.",
		"And 10 numbered tips for handing over work before a holiday, one or two full sentences each.",
	}
	streamed := 0
	for i, prompt := range prompts {
		var sent Message
		if status := c.do("POST", path, map[string]any{"content": prompt, "client_message_id": fmt.Sprintf("main-live-%d", i)}, &sent); status != http.StatusOK {
			t.Fatalf("post round %d: status=%d", i+1, status)
		}
		if i == 0 {
			var participants struct {
				Agents []AgentModelInfo `json:"agents"`
			}
			c.do("GET", "/api/apps/conversations/participants?id="+conv.ID, nil, &participants)
			if len(participants.Agents) != 1 || participants.Agents[0].ThreadID != mainThreadID {
				t.Fatalf("the agent's first chat should be answered by main: %+v", participants.Agents)
			}
		}
		var reply Message
		for deadline := time.Now().Add(240 * time.Second); reply.ID == 0 && time.Now().Before(deadline); time.Sleep(2 * time.Second) {
			for _, m := range rows() {
				if m.Role == "agent" && m.Phase == "final" && m.ID > sent.ID && len(m.Content) > 300 {
					reply = m
				}
			}
		}
		if reply.ID == 0 {
			t.Fatalf("round %d: no long final reply within 240s", i+1)
		}
		c.waitIdle(conv.ID, 60*time.Second)
		// Late telemetry has had its chance; anything still open now stays on screen.
		time.Sleep(5 * time.Second)
		n := checkLiveTextSettled(t, frames, rows(), sent.ID, fmt.Sprintf("round %d", i+1))
		streamed += n
		t.Logf("round %d: reply %d (%d chars), %d streamed calls settled", i+1, reply.ID, len(reply.Content), n)
	}
	if streamed == 0 {
		t.Fatalf("no reply streamed live text, so the scenario checked nothing; frames: %s", frames.summary())
	}

	// A fresh connection (a reload) must not bring live text back.
	reload := c.liveFrames(conv.ID)
	time.Sleep(3 * time.Second)
	reload.stop()
	reload.mu.Lock()
	defer reload.mu.Unlock()
	for _, f := range reload.frames {
		if f.frame.Text != "" {
			t.Fatalf("a fresh connection re-sent live text %q (call %s)", clip(f.frame.Text), f.frame.CallID)
		}
	}
}

// checkLiveTextSettled applies the browser's rule to every streamed call since
// the operator's message: its last live text must equal a saved agent
// message, or the bubble never goes away, and a done frame must follow it.
// It returns how many calls streamed text.
func checkLiveTextSettled(t *testing.T, frames *frameLog, messages []Message, afterID int64, label string) int {
	t.Helper()
	saved := map[string]bool{}
	for _, m := range messages {
		if m.Role == "agent" {
			saved[normalizeLiveText(m.Content)] = true
		}
	}
	type callState struct {
		last string
		at   time.Time
		done bool
	}
	calls := map[string]*callState{}
	var order []string
	frames.mu.Lock()
	for _, f := range frames.frames {
		fr := f.frame
		if fr.CallID == "" || fr.CallID == "snapshot" || fr.Progress != nil || fr.Activity != nil || (fr.AfterMessageID != 0 && fr.AfterMessageID < afterID) {
			continue
		}
		key := fmt.Sprintf("%d:%s:%s", fr.AgentID, fr.ThreadID, fr.CallID)
		st := calls[key]
		if fr.Text != "" {
			if st == nil {
				st = &callState{}
				calls[key] = st
				order = append(order, key)
			}
			st.last, st.at, st.done = fr.Text, f.at, false
		} else if fr.Done && st != nil {
			st.done = true
		}
	}
	frames.mu.Unlock()
	for _, key := range order {
		st := calls[key]
		if !saved[normalizeLiveText(st.last)] {
			t.Fatalf("%s: live text for %s ended at %q, which no saved message matches; the chat would keep it next to the reply", label, key, clip(st.last))
		}
		if !st.done {
			t.Fatalf("%s: live text for %s was never closed (last at %s)", label, key, st.at.Format("15:04:05.000"))
		}
	}
	return len(order)
}

func normalizeLiveText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

func clip(s string) string {
	if len(s) <= 120 {
		return s
	}
	return "…" + s[len(s)-120:]
}
