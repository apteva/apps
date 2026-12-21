package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
	"github.com/apteva/apps/mcp/computer/internal/browser/testbrowser"
)

func TestLocalChromeExecutableSelection(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	missing := filepath.Join(root, "no such Chrome")
	bad := filepath.Join(root, "not executable")
	if err = os.WriteFile(bad, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := func(value string) *sdk.AppCtx {
		return tk.NewAppCtx(t, "apteva.yaml", tk.WithConfig(map[string]string{"chrome_path": value}))
	}
	t.Setenv("CHROME_BIN", "")
	if path, err := localChromeExecutable(ctx(" ")); path != "" || err != nil {
		t.Fatalf("automatic discovery: %q, %v", path, err)
	}
	t.Setenv("CHROME_BIN", exe)
	if path, err := localChromeExecutable(ctx("")); path != exe || err != nil {
		t.Fatalf("env: %q, %v", path, err)
	}
	for _, path := range []string{"chrome", "./chrome", missing, root, bad, exe + " --flag"} {
		if got, err := localChromeExecutable(ctx(path)); got != "" || err == nil || !strings.Contains(err.Error(), "backend_not_configured: chrome_path") {
			t.Fatalf("invalid override %q fell through to %q: %v", path, got, err)
		}
	}
	t.Setenv("CHROME_BIN", missing)
	if path, err := localChromeExecutable(ctx(" " + exe + " ")); path != exe || err != nil {
		t.Fatalf("setting: %q, %v", path, err)
	}
	if path, err := localChromeExecutable(nil); path != "" || err == nil || !strings.Contains(err.Error(), "CHROME_BIN") {
		t.Fatalf("ignored invalid environment: %q, %v", path, err)
	}
}

func TestChromePathIsOperatorOnly(t *testing.T) {
	a := &App{reg: &registry{m: map[string]*session{}}}
	declared := false
	for _, field := range a.Manifest().ConfigSchema {
		if field.Name == "chrome_path" {
			declared = field.Type == "text" && field.Default == "" && !field.Required
		}
	}
	if !declared {
		t.Fatal("missing optional installation setting")
	}
	for _, name := range []string{"chrome_path", "chrome_bin", "executable_path"} {
		if err := validateBrowserSessionArguments(map[string]any{"action": "open", name: "/agent/program"}); err == nil {
			t.Fatalf("session accepted %s", name)
		}
	}
	var opts testbrowser.Options
	if err := json.Unmarshal([]byte(`{"ChromePath":"/agent/program","chrome_path":"/agent/program"}`), &opts); err != nil || opts.ChromePath != "" {
		t.Fatal("test payload can control executable")
	}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithConfig(map[string]string{"chrome_path": filepath.Join(t.TempDir(), "missing")}))
	if _, err := a.toolBrowserSession(ctx, map[string]any{"action": "open", "backend": "local"}); err == nil || !strings.Contains(err.Error(), "backend_not_configured: chrome_path") {
		t.Fatalf("invalid app configuration: %v", err)
	}
}

// A launcher that delegates to the real browser proves which binary ChromeDP
// actually invoked. Merely checking a path at startup missed this regression.
func TestLocalChromeExecutableBrowser(t *testing.T) {
	if os.Getenv("RUN_COMPUTER_APP_BROWSER_TESTS") == "" || runtime.GOOS == "windows" {
		t.Skip("requires a POSIX host with Chrome")
	}
	browser := os.Getenv("CHROME_BIN")
	if browser == "" && runtime.GOOS == "darwin" {
		browser = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	}
	if browser == "" {
		t.Fatal("set CHROME_BIN to the test browser")
	}
	for _, source := range []string{"chrome_path", "CHROME_BIN"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			log := filepath.Join(root, "launches")
			launcher := filepath.Join(root, "Google Chrome")
			if err := os.WriteFile(launcher, []byte(`#!/bin/sh
printf '%s\n' "$@" >> "$TEST_LAUNCH_LOG"
exec "$TEST_REAL_BROWSER" "$@"
`), 0700); err != nil {
				t.Fatal(err)
			}
			cfg := map[string]string{}
			env := launcher
			if source == "chrome_path" {
				cfg["chrome_path"] = launcher
				env = filepath.Join(root, "missing")
			}
			profiles := filepath.Join(root, "profiles")
			parent := tk.SpawnSidecar(t, ".", tk.WithConfig(cfg), tk.WithEnv("CHROME_BIN", env), tk.WithEnv("APTEVA_HEADLESS_BROWSER", "1"), tk.WithEnv("APTEVA_LOCAL_CONTEXT_DIR", profiles), tk.WithEnv("TEST_LAUNCH_LOG", log), tk.WithEnv("TEST_REAL_BROWSER", browser))
			res := callComputerMCP(t, parent, "browser_session", map[string]any{"action": "open", "backend": "local", "context_name": "qa", "auto_create_context": true})
			id, _ := res["session_id"].(string)
			if id == "" {
				t.Fatalf("open: %.400v", res)
			}
			if r := callComputerMCP(t, parent, "browser_session", map[string]any{"action": "close", "session_id": id}); r["error"] != nil {
				t.Fatalf("close: %.400v", r)
			}
			data, err := os.ReadFile(log)
			if err != nil || strings.Count(string(data), "--user-data-dir=") < 2 || !strings.Contains(string(data), "--user-data-dir="+profiles+string(os.PathSeparator)) {
				t.Fatalf("expected the pinned executable on initial launch and saved-profile relaunch: %v", err)
			}
		})
	}
}
