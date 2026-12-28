package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
	"golang.org/x/crypto/ssh"
)

func TestCommandStdinExactBytesAndLimits(t *testing.T) {
	dir := t.TempDir()
	oldDial := dialAdministrativeSSH
	defer func() { dialAdministrativeSSH = oldDial }()
	dials := 0
	dialAdministrativeSSH = func(*Instance, time.Duration) (*ssh.Client, error) { dials++; return auditSSHClient(t, dir), nil }
	run := map[string]func(cmd, stdin string, timeout time.Duration) (string, int, error){
		"ssh": func(cmd, stdin string, timeout time.Duration) (string, int, error) {
			return runSSHWithStdin(&Instance{ID: 1}, "cd "+quoteShellArg(dir)+"; "+cmd, stdin, timeout)
		},
		"local": func(cmd, stdin string, timeout time.Duration) (string, int, error) {
			return runLocalWithStdin("cd "+quoteShellArg(dir)+"; "+cmd, stdin, timeout)
		},
	}
	for name, exec := range run {
		t.Run(name, func(t *testing.T) {
			full := strings.Repeat("x", maxCommandStdinBytes)
			for _, in := range []string{"p4ss 'w\"ord$`\\", "é\x00\r\nend", "trailing\n", full} {
				if out, code, err := exec("cat > received", in, 5*time.Second); err != nil || code != 0 {
					t.Fatalf("%q %d %v", out, code, err)
				}
				if got, _ := os.ReadFile(filepath.Join(dir, "received")); string(got) != in {
					t.Fatalf("received %d bytes, want %d", len(got), len(in))
				}
			}
			// Input the command never reads must not turn success into failure.
			for i := 0; i < 40; i++ {
				if out, code, err := exec("printf ok", full, 5*time.Second); err != nil || code != 0 || out != "ok" {
					t.Fatalf("run %d: %q %d %v", i, out, code, err)
				}
			}
			if _, code, err := exec("exit 7", full, 5*time.Second); err == nil || code == 0 {
				t.Fatalf("failure hidden: %d %v", code, err)
			}
			started := time.Now()
			if _, _, err := exec("sleep 3", full, 150*time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("timeout: %v", err)
			}
			if time.Since(started) > 2*time.Second {
				t.Fatal("timeout waited for the command")
			}
			before := dials
			if _, _, err := exec("touch oversized", full+"x", time.Second); !errors.Is(err, errCommandStdinTooLarge) || dials != before {
				t.Fatalf("oversized input: %v dials=%d", err, dials-before)
			}
			if _, err := os.Stat(filepath.Join(dir, "oversized")); err == nil {
				t.Fatal("oversized input ran the command")
			}
		})
	}
}

func TestCommandStdinSecretStaysOut(t *testing.T) {
	const secret = "MARKER-s3cr3t-9f2c"
	rec := tk.NewEmitRecorder()
	ctx := newInstancesTestCtx(t, "apteva.yaml", tk.WithEmitter(rec))
	oldGlobal, oldDial := globalCtx, dialAdministrativeSSH
	globalCtx = ctx
	dir := t.TempDir()
	dialAdministrativeSSH = func(*Instance, time.Duration) (*ssh.Client, error) { return auditSSHClient(t, dir), nil }
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer func() { globalCtx, dialAdministrativeSSH = oldGlobal, oldDial; log.SetOutput(os.Stderr) }()
	if err := ensureLocalInstance(ctx.AppDB()); err != nil {
		t.Fatal(err)
	}
	remote := registeredHost(t, ctx, map[string]any{})
	if err := dbUpdateInstance(ctx.AppDB(), remote.ID, map[string]any{"status": "ready"}); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	var replies []string
	// $PPID's arguments are the command line the SSH server ran.
	for _, id := range []int64{0, remote.ID} {
		for _, cmd := range []string{"cat >/dev/null; ps -ww -o args= -p $$ -p $PPID", "exit 9", "sleep 2"} {
			out, err := app.toolRunCommand(context.Background(), ctx, map[string]any{"id": id, "cmd": cmd, "stdin": secret, "timeout_s": 1})
			raw, _ := json.Marshal(out)
			replies = append(replies, string(raw), fmt.Sprint(err))
			w := httptest.NewRecorder()
			body, _ := json.Marshal(map[string]any{"cmd": cmd, "stdin": secret, "timeout_s": 1})
			app.handleInstanceItem(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/instances/%d/run", id), bytes.NewReader(body)))
			replies = append(replies, w.Body.String())
		}
	}
	// Tool and HTTP, local and remote: all four must have listed processes.
	if n := strings.Count(strings.Join(replies, "\n"), `"exit_code":0`); n != 4 || strings.Contains(strings.Join(replies, "\n"), "not found") {
		t.Fatalf("command lines were not inspected (%d): %s", n, replies)
	}
	huge := secret + strings.Repeat("x", maxCommandStdinBytes)
	for _, bad := range []any{huge, []any{secret}} {
		_, err := app.toolRunCommand(context.Background(), ctx, map[string]any{"id": int64(0), "cmd": "true", "stdin": bad})
		if err == nil {
			t.Fatal("bad stdin accepted")
		}
		replies = append(replies, err.Error())
		body, _ := json.Marshal(map[string]any{"cmd": "true", "stdin": bad})
		w := httptest.NewRecorder()
		app.handleInstanceItem(w, httptest.NewRequest(http.MethodPost, "/api/instances/0/run", bytes.NewReader(body)))
		if w.Code != http.StatusRequestEntityTooLarge && w.Code != http.StatusBadRequest {
			t.Fatalf("bad stdin over HTTP: %d", w.Code)
		}
		replies = append(replies, w.Body.String())
	}
	events, _ := json.Marshal(rec.Events())
	var dump bytes.Buffer
	tables, err := ctx.AppDB().Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tables.Next() {
		var n string
		_ = tables.Scan(&n)
		names = append(names, n)
	}
	tables.Close()
	for _, n := range names {
		rows, err := ctx.AppDB().Query(`SELECT * FROM "` + n + `"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			values, refs := make([]any, len(cols)), make([]any, len(cols))
			for i := range values {
				refs[i] = &values[i]
			}
			_ = rows.Scan(refs...)
			for _, v := range values {
				fmt.Fprintf(&dump, "%s\n", v)
			}
		}
		rows.Close()
	}
	for where, text := range map[string]string{"reply or error": strings.Join(replies, "\n"), "events": string(events), "log": logs.String(), "database": dump.String()} {
		if strings.Contains(text, secret) {
			t.Fatalf("secret found in %s", where)
		}
	}
}

func TestCommandStdinRefusesAgents(t *testing.T) {
	ctx := newInstancesTestCtx(t, "apteva.yaml")
	if err := ensureLocalInstance(ctx.AppDB()); err != nil {
		t.Fatal(err)
	}
	call := func(c *sdk.Caller, args map[string]any) (any, error) {
		args["id"] = int64(0)
		return (&App{}).toolRunCommand(sdk.WithCaller(context.Background(), c), ctx, args)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	if _, err := call(&sdk.Caller{AgentID: 5}, map[string]any{"cmd": "touch " + marker, "stdin": "s"}); err == nil || !strings.Contains(err.Error(), "other apps") {
		t.Fatalf("agent stdin: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("refused call still ran")
	}
	if out, err := call(&sdk.Caller{AgentID: 5}, map[string]any{"cmd": "printf hi"}); err != nil || out.(map[string]any)["output"] != "hi" {
		t.Fatalf("agent without stdin: %v %v", out, err)
	}
	for _, c := range []*sdk.Caller{{AppInstallID: 3, AppName: "hosting"}, {AgentID: 5, AppInstallID: 3, AppName: "hosting"}} {
		if out, err := call(c, map[string]any{"cmd": "cat", "stdin": "hi"}); err != nil || out.(map[string]any)["output"] != "hi" {
			t.Fatalf("app stdin: %v %v", out, err)
		}
	}
}

// Two timers end a timed out command: one closes the connection, the other
// reports the timeout. Whichever wins, the caller must be told it timed out.
func TestCommandTimeoutIsAlwaysReportedAsTimeout(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 60; i++ {
		client := auditSSHClient(t, dir)
		_, code, err := runSSHOnceWithStdin(client, "sleep 0.2", []string{"", "input"}[i%2], 20*time.Millisecond)
		if code != -1 || err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("run %d: %d %v", i, code, err)
		}
	}
	// A connection lost before the limit is not a timeout.
	client := auditSSHClient(t, dir, true)
	if _, code, err := runSSHOnceWithStdin(client, "true", "", 5*time.Second); code != -1 || err == nil || strings.Contains(err.Error(), "timed out") {
		t.Fatalf("lost connection: %d %v", code, err)
	}
}
