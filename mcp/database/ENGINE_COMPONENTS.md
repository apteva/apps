# Engine components

Database 0.20.0 can keep some of its databases in separate processes, called engine components. The platform deploys and places each one, so it can run on the same host as Database or on another machine that a runtime backend (Instances) offers. Callers see no change: they call Database with the same tools, names, grants and cursors.

No data format changes. Nothing moves unless an operator moves it.

## Why

Without engine components, one Database process holds every database of the install. All of them share:

- RAM and the page cache, so one large database pushes the others' data out of memory;
- CPU, the native query slots and the read cache;
- the open-handle limit and one machine's disk.

A heavy database slows every other one. Moving the whole app to a bigger machine raises that ceiling but keeps the sharing. Moving one database to its own engine component gives it its own process, and optionally its own machine.

## Platform pieces used

Engine components are Apteva owned components, the same mechanism Composer uses for its renderer:

- Database's manifest declares `engine-1` to `engine-4` under `components:`, with protocol `apteva.database-engine/v1`. A declaration starts nothing.
- A platform admin creates one with `POST /api/apps/installs/<database install>/components/engine-1` and a placement. It can be moved later through `/components/engine-1/placement`.
- Each component is its own managed install: it has its own data directory, deployment, health checks, recovery and upgrades. It runs the release its parent declares.
- Only Database can call it, through `Components().Call`. The server checks ownership and protocol on every call. Database requests `platform.apps.call` for this (from 0.20.1).

The component's binary is `mcp/database/enginehost`, the same `engine` package in its own process. Its manifest is `enginehost/apteva.yaml`. The platform builds it from a sparse checkout of that directory alone, so `enginehost` is a self-contained module that holds the `engine` and `hosting` packages; Database requires it through a local `replace`. The four declarations in `apteva.yaml` are generated from that file and pinned to the release commit; `TestEngineComponentDeclarations` fails if they drift.

## What stays in Database

- MCP and HTTP handlers;
- grants (`database.read`, `write`, `manage`, `watch`) and app access grants;
- scopes and name resolution;
- the registry, which records each database's **home**: empty for Database itself, or an engine component's name;
- `databases_list` and the access operations;
- the dashboard.

Database resolves and authorizes every call before it forwards anything. The engine component trusts the scope and database id it receives.

## What runs in an engine component

The engine component runs everything from opening the database onward: the adapter (SQLite, Pebble or AptevaDB), records, schema, queries, batches, computed collections, read reuse, write locks, native query slots and the realtime feed.

Each database is self-contained: batches and pipelines never cross databases. A database can therefore move without splitting any operation.

The engine component's tools are called by Database only. Errors return inside the result, so codes stay the same as for a local database.

| Tool | Purpose |
|---|---|
| `execute` | Run one validated operation: `{scope, database_id, op, request}` |
| `stats` | List the databases held here, with their sizes |
| `send_begin`, `send_chunk`, `send_finish` | Close a database and stream its files out |
| `receive_begin`, `receive_chunk`, `receive_commit`, `receive_abort` | Accept a database's files, check them and open it |
| `unreceive` | Remove a received copy when the move could not be recorded |

The component starts passive. It opens its databases when Server activates its generation and closes them on drain, so two generations never open the same files. Run standalone, without a deployment identity, it opens at once.

## Using it

- `db_engines_list` lists `local` and each declared engine component: whether it is reachable, and which of the caller's databases it holds with their size. It also reports the caller's recent moves. Other projects' databases are never named or counted.
- `db_database_create {database, adapter, engine}` creates a database directly in an engine component.
- `db_database_move {database, engine}` moves a database to an engine component, or back with `engine: "local"`. The call returns at once with the move's status. `db_engines_list` shows progress, and `db_databases_list` shows `engine` and `moving` for each database.

All three need `database.manage`. Calling apps cannot use them on project databases.

## How a move works

1. Database marks the database `moving`. New calls get `database_moving` (HTTP 503), which is retryable.
2. The source waits for running operations to finish, closes realtime watches, then closes the database.
3. The files of `databases/<id>/` stream to the target in 2 MiB pieces. Each file's SHA-256 is checked when its last piece arrives.
4. The target installs the files, records the cursor key and realtime policy, and opens the database. A damaged copy fails here, not on the first caller.
5. Database records the new home. Only then does the source delete its copy.

A failure at any step leaves the old home and its copy in place, and the database reopens there. A transfer idle for 10 minutes is abandoned on both sides. A restart abandons an unfinished move and removes copies that were already recorded elsewhere.

Moves copy closed files, so they work the same for SQLite, Pebble and AptevaDB. They do not use the platform's state transfer, so its 16 GB cap does not apply. To put a database on another machine, create an empty engine component there and move the database into it.

**Downtime.** The database is unavailable for the length of the copy: for example, minutes for 10 GB at tunnel speeds. Other databases are not affected.

## Realtime

Watch cursors are signed with a per-database key. When a database moves, the key moves with it, so cursors issued before a move resume after it, in either direction. The change history travels with the AptevaDB files.

- `db_changes` is forwarded like any other operation.
- `POST /realtime/watch` on a database held by an engine component is served by Database: it long-polls the component's feed and sends the same `snapshot`, `ready`, `invalidate`, `progress` and `error` frames.

## Cost

A forwarded call adds one platform hop and, for a component on another machine, the network round trip. Results pass through Database once more.

`db_batch` and read batches keep request-heavy pages to one round trip. Measure p50 and p99 of `get`, `find` and a dashboard read batch, local and forwarded, on the target before moving a busy database.

## Limits in 0.20.1

- **Fixed names.** There are four engine component names. Dynamic names need a server change.
- **Offline moves.** The database is closed for the whole copy. Live moves (copy while open, then a short final pass) are the next phase.
- **Backups.** Platform snapshots cover the parent's data directory. An engine component on another host is not in them until the server can fetch its data from the runtime backend.
- **Renames after restore.** After a snapshot restore that remaps scopes, an engine component updates its own copy of a database's scope on the next call for it.
- **Removing a component.** Move its databases out first. Removing a component removes its data directory, and Database does not prevent it. `db_engines_list` shows what each component holds.
