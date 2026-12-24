package engine

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A write that runs out of time must not leave its connection inside the
// transaction: every later write would fail with "database is locked".
func TestSQLiteExpiredWriteLeavesNoLock(t *testing.T) {
	m, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	ctx := context.Background()
	run := func(ctx context.Context, op string, r Request) error {
		r.Database = "d"
		_, e := m.Execute(ctx, "s", op, r)
		return e
	}
	if e := run(ctx, "database_create", Request{}); e != nil {
		t.Fatal(e)
	}
	if e := run(ctx, "collection_create", Request{Collection: "c", Fields: []Field{{Name: "n", Type: "integer"}}}); e != nil {
		t.Fatal(e)
	}
	records := make([]Record, 1000)
	for i := range records {
		records[i] = Record{"n": "1"}
	}
	expired := 0
	for i := 0; i < 60; i++ {
		short, cancel := context.WithTimeout(ctx, time.Duration(200+i*100)*time.Microsecond)
		e := run(short, "insert", Request{Collection: "c", Records: records})
		cancel()
		if errors.Is(e, context.DeadlineExceeded) {
			expired++
		} else if e != nil {
			t.Fatalf("expired write %d: %v", i, e)
		}
		if e = run(ctx, "insert", Request{Collection: "c", Records: records[:1]}); e != nil {
			t.Fatalf("write after %d: %v", i, e)
		}
	}
	if expired == 0 {
		t.Fatal("no write expired")
	}
}
