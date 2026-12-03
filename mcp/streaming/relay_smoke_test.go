//go:build smoke

package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Exercise the normal app surface end to end using two independent receiving
// streams. Killing a receiver must let its sibling and source continue.
func TestSmokeRelayFanout(t *testing.T) {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " unavailable")
		}
	}
	app, ctx := newTestApp(t)
	ctx.Config()["hls_segment_seconds"] = "1"
	ctx.Config()["destination_allow_private_hosts"] = "true"
	app.runnerFactory = newFFmpegRunner
	t.Cleanup(func() { _ = app.OnUnmount(ctx) })
	create := func(name string, continuous bool) *Stream {
		out, e := app.toolCreate(ctx, map[string]any{"name": name, "continuous": continuous})
		if e != nil {
			t.Fatal(e)
		}
		return out.(map[string]any)["stream"].(*Stream)
	}
	source := create("source", false)
	primary := create("primary", true)
	backup := create("backup", true)
	dest := func(s *Stream) Destination {
		out, e := app.destinationTool(ctx, map[string]any{"id": source.ID, "label": s.Name, "url": fmt.Sprintf("rtmp://127.0.0.1:%d/live", s.IngestPort), "stream_key": s.StreamKey}, "add")
		if e != nil {
			t.Fatal(e)
		}
		return out.(map[string]any)["destination"].(Destination)
	}
	first, second := dest(primary), dest(backup)
	publisher := exec.Command("ffmpeg", "-v", "error", "-nostdin", "-re", "-f", "lavfi", "-i", "testsrc2=size=128x72:rate=10", "-f", "lavfi", "-i", "sine=frequency=440", "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-g", "10", "-c:a", "aac", "-f", "flv", fmt.Sprintf("rtmp://127.0.0.1:%d/live/%s", source.IngestPort, source.StreamKey))
	time.Sleep(400 * time.Millisecond)
	if err := publisher.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { publisher.Process.Kill(); publisher.Wait() }()
	tickUntil := func(label string, predicate func() bool) {
		t.Helper()
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			if err := app.runWatchdog(context.Background(), ctx); err != nil {
				t.Fatal(err)
			}
			if predicate() {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		rows, _ := listDestinations(ctx, source.ProjectID, source.ID)
		t.Fatalf("%s: timed out, destinations %+v", label, rows)
	}
	mediaCount := func(s *Stream) int {
		paths, _ := filepath.Glob(filepath.Join(streamDataDir(ctx, s.StoragePrefix), "seg-*.ts"))
		return len(paths)
	}
	tickUntil("initial fanout", func() bool { return mediaCount(primary) >= 2 && mediaCount(backup) >= 2 })
	base := mediaCount(backup)
	if err := syscall.Kill(-app.runners[primary.ID].cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	tickUntil("primary recovers", func() bool {
		var connects int
		_ = ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM stream_events WHERE stream_id=? AND kind='destination_connected' AND json_extract(source_detail,'$.destination_id')=?`, source.ID, first.ID).Scan(&connects)
		return connects >= 2 && mediaCount(backup) > base+2 && mediaCount(primary) >= 4
	})
	if _, err := app.toolStop(ctx, map[string]any{"id": source.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(streamDataDir(ctx, source.StoragePrefix), replayPlaylistFile)); err != nil {
		t.Fatal(err)
	}
	if !mp4HasMoov(filepath.Join(streamDataDir(ctx, source.StoragePrefix), recordingFile)) {
		t.Fatal("missing finalized source recording")
	}
	var disconnects int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM stream_events WHERE stream_id=? AND kind='destination_disconnected' AND json_extract(source_detail,'$.destination_id')=?`, source.ID, second.ID).Scan(&disconnects); err != nil || disconnects != 1 {
		t.Fatalf("backup disconnected %d times: %v", disconnects, err)
	}
}

// A process-only crash on a native install leaves the machine and publisher
// network intact. Check that the replacement can acquire both the lock and
// the exact same TCP port even when the previous ffmpeg was idle in accept.
func TestSmokeNativeSidecarCrash(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	if dir := os.Getenv("STREAMING_CRASH_FIXTURE_DIR"); dir != "" {
		port, err := strconv.Atoi(os.Getenv("STREAMING_CRASH_FIXTURE_PORT"))
		if err != nil {
			t.Fatal(err)
		}
		owner, err := os.OpenFile(filepath.Join(dir, "owner.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err = syscall.Flock(int(owner.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		r, err := newFFmpegRunner(runnerOpts{streamID: 1, port: port, ffmpegBin: "ffmpeg", dataDir: dir, streamKey: "fixture", hlsTime: 1, hlsWindow: 3, continuous: true, retentionMinutes: 1, owner: owner})
		if err != nil {
			t.Fatal(err)
		}
		defer r.stop(time.Second)
		if err = os.WriteFile(filepath.Join(dir, "started"), []byte("ready"), 0600); err != nil {
			t.Fatal(err)
		}
		select {
		case ex := <-r.done:
			t.Fatalf("fixture listener exited: %v", ex.err)
		case <-time.After(20 * time.Second):
		}
		return
	}
	dir := t.TempDir()
	port, err := pickFreePort()
	if err != nil {
		t.Fatal(err)
	}
	victim := exec.Command(os.Args[0], "-test.run=^TestSmokeNativeSidecarCrash$")
	victim.Stdout = os.Stdout
	victim.Stderr = os.Stderr
	victim.Env = append(os.Environ(), "STREAMING_CRASH_FIXTURE_DIR="+dir, fmt.Sprintf("STREAMING_CRASH_FIXTURE_PORT=%d", port))
	if err = victim.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if victim.ProcessState == nil {
			victim.Process.Kill()
			victim.Wait()
		}
	}()
	deadline := time.Now().Add(8 * time.Second)
	for {
		_, e := os.Stat(filepath.Join(dir, "started"))
		if e == nil && probeTCPPort(port) != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("listener did not start (fixture ready file: %v)", e)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err = victim.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = victim.Wait()
	lock, err := os.OpenFile(filepath.Join(dir, "owner.lock"), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	deadline = time.Now().Add(6 * time.Second)
	for {
		if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil && probeTCPPort(port) == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("orphaned listener or ownership lock survived native sidecar death")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A relay process can remain alive after it stops sending. A blocked process
// must time out even when no further progress callbacks will ever arrive.
func TestSmokeRelayStall(t *testing.T) {
	if testing.Short() {
		t.Skip("real-time stall deadline")
	}
	a, ctx := newTestApp(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "ffmpeg")
	if e := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 120\n"), 0700); e != nil {
		t.Fatal(e)
	}
	probe := filepath.Join(dir, "ffprobe")
	if e := os.WriteFile(probe, []byte(`#!/bin/sh
echo '{"streams":[{"codec_type":"video","codec_name":"h264"},{"codec_type":"audio","codec_name":"aac"}]}'
`), 0700); e != nil {
		t.Fatal(e)
	}
	ctx.Config()["ffmpeg_path"] = bin
	ctx.Config()["destination_allow_private_hosts"] = "true"
	sink, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer sink.Close()
	run, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	err := a.forwardMedia(run, ctx, relaySecret{URL: "rtmp://" + sink.Addr().String() + "/live", Key: "fixture"}, "segment", "playlist", func(relayProgress) { t.Error("progress from blocked relay") })
	if err == nil || !strings.Contains(err.Error(), "stalled") || run.Err() != nil {
		t.Fatalf("expected stall watchdog to reap child, got %v", err)
	}
}
