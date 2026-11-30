package main

import (
	"os"
	"strings"
	"testing"
)

func updateResult(t *testing.T, out any, err error) map[string]any {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("update result %T %+v", out, out)
	}
	return m
}

// got checks a toolUpdate call: got(t)(a.toolUpdate(...)).
func got(t *testing.T) func(any, error) map[string]any {
	return func(out any, err error) map[string]any {
		t.Helper()
		return updateResult(t, out, err)
	}
}

func titleOf(t *testing.T, a *App, id string) (string, string) {
	t.Helper()
	c, err := a.store.GetConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	return c.Title, c.TitleSource
}

func TestNewConversationsRecordWhoNamedThem(t *testing.T) {
	a, _, _ := newTestEnv(t)
	for name, tc := range map[string]struct {
		in    CreateConversationInput
		title string
		src   string
	}{
		"untitled chat":         {CreateConversationInput{}, "Chat", titleSourceDefault},
		"chat titled Chat":      {CreateConversationInput{Title: " Chat "}, "Chat", titleSourceDefault},
		"chat the person named": {CreateConversationInput{Title: "Tasks"}, "Tasks", titleSourceOperator},
		"agent topic":           {CreateConversationInput{Title: "Backup recovery", Origin: "agent"}, "Backup recovery", titleSourceFixed},
		"app conversation":      {CreateConversationInput{Title: "Webchat", Origin: "app"}, "Webchat", titleSourceFixed},
	} {
		tc.in.ProjectID, tc.in.LeadAgentID, tc.in.OwnerUserID = testProject, 41, 1
		conv, err := a.store.CreateConversation(tc.in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if conv.Title != tc.title || conv.TitleSource != tc.src {
			t.Errorf("%s: title=%q source=%q, want %q %q", name, conv.Title, conv.TitleSource, tc.title, tc.src)
		}
	}
}

// The rule a person sees: a chat called "Chat" gets the agent's name for its
// topic, the agent may rename it when the topic changes, and once the person
// renames it, the agent never does again.
func TestChatThreadNamesItsUnnamedConversation(t *testing.T) {
	a, sctx, _ := newTestEnv(t)
	conv, err := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, OwnerUserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	from := boundConversationCaller(t, a, conv, 41)

	out := got(t)(a.toolUpdate(from, sctx, map[string]any{"title": "  \"Lisbon   weekend trip\" "}))
	if out["renamed"] != true || out["title"] != "Lisbon weekend trip" || out["conversation_id"] != conv.ID {
		t.Fatalf("first name: %+v", out)
	}
	if title, src := titleOf(t, a, conv.ID); title != "Lisbon weekend trip" || src != titleSourceAgent {
		t.Fatalf("stored %q %q", title, src)
	}
	out = got(t)(a.toolUpdate(from, sctx, map[string]any{"title": "Lisbon weekend trip"}))
	if out["renamed"] != false || out["reason"] != "it already has this name" {
		t.Fatalf("same name: %+v", out)
	}
	// The agent may rename its own name when the topic changes.
	out = got(t)(a.toolUpdate(from, sctx, map[string]any{"conversation_id": conv.ID, "title": "Porto food tour"}))
	if out["renamed"] != true || out["title"] != "Porto food tour" {
		t.Fatalf("rename own name: %+v", out)
	}
	// A person's name is final.
	if _, err := a.store.UpdateConversationTitle(conv.ID, "My trip"); err != nil {
		t.Fatal(err)
	}
	out = got(t)(a.toolUpdate(from, sctx, map[string]any{"title": "Lisbon and Porto"}))
	if out["renamed"] != false || out["title"] != "My trip" || !strings.Contains(out["reason"].(string), "the person named") {
		t.Fatalf("after the person renamed it: %+v", out)
	}
	if title, src := titleOf(t, a, conv.ID); title != "My trip" || src != titleSourceOperator {
		t.Fatalf("stored %q %q", title, src)
	}
}

func TestMainNamesTheConversationItAnswers(t *testing.T) {
	a, sctx, _ := newTestEnv(t)
	// Agent 45 has no main conversation elsewhere; main answers routed.
	routed, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 45, OwnerUserID: 1})
	unrouted, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 45, OwnerUserID: 1})
	if err := a.store.RecordAgentThread(routed.ID, 45, mainThreadID, "test", "test", ""); err != nil {
		t.Fatal(err)
	}
	main := callerCtx(45, mainThreadID)
	if _, err := a.toolUpdate(main, sctx, map[string]any{"conversation_id": unrouted.ID, "title": "Elsewhere"}); err == nil || !strings.Contains(err.Error(), "only the conversation it answers") {
		t.Fatalf("main named a conversation it does not answer: %v", err)
	}
	out := got(t)(a.toolUpdate(main, sctx, map[string]any{"title": "Kitchen renovation todos"}))
	if out["renamed"] != true || out["conversation_id"] != routed.ID {
		t.Fatalf("main without conversation_id: %+v", out)
	}
	if title, _ := titleOf(t, a, unrouted.ID); title != "Chat" {
		t.Fatalf("unrouted renamed to %q", title)
	}
}

func TestUpdateRefusesWhatIsNotTheAgentsToName(t *testing.T) {
	a, sctx, _ := newTestEnv(t)
	conv, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, OwnerUserID: 1})
	from := boundConversationCaller(t, a, conv, 41)

	for name, title := range map[string]any{"missing": nil, "blank": "  ", "placeholder": "chat", "too long": strings.Repeat("word ", 13)} {
		args := map[string]any{}
		if title != nil {
			args["title"] = title
		}
		if _, err := a.toolUpdate(from, sctx, args); err == nil {
			t.Errorf("%s title accepted", name)
		}
	}
	// A worker answers no conversation, even one its agent takes part in.
	if _, err := a.toolUpdate(callerCtx(41, "worker-1"), sctx, map[string]any{"conversation_id": conv.ID, "title": "Worker name"}); err == nil {
		t.Fatal("a worker renamed the conversation")
	}
	// A chat thread names only its own conversation.
	other, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, OwnerUserID: 1})
	if _, err := a.toolUpdate(from, sctx, map[string]any{"conversation_id": other.ID, "title": "Other name"}); err == nil {
		t.Fatal("a chat thread renamed another conversation")
	}

	refused := func(name string, c *Conversation, agentID int64, want string) {
		t.Helper()
		before, _ := titleOf(t, a, c.ID)
		out := got(t)(a.toolUpdate(boundConversationCaller(t, a, c, agentID), sctx, map[string]any{"title": "New name"}))
		if out["renamed"] != false || !strings.Contains(out["reason"].(string), want) {
			t.Errorf("%s: %+v", name, out)
		}
		if after, _ := titleOf(t, a, c.ID); after != before {
			t.Errorf("%s: renamed %q to %q", name, before, after)
		}
	}
	room, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, AgentIDs: []int64{42}, OwnerUserID: 1})
	refused("room participant", room, 42, "only the lead agent")
	public, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, Audience: "public", OwnerUserID: 1})
	refused("public chat", public, 41, "public conversation")
	named, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, Title: "Tasks", OwnerUserID: 1})
	refused("chat the person named", named, 41, "the person named")
	topic, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, Title: "Backup recovery", Origin: "agent"})
	refused("agent topic", topic, 41, "fixed")
}

// The agent is told on every message until the conversation has a name.
func TestUnnamedConversationAsksTheLeadToNameIt(t *testing.T) {
	a, _, _ := newTestEnv(t)
	conv, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, AgentIDs: []int64{42}, OwnerUserID: 1})
	msg := &Message{ID: 1, ConversationID: conv.ID, Role: "user", Content: "Plan a weekend in Lisbon"}
	text := func(c *Conversation, agentID int64, m *Message) string {
		out, _ := a.agentEventPayload(c, m, agentID, nil).(string)
		return out
	}
	want := "conversations_update conversation_id=" + conv.ID
	if got := text(conv, 41, msg); !strings.Contains(got, "has no name yet") || !strings.Contains(got, want) {
		t.Fatalf("lead not asked to name it: %q", got)
	}
	if got := text(conv, 42, msg); strings.Contains(got, "no name yet") {
		t.Fatalf("a participant was asked to name it: %q", got)
	}
	soft := &Message{ID: 2, ConversationID: conv.ID, Role: "user", Content: "wait", Metadata: map[string]any{"intent": messageIntentSoftBreak}}
	if got := text(conv, 41, soft); strings.Contains(got, "no name yet") {
		t.Fatalf("a soft break asked to name it: %q", got)
	}
	public, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, Audience: "public", OwnerUserID: 1})
	if got := text(public, 41, msg); strings.Contains(got, "no name yet") {
		t.Fatalf("a public chat asked to be named: %q", got)
	}
	named, _, err := a.store.RenameByAgent(conv.ID, "Lisbon weekend")
	if err != nil {
		t.Fatal(err)
	}
	if got := text(named, 41, msg); strings.Contains(got, "no name yet") {
		t.Fatalf("still asked after it was named: %q", got)
	}
}

// Migration 023 sorts existing conversations: only those still called
// "Chat" may be named by their agent.
func TestTitleSourceBackfill(t *testing.T) {
	a, _, _ := newTestEnv(t)
	raw, err := os.ReadFile("migrations/023_title_source.sql")
	if err != nil {
		t.Fatal(err)
	}
	update := string(raw[strings.Index(string(raw), "UPDATE conversations"):])
	rows := map[string]struct {
		in   CreateConversationInput
		want string
	}{
		"untitled web chat": {CreateConversationInput{}, titleSourceDefault},
		"renamed web chat":  {CreateConversationInput{Title: "Tasks"}, titleSourceOperator},
		"agent topic":       {CreateConversationInput{Title: "Backup recovery", Origin: "agent"}, titleSourceFixed},
		"agent topic Chat":  {CreateConversationInput{Title: "Chat", Origin: "agent"}, titleSourceFixed},
		"app conversation":  {CreateConversationInput{Title: "Webchat", Origin: "app"}, titleSourceFixed},
	}
	ids := map[string]string{}
	for name, row := range rows {
		row.in.ProjectID, row.in.LeadAgentID, row.in.OwnerUserID = testProject, 41, 1
		conv, err := a.store.CreateConversation(row.in)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = conv.ID
	}
	// As before the migration, then the migration's backfill.
	if _, err := a.store.db.Exec(`UPDATE conversations SET title_source='fixed'`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.db.Exec(update); err != nil {
		t.Fatal(err)
	}
	for name, row := range rows {
		if _, src := titleOf(t, a, ids[name]); src != row.want {
			t.Errorf("%s: %q, want %q", name, src, row.want)
		}
	}
}

func TestUpdateToolIsPreloadedAndTaught(t *testing.T) {
	app := &App{}
	var found bool
	for _, tool := range app.MCPTools() {
		if tool.Name != updateToolName {
			continue
		}
		found = true
		if tool.Meta != nil {
			t.Fatalf("update must load with the other conversation tools: %+v", tool.Meta)
		}
		for _, fragment := range []string{"2-6 words", "same response as your reply", "renamed=false", "never changed"} {
			if !strings.Contains(tool.Description, fragment) {
				t.Errorf("update description missing %q", fragment)
			}
		}
	}
	if !found {
		t.Fatal("no update tool")
	}
	preloaded := false
	for _, name := range conversationThreadTools {
		preloaded = preloaded || name == "conversations_update"
	}
	if !preloaded {
		t.Fatal("chat threads do not preload conversations_update")
	}
	skill, err := os.ReadFile("skills/using-conversations.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(skill), "conversations_update") {
		t.Fatal("the skill does not teach conversations_update")
	}
}
