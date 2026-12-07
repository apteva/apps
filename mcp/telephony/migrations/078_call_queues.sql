-- Call queues: a caller waits with music and messages until an adviser is
-- free. A queue is a project resource that several flows and numbers share;
-- the queue flow step points at it.
CREATE TABLE IF NOT EXISTS call_queues (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    name TEXT NOT NULL,
    config_json TEXT NOT NULL DEFAULT '{}',
    enabled INTEGER NOT NULL DEFAULT 1,
    wake_destination_id TEXT NOT NULL DEFAULT '',
    wake_reason TEXT NOT NULL DEFAULT '',
    woken_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_call_queues_project ON call_queues(project_id, name);

-- One row per visit of a call to a queue step. A call has at most one active
-- entry (waiting or offering).
CREATE TABLE IF NOT EXISTS call_queue_entries (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    queue_id TEXT NOT NULL,
    call_id TEXT NOT NULL REFERENCES calls(id) ON DELETE CASCADE,
    node_id TEXT NOT NULL,
    status TEXT NOT NULL,                  -- waiting | offering | connected | timed_out | full | callback | abandoned | left
    priority INTEGER NOT NULL DEFAULT 0,
    entered_at TEXT NOT NULL,
    deadline_at TEXT NOT NULL,
    settings_json TEXT NOT NULL DEFAULT '{}',
    offers INTEGER NOT NULL DEFAULT 0,
    last_offer_at TEXT NOT NULL DEFAULT '',
    connected_at TEXT NOT NULL DEFAULT '',
    destination_id TEXT NOT NULL DEFAULT '',
    ended_at TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    intro_text TEXT NOT NULL DEFAULT '',   -- announcements the flow played on the way in
    -- Carrier-played waiting audio (Telnyx, Twilio): what plays now, a
    -- sequence that tags carrier commands, and when the next periodic message
    -- is due.
    audio_state TEXT NOT NULL DEFAULT '',  -- '' | greeting:N | music | message:N | stopped
    audio_seq INTEGER NOT NULL DEFAULT 0,
    audio_next_at TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_call_queue_entries_active_call ON call_queue_entries(call_id) WHERE status IN ('waiting','offering');
CREATE INDEX IF NOT EXISTS idx_call_queue_entries_active ON call_queue_entries(project_id, queue_id, priority, entered_at) WHERE status IN ('waiting','offering');
CREATE INDEX IF NOT EXISTS idx_call_queue_entries_history ON call_queue_entries(project_id, entered_at);
CREATE INDEX IF NOT EXISTS idx_call_queue_entries_call ON call_queue_entries(call_id, entered_at);
CREATE INDEX IF NOT EXISTS idx_call_queue_entries_audio ON call_queue_entries(audio_next_at) WHERE status IN ('waiting','offering') AND audio_next_at<>'';

-- Routing rounds of a queued call reuse routing decisions. The queue column
-- lets the dispatcher serve each queue oldest caller first.
ALTER TABLE routing_decisions ADD COLUMN queue_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_routing_decisions_queue ON routing_decisions(project_id, queue_id, status) WHERE queue_id<>'';

-- Call lists and the live view are cached per read version; a queue entry
-- changes what a waiting call shows.
CREATE TRIGGER IF NOT EXISTS telephony_read_call_queue_entries_insert AFTER INSERT ON call_queue_entries BEGIN
 INSERT INTO telephony_read_versions(project_id,revision) SELECT NEW.project_id,1 ON CONFLICT(project_id) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS telephony_read_call_queue_entries_update AFTER UPDATE OF status ON call_queue_entries WHEN NEW.status IS NOT OLD.status BEGIN
 INSERT INTO telephony_read_versions(project_id,revision) SELECT NEW.project_id,1 ON CONFLICT(project_id) DO UPDATE SET revision=revision+1;
END;
