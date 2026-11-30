# Database 0.20.0

## Engine components

A database can now run in an engine component: an Apteva owned component that runs the Database engine in its own process. The platform deploys and places it, on this host or on another machine. Callers keep the same tools, names, grants and realtime cursors. See [ENGINE_COMPONENTS.md](../ENGINE_COMPONENTS.md).

- The manifest declares four engine components, `engine-1` to `engine-4`. A platform admin creates one with `POST /api/apps/installs/<install>/components/<name>`. Declaring them starts nothing.
- `db_engines_list` lists the components, what each holds, and recent moves.
- `db_database_create` takes `engine` to create a database in a component.
- `db_database_move {database, engine}` moves a database to a component, or back with `"local"`. The move copies the database's closed files, so it works for SQLite, Pebble and AptevaDB. Each file's SHA-256 is checked. The database answers `database_moving` (HTTP 503, retryable) during the copy, and other databases are not affected. A failed move leaves the database where it was.
- `db_databases_list` and `db_database_describe` report each database's `engine`.
- Realtime watches on a database in a component work through Database. Cursors survive moves in both directions.

The registry gains `home` and `moving` columns and a `keys` table on first start. No database files change.

## Reads during writes

AptevaDB reads no longer wait for record writes. Record writes on AptevaDB now run one at a time under a per-database write lock and hold the database lock only for reading. Reads that are waiting no longer hold one of the native query slots, so writes on one database cannot stall reads on another. An operation slower than 500 ms is logged with its wait and run times.

## Dependencies

AptevaDB v0.2.0-alpha.25: index maintenance is now prepared outside its exclusive commit lock. The app still pins SDK v0.118.0.
