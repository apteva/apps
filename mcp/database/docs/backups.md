# Backups

Database 0.21.0 copies databases while they stay in use. Reads, writes and schema changes continue during a backup; each database's copy is one consistent point in time.

## Taking a backup

- `db_backup` starts a backup of every database in the caller's project and returns at once with `state: "running"`. Pass `database` to copy one database. `label` is an optional note shown in the list.
- `db_backups_list` returns `{backups, dir, keep, schedule}`. A running backup reports `bytesDone` against `bytesEstimate`.
- `db_backup_delete` deletes one finished backup and needs `confirm: true`.
- The dashboard's **Backups** button shows the list, a **Back up now** button and delete.
- The same operations are served at `POST /operations/backup`, `/operations/backups_list` and `/operations/backup_delete`, with the `X-Apteva-Project-ID` header.

Only one backup runs at a time; another request gets `backup_busy`. Backups belong to the project; calling apps' private scopes cannot start, list or delete them. An install-wide or scheduled backup that also covers other projects is listed to each project with `installWide: true`, showing only that project's databases and their size; no project can delete it.

When a backup finishes, Database publishes `backup.done` with its id, kind, size, databases and skipped databases. When it fails or is cancelled, it publishes `backup.failed` with the error, and the partial copy is removed.

## Settings

| Setting | Default | Meaning |
|---|---|---|
| `backup_dir` | `backups/` in the app's data folder | Absolute folder for backups. It must not be inside the live `database/` folder. A separate disk protects against losing the disk the databases are on. |
| `backup_keep` | 2 | Finished backups kept per project. Older ones are deleted after each new backup. |
| `backup_schedule` | off | `HH:MM` in UTC for a daily backup of every database in the install. A run missed while the app was down is not made up. |
| `backup_max_mb_per_s` | 100 | Read rate limit for AptevaDB copies, in MiB/s, so live queries keep their disk. 0 means no limit. SQLite and Pebble copies are not rate-limited. |

Before it starts, a backup checks for free space: 1.2 times the live size in `backup_dir`, and for AptevaDB databases also 0.2 times their size in the live folder for the snapshot the copy reads from.

## What a backup holds

Each backup is a folder in `backup_dir`, named `<UTC time>-<random>`, for example `20261130T033000Z-3fa2c1`:

```
20261130T033000Z-3fa2c1/
  manifest.json             id, kind, versions, times, sizes, databases, skipped
  control.db                full backups only
  databases/<id>/
    registry.json           the database's registry row, grants, realtime policy and cursor key
    data.sqlite | pebble/ | aptevadb/
```

- SQLite databases are copied with `VACUUM INTO`, Pebble with a checkpoint, and AptevaDB with `BackupWithOptions` (AptevaDB 0.2.0-alpha.26), which writes a compact copy from a snapshot. Every file and folder is synced before the manifest is written.
- A backup is written to `<id>.partial` and renamed when `manifest.json` is in place. A folder without a manifest is not a backup. Partial folders left by a crash are removed at the next start.
- **Full** backups include `control.db`, which holds every database, grant, setting and cursor key of the install. A backup is full when it covers every database the install stores: a backup of all databases in a project that owns every database, or a scheduled backup. Otherwise the backup is a **project** backup and has no `control.db`; its `registry.json` files hold what one database needs.
- Databases held by an engine component or in the middle of a move are skipped and listed under `skipped`. Back them up after they move back, or from the component's own host.
- A backup holds a pin on each database while copying it. Moves and cache eviction wait for the pin, and `db_database_drop` waits until the copy of that database ends.

## Restoring

Restoring is a manual operation in this version. It replaces the live data, so stop Database first.

**From a full backup** (the whole install):

1. Stop the Database app.
2. Move the live `database/` folder in the app's data folder aside, for example to `database.before-restore/`.
3. Create a new `database/` folder with a `databases/` folder inside it.
4. Copy `control.db` from the backup into `database/`.
5. For each `databases/<id>/` in the backup, copy its contents except `registry.json` into `database/databases/<id>/`.
6. Start Database. Check the databases, then remove `database.before-restore/`.

Databases created after the backup are gone after the restore. Cursors issued before the backup stay valid, because the cursor keys are in `control.db`.

**From a project backup** (one database): `registry.json` carries the database's registry row, grants, realtime policy and cursor key, and the data folder can be copied into `databases/<id>/`. Restoring it into a running install needs the registry rows written into `control.db`, which no tool does yet. Restore a single database from a full backup, or ask for help.

A full backup can also be restored without stopping Database, through the Backup app (next section).

## Backup app

Database 0.24.0 is a provider for the Backup app's **App data** scope. Backup finds the tools by their tags in `apteva.yaml`:

| Tool | Tag | Backup sends |
|---|---|---|
| `db_backup` | `io.apteva/backup: start` | `{install_wide: true}` |
| `db_backups_list` | `io.apteva/backup: status` | `{id, download: true}` |
| `db_backup_restore` | `io.apteva/backup: restore` | `{install_wide: true, prepare_stream: true}` |

1. `db_backup` with `install_wide` starts a backup of every database of the install and returns `{id, state: "running"}`. When the install stores only local databases, it is a full backup with `control.db`.
2. Backup asks `db_backups_list` for that id every few seconds. While it runs, `bytesDone` grows. When `state` is `done`, the reply carries `download_url`: a one-time link, valid for one hour, to the backup folder as a gzip tar with `manifest.json` first, at its root.
3. To restore, `db_backup_restore` returns a one-time `upload_url`. Backup POSTs the archive there. Database:
   - unpacks it into `restore-<id>/` in the data folder and checks it: a finished full backup, with `control.db` and every listed database, and no paths outside the archive;
   - moves the backup to this project if it was taken in another project (as a platform snapshot restore does);
   - waits for running operations to finish, closes the databases, moves the live `database/` folder aside as `database.before-restore-<id>/`, puts the restored one in its place and opens it. If it does not open, the previous folder comes back and the restore fails;
   - answers with the restore report.

   During the swap, new operations get `database_unavailable` (retryable), and open realtime watches end; clients reconnect. A restore is refused while a backup or a database move runs.

The report has `status` (`ok`, or `error` when something did not come back), `backup_id`, `databases`, `previous_data`, `partial_failure` and `failures`. Databases the backup skipped (held by an engine component, or moving) are listed as failures. Databases held by an engine component keep their data there. Databases created after the backup are gone.

The previous data stays in `database.before-restore-<id>/` until the next restore replaces it. Delete it once the restored data is checked.

**Who may call them.** Backup calls Database as an app. The setting `backup_provider_apps` (default `backup`) names the apps that may start install-wide backups, download them and restore. Any other caller, agents and the dashboard included, gets `permission_denied` for `install_wide`, `download` and `db_backup_restore`; the project backups above are unchanged. An empty setting allows no app.

**Links.** They use the platform's public URL (`/api/apps/database/backup-transfers/<token>`), which must be HTTPS or loopback HTTP. Without a public URL they point at this app's own port on 127.0.0.1, which only works when Backup runs on the same host. A link works once and expires after an hour; the token is its only credential.

In Backup, bind Database to the **App data provider** role, then add an **App data: database** scope.

## Platform snapshots

Database's live files are not copied by the platform's app snapshot in a consistent way: the snapshot reads AptevaDB and Pebble files raw while they change. Until the platform copies only the newest finished folder in `backups/`, keep a schedule on and keep `backup_dir` on a disk you back up.
