-- When the agent's thread started working on a person's message: the
-- platform's lifecycle callback for that message's event (event.active, else
-- event.settled), or the agent's own reply while that response is open. Only
-- agent-inbound rows get one. Shown to people as "Read".
ALTER TABLE deliveries ADD COLUMN read_at DATETIME;

-- Messages from before receipts: an agent that has replied since had read
-- them by its first reply. Without this every chat's latest message would
-- say "Delivered" after the upgrade.
UPDATE deliveries SET read_at = (
    SELECT MIN(r.created_at) FROM messages u JOIN messages r ON r.conversation_id = u.conversation_id AND r.id > u.id
    WHERE u.id = deliveries.message_id AND r.role = 'agent' AND r.agent_id = CAST(SUBSTR(deliveries.target, 15) AS INTEGER)
)
WHERE target LIKE 'agent-inbound:%' AND status = 'delivered' AND read_at IS NULL;
