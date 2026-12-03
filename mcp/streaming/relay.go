package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type relayJob struct {
	stream int64
	cancel context.CancelFunc
	done   chan struct{}
}
type relayProgress struct {
	mediaUS, bytes int64
	fps            float64
}
type relayAttempt func(context.Context, *sdk.AppCtx, relaySecret, string, string, func(relayProgress)) error
type terminalRelayError struct{ message string }

func (e terminalRelayError) Error() string { return e.message }

func (a *App) stopRelay(id int64) {
	if job := a.relays[id]; job != nil {
		job.cancel()
		<-job.done
		delete(a.relays, id)
	}
}
func (a *App) stopRelays(stream int64) {
	for _, job := range a.relays {
		if stream == 0 || job.stream == stream {
			job.cancel()
		}
	}
	for id, job := range a.relays {
		if stream == 0 || job.stream == stream {
			a.stopRelay(id)
		}
	}
}

func latestSegment(dir string, start int) (string, bool) {
	body, err := os.ReadFile(filepath.Join(dir, indexPlaylistFile))
	if err != nil {
		return "", false
	}
	lines := strings.Split(string(body), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		name := strings.TrimSpace(lines[i])
		n, ok := segmentNumber(name)
		if !ok {
			continue
		}
		if n < start {
			return "", false
		}
		path := filepath.Join(dir, name)
		st, e := os.Stat(path)
		return path, e == nil && st.Mode().IsRegular() && st.Size() > 0
	}
	return "", false
}

func (a *App) startEligibleRelays(ctx *sdk.AppCtx) error {
	rows, err := ctx.AppDB().Query(`SELECT d.project_id,d.stream_id,d.id FROM stream_destinations d JOIN streams s ON s.id=d.stream_id AND s.project_id=d.project_id WHERE d.enabled=1 AND d.status!='failed' AND s.status='live'`)
	if err != nil {
		return err
	}
	type ref struct {
		pid        string
		stream, id int64
	}
	var refs []ref
	for rows.Next() {
		var r ref
		if err = rows.Scan(&r.pid, &r.stream, &r.id); err != nil {
			rows.Close()
			return err
		}
		refs = append(refs, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if a.relays == nil {
		a.relays = map[int64]*relayJob{}
	}
	for _, r := range refs {
		if job := a.relays[r.id]; job != nil {
			select {
			case <-job.done:
				delete(a.relays, r.id)
			default:
				continue
			}
		}
		a.runnersMu.Lock()
		runner := a.runners[r.stream]
		a.runnersMu.Unlock()
		if runner == nil || runner.startedAt.Load() == 0 {
			continue
		}
		if _, ok := latestSegment(runner.dataDir, runner.startNumber); !ok {
			continue
		}
		s, e := a.dbGet(ctx, r.pid, r.stream)
		if e != nil {
			return e
		}
		if s == nil {
			continue
		}
		run, cancel := context.WithCancel(context.Background())
		job := &relayJob{r.stream, cancel, make(chan struct{})}
		a.relays[r.id] = job
		go func() { defer close(job.done); defer cancel(); a.superviseRelay(run, ctx, s, r.id, runner) }()
	}
	return nil
}

func (a *App) superviseRelay(run context.Context, ctx *sdk.AppCtx, s *Stream, id int64, r *streamRunner) {
	state := "idle"
	failures := 0
	set := func(next, msg string, kbps int, fps float64, progress string) {
		res, err := ctx.AppDB().Exec(`UPDATE stream_destinations SET status=?,last_error=?,consecutive_failures=?,current_bitrate_kbps=?,current_fps=?,last_progress_at=COALESCE(NULLIF(?,''),last_progress_at) WHERE project_id=? AND stream_id=? AND id=?`, next, msg, failures, kbps, fps, progress, s.ProjectID, s.ID, id)
		if err != nil {
			ctx.Logger().Warn("relay status write failed", "destination_id", id)
			return
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return
		}
		if next != state {
			if state == "live" {
				destinationEvent(ctx, s, id, "disconnected")
			}
			switch next {
			case "live":
				destinationEvent(ctx, s, id, "connected")
			case "failed":
				destinationEvent(ctx, s, id, "failed")
			}
			state = next
		}
	}
	defer func() {
		if run.Err() != nil {
			set("idle", "", 0, 0, "")
		}
	}()
	attempt := a.relayFactory
	if attempt == nil {
		attempt = a.forwardMedia
	}
	for run.Err() == nil {
		set("connecting", "", 0, 0, "")
		secret, err := readSecret(ctx, s.ProjectID, s.ID, id)
		if err != nil {
			set("failed", "destination credential unavailable", 0, 0, "")
			return
		}
		segment, ready := latestSegment(r.dataDir, r.startNumber)
		var lastWrite, liveSince time.Time
		var lastBytes int64
		var lastKbps int
		if ready {
			err = attempt(run, ctx, secret, segment, filepath.Join(r.dataDir, indexPlaylistFile), func(p relayProgress) {
				now := time.Now()
				if liveSince.IsZero() {
					liveSince = now
				}
				if !lastWrite.IsZero() && now.Sub(lastWrite) < 10*time.Second {
					return
				}
				kbps := 0
				if !lastWrite.IsZero() && p.bytes >= lastBytes {
					kbps = int(float64(p.bytes-lastBytes) * 8 / now.Sub(lastWrite).Seconds() / 1000)
				}
				if now.Sub(liveSince) >= 60*time.Second {
					failures = 0
				}
				if kbps == 0 && lastKbps > 0 {
					ctx.Logger().Warn("relay output bitrate dropped to zero", "stream_id", s.ID, "destination_id", id)
				}
				lastKbps = kbps
				set("live", "", kbps, p.fps, nowStamp())
				lastWrite = now
				lastBytes = p.bytes
			})
		}
		if run.Err() != nil {
			return
		}
		failures++
		var fatal terminalRelayError
		if errors.As(err, &fatal) {
			set("failed", fatal.message, 0, 0, "")
			return
		}
		msg := "relay interrupted"
		if err != nil {
			msg = strings.ReplaceAll(err.Error(), secret.URL, "[redacted]")
			msg = strings.ReplaceAll(msg, secret.Key, "[redacted]")
		}
		set("retrying", msg, 0, 0, "")
		if failures == 3 || failures == 10 {
			ctx.Logger().Warn("relay repeatedly interrupted", "stream_id", s.ID, "destination_id", id, "attempts", failures)
		}
		wait := min(2<<min(failures-1, 16), configPositive(ctx, "relay_backoff_max_seconds", 60))
		select {
		case <-time.After(time.Duration(wait) * time.Second):
		case <-run.Done():
			return
		}
	}
}

func checkRelayCodecs(ctx context.Context, bin, segment string) error {
	probe := filepath.Join(filepath.Dir(bin), "ffprobe")
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(probeCtx, probe, "-v", "error", "-show_entries", "stream=codec_type,codec_name", "-of", "json", segment).Output()
	if err != nil {
		return errors.New("media probe failed (ffprobe required)")
	}
	var data struct {
		Streams []struct {
			Type string `json:"codec_type"`
			Name string `json:"codec_name"`
		}
	}
	if json.Unmarshal(raw, &data) != nil {
		return errors.New("invalid media probe result")
	}
	var video, audio bool
	for _, s := range data.Streams {
		switch s.Type {
		case "video":
			if !video {
				if s.Name != "h264" {
					return terminalRelayError{"destination requires H.264 video"}
				}
				video = true
			}
		case "audio":
			if !audio {
				if s.Name != "aac" {
					return terminalRelayError{"destination requires AAC audio"}
				}
				audio = true
			}
		}
	}
	if !video || !audio {
		return terminalRelayError{"destination requires H.264 video and AAC audio"}
	}
	return nil
}

func (a *App) forwardMedia(parent context.Context, ctx *sdk.AppCtx, secret relaySecret, segment, playlist string, report func(relayProgress)) error {
	run, cancel := context.WithCancel(parent)
	defer cancel()
	bin := a.ffmpegPath(ctx)
	if err := checkRelayCodecs(run, bin, segment); err != nil {
		return err
	}
	dial, finish := context.WithTimeout(run, 10*time.Second)
	target, err := resolveTarget(dial, secret.URL, allowPrivate(ctx))
	finish()
	if err != nil {
		return err
	}
	listener, err := target.bridge(run, nil)
	if err != nil {
		return err
	}
	defer listener.Close()
	app := strings.TrimPrefix(target.url.EscapedPath(), "/")
	if target.url.RawQuery != "" {
		app += "?" + target.url.RawQuery
	}
	cmd := exec.CommandContext(run, bin, "-nostdin", "-hide_banner", "-nostats", "-loglevel", "error", "-progress", "pipe:1", "-live_start_index", "-1", "-re", "-i", playlist,
		"-map", "0:v:0", "-map", "0:a:0", "-c", "copy", "-f", "flv", "-flvflags", "no_duration_filesize", "-rw_timeout", "10000000",
		"-rtmp_tcurl", secret.URL, "-rtmp_app", app, "-rtmp_playpath", secret.Key, "rtmp://"+listener.Addr().String()+"/relay/output")
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 2 * time.Second
	var rejected atomic.Bool
	// Raw stderr may contain credentials. Classify it in memory and discard it.
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return errors.New("relay stderr unavailable")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errors.New("relay progress unavailable")
	}
	if err = cmd.Start(); err != nil {
		return errors.New("cannot start relay ffmpeg")
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := strings.ToLower(scanner.Text())
			if strings.Contains(line, "netstream.publish.badauth") || strings.Contains(line, "authentication failed") || strings.Contains(line, "unauthorized") || strings.Contains(line, "403 forbidden") {
				rejected.Store(true)
			}
		}
		io.Copy(io.Discard, stderr)
	}()
	stalled := atomic.Bool{}
	timeout := time.Duration(max(30, 4*a.hlsSegmentSeconds(ctx))) * time.Second
	var latest atomic.Int64
	latest.Store(time.Now().UnixNano())
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-run.Done():
				return
			case <-tick.C:
				if time.Since(time.Unix(0, latest.Load())) >= timeout {
					stalled.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	scan := bufio.NewScanner(stdout)
	var p relayProgress
	var previous int64
	for scan.Scan() {
		k, v, ok := strings.Cut(scan.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "out_time_us":
			p.mediaUS, _ = strconv.ParseInt(v, 10, 64)
		case "fps":
			p.fps, _ = strconv.ParseFloat(v, 64)
		case "total_size":
			p.bytes, _ = strconv.ParseInt(v, 10, 64)
		case "progress":
			if p.mediaUS > previous {
				previous = p.mediaUS
				latest.Store(time.Now().UnixNano())
				report(p)
			}
		}
	}
	io.Copy(io.Discard, stdout)
	<-drained
	_ = cmd.Wait()
	cancel()
	<-monitorDone
	if rejected.Load() {
		return terminalRelayError{"destination rejected the publishing credentials"}
	}
	if stalled.Load() {
		return fmt.Errorf("media progress stalled for %s", timeout)
	}
	return errors.New("destination connection ended")
}
