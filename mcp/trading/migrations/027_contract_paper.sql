-- Separate, never broker-routable accounts. State, rule checkpoint and audit
-- events commit in the same transaction. The app installation owns its books.
CREATE TABLE contract_paper (
 project TEXT NOT NULL, owner INTEGER NOT NULL, book TEXT NOT NULL,
 revision INTEGER NOT NULL, status TEXT NOT NULL, data TEXT NOT NULL,
 PRIMARY KEY(project, book)
);
CREATE TABLE contract_events (
 project TEXT NOT NULL, book TEXT NOT NULL, revision INTEGER NOT NULL,
 at TEXT NOT NULL, payload TEXT NOT NULL,
 PRIMARY KEY(project, book, revision)
);
