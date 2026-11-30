package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// conversations_update lets the agent answering a conversation change it.
// Today it only names it: a chat the person started is called "Chat" until
// the agent names it after its topic. Each field has its own rule; only the
// title exists so far.

const updateToolName = "update"

// agentTitleMaxRunes keeps agent-chosen names short enough for the sidebar.
const agentTitleMaxRunes = 60

const updateToolDescription = "Update the conversation you are answering. Today this names it: pass title, 2-6 words naming its topic in the person's language " +
	"(\"Lisbon weekend trip\", \"Kitchen renovation todos\"), with no date, quotes, emoji, or words like Chat or Conversation. " +
	"Name a conversation once its topic is clear, in the same response as your reply; rename it only when the topic has clearly changed. " +
	"A name the person chose is never changed: the call then returns renamed=false with the reason, which is not an error to retry."

func updateToolSchema() map[string]any {
	return schemaObject(map[string]any{
		"conversation_id": map[string]any{"type": "string", "description": "A conversation thread may omit it for its own conversation; main may omit it for the conversation it answers."},
		"title":           map[string]any{"type": "string", "maxLength": agentTitleMaxRunes, "description": "The conversation's new name: 2-6 words naming its topic."},
	}, []string{"title"})
}

func (a *App) toolUpdate(ctx context.Context, _ *sdk.AppCtx, args map[string]any) (any, error) {
	from, err := requireAgentCaller(ctx)
	if err != nil {
		return nil, err
	}
	title, err := agentTitleArg(args)
	if err != nil {
		return nil, err
	}
	conv, err := a.answeredConversation(from, args)
	if err != nil {
		return nil, err
	}
	result := func(c *Conversation, renamed bool, reason string) map[string]any {
		out := map[string]any{"conversation_id": c.ID, "title": c.Title, "renamed": renamed}
		if reason != "" {
			out["reason"] = reason
		}
		return out
	}
	if conv.LeadAgentID != from.AgentID {
		return result(conv, false, "only the lead agent names this conversation"), nil
	}
	if conv.Audience != "operator" {
		return result(conv, false, "a public conversation keeps its name"), nil
	}
	if reason := titleLockedReason(conv.TitleSource); reason != "" {
		return result(conv, false, reason), nil
	}
	updated, renamed, err := a.store.RenameByAgent(conv.ID, title)
	if err != nil {
		return nil, err
	}
	if !renamed {
		if updated.Title == title {
			return result(updated, false, "it already has this name"), nil
		}
		// A person renamed it between the read and the update.
		return result(updated, false, titleLockedReason(updated.TitleSource)), nil
	}
	return result(updated, true, ""), nil
}

// answeredConversation is the conversation the calling thread answers: a
// conversation thread's own, or for main the conversation main answers.
// Workers and other threads answer none.
func (a *App) answeredConversation(from *callIdentity, args map[string]any) (*Conversation, error) {
	id := strings.TrimSpace(stringArg(args, "conversation_id"))
	if from.ThreadID == mainThreadID {
		if id == "" {
			id = a.store.mainConversationID(from.ProjectID, from.AgentID)
		}
		if id == "" {
			return nil, errors.New("conversations_update changes the conversation you answer; main answers none right now")
		}
		conv, err := a.requireParticipant(from, id)
		if err != nil {
			return nil, err
		}
		if !a.store.mainRouted(conv.ID, from.AgentID) {
			return nil, errors.New("main updates only the conversation it answers")
		}
		return conv, nil
	}
	bound, err := a.boundConversation(from)
	if err != nil {
		return nil, err
	}
	if bound == nil {
		return nil, errors.New("conversations_update changes the conversation you answer; this thread answers none")
	}
	if id == "" {
		id = bound.ID
	}
	return a.requireParticipant(from, id)
}

// agentTitleArg reads and tidies the title an agent proposes.
func agentTitleArg(args map[string]any) (string, error) {
	raw, _ := args["title"].(string)
	title := strings.Join(strings.Fields(raw), " ")
	title = strings.TrimSpace(strings.Trim(title, "\"'`“”‘’«»"))
	if title == "" {
		return "", errors.New("title required: 2-6 words naming the conversation's topic (title is the only field you can update)")
	}
	if strings.EqualFold(title, defaultConversationTitle) {
		return "", errors.New("\"Chat\" is the placeholder name; name the conversation's topic")
	}
	if n := len([]rune(title)); n > agentTitleMaxRunes {
		return "", fmt.Errorf("title is %d characters; keep it to %d (2-6 words)", n, agentTitleMaxRunes)
	}
	return title, nil
}

// titleLockedReason says why an agent may not rename a title from source,
// or "" when it may.
func titleLockedReason(source string) string {
	switch source {
	case titleSourceDefault, titleSourceAgent:
		return ""
	case titleSourceOperator:
		return "the person named this conversation; keep their name"
	default:
		return "this conversation's name is fixed: it comes from its topic or channel"
	}
}

// unnamedConversationNote asks the lead agent to name a conversation nobody
// has named yet. It goes on every message the agent receives there until the
// conversation has a name, so the agent never has to remember to do it.
func unnamedConversationNote(conv *Conversation, agentID int64) string {
	if conv == nil || conv.TitleSource != titleSourceDefault || conv.LeadAgentID != agentID || conv.Audience != "operator" {
		return ""
	}
	return fmt.Sprintf("\nThis conversation has no name yet. Once its topic is clear, name it with conversations_update conversation_id=%s title=<2-6 words naming the topic>, in the same response as your reply.", conv.ID)
}
