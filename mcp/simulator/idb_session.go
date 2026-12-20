package main

// IDB's noninteractive shell dispatches each command through one gRPC client.
// Only the worker talks to this child, over private pipes. No new listener,
// Python environment or companion management is needed.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const idbIdleTimeout = 30 * time.Second

// Recreating a companion after device shutdown can exceed the normal
// five-second command deadline. Only the initial probe/frame waits longer.
const idbStartupTimeout = 15 * time.Second

// One session per device, shared by live viewers and HTTP/tool input.
// The pool lock is never held across device I/O.
type idbPool struct {
	mu      sync.Mutex
	devices map[string]*idbSession
}

type idbSession struct {
	udid   string
	refs   int
	idle   *time.Timer
	ctx    context.Context
	cancel context.CancelFunc

	mu           sync.Mutex // serialize complete request/response exchanges
	shell        *idbShell
	fallbackSize [2]int
	retryAfter   time.Time
}

func (p *idbPool) acquire(udid string) (*idbSession, func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.devices == nil {
		p.devices = make(map[string]*idbSession)
	}
	s := p.devices[udid]
	if s == nil {
		ctx, cancel := context.WithCancel(context.Background())
		s = &idbSession{udid: udid, ctx: ctx, cancel: cancel}
		p.devices[udid] = s
	}
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	s.refs++
	return s, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		s.refs--
		if s.refs != 0 || p.devices[udid] != s {
			return
		}
		var timer *time.Timer
		timer = time.AfterFunc(idbIdleTimeout, func() {
			p.mu.Lock()
			if p.devices[udid] != s || s.idle != timer {
				p.mu.Unlock()
				return
			}
			delete(p.devices, udid)
			p.mu.Unlock()
			s.close()
		})
		s.idle = timer
	}
}

func (p *idbPool) stop(udid string) {
	p.mu.Lock()
	var closing []*idbSession
	for id, s := range p.devices {
		if udid != "" && udid != id {
			continue
		}
		delete(p.devices, id)
		if s.idle != nil {
			s.idle.Stop()
		}
		closing = append(closing, s)
	}
	p.mu.Unlock()
	for _, s := range closing {
		s.close()
	}
}

func (s *idbSession) close() {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reset()
}

func (s *idbSession) reset() {
	if s.shell != nil {
		s.shell.close()
		s.shell = nil
	}
}

func (s *idbSession) warm() {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.connect()
}

// connect only sends a read-only probe. An older idb without shell support
// can use the single-command path without risking duplicate input.
func (s *idbSession) connect() error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.shell != nil {
		select {
		case <-s.shell.done:
			s.reset()
		default:
			return nil
		}
	}
	if time.Now().Before(s.retryAfter) {
		return nil
	}
	shell, err := startIDBShell(s.ctx, s.udid)
	if err != nil {
		s.retryAfter = time.Now().Add(idbIdleTimeout)
		return s.ctx.Err()
	}
	if !strings.EqualFold(shell.device.UDID, s.udid) {
		shell.close()
		return errors.New("idb shell returned a different device")
	}
	s.shell = shell
	return nil
}

type idbShell struct {
	cmd     *exec.Cmd
	in, out *os.File
	reader  *bufio.Reader
	done    chan struct{}
	device  idbDescription
}

func startIDBShell(ctx context.Context, udid string) (*idbShell, error) {
	cmd := exec.CommandContext(ctx, "idb", "shell", "--no-prompt", "--udid", udid)
	stdin, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}

	out, stdout, err := os.Pipe()
	if err != nil {
		stdin.Close()
		in.Close()
		return nil, err
	}

	cmd.Stdin, cmd.Stdout = stdin, stdout
	err = cmd.Start()
	stdin.Close()
	stdout.Close()
	if err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	c := &idbShell{cmd: cmd, in: in, out: out, reader: bufio.NewReaderSize(out, 64<<10), done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(c.done) }()
	if err := c.command("describe --json", idbStartupTimeout, true); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func (c *idbShell) close() {
	_ = c.in.Close()
	_ = c.out.Close()
	_ = c.cmd.Process.Kill()
	<-c.done
}

// IDB emits one line of JSON for describe and one status line per command.
// Bound both pipes and never surface raw child output (it may contain text).
func (c *idbShell) command(line string, timeout time.Duration, describe bool) error {
	if strings.ContainsAny(line, "\r\n\x00") {
		return errors.New("invalid idb command line")
	}
	deadline := time.Now().Add(timeout)
	if err := c.in.SetWriteDeadline(deadline); err != nil {
		return err
	}
	if err := c.out.SetReadDeadline(deadline); err != nil {
		return err
	}
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		return fmt.Errorf("idb shell write: %w", err)
	}
	if describe {
		data, err := c.reader.ReadSlice('\n')
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &c.device); err != nil {
			return err
		}
	}
	ack, err := c.reader.ReadSlice('\n')
	if err != nil {
		return fmt.Errorf("idb shell acknowledgment: %w", err)
	}
	if strings.TrimSpace(string(ack)) != "SUCCESS=1" {
		return errors.New("idb shell command failed")
	}
	return nil
}
