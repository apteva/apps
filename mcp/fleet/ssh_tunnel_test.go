package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	"golang.org/x/crypto/ssh"
)

// testSSHServer behaves like sshd with the restricted line Fleet hands out:
// public-key auth for one key, direct-tcpip only to 127.0.0.1:permitPort,
// and no sessions (no shell, no exec).
type testSSHServer struct {
	t          *testing.T
	ln         net.Listener
	host       ssh.Signer
	permitPort int

	mu        sync.Mutex
	allowed   []ssh.PublicKey
	conns     []net.Conn
	sessions  int
	refusedTo []string
}

func newTestSSHServer(t *testing.T, permitPort int) *testSSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	host, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &testSSHServer{t: t, ln: ln, host: host, permitPort: permitPort}
	go s.serve()
	t.Cleanup(func() { _ = ln.Close(); s.dropAll() })
	return s
}

func (s *testSSHServer) port() int           { return s.ln.Addr().(*net.TCPAddr).Port }
func (s *testSSHServer) fingerprint() string { return ssh.FingerprintSHA256(s.host.PublicKey()) }

func (s *testSSHServer) allow(line string) {
	s.t.Helper()
	pub, _, options, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		s.t.Fatalf("parse authorized_keys line %q: %v", line, err)
	}
	want := fmt.Sprintf(`permitopen="127.0.0.1:%d"`, s.permitPort)
	joined := strings.Join(options, ",")
	if !strings.Contains(joined, "restrict") || !strings.Contains(joined, "port-forwarding") || !strings.Contains(joined, want) {
		s.t.Fatalf("authorized_keys options %q must restrict the key to %s", joined, want)
	}
	s.mu.Lock()
	s.allowed = append(s.allowed, pub)
	s.mu.Unlock()
}

func (s *testSSHServer) dropAll() {
	s.mu.Lock()
	conns := s.conns
	s.conns = nil
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (s *testSSHServer) serve() {
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, k := range s.allowed {
				if bytes.Equal(k.Marshal(), key.Marshal()) {
					return &ssh.Permissions{}, nil
				}
			}
			return nil, fmt.Errorf("key not authorized")
		},
	}
	cfg.AddHostKey(s.host)
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns = append(s.conns, conn)
		s.mu.Unlock()
		go s.handle(conn, cfg)
	}
}

func (s *testSSHServer) handle(conn net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		_ = conn.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "direct-tcpip" {
			s.mu.Lock()
			s.sessions++
			s.mu.Unlock()
			_ = nc.Reject(ssh.Prohibited, "no shell")
			continue
		}
		var target struct {
			Host     string
			Port     uint32
			OrigHost string
			OrigPort uint32
		}
		if err := ssh.Unmarshal(nc.ExtraData(), &target); err != nil || target.Host != "127.0.0.1" || int(target.Port) != s.permitPort {
			s.mu.Lock()
			s.refusedTo = append(s.refusedTo, fmt.Sprintf("%s:%d", target.Host, target.Port))
			s.mu.Unlock()
			_ = nc.Reject(ssh.Prohibited, "permitopen")
			continue
		}
		up, err := net.Dial("tcp", net.JoinHostPort(target.Host, strconv.Itoa(int(target.Port))))
		if err != nil {
			_ = nc.Reject(ssh.ConnectionFailed, err.Error())
			continue
		}
		ch, chReqs, err := nc.Accept()
		if err != nil {
			_ = up.Close()
			continue
		}
		go ssh.DiscardRequests(chReqs)
		go func() {
			defer ch.Close()
			defer up.Close()
			done := make(chan struct{}, 2)
			go func() { _, _ = io.Copy(up, ch); done <- struct{}{} }()
			go func() { _, _ = io.Copy(ch, up); done <- struct{}{} }()
			<-done
		}()
	}
}

// fakeApteva is the client server's private API, listening on loopback.
type fakeApteva struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls []string
}

func newFakeApteva(t *testing.T) *fakeApteva {
	f := &fakeApteva{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-client" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/auth/me":
			_, _ = w.Write([]byte(`{"user_id":1,"role":"admin"}`))
		case r.URL.Path == "/api/health":
			_, _ = w.Write([]byte(`{"ok":true,"apteva":"0.100.42"}`))
		case strings.HasPrefix(r.URL.Path, "/api/apps/") && strings.HasSuffix(r.URL.Path, "/mcp"):
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"{\"repos\":[\"crm\"]}"}]}}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeApteva) port() int { return f.srv.Listener.Addr().(*net.TCPAddr).Port }

// connectSSHTenant runs tenant_ssh_prepare, installs the line on the test
// server and connects the tenant.
func connectSSHTenant(t *testing.T, app *App, ctx *sdk.AppCtx, srv *testSSHServer, api *fakeApteva, extra map[string]any) string {
	t.Helper()
	res, err := app.toolSSHPrepare(ctx, map[string]any{"ssh_host": "127.0.0.1", "ssh_port": srv.port(), "remote_port": api.port()})
	if err != nil {
		t.Fatalf("tenant_ssh_prepare: %v", err)
	}
	prep := res.(map[string]any)
	srv.allow(prep["authorized_keys_line"].(string))
	args := map[string]any{
		"ssh_registration_id": prep["ssh_registration_id"],
		// ssh-keygen -lf output, as an operator would paste it.
		"expected_host_key": "256 " + srv.fingerprint() + " root@client (ED25519)",
		"api_key":           "sk-client",
		"owner_email":       "ops@example.com",
		"client_ref":        "Flexylead",
	}
	for k, v := range extra {
		args[k] = v
	}
	out, err := app.toolConnect(ctx, args)
	if err != nil {
		t.Fatalf("tenant_connect over SSH: %v", err)
	}
	return out.(map[string]any)["tenant_id"].(string)
}

func callTool(t *testing.T, app *App, ctx *sdk.AppCtx, name string, args map[string]any) (any, error) {
	t.Helper()
	for _, tool := range app.MCPTools() {
		if tool.Name == name {
			return tool.HandlerCtx(context.Background(), ctx, args)
		}
	}
	t.Fatalf("tool %s not registered", name)
	return nil, nil
}

func TestSSHTenantConnectListAndAppCall(t *testing.T) {
	app, ctx := newTestApp(t)
	api := newFakeApteva(t)
	srv := newTestSSHServer(t, api.port())
	id := connectSSHTenant(t, app, ctx, srv, api, nil)

	tn, _, err := app.store.get(id)
	if err != nil {
		t.Fatal(err)
	}
	if !tn.UsesSSHTunnel() || tn.BaseURL != "" || tn.IsHosted() || tn.Kind != KindRemote {
		t.Fatalf("tenant shape = kind %s transport %s base %q instance %d", tn.Kind, tn.Transport, tn.BaseURL, tn.InstanceID)
	}
	if tn.Management != ManagementClientServerUs || tn.ClientRef != "Flexylead" || tn.CurrentVersion != "0.100.42" {
		t.Fatalf("labels/version = %q %q %q", tn.Management, tn.ClientRef, tn.CurrentVersion)
	}
	var portRows int
	_ = app.store.db.QueryRow(`SELECT COUNT(*) FROM fleet_port_reservations WHERE tenant_id=?`, id).Scan(&portRows)
	if portRows != 0 {
		t.Fatalf("SSH tenant reserved %d management ports", portRows)
	}

	seedTenant(t, app, "local-one", StatusActive)
	for filter, want := range map[string]int{"management=client_server_managed_by_us": 1, "transport=ssh_tunnel": 1, "management=fleet_managed": 1, "client_ref=Flexylead": 1} {
		k, v, _ := strings.Cut(filter, "=")
		res, err := app.toolList(ctx, map[string]any{k: v})
		if err != nil {
			t.Fatal(err)
		}
		if got := res.(map[string]any)["count"].(int); got != want {
			t.Fatalf("tenant_list %s = %d, want %d", filter, got, want)
		}
	}

	out, err := callTool(t, app, ctx, "tenant_app_call", map[string]any{"tenant_id": id, "app": "code", "tool": "repos_list"})
	if err != nil {
		t.Fatalf("tenant_app_call through tunnel: %v", err)
	}
	if b, _ := json.Marshal(out); !strings.Contains(string(b), "crm") {
		t.Fatalf("app call result = %s", b)
	}
	events, _ := app.store.recentEvents(id, 10)
	var call *Event
	for i := range events {
		if events[i].Kind == "remote_call" {
			call = &events[i]
		}
	}
	if call == nil {
		t.Fatal("no remote_call event")
	}
	payload, _ := json.Marshal(call.Payload)
	if !strings.Contains(string(payload), `"transport":"ssh_tunnel"`) || !strings.Contains(string(payload), `"ssh_host":"127.0.0.1"`) {
		t.Fatalf("remote_call payload = %s", payload)
	}
	if srv.sessions != 0 {
		t.Fatalf("Fleet opened %d SSH sessions; it must only forward", srv.sessions)
	}
	got, _ := app.toolGet(ctx, map[string]any{"tenant_id": id})
	if st := got.(map[string]any)["ssh_tunnel"].(map[string]any)["state"]; st != "connected" {
		t.Fatalf("tunnel state = %v", st)
	}
}

func TestSSHPortOutsideAllowlistIsRefused(t *testing.T) {
	app, ctx := newTestApp(t)
	api := newFakeApteva(t)
	srv := newTestSSHServer(t, api.port())
	res, err := app.toolSSHPrepare(ctx, map[string]any{"ssh_host": "127.0.0.1", "ssh_port": srv.port(), "remote_port": api.port() + 1})
	if err != nil {
		t.Fatal(err)
	}
	prep := res.(map[string]any)
	// The operator installs a line for the real port; Fleet asks for another.
	pub := strings.Fields(prep["authorized_keys_line"].(string))
	srv.allow(fmt.Sprintf(`restrict,port-forwarding,permitopen="127.0.0.1:%d" %s %s`, api.port(), pub[1], pub[2]))
	_, err = app.toolConnect(ctx, map[string]any{
		"ssh_registration_id": prep["ssh_registration_id"], "expected_host_key": srv.fingerprint(),
		"api_key": "sk-client", "owner_email": "ops@example.com",
	})
	if err == nil || !strings.Contains(err.Error(), "forward to") {
		t.Fatalf("connect with a refused port = %v", err)
	}
	if len(srv.refusedTo) == 0 {
		t.Fatal("server never saw the refused forward")
	}
}

func TestSSHHostKeyMismatchFailsClosedAndUpdateRecovers(t *testing.T) {
	app, ctx := newTestApp(t)
	api := newFakeApteva(t)
	srv := newTestSSHServer(t, api.port())
	id := connectSSHTenant(t, app, ctx, srv, api, nil)

	// The same address now answers with another host key.
	impostor := newTestSSHServer(t, api.port())
	current, _, _ := app.store.sshKeys(id)
	priv, _ := app.keys.open(current)
	pub, _ := publicKeyFromPrivate(priv)
	impostor.allow(fmt.Sprintf(`restrict,port-forwarding,permitopen="127.0.0.1:%d" %s x`, api.port(), pub))
	if _, err := app.store.db.Exec(`UPDATE fleet_tenants SET ssh_port=? WHERE id=?`, impostor.port(), id); err != nil {
		t.Fatal(err)
	}
	app.tunnels().close(id)

	_, err := callTool(t, app, ctx, "tenant_app_call", map[string]any{"tenant_id": id, "app": "code", "tool": "repos_list"})
	if err == nil || !strings.Contains(err.Error(), "host key") {
		t.Fatalf("call against a changed host key = %v", err)
	}
	tn, _, _ := app.store.get(id)
	app.probeOnceLocked(context.Background(), ctx, tn)
	tn, _, _ = app.store.get(id)
	health, _ := tn.LastHealth.(map[string]any)
	if health["status"] != "tunnel_error" || health["host_key_mismatch"] != true {
		t.Fatalf("health after mismatch = %v", tn.LastHealth)
	}
	// Still closed: no retry dials through after a mismatch.
	if _, err := app.sshTunnelBaseURL(tn); err == nil {
		t.Fatal("mismatch must keep the tunnel closed")
	}
	if _, err := app.toolSSHUpdate(ctx, map[string]any{"tenant_id": id, "expected_host_key": impostor.fingerprint()}); err != nil {
		t.Fatalf("tenant_ssh_update: %v", err)
	}
	if _, err := callTool(t, app, ctx, "tenant_app_call", map[string]any{"tenant_id": id, "app": "code", "tool": "repos_list"}); err != nil {
		t.Fatalf("call after re-pinning: %v", err)
	}
}

func TestSSHTunnelReconnectsAfterDrop(t *testing.T) {
	app, ctx := newTestApp(t)
	api := newFakeApteva(t)
	srv := newTestSSHServer(t, api.port())
	id := connectSSHTenant(t, app, ctx, srv, api, nil)
	srv.dropAll()
	deadline := time.Now().Add(5 * time.Second)
	var err error
	for time.Now().Before(deadline) {
		if _, err = callTool(t, app, ctx, "tenant_app_call", map[string]any{"tenant_id": id, "app": "code", "tool": "repos_list"}); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("tunnel did not reconnect: %v", err)
	}
}

func TestSSHTenantRefusesServerManagementAndDeleteOnlyDisconnects(t *testing.T) {
	app, ctx := newTestApp(t)
	api := newFakeApteva(t)
	srv := newTestSSHServer(t, api.port())
	id := connectSSHTenant(t, app, ctx, srv, api, nil)
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"tenant_start", map[string]any{"tenant_id": id}},
		{"tenant_stop", map[string]any{"tenant_id": id}},
		{"tenant_migrate", map[string]any{"tenant_id": id, "instance_id": 0}},
		{"tenant_clone", map[string]any{"source_tenant_id": id, "slug": "copy", "owner_email": "a@b.c"}},
		{"tenant_update", map[string]any{"tenant_id": id}},
		{"tenant_attach_domain", map[string]any{"tenant_id": id, "fqdn": "x.example.com"}},
		{"tenant_host_attach", map[string]any{"tenant_id": id, "hostname": "x.example.com"}},
		{"fleet_tenant_snapshot", map[string]any{"tenant_id": id}},
	} {
		_, err := callTool(t, app, ctx, tc.tool, tc.args)
		if err == nil || !strings.Contains(err.Error(), "connected server reached over SSH") {
			t.Fatalf("%s on an SSH tenant = %v", tc.tool, err)
		}
	}
	out, err := callTool(t, app, ctx, "tenant_delete", map[string]any{"tenant_id": id, "confirm": true})
	if err != nil {
		t.Fatalf("tenant_delete: %v", err)
	}
	m := out.(map[string]any)
	if cmd, _ := m["remove_key_command"].(string); !strings.Contains(cmd, "ssh-ed25519 ") || !strings.Contains(cmd, "/home/apteva-tunnel/.ssh/authorized_keys") {
		t.Fatalf("delete result = %v", m)
	}
	if _, _, err := app.store.get(id); err == nil {
		t.Fatal("tenant row still present")
	}
	if st := app.tunnels().status(id)["state"]; st != "idle" {
		t.Fatalf("tunnel after delete = %v", st)
	}
	resp, err := http.Get(api.srv.URL + "/api/health")
	if err != nil {
		t.Fatalf("server API after delete: %v", err)
	}
	resp.Body.Close()
}

func TestClientManagedRefusesPlatformCallsAndUpdates(t *testing.T) {
	app, ctx := newTestApp(t)
	api := newFakeApteva(t)
	srv := newTestSSHServer(t, api.port())
	id := connectSSHTenant(t, app, ctx, srv, api, map[string]any{"management": ManagementClient})
	if _, err := callTool(t, app, ctx, "tenant_platform_call", map[string]any{"tenant_id": id, "resource": "users", "action": "list"}); err == nil || !strings.Contains(err.Error(), "client_managed") {
		t.Fatalf("platform call on client_managed = %v", err)
	}
	tn, _, _ := app.store.get(id)
	if _, err := app.connectedUpdateURL(tn); err == nil || !strings.Contains(err.Error(), "client_managed") {
		t.Fatalf("update on client_managed = %v", err)
	}
	if _, err := callTool(t, app, ctx, "tenant_app_call", map[string]any{"tenant_id": id, "app": "code", "tool": "repos_list"}); err != nil {
		t.Fatalf("app call on client_managed must stay allowed: %v", err)
	}
	if _, err := app.toolSetManagement(ctx, map[string]any{"tenant_id": id, "management": ManagementClientServerUs}); err != nil {
		t.Fatal(err)
	}
	if _, err := callTool(t, app, ctx, "tenant_platform_call", map[string]any{"tenant_id": id, "resource": "users", "action": "list"}); err != nil {
		t.Fatalf("platform call after relabel: %v", err)
	}
	tn, _, _ = app.store.get(id)
	base, err := app.connectedUpdateURL(tn)
	if err != nil || !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatalf("update base for an SSH tenant = %q, %v", base, err)
	}
}

func TestSSHKeyRotation(t *testing.T) {
	app, ctx := newTestApp(t)
	api := newFakeApteva(t)
	srv := newTestSSHServer(t, api.port())
	id := connectSSHTenant(t, app, ctx, srv, api, nil)
	if _, err := app.toolSSHRotateKey(ctx, map[string]any{"tenant_id": id, "confirm": true}); err == nil {
		t.Fatal("confirm without a pending key must fail")
	}
	res, err := app.toolSSHRotateKey(ctx, map[string]any{"tenant_id": id})
	if err != nil {
		t.Fatal(err)
	}
	line := res.(map[string]any)["authorized_keys_line"].(string)
	if _, err := app.toolSSHRotateKey(ctx, map[string]any{"tenant_id": id, "confirm": true}); err == nil {
		t.Fatal("confirm before installing the new line must fail")
	}
	srv.allow(line)
	out, err := app.toolSSHRotateKey(ctx, map[string]any{"tenant_id": id, "confirm": true})
	if err != nil {
		t.Fatalf("confirm rotation: %v", err)
	}
	if !strings.Contains(out.(map[string]any)["remove_old_key_command"].(string), "grep -vF") {
		t.Fatalf("rotation result = %v", out)
	}
	if _, err := callTool(t, app, ctx, "tenant_app_call", map[string]any{"tenant_id": id, "app": "code", "tool": "repos_list"}); err != nil {
		t.Fatalf("call with the rotated key: %v", err)
	}
}

func TestParseHostKeyPins(t *testing.T) {
	fp := "SHA256:" + strings.Repeat("A", 43)
	pins, err := parseHostKeyPins("256 " + fp + " root@h (ED25519)\n3072 " + "SHA256:" + strings.Repeat("B", 43) + " root@h (RSA)")
	if err != nil || len(pins) != 2 {
		t.Fatalf("pins = %v, %v", pins, err)
	}
	for _, bad := range []string{"", "no fingerprints here", "SHA256:short"} {
		if _, err := parseHostKeyPins(bad); err == nil {
			t.Fatalf("parseHostKeyPins(%q) accepted", bad)
		}
	}
	if err := validateSSHTarget("10.0.0.1", 22, "root", 5280); err == nil {
		t.Fatal("root must be refused as the tunnel account")
	}
}
