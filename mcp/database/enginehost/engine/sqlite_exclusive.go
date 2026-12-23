package engine

import (
	"context"
	"os"
)

// SQLite readers and the writer proceed together on WAL snapshots, with two
// exceptions where a record write must also exclude reads:
//
//   - Migrating a v1 collection replaces its table, so a point read that has
//     already looked up the old layout would fail.
//   - SQLite can only restart its WAL at a moment without readers. Reads that
//     always overlap would let the file grow without limit.
type exclusiveWrites struct {
	v1       bool // protected by database.writeMu, like walLimit
	wal      string
	walLimit int64
}

// sqliteWALLimit is well above the 40 MiB at which SQLite checkpoints on its
// own, so a write waits for running reads only when they never leave a gap.
var sqliteWALLimit int64 = 128 << 20

func (b *sqliteBackend) needsExclusive() bool { return b.v1 || b.walBytes() > b.walLimit }

func (b *sqliteBackend) walBytes() int64 {
	info, e := os.Stat(b.wal)
	if e != nil {
		return 0
	}
	return info.Size()
}

func (b *sqliteBackend) prepareExclusive() {
	if b.v1 {
		b.findV1()
	}
	if b.walBytes() <= b.walLimit {
		return
	}
	b.truncateWAL()
	// A backup may still be reading. Try again after another limit's growth
	// instead of stopping every read for each write until it ends.
	b.walLimit = b.walBytes() + sqliteWALLimit
}

// truncateWAL moves the WAL into the database file and empties it, or gives up
// at once if another reader holds it.
func (b *sqliteBackend) truncateWAL() {
	ctx := context.Background()
	conn, e := b.db.Conn(ctx)
	if e != nil {
		return
	}
	defer conn.Close()
	if _, e = conn.ExecContext(ctx, `PRAGMA busy_timeout=0`); e != nil {
		return
	}
	_, _ = conn.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	_, _ = conn.ExecContext(ctx, `PRAGMA busy_timeout=5000`)
}

// findV1 notes whether a collection still has the v1 layout.
func (b *sqliteBackend) findV1() {
	e := b.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM __collections WHERE storage_version=1)`).Scan(&b.v1)
	b.v1 = b.v1 || e != nil
}
