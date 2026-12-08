# Database 0.24.0

Database is a provider for the Backup app's App data scope (Backup 0.3.10 or
later). Backup finds the tools by their `io.apteva/backup` tags:

- `db_backup` with `install_wide: true` backs up every database of the install.
- `db_backups_list` with `{id, download: true}` returns that backup and, once
  it is done, a one-time `download_url` to it as a gzip tar with
  `manifest.json` first.
- `db_backup_restore` with `prepare_stream: true` returns a one-time
  `upload_url`. Posting a full backup archive there replaces every database of
  the install while Database keeps running, and returns the restore report.
  The previous data is kept as `database.before-restore-<id>/`.

The new setting `backup_provider_apps` (default `backup`) names the apps
allowed to do this. Agents, the dashboard and other apps get
`permission_denied` for `install_wide`, `download` and `db_backup_restore`.
Project backups are unchanged.

Links use the platform's public URL, which must be HTTPS or HTTP on loopback.

To use it, bind Database to Backup's App data provider role, then add an App
data: database scope. See docs/backups.md, "Backup app".

No data migration.
