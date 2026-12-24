package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/sipgo/sip"
)

const (
	// A connection must deliver a complete SIP message within this time. After
	// the first one it may stay quiet for as long as the carrier wants.
	sipFirstMessageTimeout = 30 * time.Second
	// The SIP parser keeps unparsed bytes without a limit of its own. Its
	// largest message is 64 KiB and one read adds up to 32 KiB of the next.
	sipMaxUnparsedBytes = 128 << 10
	sipListenerRetryMin = 250 * time.Millisecond
	sipListenerRetryMax = 30 * time.Second
	sipAcceptRetryMax   = time.Second
	sipRefusalLogEvery  = time.Minute
)

// sipConnections tracks the connections carriers opened to the listener, so
// that one peer can neither buffer data nor hold connections without a limit.
// Connections Telephony dials itself are not in it.
type sipConnections struct {
	gateway      *sipGateway
	limit        int
	firstMessage time.Duration

	mu        sync.Mutex
	byAddress map[string]*sipCarrierConn
	refused   int
	refusedAt time.Time
}

func newSIPConnections(g *sipGateway) *sipConnections {
	return &sipConnections{
		gateway: g, firstMessage: sipFirstMessageTimeout,
		// Carriers may open one connection per call and leave it open.
		limit:     256 + 4*g.cfg.MaxSessions,
		byAddress: map[string]*sipCarrierConn{},
	}
}

// received runs for every parsed message, on the goroutine that reads the
// connection it came from.
func (s *sipConnections) received(message sip.Message) {
	s.mu.Lock()
	conn := s.byAddress[message.Source()]
	s.mu.Unlock()
	if conn != nil {
		conn.messageParsed()
	}
}

func (s *sipConnections) add(conn *sipCarrierConn) {
	s.mu.Lock()
	var evicted *sipCarrierConn
	if len(s.byAddress) >= s.limit {
		for _, c := range s.byAddress {
			if evicted == nil || c.staler(evicted) {
				evicted = c
			}
		}
		delete(s.byAddress, evicted.address)
	}
	s.byAddress[conn.address] = conn
	s.mu.Unlock()
	if evicted != nil {
		s.gateway.appCtx.Logger().Warn("direct SIP connection limit reached; closed the longest idle connection", "limit", s.limit, "source", evicted.address)
		_ = evicted.socket.Close()
	}
}

func (s *sipConnections) remove(conn *sipCarrierConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byAddress[conn.address] == conn {
		delete(s.byAddress, conn.address)
	}
}

// refuse counts a connection from outside the carrier ranges and logs at most
// one line a minute: scanners try a public SIP port all day.
func (s *sipConnections) refuse(address string) {
	s.mu.Lock()
	s.refused++
	count := s.refused
	log := time.Since(s.refusedAt) >= sipRefusalLogEvery
	if log {
		s.refused, s.refusedAt = 0, time.Now()
	}
	s.mu.Unlock()
	if log {
		s.gateway.appCtx.Logger().Warn("direct SIP connection refused: the address is outside the allowed carrier ranges", "source", address, "refused", count)
	}
}

// sipCarrierConn is one accepted connection. sipgo reads it from a single
// goroutine, which also delivers the parsed messages.
type sipCarrierConn struct {
	net.Conn          // what sipgo reads: the TLS connection, or the socket itself
	socket   net.Conn // closing it never waits for a TLS alert
	owner    *sipConnections
	address  string

	unparsed  int
	lastRead  atomic.Int64
	hasSpoken atomic.Bool
}

// staler orders connections for eviction: those that never delivered a message
// first, then the longest quiet.
func (c *sipCarrierConn) staler(than *sipCarrierConn) bool {
	if spoken := c.hasSpoken.Load(); spoken != than.hasSpoken.Load() {
		return !spoken
	}
	return c.lastRead.Load() < than.lastRead.Load()
}

func (c *sipCarrierConn) messageParsed() {
	c.unparsed = 0
	if !c.hasSpoken.Swap(true) {
		_ = c.Conn.SetReadDeadline(time.Time{})
	}
}

func (c *sipCarrierConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.lastRead.Store(time.Now().UnixNano())
		if n <= 4 && len(bytes.Trim(b[:n], "\r\n")) == 0 {
			// An RFC 5626 keep-alive. sipgo answers it and buffers nothing.
			if !c.hasSpoken.Load() {
				_ = c.Conn.SetReadDeadline(time.Now().Add(c.owner.firstMessage))
			}
		} else if c.unparsed += n; c.unparsed > sipMaxUnparsedBytes {
			c.owner.gateway.appCtx.Logger().Warn("direct SIP connection closed: no complete message in the data it sent", "source", c.address, "bytes", c.unparsed)
			return 0, io.EOF
		}
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return n, io.EOF // no first message in time
	}
	return n, err
}

func (c *sipCarrierConn) Close() error {
	c.owner.remove(c)
	return c.Conn.Close()
}

// sipListener accepts carrier connections only: the address is checked before
// TLS and before anything is read.
type sipListener struct {
	net.Listener
	conns *sipConnections
	tls   *tls.Config
}

func (l *sipListener) Accept() (net.Conn, error) {
	var wait time.Duration
	for {
		socket, err := l.Listener.Accept()
		if err != nil {
			// Out of file descriptors, or a peer that left at once: the
			// listener itself is fine. sipgo would stop at the first error.
			var temporary interface{ Temporary() bool }
			if !errors.As(err, &temporary) || !temporary.Temporary() {
				return nil, err
			}
			if wait == 0 {
				l.conns.gateway.appCtx.Logger().Warn("direct SIP listener could not accept a connection; retrying", "err", err)
			}
			wait = min(max(2*wait, 5*time.Millisecond), sipAcceptRetryMax)
			if !sleepSIPListener(l.conns.gateway.ctx, wait) {
				return nil, err
			}
			continue
		}
		wait = 0
		address := socket.RemoteAddr().String()
		if !l.conns.gateway.cfg.sourceAllowed(address) {
			_ = socket.Close()
			l.conns.refuse(address)
			continue
		}
		conn := &sipCarrierConn{Conn: socket, socket: socket, owner: l.conns, address: address}
		if l.tls != nil {
			conn.Conn = tls.Server(socket, l.tls)
		}
		conn.lastRead.Store(time.Now().UnixNano())
		_ = socket.SetReadDeadline(time.Now().Add(l.conns.firstMessage))
		l.conns.add(conn)
		return conn, nil
	}
}

func sleepSIPListener(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// serve opens the signaling socket, calls ready, and serves it until it fails
// or the gateway stops.
func (g *sipGateway) serve(ready func()) error {
	network, address := g.cfg.Transport, g.cfg.ListenAddress
	if network == "udp" {
		local, err := net.ResolveUDPAddr("udp", address)
		if err != nil {
			return fmt.Errorf("resolve SIP listen address: %w", err)
		}
		// Datagrams are bounded and checked by the request handlers.
		conn, err := net.ListenUDP("udp", local)
		if err != nil {
			return fmt.Errorf("listen for SIP: %w", err)
		}
		defer conn.Close()
		defer context.AfterFunc(g.ctx, func() { _ = conn.Close() })()
		ready()
		return g.server.ServeUDP(conn)
	}
	tlsConfig, err := g.cfg.tlsConfig()
	if err != nil {
		return err
	}
	socket, err := g.listenTCP("tcp", address)
	if err != nil {
		return fmt.Errorf("listen for SIP: %w", err)
	}
	defer socket.Close()
	defer context.AfterFunc(g.ctx, func() { _ = socket.Close() })()
	listener := &sipListener{Listener: socket, conns: g.connections, tls: tlsConfig}
	ready()
	if tlsConfig != nil {
		return g.server.ServeTLS(listener)
	}
	return g.server.ServeTCP(listener)
}

// Start opens the listener and keeps it open: if it fails later it is opened
// again, because nothing else would notice that no call can arrive.
func (g *sipGateway) Start() error {
	listenerDone := make(chan struct{})
	g.mu.Lock()
	g.listenerDone = listenerDone
	g.mu.Unlock()
	started := make(chan error, 1)
	go func() {
		defer close(listenerDone)
		opened, wait := false, sipListenerRetryMin
		for {
			begun := time.Now()
			err := g.serve(func() {
				g.listenerDown.Store(false)
				if !opened {
					opened = true
					started <- nil
				} else {
					g.appCtx.Logger().Info("direct SIP listener restarted")
				}
			})
			if !opened {
				started <- err
				return
			}
			if g.ctx.Err() != nil {
				return
			}
			g.listenerDown.Store(true)
			if time.Since(begun) > sipListenerRetryMax {
				wait = sipListenerRetryMin
			}
			g.appCtx.Logger().Error("direct SIP listener stopped; restarting it", "err", err, "retry_in", wait.String())
			if !sleepSIPListener(g.ctx, wait) {
				return
			}
			wait = min(2*wait, sipListenerRetryMax)
		}
	}()
	select {
	case err := <-started:
		return err
	case <-time.After(3 * time.Second):
		return errors.New("direct SIP listener did not become ready")
	}
}
