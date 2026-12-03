package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	sdk "github.com/apteva/app-sdk"
)

// The platform may start a new sidecar before retiring the previous version.
// Keep playback and health available during handoff. Only the lock holder may
// reconcile the database, allocate ingest listeners or supervise destinations.
func (a *App) acquireOwnership(ctx *sdk.AppCtx) error {
	f, err := os.OpenFile(filepath.Join(ctx.DataDir(), "streaming-owner.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil
		}
		return err
	}
	if _, err = ctx.AppDB().Exec(`UPDATE stream_destinations SET status='idle',current_bitrate_kbps=0,current_fps=0 WHERE status IN ('connecting','live','retrying')`); err != nil {
		f.Close()
		return err
	}
	if err = a.reconcileOrphans(ctx); err != nil {
		f.Close()
		return err
	}
	a.owner = f
	a.standby = false
	return nil
}

const continuousChildArg = "--continuous-ingest-child"

// A continuous FFmpeg listener can outlive a crashed native sidecar, including
// on macOS. Its small parent watches an inherited pipe. EOF kills and reaps
// FFmpeg even while it is blocked waiting for a publisher. The helper also
// holds the installation lock until that writer has exited.
func runContinuousChild() {
	if len(os.Args) < 3 || os.Args[1] != continuousChildArg {
		return
	}
	lease := os.NewFile(3, "sidecar lifetime")
	run, cancel := context.WithCancel(context.Background())
	go func() { _, _ = io.Copy(io.Discard, lease); cancel() }()
	signals := make(chan os.Signal, 1)
	// Normal stop signals target the whole group. FFmpeg handles those directly,
	// and this process must stay alive long enough to reap it.
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	child := exec.CommandContext(run, os.Args[2], os.Args[3:]...)
	child.Stderr = os.Stderr
	if err := child.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			os.Exit(exit.ExitCode())
		}
		os.Exit(1)
	}
	os.Exit(0)
}

func continuousCommand(bin string, args []string, owner *os.File) (*exec.Cmd, *os.File, error) {
	bin, err := exec.LookPath(bin)
	if err != nil {
		return nil, nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.Command(self, append([]string{continuousChildArg, bin}, args...)...)
	cmd.ExtraFiles = []*os.File{reader}
	if owner != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, owner)
	}
	return cmd, writer, nil
}
