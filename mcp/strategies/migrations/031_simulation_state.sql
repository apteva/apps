-- Event-simulation checkpoints get their own table. backtest_simulations also
-- holds the input tape (tens of MB for a large universe), and updating any
-- column of that row made SQLite rewrite the whole tape on every committed
-- event. backtest_simulations.state_json stays for rows copied by the legacy
-- import; readers prefer this table.
CREATE TABLE IF NOT EXISTS backtest_simulation_state (
  run_id INTEGER PRIMARY KEY REFERENCES backtest_runs(id) ON DELETE CASCADE,
  state_json TEXT NOT NULL,
  revision INTEGER NOT NULL
);
INSERT OR IGNORE INTO backtest_simulation_state(run_id, state_json, revision)
  SELECT run_id, state_json, revision FROM backtest_simulations WHERE state_json IS NOT NULL;
