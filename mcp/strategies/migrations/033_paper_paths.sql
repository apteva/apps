CREATE TABLE path_reports (
 project TEXT NOT NULL, run_id INTEGER NOT NULL REFERENCES backtest_runs(id) ON DELETE CASCADE,
 portfolio_id INTEGER NOT NULL, strategy_id INTEGER NOT NULL, id TEXT NOT NULL, report TEXT NOT NULL,
 PRIMARY KEY(project, run_id, id)
);
CREATE INDEX path_scorecard ON path_reports(project,portfolio_id,strategy_id);
