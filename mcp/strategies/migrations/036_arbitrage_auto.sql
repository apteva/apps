-- The automatic paper trader: one per project. Its trades are ordinary books
-- in Trading; this row holds the settings, running trades and past results.
CREATE TABLE arbitrage_auto (project TEXT PRIMARY KEY, enabled INTEGER NOT NULL, state TEXT NOT NULL);
