package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// transfer sends database "d" of from to to, up to but not including the commit.
func transfer(t *testing.T, from, to *Manager, damage bool) TransferManifest {
	t.Helper()
	ctx := context.Background()
	mf, e := from.SendBegin(ctx, "p", "d")
	checkErr(t, e)
	checkErr(t, to.ReceiveBegin(ctx, mf, false))
	for _, f := range mf.Files {
		for offset := int64(0); ; {
			c, e := from.SendChunk(mf.Info.ID, f.Path, offset, 1<<20)
			checkErr(t, e)
			checkErr(t, to.ReceiveChunk(mf.Info.ID, c))
			offset += int64(len(c.Data))
			if c.Last {
				break
			}
		}
	}
	if damage {
		checkErr(t, filepath.WalkDir(filepath.Join(to.root, "incoming", mf.Info.ID), func(path string, d os.DirEntry, e error) error {
			if e != nil || d.IsDir() {
				return e
			}
			return os.WriteFile(path, []byte("not a database file, but long enough to be read as a header by every adapter"), 0600)
		}))
	}
	return mf
}

// A copy that cannot be opened fails the move and leaves the receiver as it was.
func TestReceiveCommitRejectsUnopenableCopy(t *testing.T) {
	ctx := context.Background()
	for _, adapter := range adapters {
		t.Run(adapter, func(t *testing.T) {
			from, to := manager(t), manager(t)
			itemsDatabase(t, from, "d", adapter)
			mf := transfer(t, from, to, true)
			if _, e := to.ReceiveCommit(ctx, mf.Info.ID); e == nil {
				t.Fatal("installed a damaged copy")
			}
			for _, table := range []string{"databases", "keys", "realtime"} {
				var n int
				checkErr(t, to.registry.QueryRow(`SELECT count(*) FROM `+table).Scan(&n))
				if n != 0 {
					t.Errorf("%d rows left in %s", n, table)
				}
			}
			if _, e := os.Stat(filepath.Join(to.root, "databases", mf.Info.ID)); !os.IsNotExist(e) {
				t.Error("files left behind", e)
			}
			checkErr(t, from.SendFinish(ctx, mf.Info.ID, false, ""))
			checkErr(t, getItem(from, "d"))

			mf = transfer(t, from, to, false)
			info, e := to.ReceiveCommit(ctx, mf.Info.ID)
			checkErr(t, e)
			if info.ID != mf.Info.ID || info.Name != "d" || info.Adapter != adapter {
				t.Fatal(info)
			}
			checkErr(t, getItem(to, "d"))
		})
	}
}

// The handle limit applies to a received database before it is recorded.
func TestReceiveCommitWithoutRoomKeepsRegistry(t *testing.T) {
	ctx := context.Background()
	from, to := manager(t), resourceManager(t, 1)
	itemsDatabase(t, from, "d", "aptevadb")
	itemsDatabase(t, to, "pinned", "aptevadb")
	mf := transfer(t, from, to, false)
	finish := holdRead(t, to, "pinned")
	defer finish()
	_, e := to.ReceiveCommit(ctx, mf.Info.ID)
	expectCode(t, e, "resource_limit")
	expectCode(t, getItem(to, "d"), "not_found")
}
