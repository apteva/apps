package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

var errConflict = errors.New("workload operation conflict")

type workloadGuard struct {
	token            chan struct{}
	refs             int
	cancel           context.CancelFunc
	destroyRequested bool
}

func (a *App) lockWorkload(ctx context.Context, id string, creating bool) (context.Context, func(), error) {
	a.guardMu.Lock()
	if a.guards == nil {
		a.guards = map[string]*workloadGuard{}
	}
	g := a.guards[id]
	if g == nil {
		g = &workloadGuard{token: make(chan struct{}, 1)}
		a.guards[id] = g
	}
	g.refs++
	a.guardMu.Unlock()
	select {
	case g.token <- struct{}{}:
	case <-ctx.Done():
		a.releaseGuard(id, g)
		return ctx, nil, ctx.Err()
	}
	child, cancel := context.WithCancel(ctx)
	a.guardMu.Lock()
	if creating && g.destroyRequested {
		a.guardMu.Unlock()
		cancel()
		<-g.token
		a.releaseGuard(id, g)
		return ctx, nil, errConflict
	}
	if creating {
		g.cancel = cancel
	}
	a.guardMu.Unlock()
	return child, func() {
		cancel()
		a.guardMu.Lock()
		g.cancel = nil
		a.guardMu.Unlock()
		<-g.token
		a.releaseGuard(id, g)
	}, nil
}
func (a *App) cancelCreation(id string) {
	a.guardMu.Lock()
	defer a.guardMu.Unlock()
	if a.guards == nil {
		a.guards = map[string]*workloadGuard{}
	}
	g := a.guards[id]
	if g == nil {
		g = &workloadGuard{token: make(chan struct{}, 1)}
		a.guards[id] = g
	}
	g.destroyRequested = true
	if g.cancel != nil {
		g.cancel()
	}
}

// tailBuffer bounds allocation while retaining the newest bytes and the full count.
type tailBuffer struct {
	mu           sync.Mutex
	data         []byte
	limit, total int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	b.total += n
	if b.limit <= 0 {
		return n, nil
	}
	if n >= b.limit {
		b.data = append(b.data[:0], p[n-b.limit:]...)
	} else {
		drop := len(b.data) + n - b.limit
		if drop > 0 {
			copy(b.data, b.data[drop:])
			b.data = b.data[:len(b.data)-drop]
		}
		b.data = append(b.data, p...)
	}
	return n, nil
}
func (b *tailBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return string(b.data) }
func executionOutputLimit(n int) int {
	if n <= 0 {
		return 1048576
	}
	if n > maxDockerOutputBytes {
		return maxDockerOutputBytes
	}
	return n
}
func dockerCombined(ctx context.Context, args ...string) (string, error) {
	b := &tailBuffer{limit: maxDockerOutputBytes}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout = b
	cmd.Stderr = b
	if err := cmd.Run(); err != nil {
		return b.String(), formatDockerError(args, err.Error()+": "+b.String())
	}
	return b.String(), nil
}

// Helpers have identities and explicit cleanup; killing the docker CLI alone does
// not stop a container already created by the daemon.
func helperContainer(ctx context.Context, input []byte, limit int, args ...string) (output string, resultErr error) {
	name := "containers-helper-" + newWorkloadID()[4:]
	base := []string{"run", "--rm", "--name", name, "--memory", "256m", "--cpus", "1", "--pids-limit", "64"}
	hasNetwork := false
	for _, arg := range args {
		if arg == "--network" {
			hasNetwork = true
		}
	}
	if !hasNetwork {
		base = append(base, "--network", "none")
	}
	base = append(base, args...)
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := removeHelper(c, name); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	// Not CommandContext: killing the CLI while the daemon is still creating
	// the helper leaves it in Created, after our removal already found
	// nothing. On cancel the CLI stays alive and the helper is removed by name
	// until the CLI returns, which also catches a create that lands late.
	cmd := exec.Command("docker", base...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	out := &hardLimitBuffer{limit: limit, cancel: cancel}
	stderr := newLimitedBuffer(maxDockerErrorBytes)
	cmd.Stdout = out
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("helper failed: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	stopped := false
	select {
	case err = <-done:
	case <-child.Done():
		stopped = true
		err = stopHelper(name, cmd, done)
	}
	if out.exceeded {
		return "", errors.New("helper output exceeds byte limit")
	}
	if stopped {
		return "", fmt.Errorf("helper cancelled: %w", ctx.Err())
	}
	if err != nil {
		return "", fmt.Errorf("helper failed: %w: %s", err, stderr.String())
	}
	return out.buf.String(), nil
}

const helperStopGrace = 30 * time.Second

// stopHelper removes a cancelled helper by name until its docker CLI exits.
// If the CLI does not exit within helperStopGrace it is killed, and removal
// keeps retrying briefly for a create the daemon finishes afterwards.
func stopHelper(name string, cmd *exec.Cmd, done <-chan error) error {
	deadline := time.After(helperStopGrace)
	for {
		forceRemove(name)
		select {
		case err := <-done:
			return err
		case <-deadline:
			_ = cmd.Process.Kill()
			err := <-done
			for i := 0; i < 20; i++ {
				time.Sleep(250 * time.Millisecond)
				forceRemove(name)
			}
			return err
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func forceRemove(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "docker", "rm", "-f", name).Run()
}

// containerTreeKill runs as user (the session's or command's own user, or the
// container default when empty): without capabilities only the owner can
// read a process's environment and signal it.
func containerTreeKill(ctx context.Context, container, dir, user string) error {
	if dir == "" {
		return nil
	}
	// /proc is available on Linux workloads; snapshot descendants before killing
	// their parents. No signals are sent outside this session's process tree.
	script := `root=$(cat "$1/pid" 2>/dev/null) || exit 0
case "$root" in ''|*[!0-9]*|0|1) exit 1;; esac
pids="$root"
mark="${1##*/}"
` + processTreeCollectScript + `
collect
for pid in $pids; do kill -KILL "$pid" 2>/dev/null || true; done
collect
for pid in $pids; do kill -KILL "$pid" 2>/dev/null || true; done`
	_, err := docker(ctx, execAs(user, container, "/bin/sh", "-c", script, "sh", dir)...)
	return err
}

// inputError marks a mistake in the request, reported as HTTP 400. Docker and
// host failures are never input errors, whatever their text says.
type inputError struct{ err error }

func (e inputError) Error() string { return e.err.Error() }
func (e inputError) Unwrap() error { return e.err }

func typedInputError(err error) error { return inputError{fmt.Errorf("invalid input: %w", err)} }
func isInputError(err error) bool {
	var in inputError
	return errors.As(err, &in)
}

type hardLimitBuffer struct {
	buf      bytes.Buffer
	limit    int
	cancel   context.CancelFunc
	exceeded bool
}

func (b *hardLimitBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		b.exceeded = true
		b.cancel()
		return 0, errors.New("output limit exceeded")
	}
	return b.buf.Write(p)
}

func (a *App) releaseGuard(id string, g *workloadGuard) {
	a.guardMu.Lock()
	defer a.guardMu.Unlock()
	g.refs--
	if g.refs == 0 && a.guards[id] == g {
		delete(a.guards, id)
	}
}

func removeHelper(ctx context.Context, name string) error {
	for {
		out, err := exec.CommandContext(ctx, "docker", "rm", "-f", name).CombinedOutput()
		if err == nil || strings.Contains(strings.ToLower(string(out)), "no such container") {
			return nil
		}
		if !strings.Contains(strings.ToLower(string(out)), "removal") {
			return fmt.Errorf("helper cleanup %s: %w: %s", name, err, out)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
