-- One synchronized multi-venue recorder per project, plus paper books.
CREATE TABLE venue_recorders (
 project TEXT PRIMARY KEY, enabled INTEGER NOT NULL, config TEXT NOT NULL,
 last_at INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT '{}'
);
CREATE TABLE venue_frames (
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 project TEXT NOT NULL, dataset TEXT NOT NULL, at INTEGER NOT NULL, data BLOB NOT NULL
);
CREATE INDEX venue_frames_scan ON venue_frames(project,dataset,seq);
CREATE INDEX venue_frames_age ON venue_frames(project,dataset,at);
CREATE TABLE venue_settlements (
 project TEXT NOT NULL, market TEXT NOT NULL, at INTEGER NOT NULL,
 PRIMARY KEY(project,market,at)
);
CREATE TABLE venue_books (
 project TEXT NOT NULL, book TEXT NOT NULL, revision INTEGER NOT NULL,
 status TEXT NOT NULL, state TEXT NOT NULL,
 PRIMARY KEY(project,book)
);
CREATE TABLE venue_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 project TEXT NOT NULL, book TEXT NOT NULL, at INTEGER NOT NULL, kind TEXT NOT NULL, event TEXT NOT NULL
);
CREATE INDEX venue_events_book ON venue_events(project,book,id);
CREATE TABLE venue_equity (
 project TEXT NOT NULL, book TEXT NOT NULL, at INTEGER NOT NULL, equity REAL NOT NULL,
 PRIMARY KEY(project,book,at)
);
