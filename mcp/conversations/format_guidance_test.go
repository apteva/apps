package main

import (
	"os"
	"strings"
	"testing"
)

// Live prod reply: "1. 01. Define the goal" rendered as "1. 1." because the
// leading "01." starts a nested list. Agents learn the rule from the send
// tool's text field (always visible) and from the skill. Titles that carry
// their own sequence numbers go in a plain numbered list without the prefix.
func TestNumberedListRuleReachesAgents(t *testing.T) {
	var send map[string]any
	for _, tool := range (&App{}).MCPTools() {
		if tool.Name == "send" {
			send, _ = tool.InputSchema["properties"].(map[string]any)["text"].(map[string]any)
		}
	}
	description, _ := send["description"].(string)
	if !strings.Contains(description, `never "1. 01. Define the goal"`) || !strings.Contains(description, "drop that prefix and use a plain numbered list") {
		t.Fatalf("send text description lacks the numbered-list rule: %q", description)
	}
	skill, err := os.ReadFile("skills/using-conversations.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(skill), "never `1. 01. Define the goal`") || !strings.Contains(string(skill), "drop that prefix and write a plain numbered list") {
		t.Fatal("skill lacks the numbered-list rule")
	}
}

// Prod H Sites 2026-12-07: main ended a reply with "My wake is still set for
// 14:31 UTC." Agents keep their timers to themselves and say what they will
// check and when instead. Main reads the rule with every message, chat
// threads in their directive, and both in the skill. The send tool has no
// room left for it (TestSendToolStaysSmall), and only these threads post in
// a conversation.
func TestWakeTimersStayOutOfMessages(t *testing.T) {
	conv := &Conversation{ID: "conv-1", Title: "Management", Audience: "operator", Origin: "web"}
	for name, text := range map[string]string{
		"main":   mainReplyContract(conv),
		"thread": conversationThreadDirective(conv),
	} {
		for _, want := range []string{
			`tell the person what you will check and when, in plain words: "I'll check the run again at 14:30"`,
			"Your wakes and pace timers themselves are internal: never mention them in a message",
			`"my wake is set for 14:31"`,
			"Asked what is scheduled, name the work and its time, not your wake.",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s guidance missing %q", name, want)
			}
		}
	}
	skill, err := os.ReadFile("skills/using-conversations.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`tell the person what you will
check and when, in plain words: "I'll check the run again at 14:30"`,
		"timers themselves are internal: never mention them in a",
		`Do not write "my wake is set for 14:31"`,
		"Asked what is scheduled, name the work and its\ntime, not your wake.",
		"never\nwhen you wake",
	} {
		if !strings.Contains(string(skill), want) {
			t.Errorf("skill missing %q", want)
		}
	}
}
