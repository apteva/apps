-- The latest checked pairs across every market. One row per project; it keeps
-- "profitable since" across restarts.
CREATE TABLE arbitrage_wide (project TEXT PRIMARY KEY, at INTEGER NOT NULL, data BLOB NOT NULL);
