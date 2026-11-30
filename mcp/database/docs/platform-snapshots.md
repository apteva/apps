# Platform snapshots and Database: hand-off for apteva-server

Status: proposal for the server team. Database 0.21.0 does not depend on it.

## Problem

The platform snapshot (`server/recovery_v2.go`) walks `cacheDir/<app>/data/<install id>/` for every app install. For Database that folder holds:

```
database/                 live engine root
  control.db              SQLite
  databases/<id>/data.sqlite     SQLite
  databases/<id>/pebble/...      Pebble files, changing
  databases/<id>/aptevadb/...    AptevaDB files, changing
backups/                  Database 0.21.0 backups (default backup_dir)
  <id>/manifest.json ...  finished, immutable
  <id>.partial/           in progress
```

Today:

1. SQLite files are captured online (`onlineBackupPath`), which is consistent.
2. Pebble and AptevaDB files are streamed raw while the databases are open. A restored copy can be torn: files from different moments, or a half-written segment. AptevaDB recovers to its last checkpoint at best; Pebble may refuse to open.
3. `backups/` is copied whole, so a snapshot carries every kept backup as well as the live files, two or three times the data.
4. A `.partial` folder can be captured mid-write.

## Proposal

Let an app declare which parts of its data folder a snapshot takes, in `apteva.yaml`:

```yaml
snapshot:
  exclude: [database]            # live files; never read raw
  newest_of:                     # include only the newest finished child
    - path: backups
      require: manifest.json     # a child counts only when this file exists
```

Server behaviour:

- `exclude` paths are skipped and listed in `manifest.Excluded`, the same way `.apteva-backup-destination` folders are today.
- For each `newest_of` entry, list the children of `path` that contain `require`, take the newest by name (Database ids sort by UTC time), and include only that child. Children without `require` (such as `*.partial`) are skipped.
- If `newest_of` finds no finished child, the snapshot records a warning for that install ("no finished backup in backups/"). Whether that fails the snapshot is the server team's call; Database would prefer a warning.
- Apps without a `snapshot:` block keep today's behaviour.

## Restore side

On a platform restore, Database receives `backups/<id>/` and no `database/`. Two options, either is fine for Database:

- **A. App-side.** On mount, if `database/` is missing and `backups/` holds a full backup, Database rebuilds `database/` from it (the manual steps in [backups.md](backups.md)). This needs no further server work; Database would add it in a later version.
- **B. Server-side.** The manifest declares a restore mapping. More general, more server work.

We suggest A.

## Optional: snapshot on demand

Better still, the platform asks the app for a fresh backup before it snapshots: a `POST /snapshot/prepare` hook on the sidecar returning the folder to include once ready, with a timeout. Database already has the backup engine behind `db_backup`. This can come later; the manifest block above is enough for consistent snapshots as long as `backup_schedule` is on.

## Until then

Operators keep `backup_schedule` on and put `backup_dir` on a disk that is backed up outside the platform. Setting `backup_dir` outside the data folder also keeps backups out of the platform snapshot; adding a `.apteva-backup-destination` file to the default `backups/` folder does the same.
