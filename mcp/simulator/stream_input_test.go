package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestStreamInputValidationAndRecovery(t *testing.T) {
	// Keep the stream open without a real device. Only UI commands reach the
	// fake IDB, which refuses text and records the next successful tap.
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("EVENTS", filepath.Join(dir, "events"))
	const idb = `#!/bin/sh
case "$1" in
 describe) echo '{"screen_dimensions":{"width_points":400,"height_points":800}}' ;;
 ui) echo "$*" >> "$EVENTS"; [ "$2" != "text" ] ;;
 *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "idb"), []byte(idb), 0700); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	defer app.iosInputs.stop("")
	sim := &Sim{ID: "test-input", Platform: "ios"}
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		upgrader := websocket.Upgrader{}
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		app.runStreamSession(sim, ws, iosStreamOptions{30, 50, 80})
	}))
	defer server.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ws.Close()
		select {
		case <-finished:
		case <-time.After(3 * time.Second):
			t.Error("stream did not stop")
		}
	}()
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	read := func(want string) {
		t.Helper()
		var msg struct{ Type, Message string }
		if err := ws.ReadJSON(&msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type != want || strings.Contains(msg.Message, "private-input") {
			t.Fatalf("unexpected stream message: %+v", msg)
		}
	}
	send := func(data string) {
		t.Helper()
		if err := ws.WriteMessage(websocket.TextMessage, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	read("meta")
	send(`{"type":"other","kind":"tap"}`)
	send(`{"type":"input","kind":"text","text":"private-input"}`)
	read("input_error")
	send(`{"type":"input","kind":"tap","x":0.25,"y":0.75}`)
	// The reader processes events in order. A rejection acts as a barrier.
	send(`{"type":"input","kind":"tap","x":2,"y":0.5}`)
	read("input_error")
	events, err := os.ReadFile(os.Getenv("EVENTS"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(events), "ui text --udid test-input -- private-input\nui tap --udid test-input 100 600\n"; got != want {
		t.Fatalf("events %q, want %q", got, want)
	}
}
