package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// holdRead keeps a read running on a database until the returned function ends it.
func holdRead(t *testing.T, m *Manager, name string) (finish func()) {
	t.Helper()
	d, release, e := m.acquireDatabase(context.Background(), "p", name, "", false)
	checkErr(t, e)
	d.mu.RLock()
	var once sync.Once
	return func() { once.Do(func() { d.mu.RUnlock(); release() }) }
}

func itemsDatabase(t *testing.T, m *Manager, name, adapter string) {
	t.Helper()
	call(t, m, "p", "database_create", Request{Database: name, Adapter: adapter})
	call(t, m, "p", "collection_create", Request{Database: name, Collection: "items", Fields: []Field{{"id", "text", false}, {"v", "text", true}}})
	call(t, m, "p", "insert", Request{Database: name, Collection: "items", Records: []Record{{"id": "a", "v": "1"}}})
}

func getItem(m *Manager, name string) error {
	v, e := m.Execute(context.Background(), "p", "get", Request{Database: name, Collection: "items", Key: Record{"id": "a"}})
	if e == nil && v.(map[string]any)["found"] != true {
		e = errors.New("record missing")
	}
	return e
}

// An operation that needs one database to itself waits for its reads without
// stopping calls on other databases.
func TestExclusiveOperationsLeaveOtherDatabasesAvailable(t *testing.T) {
	enabled := true
	for name, r := range map[string]Request{
		"database_drop":      {Database: "busy", Confirm: true},
		"realtime_configure": {Database: "busy", Enabled: &enabled},
	} {
		t.Run(name, func(t *testing.T) {
			m := manager(t)
			itemsDatabase(t, m, "busy", "aptevadb")
			itemsDatabase(t, m, "other", "sqlite")
			finish := holdRead(t, m, "busy")
			defer finish()
			done := make(chan error, 1)
			go func() { _, e := m.Execute(context.Background(), "p", name, r); done <- e }()
			time.Sleep(50 * time.Millisecond)
			within(t, 2*time.Second, "read of another database", func() error { return getItem(m, "other") })
			within(t, 2*time.Second, "open of another database", func() error {
				_, e := m.Execute(context.Background(), "p", "database_create", Request{Database: "new"})
				return e
			})
			select {
			case e := <-done:
				t.Fatalf("%s did not wait for the read: %v", name, e)
			default:
			}
			finish()
			checkErr(t, <-done)
			if name == "database_drop" {
				expectCode(t, getItem(m, "busy"), "not_found")
			} else {
				checkErr(t, getItem(m, "busy"))
			}
		})
	}
}

func TestConcurrentDropsMoveAndClose(t *testing.T) {
	for range 10 {
		m, e := Open(t.TempDir())
		checkErr(t, e)
		itemsDatabase(t, m, "d", "pebble")
		finish := holdRead(t, m, "d")
		var dropped, other atomic.Int32
		var wg sync.WaitGroup
		for range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, e := m.Execute(context.Background(), "p", "database_drop", Request{Database: "d", Confirm: true}); e == nil {
					dropped.Add(1)
				} else {
					other.Add(1)
				}
			}()
		}
		moved := make(chan error, 1)
		time.Sleep(5 * time.Millisecond)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, e := m.SendBegin(ctx, "p", "d")
			moved <- e
		}()
		time.Sleep(5 * time.Millisecond)
		finish()
		within(t, 10*time.Second, "drops", func() error { wg.Wait(); return nil })
		if dropped.Load() != 1 {
			t.Fatalf("%d drops succeeded, %d failed", dropped.Load(), other.Load())
		}
		expectCode(t, <-moved, "not_found")
		within(t, 10*time.Second, "close", m.Close)
		left, e := os.ReadDir(filepath.Join(m.root, "databases"))
		checkErr(t, e)
		if len(left) != 0 {
			t.Fatal("a drop left files behind", left)
		}
	}
}

// Closing waits for a drop that is still removing files.
func TestCloseRacesOperations(t *testing.T) {
	for range 5 {
		m, e := Open(t.TempDir())
		checkErr(t, e)
		enabled := true
		itemsDatabase(t, m, "a", "aptevadb")
		itemsDatabase(t, m, "b", "sqlite")
		var wg sync.WaitGroup
		for _, op := range []func(){
			func() {
				_, _ = m.Execute(context.Background(), "p", "realtime_configure", Request{Database: "a", Enabled: &enabled})
			},
			func() {
				_, _ = m.Execute(context.Background(), "p", "database_drop", Request{Database: "b", Confirm: true})
			},
			func() { _ = getItem(m, "a") },
			func() { _ = m.Close() },
		} {
			wg.Add(1)
			go func() { defer wg.Done(); op() }()
		}
		within(t, 10*time.Second, "close", func() error { wg.Wait(); return m.Close() })
	}
}

func TestRealtimeConfigureWaitsForBackup(t *testing.T) {
	m := manager(t)
	itemsDatabase(t, m, "d", "aptevadb")
	pin, e := m.PinForBackup(context.Background(), "p", "d")
	checkErr(t, e)
	defer pin.Release()
	enabled := true
	configure := func(ctx context.Context) error {
		_, e := m.Execute(ctx, "p", "realtime_configure", Request{Database: "d", Enabled: &enabled})
		return e
	}
	short, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if e := configure(short); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("configure during a backup: %v", e)
	}
	done := make(chan error, 1)
	go func() { done <- configure(context.Background()) }()
	time.Sleep(100 * time.Millisecond)
	checkErr(t, getItem(m, "d"))
	checkErr(t, pin.Copy(context.Background(), filepath.Join(t.TempDir(), "copy"), BackupOptions{}))
	select {
	case e := <-done:
		t.Fatalf("realtime replaced the backend during a backup: %v", e)
	default:
	}
	pin.Release()
	checkErr(t, <-done)
	checkErr(t, getItem(m, "d"))
}

// A backend that refuses work after an uncertain commit is reopened by a later
// call instead of failing until the app restarts.
func TestFailedBackendIsReopened(t *testing.T) {
	for _, adapter := range []string{"pebble", "aptevadb"} {
		t.Run(adapter, func(t *testing.T) {
			m := manager(t)
			itemsDatabase(t, m, "d", adapter)
			d, e := m.resolve(context.Background(), "p", "d", "", false)
			checkErr(t, e)
			finish := holdRead(t, m, "d")
			switch b := d.backend.(type) {
			case *pebbleBackend:
				b.poison(fail("storage_error", "uncertain commit"))
			case *aptevaBackend:
				b.poison(errors.New("uncertain commit"))
			}
			// It is not replaced under an operation that still uses it.
			for range 3 {
				expectCode(t, getItem(m, "d"), "storage_error")
			}
			finish()
			checkErr(t, getItem(m, "d"))
			call(t, m, "p", "insert", Request{Database: "d", Collection: "items", Records: []Record{{"id": "b"}}})
			if next, e := m.resolve(context.Background(), "p", "d", "", false); e != nil || next == d {
				t.Fatal("kept the failed handle", e)
			}
		})
	}
}

func TestRealtimeReopenFailureRecovers(t *testing.T) {
	m := manager(t)
	itemsDatabase(t, m, "d", "aptevadb")
	d, e := m.resolve(context.Background(), "p", "d", "", false)
	checkErr(t, e)
	path := filepath.Join(m.root, "databases", d.info.ID, "aptevadb")
	info, e := os.Stat(path)
	checkErr(t, e)
	checkErr(t, os.Chmod(path, 0))
	enabled := true
	_, e = m.Execute(context.Background(), "p", "realtime_configure", Request{Database: "d", Enabled: &enabled})
	checkErr(t, os.Chmod(path, info.Mode().Perm()))
	if e == nil {
		t.Skip("permissions do not stop this user from opening files")
	}
	checkErr(t, getItem(m, "d"))
	// The stored policy applies, as after a restart.
	v := call(t, m, "p", "realtime_describe", Request{Database: "d"}).(map[string]any)
	if v["enabled"] != true {
		t.Fatal(v)
	}
}
