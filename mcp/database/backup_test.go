package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

type recordedEvent struct {
	topic, project string
	data           any
}

type backupFixture struct {
	a      *App
	data   string
	mu     sync.Mutex
	events []recordedEvent
}

func newBackupFixture(t *testing.T, keep int, rate int64) *backupFixture {
	t.Helper()
	data := t.TempDir()
	root := filepath.Join(data, "database")
	m, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	f := &backupFixture{data: data}
	settings := backupSettings{dir: filepath.Join(data, "backups"), keep: keep, rate: rate}
	b, err := newBackups(settings, root, m, nil, func(topic, project string, v any) {
		f.mu.Lock()
		f.events = append(f.events, recordedEvent{topic, project, v})
		f.mu.Unlock()
	}, "0.21.0-test")
	if err != nil {
		t.Fatal(err)
	}
	f.a = &App{manager: m, backups: b}
	t.Cleanup(func() { b.close(); m.Close() })
	return f
}

func (f *backupFixture) call(t *testing.T, project, op string, args map[string]any) any {
	t.Helper()
	out, err := f.try(project, op, args)
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return out
}

func (f *backupFixture) try(project, op string, args map[string]any) (any, error) {
	s := toolSpec{op: op}
	for _, x := range specs {
		if x.op == op {
			s = x
		}
	}
	r, err := parseArgs(args, s)
	if err != nil {
		return nil, err
	}
	return f.a.run(context.Background(), scope(project, nil), op, r)
}

func (f *backupFixture) seed(t *testing.T, project, name, adapter string, rows int) {
	t.Helper()
	f.call(t, project, "database_create", map[string]any{"database": name, "adapter": adapter})
	f.call(t, project, "collection_create", map[string]any{"database": name, "collection": "items", "fields": []any{map[string]any{"name": "n", "type": "integer"}, map[string]any{"name": "label", "type": "text"}}})
	for start := 0; start < rows; start += 500 {
		records := []any{}
		for i := start; i < start+500 && i < rows; i++ {
			records = append(records, map[string]any{"n": fmt.Sprint(i), "label": strings.Repeat("x", 200)})
		}
		f.call(t, project, "insert", map[string]any{"database": name, "collection": "items", "records": records})
	}
}

func (f *backupFixture) count(t *testing.T, project, name string) int64 {
	t.Helper()
	return countIn(t, f.a, project, name)
}

func countIn(t *testing.T, a *App, project, name string) int64 {
	t.Helper()
	out, err := a.run(context.Background(), scope(project, nil), "count", engine.Request{Database: name, Collection: "items"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	var c struct {
		Count json.Number `json:"count"`
	}
	if err = json.Unmarshal(b, &c); err != nil {
		t.Fatal(string(b), err)
	}
	n, _ := c.Count.Int64()
	return n
}

// wait returns the newest backup once nothing is running.
func (f *backupFixture) wait(t *testing.T, project string) backupInfo {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		list := f.a.backups.list(project)
		if len(list) > 0 && list[0].State != "running" {
			return list[0]
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("backup did not finish")
	return backupInfo{}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// restore follows docs/backups.md: control.db and databases/ go into a new
// engine root; manifest.json and registry.json stay out.
func restore(t *testing.T, backupDir string) *App {
	t.Helper()
	root := filepath.Join(t.TempDir(), "database")
	if err := os.MkdirAll(filepath.Join(root, "databases"), 0700); err != nil {
		t.Fatal(err)
	}
	copyTree(t, filepath.Join(backupDir, "control.db"), filepath.Join(root, "control.db"))
	entries, err := os.ReadDir(filepath.Join(backupDir, "databases"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		src := filepath.Join(backupDir, "databases", e.Name())
		dst := filepath.Join(root, "databases", e.Name())
		if err = os.MkdirAll(dst, 0700); err != nil {
			t.Fatal(err)
		}
		inner, _ := os.ReadDir(src)
		for _, x := range inner {
			if x.Name() == "registry.json" {
				continue
			}
			copyTree(t, filepath.Join(src, x.Name()), filepath.Join(dst, x.Name()))
		}
	}
	m, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	return &App{manager: m}
}

func TestBackupEachAdapterDuringWritesRestores(t *testing.T) {
	f := newBackupFixture(t, 2, 0)
	adapters := []string{"sqlite", "pebble", "aptevadb"}
	for _, ad := range adapters {
		f.seed(t, "p1", ad+"_db", ad, 2000)
	}
	f.call(t, "p1", "access_grant", map[string]any{"database": "sqlite_db", "app": "crm", "access": "read"})
	before := map[string]int64{}
	for _, ad := range adapters {
		before[ad] = f.count(t, "p1", ad+"_db")
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for _, ad := range adapters {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := f.try("p1", "insert", map[string]any{"database": name, "collection": "items", "records": []any{map[string]any{"n": fmt.Sprint(100000 + i), "label": "live"}}}); err != nil {
					t.Error(err)
					return
				}
			}
		}(ad + "_db")
	}
	started := f.call(t, "p1", "backup", map[string]any{"label": "during writes"}).(backupInfo)
	if started.State != "running" || started.Kind != backupKindFull {
		t.Fatalf("started = %+v", started)
	}
	done := f.wait(t, "p1")
	close(stop)
	wg.Wait()
	if done.State != "done" || done.ID != started.ID || len(done.Databases) != 3 || done.Label != "during writes" {
		t.Fatalf("backup = %+v", done)
	}
	after := map[string]int64{}
	for _, ad := range adapters {
		after[ad] = f.count(t, "p1", ad+"_db")
	}
	dir := filepath.Join(f.data, "backups", done.ID)
	for _, name := range []string{"control.db", "manifest.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	restored := restore(t, dir)
	for _, ad := range adapters {
		n := countIn(t, restored, "p1", ad+"_db")
		if n < before[ad] || n > after[ad] {
			t.Fatalf("%s restored %d rows; live had %d before and %d after", ad, n, before[ad], after[ad])
		}
	}
	grants, err := restored.run(context.Background(), scope("p1", nil), "access_list", engine.Request{Database: "sqlite_db"})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(grants); !strings.Contains(string(b), "crm") {
		t.Fatalf("grants after restore: %s", b)
	}
	if len(f.events) != 1 || f.events[0].topic != "backup.done" || f.events[0].project != "p1" {
		t.Fatalf("events = %+v", f.events)
	}
}

func TestProjectBackupLeavesOtherScopesOut(t *testing.T) {
	f := newBackupFixture(t, 2, 0)
	f.seed(t, "p1", "mine", "sqlite", 10)
	f.seed(t, "p2", "theirs", "sqlite", 10)
	f.call(t, "p1", "backup", nil)
	done := f.wait(t, "p1")
	if done.Kind != backupKindProject || len(done.Databases) != 1 || done.Databases[0].Name != "mine" {
		t.Fatalf("backup = %+v", done)
	}
	dir := filepath.Join(f.data, "backups", done.ID)
	if _, err := os.Stat(filepath.Join(dir, "control.db")); !os.IsNotExist(err) {
		t.Fatalf("a project backup carries control.db: %v", err)
	}
	if list := f.a.backups.list("p2"); len(list) != 0 {
		t.Fatalf("p2 sees %+v", list)
	}
	if _, err := f.try("p2", "backup_delete", map[string]any{"id": done.ID, "confirm": true}); err == nil {
		t.Fatal("p2 deleted p1's backup")
	}
	var rows engine.RegistryRows
	data, err := os.ReadFile(filepath.Join(dir, "databases", done.Databases[0].ID, "registry.json"))
	if err != nil || json.Unmarshal(data, &rows) != nil || rows.Database.Name != "mine" || len(rows.Key) != 32 {
		t.Fatalf("registry.json = %s, %v", data, err)
	}
	// One database by name.
	f.call(t, "p1", "backup", map[string]any{"database": "mine"})
	if one := f.wait(t, "p1"); one.Kind != backupKindProject || len(one.Databases) != 1 {
		t.Fatalf("single backup = %+v", one)
	}
	if _, err := f.try("p1", "backup", map[string]any{"database": "theirs"}); err == nil {
		t.Fatal("p1 backed up p2's database")
	}
}

func TestBackupBusyRetentionAndDelete(t *testing.T) {
	f := newBackupFixture(t, 2, 0)
	f.seed(t, "p1", "d", "sqlite", 10)
	var ids []string
	for i := 0; i < 3; i++ {
		ids = append(ids, f.call(t, "p1", "backup", nil).(backupInfo).ID)
		f.wait(t, "p1")
		time.Sleep(1100 * time.Millisecond) // ids sort by second
	}
	kept := f.a.backups.finished()
	if len(kept) != 2 || kept[0].ID != ids[2] || kept[1].ID != ids[1] {
		t.Fatalf("kept %+v, made %v", kept, ids)
	}
	if _, err := f.try("p1", "backup_delete", map[string]any{"id": ids[2]}); err == nil {
		t.Fatal("delete without confirm")
	}
	f.call(t, "p1", "backup_delete", map[string]any{"id": ids[2], "confirm": true})
	if left := f.a.backups.finished(); len(left) != 1 || left[0].ID != ids[1] {
		t.Fatalf("after delete: %+v", left)
	}
	if _, err := f.try("p1", "backup_delete", map[string]any{"id": "../database", "confirm": true}); err == nil {
		t.Fatal("deleted outside the backup folder")
	}
	// A running backup refuses a second one and its own deletion.
	f.a.backups.mu.Lock()
	f.a.backups.running = &backupInfo{ID: "20261130T000000Z-abcdef", Project: "p1", State: "running"}
	f.a.backups.mu.Unlock()
	_, err := f.try("p1", "backup", nil)
	if e, ok := err.(*engine.Error); !ok || e.Code != "backup_busy" {
		t.Fatalf("second backup: %v", err)
	}
	if _, err = f.try("p1", "backup_delete", map[string]any{"id": "20261130T000000Z-abcdef", "confirm": true}); err == nil {
		t.Fatal("deleted a running backup")
	}
	f.a.backups.mu.Lock()
	f.a.backups.running = nil
	f.a.backups.mu.Unlock()
}

func TestDropWaitsForBackupPin(t *testing.T) {
	f := newBackupFixture(t, 2, 0)
	f.seed(t, "p1", "d", "aptevadb", 10)
	pin, err := f.a.manager.PinForBackup(context.Background(), scope("p1", nil), "d")
	if err != nil {
		t.Fatal(err)
	}
	dropped := make(chan error, 1)
	go func() {
		_, err := f.try("p1", "database_drop", map[string]any{"database": "d", "confirm": true})
		dropped <- err
	}()
	select {
	case err := <-dropped:
		t.Fatalf("drop finished while pinned: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	pin.Release()
	select {
	case err := <-dropped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("drop did not finish after the pin was released")
	}
}

func TestShutdownCancelsBackupAndCleansUp(t *testing.T) {
	f := newBackupFixture(t, 2, 1<<20) // 1 MiB/s: several seconds for this data
	f.seed(t, "p1", "big", "aptevadb", 20000)
	f.call(t, "p1", "backup", nil)
	time.Sleep(300 * time.Millisecond)
	f.a.backups.close()
	entries, _ := os.ReadDir(filepath.Join(f.data, "backups"))
	if len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
	list := f.a.backups.list("p1")
	if len(list) != 1 || list[0].State != "failed" || !strings.Contains(list[0].Error, "cancelled") {
		t.Fatalf("list = %+v", list)
	}
	if f.events[len(f.events)-1].topic != "backup.failed" {
		t.Fatalf("events = %+v", f.events)
	}
	// The database is no longer pinned: drop works at once.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, _ := parseArgs(map[string]any{"database": "big", "confirm": true}, toolSpec{op: "database_drop", args: []string{"confirm"}})
	if _, err := f.a.run(ctx, scope("p1", nil), "database_drop", r); err != nil {
		t.Fatal(err)
	}
}

func TestBackupSkipsDatabasesHeldElsewhere(t *testing.T) {
	f := newBackupFixture(t, 2, 0)
	f.seed(t, "p1", "here", "sqlite", 5)
	f.seed(t, "p1", "away", "sqlite", 5)
	info, _, err := f.a.manager.Placement(context.Background(), scope("p1", nil), "away")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.a.manager.SetHome(context.Background(), info.ID, "engine-1"); err != nil {
		t.Fatal(err)
	}
	f.call(t, "p1", "backup", nil)
	done := f.wait(t, "p1")
	if len(done.Databases) != 1 || len(done.Skipped) != 1 || done.Skipped[0].Name != "away" || !strings.Contains(done.Skipped[0].Reason, "engine-1") {
		t.Fatalf("backup = %+v", done)
	}
}

func TestBackupSettingsAndSchedule(t *testing.T) {
	data := t.TempDir()
	s, err := backupSettingsFrom(map[string]string{}, data)
	if err != nil || s.dir != filepath.Join(data, "backups") || s.keep != 2 || s.rate != 100<<20 || s.schedule != "" {
		t.Fatalf("defaults = %+v, %v", s, err)
	}
	for _, bad := range []map[string]string{
		{"backup_dir": filepath.Join(data, "database", "x")},
		{"backup_dir": "relative"},
		{"backup_keep": "0"},
		{"backup_schedule": "25:00"},
		{"backup_max_mb_per_s": "-1"},
	} {
		if _, err := backupSettingsFrom(bad, data); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	now := time.Date(2026, 11, 30, 3, 30, 0, 0, time.UTC)
	if got := nextScheduled(now, "03:30"); !got.Equal(now.AddDate(0, 0, 1)) {
		t.Fatalf("at the minute: %v", got)
	}
	if got := nextScheduled(now, "04:00"); !got.Equal(now.Add(30 * time.Minute)) {
		t.Fatalf("later today: %v", got)
	}
}
