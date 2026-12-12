# Telephony 0.37.0

- Waiting callers refresh every five seconds. Queue settings and daily reports refresh once per minute and after saves. Hidden tabs pause administrative refreshes. The live call feed stays active.
- Panels share a per-project 24-hour report for up to 30 seconds. Counts can lag by the refresh interval plus snapshot age. Tools, custom ranges and the live waiting list remain uncached.
- Queue-specific statistics filter at the database and use an additional project, queue and time index. Computing waiting counts no longer requires a full scan for each queue.
- Forwarding setup checks owner and parent in a single query with a brief retry interval for early media. The attached media path stays in memory. Socket health checks read only call status.
- The calls clock updates once per minute for idle history and pauses when hidden. The active call clock still updates every second.

Database migration 081 adds an index and leaves stored call and queue records intact.
