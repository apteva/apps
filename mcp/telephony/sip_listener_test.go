package main

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// startTestSIPListener runs a TLS gateway on loopback. Loopback is a carrier
// address unless allowed says otherwise.
func startTestSIPListener(t *testing.T, allowed string, change func(*sipGateway)) (*App, *sipGateway, string) {
	t.Helper()
	app, ctx := withTelephonyTestContext(t, &answerPlatform{})
	dir := t.TempDir()
	writeSIPTestCertificate(t, dir, "sip.example.test")
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := probe.Addr().String()
	probe.Close()
	cfg := directSIPTestConfig()
	cfg.ListenAddress = address
	cfg.TLSCertFile, cfg.TLSKeyFile = filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem")
	cfg.AllowedCIDRs = []netip.Prefix{netip.MustParsePrefix(allowed)}
	g, err := newSIPGateway(app, ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(g)
	}
	if err = g.Start(); err != nil {
		t.Fatal(err)
	}
	app.sip.gateway = g
	t.Cleanup(g.Stop)
	return app, g, address
}

func dialTestSIP(t *testing.T, address string) *tls.Conn {
	t.Helper()
	conn, err := tls.Dial("tcp", address, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func testSIPOptions(conn net.Conn, id int, extra string) string {
	return fmt.Sprintf("OPTIONS sip:apteva@sip.example.test SIP/2.0\r\nVia: SIP/2.0/TLS %s;branch=z9hG4bK-%d-%d\r\nFrom: <sip:probe@example.test>;tag=a\r\nTo: <sip:apteva@sip.example.test>\r\nCall-ID: options-%d\r\nCSeq: %d OPTIONS\r\nMax-Forwards: 70\r\n%sContent-Length: 0\r\n\r\n",
		conn.LocalAddr(), id, time.Now().UnixNano(), id, id, extra)
}

func requireSIPAnswer(t *testing.T, conn net.Conn, id int, extra string) {
	t.Helper()
	if _, err := io.WriteString(conn, testSIPOptions(conn, id, extra)); err != nil {
		t.Fatalf("send OPTIONS %d: %v", id, err)
	}
	readSIPAnswer(t, conn, id)
}

func readSIPAnswer(t *testing.T, conn net.Conn, id int) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer conn.SetReadDeadline(time.Time{})
	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "SIP/2.0 200") {
		t.Fatalf("OPTIONS %d answered %q, %v", id, line, err)
	}
	for err == nil && line != "\r\n" {
		line, err = reader.ReadString('\n')
	}
	if err != nil {
		t.Fatal(err)
	}
}

// waitSIPClosed fails unless the server closes conn within the time.
func waitSIPClosed(t *testing.T, conn net.Conn, within time.Duration) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(within))
	_, err := conn.Read(make([]byte, 1))
	var timeout net.Error
	if err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
		t.Fatalf("the connection is still open: %v", err)
	}
}

func TestSIPListenerRefusesOtherAddressesBeforeTLS(t *testing.T) {
	_, g, address := startTestSIPListener(t, "203.0.113.0/24", nil)
	for range 3 {
		conn, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		waitSIPClosed(t, conn, 3*time.Second)
		conn.Close()
	}
	g.connections.mu.Lock()
	defer g.connections.mu.Unlock()
	if len(g.connections.byAddress) != 0 {
		t.Fatalf("%d refused connections are tracked", len(g.connections.byAddress))
	}
	if !g.cfg.sourceAllowed("[::ffff:203.0.113.9]:5061") {
		t.Fatal("an IPv4-mapped carrier address was refused")
	}
}

func TestSIPListenerBoundsUnparsedData(t *testing.T) {
	_, _, address := startTestSIPListener(t, "127.0.0.0/8", nil)
	for name, block := range map[string][]byte{
		"headers without an end": bytes.Repeat([]byte("X:a\r\n"), 1000),
		"line without an end":    bytes.Repeat([]byte("a"), 5000),
	} {
		conn := dialTestSIP(t, address)
		_, err := io.WriteString(conn, "OPTIONS sip:a@b SIP/2.0\r\n")
		sent := 0
		// Socket buffers hold some data after the server stopped reading.
		for err == nil && sent < 32<<20 {
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			var n int
			n, err = conn.Write(block)
			sent += n
		}
		if err == nil {
			t.Fatalf("%s: the server took %d MB", name, sent>>20)
		}
	}
	// Others are unaffected, and a message close to the parser's own limit,
	// arriving in pieces after another, is still accepted.
	conn := dialTestSIP(t, address)
	requireSIPAnswer(t, conn, 1, "")
	big := testSIPOptions(conn, 2, strings.Repeat("X-Padding: "+strings.Repeat("a", 480)+"\r\n", 120))
	for len(big) > 0 {
		n := min(len(big), 7000)
		if _, err := io.WriteString(conn, big[:n]); err != nil {
			t.Fatal(err)
		}
		big = big[n:]
		time.Sleep(5 * time.Millisecond)
	}
	readSIPAnswer(t, conn, 2)
	// The bound is on unfinished data, not on a connection's lifetime.
	padding := strings.Repeat("X-Padding: "+strings.Repeat("a", 480)+"\r\n", 40)
	for id := 3; id < 13; id++ {
		requireSIPAnswer(t, conn, id, padding)
	}
}

func TestSIPListenerFirstMessageDeadline(t *testing.T) {
	const deadline = 400 * time.Millisecond
	_, _, address := startTestSIPListener(t, "127.0.0.0/8", func(g *sipGateway) { g.connections.firstMessage = deadline })
	plain, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	silent, partial, quiet, pinging := dialTestSIP(t, address), dialTestSIP(t, address), dialTestSIP(t, address), dialTestSIP(t, address)
	requireSIPAnswer(t, quiet, 1, "")
	if _, err = io.WriteString(partial, "OPTIONS sip:a@b SIP/2.0\r\n"); err != nil {
		t.Fatal(err)
	}
	// A carrier that keeps a connection warm before its first call.
	for range 8 {
		if _, err = io.WriteString(pinging, "\r\n"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(deadline / 4)
	}
	for _, conn := range []net.Conn{plain, silent, partial} {
		waitSIPClosed(t, conn, 5*time.Second)
	}
	requireSIPAnswer(t, pinging, 2, "")
	requireSIPAnswer(t, quiet, 3, "") // quiet for longer than the deadline
}

func TestSIPListenerConnectionLimitClosesTheIdlest(t *testing.T) {
	_, g, address := startTestSIPListener(t, "127.0.0.0/8", func(g *sipGateway) { g.connections.limit = 3 })
	idle, busy := dialTestSIP(t, address), dialTestSIP(t, address)
	requireSIPAnswer(t, idle, 1, "")
	requireSIPAnswer(t, busy, 2, "")
	silent := dialTestSIP(t, address)
	next := dialTestSIP(t, address)
	waitSIPClosed(t, silent, 3*time.Second)
	requireSIPAnswer(t, next, 3, "")
	last := dialTestSIP(t, address)
	waitSIPClosed(t, idle, 3*time.Second)
	requireSIPAnswer(t, last, 4, "")
	requireSIPAnswer(t, busy, 5, "")
	for _, conn := range []*tls.Conn{busy, next, last} {
		conn.Close()
	}
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		g.connections.mu.Lock()
		left := len(g.connections.byAddress)
		g.connections.mu.Unlock()
		if left == 0 {
			break
		}
		if time.Now().After(wait) {
			t.Fatalf("%d closed connections are still tracked", left)
		}
	}
}

// failingListener returns its errors before it accepts anything.
type failingListener struct {
	net.Listener
	errs []error
}

func (l *failingListener) Accept() (net.Conn, error) {
	if len(l.errs) > 0 {
		err := l.errs[0]
		l.errs = l.errs[1:]
		return nil, err
	}
	return l.Listener.Accept()
}

func TestSIPListenerSurvivesAcceptErrors(t *testing.T) {
	outOfFiles := &net.OpError{Op: "accept", Net: "tcp", Err: syscall.EMFILE}
	var opened atomic.Int32
	app, _, address := startTestSIPListener(t, "127.0.0.0/8", func(g *sipGateway) {
		g.listenTCP = func(network, address string) (net.Listener, error) {
			switch n := opened.Add(1); n {
			case 1: // passes, then fails for good
				listener, err := net.Listen(network, address)
				return &failingListener{listener, []error{outOfFiles, outOfFiles, errors.New("socket lost")}}, err
			case 2:
				return nil, errors.New("address in use")
			}
			return net.Listen(network, address)
		}
	})
	for wait := time.Now().Add(5 * time.Second); opened.Load() < 3; time.Sleep(10 * time.Millisecond) {
		if opened.Load() == 2 {
			if state := app.inventorySIPState(globalCtx, "twilio"); state["ready"] != false || state["reason"] == nil {
				t.Fatalf("a stopped listener is reported ready: %v", state)
			}
		}
		if time.Now().After(wait) {
			t.Fatalf("the listener was opened %d times", opened.Load())
		}
	}
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if conn, err := net.Dial("tcp", address); err == nil {
			conn.Close()
			break
		} else if time.Now().After(wait) {
			t.Fatal(err)
		}
	}
	requireSIPAnswer(t, dialTestSIP(t, address), 1, "")
	if state := app.inventorySIPState(globalCtx, "twilio"); state["ready"] != true {
		t.Fatalf("the restarted listener is not reported ready: %v", state)
	}
}

func TestSIPListenerServesRenewedCertificate(t *testing.T) {
	_, g, address := startTestSIPListener(t, "127.0.0.0/8", nil)
	first := dialTestSIP(t, address)
	writeSIPTestCertificate(t, filepath.Dir(g.cfg.TLSCertFile), "sip.example.test")
	second := dialTestSIP(t, address)
	if bytes.Equal(first.ConnectionState().PeerCertificates[0].Raw, second.ConnectionState().PeerCertificates[0].Raw) {
		t.Fatal("a new connection got the old certificate")
	}
	requireSIPAnswer(t, first, 1, "")
}
