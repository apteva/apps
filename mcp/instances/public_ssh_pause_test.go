package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func setPublic(t *testing.T, f *publicSSHFixture, args map[string]any) *PublicSSH {
	t.Helper()
	out, err := setPublicSSH(f.ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	return out.(map[string]any)["public_ssh"].(*PublicSSH)
}

func setPaused(t *testing.T, f *publicSSHFixture, id int64, paused bool) *PublicSSH {
	t.Helper()
	out, err := setPublicSSHPaused(f.ctx, map[string]any{"id": id, "paused": paused})
	if err != nil {
		t.Fatal(err)
	}
	return out.(map[string]any)["public_ssh"].(*PublicSSH)
}

// Opens a session through the public port and reads the machine's greeting.
func holdPublic(t *testing.T, port int) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err = c.Read(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
	return c
}

func portClosed(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err == nil {
		_ = c.Close()
	}
	return err != nil
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

// What a restart loses: listeners and the in-memory state.
func restartPublicSSH(f *publicSSHFixture, id int64) {
	stopPublicSSHProxy(id)
	setPublicSSHState(id, nil)
	restorePublicSSH(f.ctx)
}

func TestPublicSSHPauseAndResume(t *testing.T) {
	f := usePublicSSH(t)
	inst, _ := registerTunnel(t, f.ctx, "Mac")
	on := setPublic(t, f, map[string]any{"id": inst.ID, "enabled": true, "allowed_cidrs": []any{"127.0.0.1"}, "max_connections": float64(3)})
	live := holdPublic(t, on.Port)
	f.server.scripts = nil
	// From here on nothing may contact the machine.
	oldDial := dialAdministrativeSSH
	dialAdministrativeSSH = func(*Instance, time.Duration) (*ssh.Client, error) {
		return nil, errors.New("management access broken")
	}
	defer func() { dialAdministrativeSSH = oldDial }()
	f.checkOut = func(*Instance) (string, int, error) { return "", -1, errors.New("management access broken") }
	checks, events := f.checks, publicEvents(f.rec)

	for i := 0; i < 2; i++ {
		p := setPaused(t, f, inst.ID, true)
		if !p.Enabled || !p.Paused || p.Port != on.Port || p.Host != on.Host || p.MaxConnections != 3 || p.Firewall != "ufw" || strings.Join(p.AllowedCIDRs, ",") != "127.0.0.1/32" {
			t.Fatalf("paused: %+v", p)
		}
	}
	if n := publicEvents(f.rec) - events; n != 1 {
		t.Fatalf("pausing twice emitted %d events", n)
	}
	_ = live.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := live.Read(make([]byte, 1))
	var timeout net.Error
	if err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatalf("live session survived the pause: %v", err)
	}
	if !portClosed(on.Port) {
		t.Fatal("public port open while paused")
	}
	// The management tunnel's own port still answers.
	tunnel, _ := getReverseTunnel(f.ctx.AppDB(), inst.ID)
	if got, err := dialPublic(tunnel.Port); err != nil || !strings.HasPrefix(got, "SSH-") {
		t.Fatalf("management tunnel: %q %v", got, err)
	}
	dir := t.TempDir()
	dialAdministrativeSSH = func(*Instance, time.Duration) (*ssh.Client, error) { return auditSSHClient(t, dir), nil }
	if out, code, err := runSSH(inst, "printf managed", 2*time.Second); err != nil || code != 0 || out != "managed" {
		t.Fatalf("management command while paused: %q %d %v", out, code, err)
	}
	dialAdministrativeSSH = func(*Instance, time.Duration) (*ssh.Client, error) {
		return nil, errors.New("management access broken")
	}

	// Restart: still closed, still reported.
	restartPublicSSH(f, inst.ID)
	if p := publicSSHView(inst.ID); !p.Enabled || !p.Paused || p.Port != on.Port || p.Host != on.Host {
		t.Fatalf("after restart: %+v", p)
	}
	if !portClosed(on.Port) {
		t.Fatal("restart opened a paused port")
	}

	// New limits are saved without resuming.
	p := setPublic(t, f, map[string]any{"id": inst.ID, "enabled": true, "allowed_cidrs": []any{"127.0.0.0/8"}, "max_connections": float64(2)})
	if !p.Paused || p.Port != on.Port || !portClosed(on.Port) {
		t.Fatalf("enabled=true resumed a paused machine: %+v", p)
	}

	events = publicEvents(f.rec)
	for i := 0; i < 2; i++ {
		p = setPaused(t, f, inst.ID, false)
		if !p.Enabled || p.Paused || p.Port != on.Port || p.MaxConnections != 2 || strings.Join(p.AllowedCIDRs, ",") != "127.0.0.0/8" {
			t.Fatalf("resumed: %+v", p)
		}
	}
	if n := publicEvents(f.rec) - events; n != 1 {
		t.Fatalf("resuming twice emitted %d events", n)
	}
	holdPublic(t, on.Port)
	if f.checks != checks || len(f.server.scripts) != 0 {
		t.Fatalf("pause or resume contacted the machine (%d) or changed the firewall (%d)", f.checks-checks, len(f.server.scripts))
	}
	restartPublicSSH(f, inst.ID)
	if p := publicSSHView(inst.ID); p.Paused || portClosed(on.Port) {
		t.Fatalf("resume was not saved: %+v", p)
	}
}

func TestPublicSSHResumeFailuresStayPaused(t *testing.T) {
	f := usePublicSSH(t)
	inst, _ := registerTunnel(t, f.ctx, "Mac")
	on := setPublic(t, f, map[string]any{"id": inst.ID, "enabled": true})
	setPaused(t, f, inst.ID, true)
	resume := map[string]any{"id": inst.ID, "paused": false}
	stillPaused := func(step string) {
		t.Helper()
		tunnel, _ := getReverseTunnel(f.ctx.AppDB(), inst.ID)
		if p := publicSSHView(inst.ID); !p.Paused || p.Port != on.Port || !tunnel.PublicPaused || publicSSHRunning(inst.ID) {
			t.Fatalf("%s: %+v saved=%v", step, p, tunnel.PublicPaused)
		}
	}

	taken, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", on.Port))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = setPublicSSHPaused(f.ctx, resume); err == nil || !strings.Contains(err.Error(), "stays paused") || !strings.Contains(err.Error(), fmt.Sprint(on.Port)) {
		t.Fatalf("resume on a taken port: %v", err)
	}
	stillPaused("port taken")
	_ = taken.Close()

	// The change cannot be saved: the port must not stay open.
	db := f.ctx.AppDB()
	if _, err = db.Exec(`CREATE TRIGGER no_resume BEFORE UPDATE OF public_paused ON reverse_tunnels WHEN NEW.public_paused=0 BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = setPublicSSHPaused(f.ctx, resume); err == nil || !strings.Contains(err.Error(), "stays paused") {
		t.Fatalf("unsaved resume: %v", err)
	}
	stillPaused("not saved")
	if !portClosed(on.Port) {
		t.Fatal("port open after an unsaved resume")
	}
	if _, err = db.Exec(`DROP TRIGGER no_resume`); err != nil {
		t.Fatal(err)
	}

	if err = dbUpdateInstance(db, inst.ID, map[string]any{"status": "destroying"}); err != nil {
		t.Fatal(err)
	}
	if _, err = setPublicSSHPaused(f.ctx, resume); !errors.Is(err, ErrOperationSuperseded) {
		t.Fatalf("resume while destroying: %v", err)
	}
	stillPaused("destroying")
}

func TestPublicSSHOffAndDestroyWhilePaused(t *testing.T) {
	f := usePublicSSH(t)
	inst, _ := registerTunnel(t, f.ctx, "Mac")
	on := setPublic(t, f, map[string]any{"id": inst.ID, "enabled": true})
	setPaused(t, f, inst.ID, true)
	if p := setPublic(t, f, map[string]any{"id": inst.ID, "enabled": false}); p.Enabled || p.Paused {
		t.Fatalf("off while paused: %+v", p)
	}
	if tunnel, _ := getReverseTunnel(f.ctx.AppDB(), inst.ID); tunnel.PublicPort != 0 || tunnel.PublicPaused {
		t.Fatalf("off kept port or pause: %+v", tunnel)
	}
	for _, paused := range []bool{true, false} {
		if _, err := setPublicSSHPaused(f.ctx, map[string]any{"id": inst.ID, "paused": paused}); err == nil || !strings.Contains(err.Error(), "off") {
			t.Fatalf("paused=%v while off: %v", paused, err)
		}
	}
	if p := setPublic(t, f, map[string]any{"id": inst.ID, "enabled": true}); p.Paused || p.Port != on.Port || portClosed(p.Port) {
		t.Fatalf("on again: %+v", p)
	}
	setPaused(t, f, inst.ID, true)
	if _, err := (&App{}).toolDestroy(f.ctx, map[string]any{"id": inst.ID}); err != nil {
		t.Fatal(err)
	}
	next, _ := registerTunnel(t, f.ctx, "Next")
	if p := setPublic(t, f, map[string]any{"id": next.ID, "enabled": true}); p.Port != on.Port || p.Paused {
		t.Fatalf("destroy did not free the port: %+v", p)
	}

	direct, err := registerHost(f.ctx, map[string]any{"name": "Direct", "ssh_host": "10.0.0.9", "ssh_user": "apteva"})
	if err != nil {
		t.Fatal(err)
	}
	id := direct.(map[string]any)["instance"].(*Instance).ID
	if _, err = setPublicSSHPaused(f.ctx, map[string]any{"id": id, "paused": true}); !errors.Is(err, errNoReverseTunnel) {
		t.Fatalf("direct machine: %v", err)
	}
	if _, err = setPublicSSHPaused(f.ctx, map[string]any{"id": next.ID}); err == nil {
		t.Fatal("missing paused accepted")
	}
}

// Turning off can fail at the firewall. A restart must not reopen the port.
func TestPublicSSHFailedOffStaysClosedAfterRestart(t *testing.T) {
	f := usePublicSSH(t)
	inst, _ := registerTunnel(t, f.ctx, "Mac")
	on := setPublic(t, f, map[string]any{"id": inst.ID, "enabled": true})
	run := reverseTunnelRunLocal
	reverseTunnelRunLocal = func(script string, timeout time.Duration) (string, int, error) {
		if strings.Contains(script, "ufw delete allow") {
			return "sudo unavailable", 1, nil
		}
		return run(script, timeout)
	}
	if _, err := setPublicSSH(f.ctx, map[string]any{"id": inst.ID, "enabled": false}); err == nil {
		t.Fatal("firewall failure not reported")
	}
	if p := publicSSHView(inst.ID); !p.Paused || !strings.Contains(p.Error, "turning off") {
		t.Fatalf("failed off: %+v", p)
	}
	restartPublicSSH(f, inst.ID)
	if !portClosed(on.Port) {
		t.Fatal("restart reopened a port that was being turned off")
	}
	reverseTunnelRunLocal = run
	if p := setPublic(t, f, map[string]any{"id": inst.ID, "enabled": false}); p.Enabled {
		t.Fatalf("retried off: %+v", p)
	}
}

func TestPublicSSHLimitCountsCustomersOnly(t *testing.T) {
	f := usePublicSSH(t)
	inst, _ := registerTunnel(t, f.ctx, "Mac")
	port := setPublic(t, f, map[string]any{"id": inst.ID, "enabled": true, "max_connections": float64(2)}).Port
	first := holdPublic(t, port)
	holdPublic(t, port)
	if got, _ := dialPublic(port); got != "" {
		t.Fatalf("third connection accepted: %q", got)
	}
	_ = first.Close()
	waitFor(t, "closing a connection did not free a place", func() bool {
		got, _ := dialPublic(port)
		return strings.HasPrefix(got, "SSH-")
	})
}

// A slow machine check for one machine must not delay pausing another.
func TestPublicSSHPauseDoesNotWaitForAnotherMachine(t *testing.T) {
	f := usePublicSSH(t)
	inst, _ := registerTunnel(t, f.ctx, "Mac")
	setPublic(t, f, map[string]any{"id": inst.ID, "enabled": true})
	slow, _ := registerTunnel(t, f.ctx, "Slow")
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	f.checkOut = func(*Instance) (string, int, error) { close(started); <-release; return "", 0, nil }
	go func() {
		_, err := setPublicSSH(f.ctx, map[string]any{"id": slow.ID, "enabled": true})
		finished <- err
	}()
	<-started
	paused := make(chan error, 1)
	go func() {
		_, err := setPublicSSHPaused(f.ctx, map[string]any{"id": inst.ID, "paused": true})
		paused <- err
	}()
	select {
	case err := <-paused:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(2 * time.Second):
		t.Error("pause waited for another machine's check")
	}
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}

func TestPublicSSHPauseHTTP(t *testing.T) {
	f := usePublicSSH(t)
	inst, _ := registerTunnel(t, f.ctx, "Mac")
	on := setPublic(t, f, map[string]any{"id": inst.ID, "enabled": true})
	call := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		(&App{}).handleInstanceItem(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/instances/%d/public-ssh/pause", inst.ID), strings.NewReader(body)))
		return w
	}
	if w := call(`{"paused":true}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"paused":true`) || !portClosed(on.Port) {
		t.Fatalf("pause: %d %s", w.Code, w.Body)
	}
	if w := call(`{"paused":false}`); w.Code != 200 || portClosed(on.Port) {
		t.Fatalf("resume: %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{`null`, `{`} {
		if w := call(bad); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
}
