package main

// Fleet's own SSH tunnel to an existing Apteva server whose API listens only
// on the server's loopback. Fleet holds a private key for a dedicated account
// that may only forward one port:
//
//	restrict,port-forwarding,permitopen="127.0.0.1:5280" ssh-ed25519 AAAA… fleet-<id>
//
// Fleet never opens a session and never runs a command. It pins the server's
// host key and fails closed when the key changes. Each tenant gets one SSH
// client and one loopback listener; every accepted connection becomes a
// direct-tcpip channel to 127.0.0.1:<remote_port> on the server.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	defaultSSHPort       = 22
	defaultSSHUser       = "apteva-tunnel"
	defaultRemotePort    = 5280
	sshDialTimeout       = 10 * time.Second
	sshKeepaliveInterval = 30 * time.Second
	sshKeepaliveTimeout  = 15 * time.Second
	sshMaxBackoff        = 60 * time.Second
)

var (
	sshUserPattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	sshHostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	sshPinPattern  = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}=?$`)
)

// errSSHHostKeyMismatch marks a server that presented a host key outside the
// pinned set. Fleet stops dialling it until an operator updates the pin.
var errSSHHostKeyMismatch = errors.New("SSH host key does not match the pinned key")

// sshTunnelError wraps every failure to reach the server over SSH, so callers
// can tell a tunnel problem from Apteva itself being down.
type sshTunnelError struct{ err error }

func (e *sshTunnelError) Error() string { return "ssh tunnel: " + e.err.Error() }
func (e *sshTunnelError) Unwrap() error { return e.err }

func isSSHTunnelError(err error) bool {
	var te *sshTunnelError
	return errors.As(err, &te)
}

// -- key material ---------------------------------------------------------

// newSSHKey returns a new ed25519 private key (OpenSSH PEM) and its public
// key in authorized_keys form, without a comment.
func newSSHKey() ([]byte, string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		return nil, "", err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, "", err
	}
	return pem.EncodeToMemory(block), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))), nil
}

// authorizedKeysLine is the exact line the operator installs for the
// tunnel-only account. Cleanup removes this same line.
func authorizedKeysLine(publicKey string, remotePort int, comment string) string {
	return fmt.Sprintf(`restrict,port-forwarding,permitopen="127.0.0.1:%d" %s %s`, remotePort, publicKey, comment)
}

func publicKeyFromPrivate(privPEM []byte) (string, error) {
	signer, err := ssh.ParsePrivateKey(privPEM)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
}

// parseHostKeyPins accepts 1 to 8 SHA256 fingerprints, separated by commas
// or whitespace, as printed by `ssh-keygen -lf`.
func parseHostKeyPins(raw string) ([]string, error) {
	fields := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' })
	var pins []string
	seen := map[string]bool{}
	for _, f := range fields {
		if !strings.HasPrefix(f, "SHA256:") {
			continue // tolerate the bit count, host name and key type around it
		}
		if !sshPinPattern.MatchString(f) {
			return nil, fmt.Errorf("invalid host key fingerprint %q", f)
		}
		f = strings.TrimSuffix(f, "=")
		if !seen[f] {
			seen[f] = true
			pins = append(pins, f)
		}
	}
	if len(pins) == 0 || len(pins) > 8 {
		return nil, errors.New("expected_host_key must list 1 to 8 SHA256 fingerprints, as printed by ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub")
	}
	return pins, nil
}

func validateSSHTarget(host string, port int, user string, remotePort int) error {
	if host == "" || !sshHostPattern.MatchString(host) {
		if net.ParseIP(host) == nil {
			return errors.New("ssh_host must be a host name or IP address")
		}
	}
	if port < 1 || port > 65535 {
		return errors.New("ssh_port must be between 1 and 65535")
	}
	if !sshUserPattern.MatchString(user) || user == "root" {
		return errors.New("ssh_user must be a dedicated non-root account name")
	}
	if remotePort < 1 || remotePort > 65535 {
		return errors.New("remote_port must be between 1 and 65535")
	}
	return nil
}

// -- tunnel ---------------------------------------------------------------

type sshTunnelConfig struct {
	TenantID   string
	Host       string
	Port       int
	User       string
	Pins       []string
	RemotePort int
	PrivateKey []byte
}

func (c sshTunnelConfig) fingerprint() string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%d|%s|%s|%d|", c.Host, c.Port, c.User, strings.Join(c.Pins, ","), c.RemotePort)
	h.Write(c.PrivateKey)
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (c sshTunnelConfig) clientConfig() (*ssh.ClientConfig, error) {
	signer, err := ssh.ParsePrivateKey(c.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("parse SSH key: %w", err)
	}
	pins := map[string]bool{}
	for _, p := range c.Pins {
		pins[strings.TrimSuffix(p, "=")] = true
	}
	return &ssh.ClientConfig{
		User: c.User,
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if pins[ssh.FingerprintSHA256(key)] {
				return nil
			}
			return fmt.Errorf("%w: server presented %s", errSSHHostKeyMismatch, ssh.FingerprintSHA256(key))
		},
		Timeout: sshDialTimeout,
	}, nil
}

func (c sshTunnelConfig) dial() (*ssh.Client, error) {
	cfg, err := c.clientConfig()
	if err != nil {
		return nil, err
	}
	return ssh.Dial("tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), cfg)
}

func (c sshTunnelConfig) remoteAddr() string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(c.RemotePort))
}

// probeSSHTunnel dials once, opens one forwarding channel to the remote
// port and closes everything. It proves the key, the host key and the
// permitopen rule without keeping a tunnel.
func probeSSHTunnel(cfg sshTunnelConfig) error {
	client, err := cfg.dial()
	if err != nil {
		return &sshTunnelError{err}
	}
	defer client.Close()
	conn, err := dialSSHChannel(client, cfg.remoteAddr())
	if err != nil {
		return &sshTunnelError{fmt.Errorf("forward to %s: %w", cfg.remoteAddr(), err)}
	}
	return conn.Close()
}

func dialSSHChannel(client *ssh.Client, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sshDialTimeout)
	defer cancel()
	return client.DialContext(ctx, "tcp", addr)
}

type sshTunnel struct {
	mu          sync.Mutex
	cfg         sshTunnelConfig
	cfgHash     string
	client      *ssh.Client
	listener    net.Listener
	failures    int
	retryAt     time.Time
	lastErr     error
	mismatch    error
	connectedAt time.Time
	closed      bool
}

type sshTunnels struct {
	mu sync.Mutex
	m  map[string]*sshTunnel
}

func newSSHTunnels() *sshTunnels { return &sshTunnels{m: map[string]*sshTunnel{}} }

// baseURL returns the local HTTP base for the tenant, connecting (or
// reconnecting, subject to backoff) when needed.
func (s *sshTunnels) baseURL(cfg sshTunnelConfig) (string, error) {
	t := s.tunnelFor(cfg)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return "", &sshTunnelError{errors.New("tunnel closed")}
	}
	if _, err := t.clientLocked(); err != nil {
		return "", err
	}
	if t.listener == nil {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", &sshTunnelError{fmt.Errorf("open local listener: %w", err)}
		}
		t.listener = ln
		go t.serve(ln)
	}
	return fmt.Sprintf("http://127.0.0.1:%d", t.listener.Addr().(*net.TCPAddr).Port), nil
}

func (s *sshTunnels) tunnelFor(cfg sshTunnelConfig) *sshTunnel {
	hash := cfg.fingerprint()
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.m[cfg.TenantID]; t != nil {
		if t.cfgHash == hash {
			return t
		}
		t.close()
	}
	t := &sshTunnel{cfg: cfg, cfgHash: hash}
	s.m[cfg.TenantID] = t
	return t
}

func (s *sshTunnels) close(tenantID string) bool {
	s.mu.Lock()
	t := s.m[tenantID]
	delete(s.m, tenantID)
	s.mu.Unlock()
	if t == nil {
		return false
	}
	t.close()
	return true
}

func (s *sshTunnels) closeAll() {
	s.mu.Lock()
	all := s.m
	s.m = map[string]*sshTunnel{}
	s.mu.Unlock()
	for _, t := range all {
		t.close()
	}
}

// status reports the live state without dialling.
func (s *sshTunnels) status(tenantID string) map[string]any {
	s.mu.Lock()
	t := s.m[tenantID]
	s.mu.Unlock()
	if t == nil {
		return map[string]any{"state": "idle"}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]any{"state": "connected", "failures": t.failures}
	if t.client == nil {
		out["state"] = "disconnected"
	}
	if !t.connectedAt.IsZero() {
		out["connected_at"] = t.connectedAt
	}
	if t.mismatch != nil {
		out["state"] = "host_key_mismatch"
		out["error"] = t.mismatch.Error()
	} else if t.lastErr != nil && t.client == nil {
		out["error"] = t.lastErr.Error()
		out["retry_at"] = t.retryAt
	}
	return out
}

func (t *sshTunnel) clientLocked() (*ssh.Client, error) {
	if t.client != nil {
		return t.client, nil
	}
	if t.mismatch != nil {
		return nil, &sshTunnelError{t.mismatch}
	}
	if now := time.Now(); now.Before(t.retryAt) && t.lastErr != nil {
		return nil, &sshTunnelError{fmt.Errorf("%v (next attempt in %s)", t.lastErr, t.retryAt.Sub(now).Round(time.Second))}
	}
	client, err := t.cfg.dial()
	if err != nil {
		t.lastErr = err
		if errors.Is(err, errSSHHostKeyMismatch) {
			t.mismatch = err
		}
		t.failures++
		backoff := time.Second << min(t.failures-1, 6)
		if backoff > sshMaxBackoff {
			backoff = sshMaxBackoff
		}
		t.retryAt = time.Now().Add(backoff)
		return nil, &sshTunnelError{err}
	}
	t.client, t.failures, t.lastErr, t.retryAt = client, 0, nil, time.Time{}
	t.connectedAt = time.Now().UTC()
	go t.watch(client)
	return client, nil
}

// watch drops the client when the connection ends or stops answering
// keepalives, so the next use reconnects.
func (t *sshTunnel) watch(client *ssh.Client) {
	done := make(chan struct{})
	go func() {
		_ = client.Wait()
		close(done)
	}()
	ticker := time.NewTicker(sshKeepaliveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			t.drop(client, errors.New("SSH connection closed"))
			return
		case <-ticker.C:
			replied := make(chan error, 1)
			go func() {
				_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
				replied <- err
			}()
			select {
			case err := <-replied:
				if err != nil {
					t.drop(client, fmt.Errorf("keepalive failed: %w", err))
					return
				}
			case <-time.After(sshKeepaliveTimeout):
				t.drop(client, errors.New("keepalive timed out"))
				return
			case <-done:
				t.drop(client, errors.New("SSH connection closed"))
				return
			}
		}
	}
}

func (t *sshTunnel) drop(client *ssh.Client, reason error) {
	t.mu.Lock()
	if t.client == client {
		t.client = nil
		t.lastErr = reason
	}
	t.mu.Unlock()
	_ = client.Close()
}

func (t *sshTunnel) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go t.forward(conn)
	}
}

func (t *sshTunnel) forward(local net.Conn) {
	defer local.Close()
	t.mu.Lock()
	client, err := t.clientLocked()
	t.mu.Unlock()
	if err != nil {
		return
	}
	remote, err := dialSSHChannel(client, t.cfg.remoteAddr())
	if err != nil {
		// A refused channel leaves the connection usable; a dead
		// connection is noticed by watch.
		return
	}
	defer remote.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(remote, local); done <- struct{}{} }()
	go func() { _, _ = io.Copy(local, remote); done <- struct{}{} }()
	<-done
}

func (t *sshTunnel) close() {
	t.mu.Lock()
	t.closed = true
	client, ln := t.client, t.listener
	t.client, t.listener = nil, nil
	t.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	if client != nil {
		_ = client.Close()
	}
}
