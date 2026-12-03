# Database 0.23.0

Two widgets for a project's Home.

- **Database health** (suggested): databases, size on disk, last backup and slow queries in the last 24 h; what needs attention (no backup, a failed or week-old backup, a database moving, a stopped engine, slow queries that read every record), each with a link to the right tab; and the largest databases. It uses only quick calls (no record counting) and refreshes on `backup.done` / `backup.failed` and every minute. Setting: show or hide the attention list.
- **Slow queries**: the latest slow queries with database and collection, filter shape (field names, never values), plan and duration, under a line with the 24 h count, the slowest and how many read every record. A database picker and a "Full scans only" box sit in the widget; settings pick the defaults and how many rows (5-20). Rows open the Performance tab on that database. The slow log is in memory, so it is empty after the app restarts.
- Both widgets are project-only: each Database install holds one project's data, so they are not offered on the All projects Home.
- The Database page opens on the tab and database a link asks for (`?tab=performance&database=crm`).
- The Overview, Performance and Indexes views and the widgets share one set of attention and full-scan rules.
