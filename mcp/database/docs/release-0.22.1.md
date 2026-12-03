# Database 0.22.1

Dashboard fixes after the first look at a real project.

- **Overview** lists databases as a sortable table (size, collections, records, largest collection) instead of cards.
- **Data** picks the database and collection from a labelled bar at the top instead of a grey side rail, so switching database is explicit. **Settings** uses the same bar.
- The page measures databases one at a time. Measuring three at once queued AptevaDB counts past their 4 s budget, so large collections showed as uncounted.
- `db_collection_stats` no longer caches a measurement in which a count ran out of time; the next call counts again.
- **Performance** has one database filter at the top that applies to the whole tab (slow queries, the numbers above them and the collections compared) and starts on the database chosen elsewhere; and a slow query with no filter shows "all records" rather than "full scan". Full-scan counts only include filtered reads.
- Engine components that are declared but not running show "not running" instead of the raw error.
- Errors from the server show its message instead of only the status code.
