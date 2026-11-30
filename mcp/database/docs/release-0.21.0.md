# Database 0.21.0

Adds online backups. See [backups.md](backups.md).

## Backups

- New tools `db_backup`, `db_backups_list` and `db_backup_delete`, also served under `/operations/`. A backup copies every database in the project, or one database, while reads and writes continue.
- SQLite is copied with `VACUUM INTO`, Pebble with a checkpoint, and AptevaDB with `BackupWithOptions` from AptevaDB 0.2.0-alpha.26, which limits the read rate and syncs the copy.
- A backup pins each database it copies. `db_database_drop` waits for the pin; moves and cache eviction already wait for any operation.
- Each backup is written to a `.partial` folder and published by writing `manifest.json` last and renaming the folder. A failed or cancelled backup is removed.
- A backup that covers every database in the install includes `control.db`; others carry each database's registry rows and cursor key in `registry.json`.
- Databases held by an engine component or moving are skipped and listed.
- Events `backup.done` and `backup.failed`.
- Dashboard: a **Backups** section with the list, **Back up now** and delete.

## Settings

`backup_dir`, `backup_keep` (default 2), `backup_schedule` (daily, `HH:MM` UTC, off by default) and `backup_max_mb_per_s` (default 100).

## Not in this version

- A restore tool. Restoring is manual and documented in [backups.md](backups.md).
- Backups of databases held by engine components.
