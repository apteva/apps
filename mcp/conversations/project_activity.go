package main

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// Only the opaque chat/agent IDs and fixed status labels are project activity.
// Transcript ownership and notification recipients remain separate. Visitor
// conversations and delegated identities never participate.
func activityConversation(c *Conversation) bool {
	return c != nil && c.ProjectID != "" && c.Audience == "operator" && c.OwnerUserID >= 0 && c.LeadAgentID > 0
}

func activityMessage(c *Conversation, m *Message) bool {
	if !activityConversation(c) || m == nil || m.ConversationID != c.ID || m.Status != "final" || m.Phase != "final" ||
		m.InboxOnly || m.SourceApp != "" || messageIntent(m) == messageIntentSoftBreak || agentHop(m) != 0 {
		return false
	}
	_, note := m.Metadata["note"]
	return !note && (m.ComponentKind == "" || m.ComponentKind == kindInteractive)
}

func outboundActivity(c *Conversation, m *Message) bool {
	return activityMessage(c, m) && m.Role == "agent" && m.AgentID > 0
}

// recordMessageActivity runs inside the first committed delivery, never on a
// dispatch attempt. web:conv is the durable dashboard surface shared by every
// reply. User streams and external copies cannot generate extra replies.
func (s *store) recordMessageActivity(tx *sql.Tx, c *Conversation, m *Message, target string) error {
	if target == "web:conv" && outboundActivity(c, m) {
		recipients, err := notificationRecipients(tx, c)
		if err != nil {
			return err
		}
		// Reuse the recipient-scoped notification event. The manifest selects
		// only the public fields for activity, never the preview or title.
		topic := conversationEventTopic(m)
		id, data := conversationNotification(c, m, topic, recipients)
		// Recover the original invocation even if the delivery worker restarted.
		var trace string
		if err := tx.QueryRow("SELECT activity_trace FROM messages WHERE id=?", m.ID).Scan(&trace); err != nil {
			return err
		}
		if trace != "" {
			data["trace_id"] = trace
		}
		return s.stageActivity(tx, c, topic, id, data, "Agent replied")
	}
	raw, inbound := strings.CutPrefix(target, "agent-inbound:")
	if !inbound || !activityMessage(c, m) || m.Role != "user" {
		return nil
	}
	recipient, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || recipient <= 0 {
		return fmt.Errorf("invalid agent delivery target")
	}
	id := fmt.Sprintf("conversation:%s:message:%d:routed:%d", c.ID, m.ID, recipient)
	return s.stageActivity(tx, c, "conversation.message.routed", id, map[string]any{
		"message_id": m.ID, "recipient_agent_id": recipient,
	}, "Message routed")
}

// Revision allocation and SDK outbox insertion commit with the business
// transition. Retries reuse the exact payload, ID and snapshot revision.
func (s *store) stageActivity(tx *sql.Tx, c *Conversation, topic, id string, data map[string]any, status string) error {
	var revision int64
	if err := tx.QueryRow(`INSERT INTO conversation_activity_revisions(project_id,revision) VALUES(?,1)
		ON CONFLICT(project_id) DO UPDATE SET revision=revision+1 RETURNING revision`, c.ProjectID).Scan(&revision); err != nil {
		return err
	}
	if id == "" {
		id = fmt.Sprintf("%s:%s:%d", topic, c.ID, revision)
	}
	data["activity_visible"] = true
	data["conversation_id"] = c.ID
	data["revision"] = revision
	data["public_title"] = "Conversations"
	data["status_items"] = []string{status}
	return s.outbox.Add(tx, sdk.OutboxEvent{
		ProjectID: c.ProjectID, EventID: id, Topic: topic, OrderKey: c.ID, Data: data,
	})
}
