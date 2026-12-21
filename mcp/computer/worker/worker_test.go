package main

import (
	"archive/zip"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/remote"
)

func TestSessionIsolationAndAdmission(t *testing.T) {
	if profileID("a", "../profile") == profileID("b", "../profile") || strings.Contains(profileID("a", "../profile"), "/") || profileID("a", "") != "" {
		t.Fatal("unsafe profile identity")
	}
	w := &Worker{state: "active", capacity: 1, sessions: map[string]*session{"key": {project: "a", profile: profileID("a", "test"), busy: true}}}
	var r remote.Response
	for _, project := range []string{"", "b"} {
		if err := w.run(t.Context(), project, remote.Request{Session: "key", Op: "close"}, &r); !errors.Is(err, api.ErrSessionExpired) {
			t.Fatalf("cross-project operation: %v", err)
		}
	}
	if err := w.run(t.Context(), "a", remote.Request{Session: "key", Op: "execute"}, &r); !api.InputNotDispatched(err) {
		t.Fatalf("busy session: %v", err)
	}
	if err := w.run(t.Context(), "a", remote.Request{Op: "purge", ID: "test"}, &r); err == nil {
		t.Fatal("purged active profile")
	}
	q := remote.Request{Op: "open", Options: &api.OpenOptions{}, Display: api.DisplaySize{Width: 800, Height: 600}}
	if err := w.run(t.Context(), "a", q, &r); err == nil || !strings.Contains(err.Error(), "capacity") {
		t.Fatalf("capacity: %v", err)
	}
	w.reap(time.Now())
	if len(w.sessions) != 1 {
		t.Fatal("reaped in-flight session")
	}
	w.sessions["key"].busy = false
	w.reap(time.Now())
	if len(w.sessions) != 0 {
		t.Fatal("idle session leaked")
	}
}

func TestDrainWaitsForOutstandingWork(t *testing.T) {
	w := &Worker{state: "active", capacity: 1, sessions: map[string]*session{"s": {}}}
	w.calls.Add(1)
	done := w.startDrain()
	if done != w.startDrain() {
		t.Fatal("drain must be idempotent")
	}
	select {
	case <-done:
		t.Fatal("premature drain")
	default:
	}
	if err := w.run(t.Context(), "", remote.Request{Op: "open"}, &remote.Response{}); err == nil || !strings.Contains(err.Error(), "not active") {
		t.Fatalf("admission while draining: %v", err)
	}
	rec := httptest.NewRecorder()
	w.control(rec, httptest.NewRequest(http.MethodPost, "/_apteva/runtime/app/activate", nil))
	if rec.Code != 409 {
		t.Fatalf("reopened while draining: %d", rec.Code)
	}
	w.calls.Done()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("drain stuck")
	}
	if w.state != "inactive" || len(w.sessions) > 0 {
		t.Fatal("drain did not close all browsers")
	}
}

func TestUploadsRejectPathsAndOutOfOrderChunks(t *testing.T) {
	s := &session{}
	defer s.cleanup()
	for _, q := range []remote.Request{{Filename: "../file"}, {Filename: "/etc/passwd"}, {Filename: "."}, {Filename: "safe", Offset: 4}, {Filename: "safe", Data: make([]byte, remote.ChunkSize+1)}} {
		if err := s.stage(q); err == nil {
			t.Fatal("unsafe upload accepted")
		}
	}
	if err := s.stage(remote.Request{Filename: "f", Data: []byte("ab")}); err != nil {
		t.Fatal(err)
	}
	if err := s.stage(remote.Request{Filename: "f", Data: []byte("c"), Offset: 1}); err == nil {
		t.Fatal("overlap accepted")
	}
	if err := s.stage(remote.Request{Filename: "f", Data: []byte("c"), Offset: 2}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(s.staged); string(data) != "abc" {
		t.Fatal("damaged upload")
	}
	s.uploaded = true
	if err := s.stage(remote.Request{Filename: "f", Data: []byte("d"), Offset: 3}); err == nil {
		t.Fatal("modified an already dispatched file")
	}
	if err := s.execute(t.Context(), remote.Request{Op: "execute", Action: &api.Action{Type: "upload_file"}}, &remote.Response{}); !api.InputNotDispatched(err) {
		t.Fatal("reused a consumed upload")
	}
	if err := s.execute(t.Context(), remote.Request{Op: "execute", Action: &api.Action{Type: "upload_file", Files: []string{"/arbitrary"}}}, &remote.Response{}); !api.InputNotDispatched(err) {
		t.Fatal("worker accepted a host path")
	}
}

func TestChromeProvisioningFailsClosed(t *testing.T) {
	root := t.TempDir()
	if _, err := resolveChrome(t.Context(), root, filepath.Join(root, "missing")); err == nil {
		t.Fatal("ignored explicit path")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("unexpected")) }))
	defer server.Close()
	if err := installDependency(t.Context(), filepath.Join(root, "bin"), server.URL, "invalid", 512, func(string, string) error { t.Fatal("unpacked unverified browser"); return nil }); err == nil {
		t.Fatal("accepted corrupt package")
	}
	file, err := os.CreateTemp(root, "*.zip")
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(file)
	if _, err = w.Create("../escape"); err != nil {
		t.Fatal(err)
	}
	if w.Close() != nil || file.Close() != nil {
		t.Fatal("zip failed")
	}
	if err = extractZip(file.Name(), root, 128); err == nil {
		t.Fatal("accepted traversal")
	}
}
