-- Delivery can finish after the originating MCP handler returns.
ALTER TABLE messages ADD COLUMN activity_trace TEXT NOT NULL DEFAULT '';
