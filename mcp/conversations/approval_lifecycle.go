package main

import (
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"strconv"
	"strings"
)

// Lifecycle is execution telemetry, not proof that the approved business action
// succeeded. The receipt table accepts duplicate/out-of-order callbacks safely.
func (a *App) handleAgentEventLifecycle(_ *sdk.AppCtx, event sdk.Event) error {
	life, err := sdk.DecodeAgentEventLifecycle(event)
	if err != nil {
		return err
	}
	if a.conversationEventLifecycle(life) {
		return nil
	}
	if strings.HasPrefix(life.SourceEventID, "conversation:component:") {
		parts := strings.Split(life.SourceEventID, ":")
		if len(parts) != 5 || parts[4] != "result" {
			return fmt.Errorf("unknown component event identity")
		}
		id, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			return err
		}
		m, err := a.store.GetMessage(id)
		if err != nil {
			return err
		}
		for _, c := range m.Components {
			if c.ID == parts[3] && c.Interaction != nil && c.Interaction.Status != "pending" {
				return nil
			}
		}
		return fmt.Errorf("unknown component event identity")
	}
	var messageID int64
	if _, err := fmt.Sscanf(life.SourceEventID, "conversation:approval:%d:result", &messageID); err != nil || messageID <= 0 || life.SourceEventID != fmt.Sprintf("conversation:approval:%d:result", messageID) {
		return fmt.Errorf("unknown approval event identity")
	}
	_, err = a.store.db.Exec(`INSERT INTO approval_lifecycle(message_id,delivery_id,execution_id,sequence,state,reason)
 SELECT id,?,?,?,?,? FROM messages WHERE id=?
 ON CONFLICT(message_id) DO UPDATE SET delivery_id=excluded.delivery_id,execution_id=excluded.execution_id,sequence=excluded.sequence,state=excluded.state,reason=excluded.reason,updated_at=CURRENT_TIMESTAMP
 WHERE excluded.sequence>approval_lifecycle.sequence`, life.ID, life.ExecutionID, life.Sequence, life.Type, life.Reason, messageID)
	return err
}
