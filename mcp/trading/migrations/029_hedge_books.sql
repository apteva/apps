CREATE TABLE hedge_books (
 project TEXT NOT NULL, book TEXT NOT NULL, revision INTEGER NOT NULL,
 status TEXT NOT NULL, state TEXT NOT NULL, report TEXT,
 PRIMARY KEY (project,book)
);
CREATE TABLE hedge_events (
 project TEXT NOT NULL, book TEXT NOT NULL, at INTEGER NOT NULL, event TEXT NOT NULL,
 PRIMARY KEY(project,book,at)
);
