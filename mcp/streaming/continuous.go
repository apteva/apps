package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func (a *App) idleContinuous(ctx *sdk.AppCtx, s *Stream) error {
	_, err := ctx.AppDB().Exec(`UPDATE streams SET status='idle',error=NULL,current_viewers=0,current_bitrate_kbps=0,current_fps=0 WHERE project_id=? AND id=? AND desired_running=1`, s.ProjectID, s.ID)
	a.invalidatePlayback(s.ProjectID, s.ID)
	return err
}

// Called under lifecycle ownership at mount and on every watchdog pass.
// A temporarily occupied port or a failed spawn leaves intent intact for retry.
func (a *App) restoreContinuous(ctx *sdk.AppCtx) error {
	rows, err := ctx.AppDB().Query(`SELECT ` + streamColumns + ` FROM streams WHERE continuous=1 AND desired_running=1 ORDER BY id`)
	if err != nil {
		return err
	}
	var streams []*Stream
	for rows.Next() {
		s, e := scanStream(rows)
		if e != nil {
			rows.Close()
			return e
		}
		streams = append(streams, s)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	// Do not take a sibling channel's healthy port when another has to move.
	reserved := make(map[int]bool, len(streams))
	for _, s := range streams {
		reserved[s.IngestPort] = true
	}
	for _, s := range streams {
		a.runnersMu.Lock()
		active := a.runners[s.ID] != nil
		a.runnersMu.Unlock()
		if active {
			continue
		}
		if err := a.idleContinuous(ctx, s); err != nil {
			return err
		}
		if !a.reserveSlot(a.maxConcurrent(ctx)) {
			continue
		}
		if err := a.restoreListener(ctx, s, reserved); err != nil {
			a.releaseSlot()
			ctx.Logger().Warn("continuous listener unavailable", "id", s.ID, "error", err)
		}
	}
	return nil
}

func (a *App) restoreListener(ctx *sdk.AppCtx, s *Stream, reserved map[int]bool) error {
	port, err := a.ports.allocatePreferred(s.IngestPort, reserved)
	if err != nil {
		return err
	}
	dir := streamDataDir(ctx, s.StoragePrefix)
	start, err := prepareSessionDir(dir)
	if err != nil {
		a.ports.release(port)
		return err
	}
	r, err := a.runnerFactory(runnerOpts{
		owner: a.owner, streamID: s.ID, port: port,
		ffmpegBin: a.ffmpegPath(ctx), dataDir: dir, streamKey: s.StreamKey,
		hlsTime: a.hlsSegmentSeconds(ctx), hlsWindow: a.hlsWindowSegments(ctx),
		startNumber: start, continuous: true, retentionMinutes: s.LiveRetentionMinutes,
	})
	if err != nil {
		a.ports.release(port)
		return err
	}
	if _, err = ctx.AppDB().Exec(`UPDATE streams SET ingest_port=? WHERE project_id=? AND id=?`, port, s.ProjectID, s.ID); err != nil {
		a.stopRunner(ctx, r)
		return err
	}
	a.commitRunner(s.ID, r)
	if port != s.IngestPort {
		emitStreamEvent(ctx, s, "ingest_moved", "", map[string]any{"ingest_port": port})
	}
	return nil
}

func segmentNumber(name string) (int, bool) {
	m := rxSegmentName.FindStringSubmatch(name)
	if len(m) != 2 {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// Continuous streams keep timing data beside each retained segment. The runner
// is the sole writer and the finalizer waits for its last harvest before reading.
func (r *streamRunner) harvestContinuous(seen map[string]bool, lastSweep *time.Time) {
	body, err := os.ReadFile(filepath.Join(r.dataDir, indexPlaylistFile))
	if err != nil {
		return
	}
	window := parsePlaylistDurations(string(body))
	boundary := false
	for _, line := range strings.Split(string(body), "\n") {
		name := strings.TrimSpace(line)
		if name == "#EXT-X-DISCONTINUITY" {
			boundary = true
			continue
		}
		n, ok := segmentNumber(name)
		if !ok {
			continue
		}
		duration := window[name]
		if duration > 0 && !seen[name] {
			path := filepath.Join(r.dataDir, name+".duration")
			// Across a restart, a previous session's entries can still be in the playlist.
			if n >= r.startNumber {
				data := fmt.Sprintf("%f %t", duration, boundary || n == r.startNumber && n > 0)
				if err := os.WriteFile(path, []byte(data), 0600); err == nil {
					seen[name] = true
				}
			}
		}
		boundary = false
	}
	for name := range seen {
		if _, present := window[name]; !present {
			delete(seen, name)
		}
	}
	if len(window) > 0 && time.Since(*lastSweep) >= time.Minute {
		pruneContinuousSegments(r.dataDir, window, time.Now().Add(-time.Duration(r.retentionMinutes)*time.Minute))
		*lastSweep = time.Now()
	}
}

func pruneContinuousSegments(dir string, window map[string]float64, cutoff time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	// Retain everything from the oldest advertised segment onward, including
	// the new segment FFmpeg is still writing and has yet to publish.
	var first int
	found := false
	for name := range window {
		if n, ok := segmentNumber(name); ok && (!found || n < first) {
			first = n
			found = true
		}
	}
	if !found {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		n, ok := segmentNumber(strings.TrimSuffix(name, ".duration"))
		if !ok || n >= first {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if strings.HasSuffix(name, ".duration") {
			if _, err := os.Stat(filepath.Join(dir, strings.TrimSuffix(name, ".duration"))); !os.IsNotExist(err) {
				continue
			}
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}
