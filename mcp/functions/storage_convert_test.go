package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// legacyStorageFile builds a NONE-mode WAL database with `rows` rows of 4 KiB
// and deletes every other one, leaving free pages a conversion returns.
func legacyStorageFile(t *testing.T, rows int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		"CREATE TABLE function_active_work(kind TEXT, id INTEGER, owner TEXT)",
		"CREATE TABLE function_invocations(id INTEGER PRIMARY KEY, body TEXT)",
		"WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?) INSERT INTO function_invocations SELECT i, hex(randomblob(2048)) FROM n",
		"DELETE FROM function_invocations WHERE id % 2 = 0",
		"PRAGMA wal_checkpoint(TRUNCATE)",
	} {
		args := []any{}
		if strings.Contains(q, "?") {
			args = append(args, rows)
		}
		if _, err = db.Exec(q, args...); err != nil {
			t.Fatal(q, err)
		}
	}
	return path
}

func TestStorageConversionReturnsFreedSpace(t *testing.T) {
	path := legacyStorageFile(t, 4000)
	db, err := openStorageMaintenance(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	before, _ := os.Stat(path)
	if storageScalar(t, db, "PRAGMA auto_vacuum") != 0 || storageScalar(t, db, "PRAGMA freelist_count") == 0 {
		t.Fatal("fixture is not a legacy database with free pages")
	}
	if err = convertStorage(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if got := storageScalar(t, db, "PRAGMA auto_vacuum"); got != 2 {
		t.Fatalf("auto_vacuum=%d, want incremental", got)
	}
	if got := storageScalar(t, db, "SELECT count(*) FROM function_invocations"); got != 2000 {
		t.Fatalf("rows=%d after conversion", got)
	}
	after, _ := os.Stat(path)
	if after.Size() >= before.Size()*3/4 {
		t.Fatalf("file %d -> %d bytes: freed space not returned", before.Size(), after.Size())
	}
	if storageScalar(t, db, "PRAGMA freelist_count") != 0 {
		t.Fatal("free pages left after conversion")
	}
}

func TestStorageConversionWaitsForRunningWork(t *testing.T) {
	path := legacyStorageFile(t, 10)
	db, err := openStorageMaintenance(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("INSERT INTO function_active_work VALUES('invocation',1,'other-runtime')"); err != nil {
		t.Fatal(err)
	}
	if err = convertStorage(context.Background(), db); !errors.Is(err, errConversionActive) {
		t.Fatalf("err=%v, want active work refusal", err)
	}
	if storageScalar(t, db, "PRAGMA auto_vacuum") != 0 {
		t.Fatal("converted while work was running")
	}
}

func TestStorageConversionOverTimeLimitIsRolledBack(t *testing.T) {
	path := legacyStorageFile(t, 20000)
	db, err := openStorageMaintenance(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err = convertStorage(ctx, db); err == nil {
		t.Skip("conversion finished within 20 ms on this machine")
	}
	if got := storageScalar(t, db, "PRAGMA auto_vacuum"); got != 0 {
		t.Fatalf("auto_vacuum=%d after an interrupted conversion", got)
	}
	if got := storageScalar(t, db, "SELECT count(*) FROM function_invocations"); got != 10000 {
		t.Fatalf("rows=%d after an interrupted conversion", got)
	}
	var check string
	if err = db.QueryRow("PRAGMA quick_check").Scan(&check); err != nil || check != "ok" {
		t.Fatalf("quick_check=%q err=%v", check, err)
	}
}

func TestStorageConversionDiskCheck(t *testing.T) {
	dir := t.TempDir()
	if reason := conversionDiskCheck(filepath.Join(dir, "app.db"), 1<<20); reason != "" {
		t.Fatalf("1 MiB copy refused: %s", reason)
	}
	if reason := conversionDiskCheck(filepath.Join(dir, "app.db"), 1<<60); !strings.Contains(reason, "free") {
		t.Fatalf("huge copy allowed: %q", reason)
	}
}

func TestStorageReportHidesConversionThatWillRunByItself(t *testing.T) {
	p := &pool{}
	report := storageReport{AutoVacuum: "none", Alerts: []storageAlert{{"conversion_required", "old"}, {"large_wal", "x"}}}
	p.storageConversion = storageConversion{State: "pending", Reason: "waits for 15 s without calls"}
	p.addStorageRuntimeStatus(&report)
	if len(report.Alerts) != 1 || report.Alerts[0].Code != "large_wal" || report.Conversion == nil || report.Conversion.State != "pending" {
		t.Fatalf("pending conversion: %+v %+v", report.Alerts, report.Conversion)
	}
	report = storageReport{AutoVacuum: "none", Alerts: []storageAlert{{"conversion_required", "old"}}}
	p.storageConversion = storageConversion{State: "blocked", Reason: "needs 4.0 GiB free disk, 1.0 GiB available"}
	p.addStorageRuntimeStatus(&report)
	if len(report.Alerts) != 1 || !strings.Contains(report.Alerts[0].Message, "needs 4.0 GiB free disk") {
		t.Fatalf("blocked conversion: %+v", report.Alerts)
	}
}
