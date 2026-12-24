package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

func TestEnginesListNamesOnlyTheScopesDatabases(t *testing.T) {
	a := testApp(t)
	for _, p := range []string{"p1", "p2"} {
		if _, e := a.run(context.Background(), scope(p, nil), "database_create", engine.Request{Database: "of_" + p}); e != nil {
			t.Fatal(e)
		}
	}
	out, e := a.run(context.Background(), scope("p1", nil), "engines_list", engine.Request{})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), "of_p1") || strings.Contains(string(b), "p2") {
		t.Fatalf("p1 sees %s", b)
	}
}

func TestInstallWideBackupIsShownToEachProject(t *testing.T) {
	f := newBackupFixture(t, 2, 0)
	f.seed(t, "p1", "mine", "sqlite", 10)
	f.seed(t, "p2", "theirs", "sqlite", 10)
	info, err := f.a.backups.start(context.Background(), "", "", "scheduled")
	if err != nil {
		t.Fatal(err)
	}
	done := func() bool {
		f.a.backups.mu.Lock()
		defer f.a.backups.mu.Unlock()
		return f.a.backups.running == nil
	}
	for deadline := time.Now().Add(20 * time.Second); !done(); {
		if time.Now().After(deadline) {
			t.Fatal("backup did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	list := f.a.backups.list("p1")
	if len(list) != 1 || !list[0].InstallWide || len(list[0].Databases) != 1 || list[0].Databases[0].Name != "mine" || list[0].Bytes != list[0].Databases[0].Bytes {
		t.Fatalf("p1 sees %+v", list)
	}
	if b, _ := json.Marshal(list); strings.Contains(string(b), "theirs") {
		t.Fatalf("p1 sees p2's database: %s", b)
	}
	if other := f.a.backups.list("p3"); len(other) != 0 {
		t.Fatalf("p3 sees %+v", other)
	}
	if whole := f.a.backups.list(""); len(whole) != 1 || whole[0].InstallWide || len(whole[0].Databases) != 2 {
		t.Fatalf("the Backup app sees %+v", whole)
	}
	var known *engine.Error
	if _, err = f.try("p1", "backup_delete", map[string]any{"id": info.ID, "confirm": true}); !errors.As(err, &known) || known.Code != "permission_denied" {
		t.Fatalf("delete: %v", err)
	}
	f.a.backups.mu.Lock()
	f.a.backups.lastFailed[""] = backupInfo{ID: "29990101T000000Z-000000", State: "failed", Error: "theirs: disk full"}
	f.a.backups.mu.Unlock()
	if list = f.a.backups.list("p1"); len(list) != 2 || list[0].State != "failed" || strings.Contains(list[0].Error, "theirs") {
		t.Fatalf("after a failure p1 sees %+v", list)
	}
}

func TestStatsFollowSchemaChanges(t *testing.T) {
	a := testApp(t)
	sc := scope("p", nil)
	do := func(op string, r engine.Request) any {
		t.Helper()
		out, e := a.run(context.Background(), sc, op, r)
		if e != nil {
			t.Fatal(op, e)
		}
		return out
	}
	fields := []engine.Field{{Name: "n", Type: "integer"}}
	do("database_create", engine.Request{Database: "d"})
	do("collection_create", engine.Request{Database: "d", Collection: "one", Fields: fields})
	if n := len(do("collection_stats", engine.Request{Database: "d"}).(databaseStats).Collections); n != 1 {
		t.Fatal(n)
	}
	do("collection_create", engine.Request{Database: "d", Collection: "two", Fields: fields})
	stats := do("collection_stats", engine.Request{Database: "d"}).(databaseStats)
	if len(stats.Collections) != 2 || stats.Bytes == nil || *stats.Bytes == 0 {
		t.Fatalf("%+v", stats)
	}
}

func TestGrowingOperationsGetTimeToFinish(t *testing.T) {
	for _, op := range []string{"collection_stats", "collection_drop", "database_drop", "index_drop", "backup_delete"} {
		if d, e := engine.OperationTimeout(op, 0); e != nil || d < statsTotalTimeout {
			t.Errorf("%s: %v, %v", op, d, e)
		}
	}
	if d, _ := engine.OperationTimeout("insert", 0); d != 2*time.Second {
		t.Errorf("insert: %v", d)
	}
}

func TestExpiredWriteReportsTheDeadline(t *testing.T) {
	a := testApp(t)
	sc := scope("p", nil)
	ctx := context.Background()
	if _, e := a.run(ctx, sc, "database_create", engine.Request{Database: "d"}); e != nil {
		t.Fatal(e)
	}
	if _, e := a.run(ctx, sc, "collection_create", engine.Request{Database: "d", Collection: "c", Fields: []engine.Field{{Name: "n", Type: "integer"}}}); e != nil {
		t.Fatal(e)
	}
	records := make([]engine.Record, 1000)
	for i := range records {
		records[i] = engine.Record{"n": "1"}
	}
	for ms := 1; ms <= 6; ms++ {
		short, cancel := context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
		_, e := a.run(short, sc, "insert", engine.Request{Database: "d", Collection: "c", Records: records})
		cancel()
		var known *engine.Error
		if e != nil && (!errors.As(e, &known) || known.Code != "resource_limit") {
			t.Fatalf("%d ms: %v", ms, e)
		}
	}
}
