package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A systemd service has no $HOME by default; Mobile must still start.
func TestNewEngineWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	dir := t.TempDir()
	e, err := newEngine(testDB(t, filepath.Join(dir, "mobile.db")), dir, newDrivers(runnerConfig{}))
	if err != nil {
		t.Fatalf("start without HOME: %v", err)
	}
	t.Cleanup(e.Shutdown)
	want := filepath.Join(dir, "locks")
	if e.drivers.cfg.LockDir != want {
		t.Fatalf("lock dir = %q, want %q", e.drivers.cfg.LockDir, want)
	}
	if st, err := os.Stat(want); err != nil || !st.IsDir() {
		t.Fatalf("lock dir not created: %v", err)
	}
}

func TestDefaultLockDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got, want := defaultLockDir("/data"), filepath.Join(home, ".apteva", "mobile-locks"); got != want {
		t.Fatalf("with HOME: %q, want %q", got, want)
	}
	t.Setenv("HOME", "")
	if got, want := defaultLockDir("/data"), filepath.Join("/data", "locks"); got != want {
		t.Fatalf("without HOME: %q, want %q", got, want)
	}
}

func TestLockDirSettingWins(t *testing.T) {
	t.Setenv("HOME", "")
	dir := t.TempDir()
	set := filepath.Join(dir, "custom")
	e, err := newEngine(testDB(t, filepath.Join(dir, "mobile.db")), dir, newDrivers(runnerConfig{LockDir: set}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Shutdown)
	if e.drivers.cfg.LockDir != set {
		t.Fatalf("lock dir = %q, want %q", e.drivers.cfg.LockDir, set)
	}
}
