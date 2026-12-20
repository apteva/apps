package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// A subprocess exercises the real pipe protocol, including command boundaries
// and lost acknowledgments, on both Linux CI and macOS.
func fakeIDB(t *testing.T) func() string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "input")
	t.Setenv("PATH", dir)
	t.Setenv("INPUT_LOG", log)
	script := `#!/bin/sh
if [ "$1" != shell ]; then
 printf 'one-shot %s\n' "$*" >> "$INPUT_LOG"
 exit 0
fi
[ "$2 $3" = "--no-prompt --udid" ] || exit 1
printf 'open %s\n' "$4" >> "$INPUT_LOG"
IFS= read -r probe || exit 2
[ "$probe" = "describe --json" ] || exit 3
printf '{"udid":"%s","screen_dimensions":{"width":1200,"height":2400,"density":3}}\nSUCCESS=1\n' "${DEVICE_OVERRIDE:-$4}"
while IFS= read -r line; do
 printf '%s %s\n' "$4" "$line" >> "$INPUT_LOG"
 case "$line" in
  *lost*) exit 4 ;;
  *reject*) echo SUCCESS=0 ;;
  *stall*) IFS= read -r wait ;;
  *) echo SUCCESS=1 ;;
 esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "idb"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return func() string {
		b, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestIDBSharedInput(t *testing.T) {
	events := fakeIDB(t)
	a := &App{}
	defer a.iosInputs.stop("")
	first, release := a.iosInputs.acquire("phone")
	first.warm()
	defer release()
	sim := &Sim{ID: "phone", Platform: "ios"}
	if err := a.handleInputMessage(sim, []byte(`{"type":"input","kind":"tap","x":0.5,"y":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := a.sendInput(sim, inputEvent{Kind: "swipe", X2: 1, Y2: .25, DurationMS: 250}); err != nil {
		t.Fatal(err)
	}
	if err := a.sendInput(sim, inputEvent{Kind: "text", Text: "it's 'blue'"}); err != nil {
		t.Fatal(err)
	}
	if err := a.sendInput(&Sim{ID: "tablet", Platform: "ios"}, inputEvent{Kind: "key", Key: "home"}); err != nil {
		t.Fatal(err)
	}
	want := `open phone
phone ui 'tap' '200' '799'
phone ui 'swipe' '0' '0' '399' '200' '--duration' '0.25'
phone ui 'text' '--' 'it'"'"'s '"'"'blue'"'"''
open tablet
tablet ui 'button' 'HOME'
`
	if got := events(); got != want {
		t.Fatalf("events: %q, want %q", got, want)
	}
	done := first.shell.done
	a.iosInputs.stop("phone")
	select {
	case <-done:
	default:
		t.Fatal("IDB child not reaped")
	}
	if err := a.sendInput(sim, inputEvent{Kind: "text", Text: "next"}); err != nil {
		t.Fatal(err)
	}
	if strings.Count(events(), "open phone") != 2 {
		t.Fatal(events())
	}
}

func TestIDBInputNeverReplaysAndProtectsLines(t *testing.T) {
	events := fakeIDB(t)
	a := &App{}
	defer a.iosInputs.stop("")
	send := func(text string) error { return a.iosSendInput("phone", inputEvent{Kind: "text", Text: text}) }
	for _, text := range []string{"lost", "reject"} {
		if err := send(text); err == nil || strings.Contains(err.Error(), text) {
			t.Fatalf("unexpected failure for %s: %v", text, err)
		}
		if strings.Count(events(), text) != 1 {
			t.Fatal(events())
		}
	}
	if err := send("ok"); err != nil {
		t.Fatal(err)
	}
	if strings.Count(events(), "open phone") != 3 || strings.Contains(events(), "one-shot") {
		t.Fatal(events())
	}
	if err := send("first\nui tap 0 0"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(events(), "one-shot ui text --udid phone -- first\nui tap 0 0\n") {
		t.Fatal(events())
	}
	if err := send("text\x00"); err == nil {
		t.Fatal("expected invalid text error")
	}
}

func TestIDBConcurrentCommands(t *testing.T) {
	events := fakeIDB(t)
	a := &App{}
	defer a.iosInputs.stop("")
	var group sync.WaitGroup
	for i := 0; i < 20; i++ {
		group.Go(func() {
			if err := a.iosSendInput("phone", inputEvent{Kind: "key", Key: "ENTER"}); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if strings.Count(events(), "open phone") != 1 || strings.Count(events(), "phone ui 'key' '40'") != 20 {
		t.Fatal(events())
	}
}

func TestIDBRejectWrongDevice(t *testing.T) {
	events := fakeIDB(t)
	t.Setenv("DEVICE_OVERRIDE", "other")
	a := &App{}
	defer a.iosInputs.stop("")
	if err := a.iosSendInput("phone", inputEvent{Kind: "tap"}); err == nil || events() != "open phone\n" {
		t.Fatalf("wrong device: %v %s", err, events())
	}
}

func TestIDBCommandTimeout(t *testing.T) {
	fakeIDB(t)
	c, err := startIDBShell(context.Background(), "phone")
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if err := c.command("stall", 50*time.Millisecond, false); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
}

func TestIDBIdleExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &idbPool{}
		s, release := p.acquire("phone")
		release()
		time.Sleep(idbIdleTimeout / 2)
		again, release := p.acquire("phone")
		time.Sleep(idbIdleTimeout)
		if s != again || s.ctx.Err() != nil {
			t.Fatal("active session expired")
		}
		release()
		time.Sleep(idbIdleTimeout + time.Second)
		synctest.Wait()
		if s.ctx.Err() == nil || len(p.devices) != 0 {
			t.Fatal("idle session leaked")
		}
	})
}
