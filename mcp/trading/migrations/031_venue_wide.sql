-- Whether this project follows every market on every venue. The prices
-- themselves are refreshed each minute and stay in memory.
CREATE TABLE venue_wide (
 project TEXT PRIMARY KEY, enabled INTEGER NOT NULL, interval_seconds INTEGER NOT NULL
);
