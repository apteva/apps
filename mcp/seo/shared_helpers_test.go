package main

import (
	"database/sql"
	"path/filepath"
	"sort"
	"testing"
)

func hostIDForDomain(t testing.TB, db *sql.DB, domainID int64) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRow(`SELECT host_id FROM domains WHERE id = ?`, domainID).Scan(&id); err != nil {
		t.Fatalf("host for domain %d: %v", domainID, err)
	}
	return id
}

func termIDForKeyword(t testing.TB, db *sql.DB, keywordID int64) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRow(`SELECT term_id FROM keywords WHERE id = ?`, keywordID).Scan(&id); err != nil {
		t.Fatalf("term for keyword %d: %v", keywordID, err)
	}
	return id
}

// newSEOTestDBThrough applies migrations up to and including the one whose
// file name starts with last (e.g. "011"), for tests that seed the old
// shape and then migrate.
func newSEOTestDBThrough(t testing.TB, last string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	for _, m := range seoMigrationFiles(t) {
		if filepath.Base(m)[:3] > last {
			break
		}
		applySEOMigration(t, db, m)
	}
	return db
}

// migrateSEOTestDBAfter applies every migration newer than after.
func migrateSEOTestDBAfter(t testing.TB, db *sql.DB, after string) {
	t.Helper()
	for _, m := range seoMigrationFiles(t) {
		if filepath.Base(m)[:3] > after {
			applySEOMigration(t, db, m)
		}
	}
}

func seoMigrationFiles(t testing.TB) []string {
	t.Helper()
	all, err := filepath.Glob("migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(all)
	return all
}
