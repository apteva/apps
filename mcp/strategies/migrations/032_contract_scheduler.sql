-- Strategy scheduler subscriptions only. Positions, intents, checkpoints
-- and all executions stay in Trading, including after process restarts.
CREATE TABLE contract_subscriptions (
 project TEXT NOT NULL, book TEXT NOT NULL, strategy_id INTEGER NOT NULL,
 version INTEGER NOT NULL, last_error TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(project,book)
);
