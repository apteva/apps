-- Fixed EUR-equivalent forward test. No imported cash or historical results.
CREATE TABLE arbitrage_eur_gap_auto (project TEXT PRIMARY KEY, enabled INTEGER NOT NULL, state TEXT NOT NULL);
