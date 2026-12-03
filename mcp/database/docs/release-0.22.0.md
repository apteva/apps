# Database 0.22.0

A redesigned dashboard page, plus collection sizes and a slow-query log.

## Dashboard

The page now has five tabs, styled with the dashboard's own theme tokens:

- **Overview**: databases, collections, records, size on disk, last backup and slow queries in the last day; a "Needs attention" list (failed or missing backups, full scans, moves, counts that timed out); one card per database with its size and largest collections.
- **Data**: a rail of databases and collections with record counts, and four views per collection:
  - **Records**: filter chips, sorting, pages, total count, the read plan (index or full scan), Live updates on AptevaDB, and a record drawer with edit, copy and delete.
  - **Query**: a builder for find and group-by (count, distinct, sum, avg, min, max), a JSON mode, timing and plan, and "Copy as tool call".
  - **Indexes**: indexes with their fields and direction, create and drop, and slow filters on this collection that read every record.
  - **Schema**: fields, types, nullability and which index covers each; estimated size; dropping the collection.
- **Performance**: the slow-query log (filter by database, full scans only, newest or slowest, clear), every collection compared by records, estimated size, average record, indexes, fields and slow queries, and the size split between databases.
- **Backups**: the 0.21.0 backups with progress, schedule and space used.
- **Settings**: the app's configuration, realtime capture per AptevaDB database, moving a database between engine components, where data lives, and dropping a database.

Forms replace JSON for new databases, collections (field rows), indexes and records; JSON stays available.

## Tools

- `db_collection_stats` (`database`): per collection the record count, field and index counts, average record size from a 50-record sample, and estimated size (average times count); the database's size on disk. Counts have a 4 s budget per collection and 25 s in all; results are cached 30 s.
- `db_slow_queries_list` (optional `database`, `collection`, `limit` 1–300): recent reads and record writes slower than `slow_query_ms`, newest first, with caller, total and wait time, the filter's fields and operators (never values), rows and the plan. Kept in memory, 300 per project.
- `db_slow_queries_clear`: empties the project's log.
- `db_settings_describe`: the app's effective configuration.

## Settings

`slow_query_ms` (100–5000, default 500).

## Not in this version

- Collection sizes are estimates; storage engines do not report per-collection bytes.
- The slow-query log empties on restart.
- A restore button.
