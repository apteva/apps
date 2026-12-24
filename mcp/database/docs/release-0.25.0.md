# Database 0.25.0

Fixes from a full audit of 0.24.0, and faster joins, related reads and reads
during writes. No data migration.

## Results that can change

- Computed expressions read a stored `number` as the decimal it is written as:
  `1.005` rounds to `1.01` at two digits, not `1.00`, and `0.3` equals the
  constant `0.3`. Some report totals can move slightly.
- SQLite `exists` filters that combine `anyOf` with `!=` no longer lose
  matches, so some counts rise.
- AptevaDB returns one null group when grouping by a nullable lookup field.
- Whole-number keys of computed collections no longer read as 0.
- SQLite `requireIndex` now refuses `exists` queries that scanned the whole
  collection.

## Fixed

- A SQLite write that ran out of time could leave its connection inside the
  transaction, so later writes failed with "database is locked".
- Pebble updates and deletes work for keys containing `&`, `<` or `>`.
  Records stored under the earlier key form stay readable and editable.
- An index build interrupted by a crash rolls back to the previous schema when
  it cannot be finished, instead of leaving a database that does not open.
- A received copy is synced and opened before a move is recorded. If that
  fails, the original stays in use.
- A database whose storage failed reopens on a later call, without a restart.
- `db_collection_stats` accepts `refresh: true` to measure again instead of
  returning a result up to 30 seconds old.
- `db_engines_list` lists only the calling project's databases and moves.
- Projects see their own part of install-wide backups, and cannot delete them.
- The panel sends only the fields you changed and refuses to overwrite a newer
  version. Pausing Live no longer turns capture off for everyone. Turning
  capture off is in Settings, with a confirmation.

## Faster

- Joins and `exists` choose the most selective index on Pebble and AptevaDB.
- Related pages with an unindexed order or a total no longer reread the
  collection for every thousand rows.
- On SQLite and Pebble, reads no longer wait behind a queued record write.
- Dropping a database or changing its realtime setting no longer blocks others.
- AptevaDB databases in active use share the cache budget instead of closing
  and reopening each other.
- Deleting a backup no longer holds up other backup operations.
