package main

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func createChannel(t *testing.T, a *App, ctx *sdk.AppCtx, continuous bool) *Stream {
	t.Helper()
	v, e := a.toolCreate(ctx, map[string]any{"name": "test", "continuous": continuous})
	if e != nil {
		t.Fatal(e)
	}
	return v.(map[string]any)["stream"].(*Stream)
}

func TestDestinationCredentialsAndScope(t *testing.T) {
	a, ctx := newTestApp(t)
	s := createChannel(t, a, ctx, true)
	key := "dummy-provider-key-1234"
	args := map[string]any{"id": s.ID, "label": "primary", "url": "rtmps://203.0.113.1/live2?token=private-query", "stream_key": key}
	value, err := a.destinationTool(ctx, args, "add")
	if err != nil {
		t.Fatal(err)
	}
	dest := value.(map[string]any)["destination"].(Destination)
	if dest.KeyHint != "••••1234" || dest.Endpoint != "rtmps://203.0.113.1" {
		t.Fatal(dest)
	}
	for _, f := range []func() (any, error){
		func() (any, error) { return a.toolGet(ctx, args) }, func() (any, error) { return a.toolGetMetrics(ctx, args) }, func() (any, error) { return a.destinationTool(ctx, map[string]any{"id": s.ID}, "list") },
	} {
		result, e := f()
		if e != nil {
			t.Fatal(e)
		}
		raw, _ := json.Marshal(result)
		if strings.Contains(string(raw), key) || strings.Contains(string(raw), "private-query") {
			t.Fatal("credential in response")
		}
	}
	var sealed string
	if err = ctx.AppDB().QueryRow("SELECT sealed_key FROM stream_destinations WHERE id=?", dest.ID).Scan(&sealed); err != nil || strings.Contains(sealed, key) || strings.Contains(sealed, "private-query") {
		t.Fatal("plaintext in DB or missing row", err)
	}
	mode, e := os.Stat(filepath.Join(ctx.DataDir(), "streaming-destinations.key"))
	if e != nil || mode.Mode().Perm() != 0600 {
		t.Fatal("keyfile permissions", e)
	}
	if _, e := readSecret(ctx, "different-project", s.ID, dest.ID); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
	ctx.Config()["max_destinations_per_stream"] = "1"
	if _, e := a.destinationTool(ctx, args, "add"); e == nil {
		t.Fatal("destination limit ignored")
	}
	patch := map[string]any{"id": s.ID, "destination_id": dest.ID, "stream_key": "replacement-key"}
	if _, e := a.destinationTool(ctx, patch, "update"); e != nil {
		t.Fatal(e)
	}
	sec, e := readSecret(ctx, s.ProjectID, s.ID, dest.ID)
	if e != nil || sec.Key != "replacement-key" || sec.URL != args["url"] {
		t.Fatal("patch lost fields", e)
	}
	path := filepath.Join(ctx.DataDir(), "streaming-destinations.key")
	if err := os.Rename(path, path+".backup"); err != nil {
		t.Fatal(err)
	}
	if _, e := readSecret(ctx, s.ProjectID, s.ID, dest.ID); e == nil {
		t.Fatal("read without master key")
	}
	if _, e := destinationCipher(ctx, true); e == nil {
		t.Fatal("replaced lost master key")
	}
	if _, e := a.toolDelete(ctx, map[string]any{"id": s.ID}); e != nil {
		t.Fatal(e)
	}
	var n int
	if e := ctx.AppDB().QueryRow("SELECT COUNT(*) FROM stream_destinations").Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}

func TestRelayDestinationPolicyAndTLS(t *testing.T) {
	for _, raw := range []string{"http://example.test", "rtmp://127.0.0.1/live", "rtmp://[::1]/live", "rtmps://192.168.10.1/live", "rtmp://169.254.1.1/app", "rtmp://[::ffff:10.1.2.3]/app", "rtmp://100.64.0.1/live", "rtmp://user:pass@203.0.113.2/app"} {
		if _, e := resolveTarget(context.Background(), raw, false); e == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	// Keep the vetted socket address while preserving the original hostname for
	// SNI and verification. An untrusted receiver must see no application data.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer srv.Close()
	u, _ := url.Parse("rtmps://provider.invalid/live")
	target := relayTarget{u, srv.Listener.Addr().String()}
	if listener, e := target.bridge(context.Background(), nil); e == nil {
		listener.Close()
		t.Fatal("untrusted certificate accepted")
	}
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	if ln, e := target.bridge(context.Background(), roots); e == nil {
		ln.Close()
		t.Fatal("wrong hostname accepted")
	}
	target.url.Host = srv.Certificate().DNSNames[0]
	run, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ln, e := target.bridge(run, roots)
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	req, e := http.NewRequestWithContext(run, "GET", "http://"+ln.Addr().String()+"/", nil)
	if e != nil {
		t.Fatal(e)
	}
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	body, e := io.ReadAll(resp.Body)
	if e != nil || string(body) != "ok" {
		t.Fatal("TLS forwarding failed", e)
	}

}

func TestContinuousLifecycleAndIntent(t *testing.T) {
	a, ctx := newTestApp(t)
	if _, e := a.toolCreate(ctx, map[string]any{"name": "bad", "continuous": true, "record": true}); e == nil {
		t.Fatal("accepted infinite recording")
	}
	s := createChannel(t, a, ctx, true)
	if s.Record || !s.DesiredRunning || s.LiveRetentionMinutes != 120 {
		t.Fatal("wrong continuous defaults")
	}
	old := a.runners[s.ID]
	fakeStop(old, nil)
	if e := a.runWatchdog(context.Background(), ctx); e != nil {
		t.Fatal(e)
	}
	if r := a.runners[s.ID]; r == nil || r == old || r.port != s.IngestPort || r.streamKey != s.StreamKey {
		t.Fatal("publisher loss failed to rearm listener")
	}
	if err := a.OnUnmount(ctx); err != nil {
		t.Fatal(err)
	}
	fresh := &App{runnerFactory: newFakeRunnerFactory(t)}
	if err := fresh.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fresh.OnUnmount(ctx) })
	if r := fresh.runners[s.ID]; r == nil || r.port != s.IngestPort || r.streamKey != s.StreamKey {
		t.Fatal("clean restart changed endpoint")
	}
	// Treat a live row as lost across a hard sidecar stop and occupy its old port.
	fresh.runners = map[int64]*streamRunner{}
	fresh.ports.release(s.IngestPort)
	fresh.ports.probe = func(p int) error {
		if p == s.IngestPort {
			return errors.New("occupied")
		}
		return nil
	}
	if e := fresh.restoreContinuous(ctx); e != nil {
		t.Fatal(e)
	}
	updated, e := fresh.dbGet(ctx, s.ProjectID, s.ID)
	if e != nil || updated.IngestPort == s.IngestPort || updated.StreamKey != s.StreamKey {
		t.Fatal("port reassignment", e)
	}
	var detail string
	if err := ctx.AppDB().QueryRow("SELECT source_detail FROM stream_events WHERE kind='ingest_moved'").Scan(&detail); err != nil || strings.Contains(detail, s.StreamKey) || !strings.Contains(detail, "ingest_port") {
		t.Fatal(detail, err)
	}
	if _, err := fresh.toolStop(ctx, map[string]any{"id": s.ID}); err != nil {
		t.Fatal(err)
	}
	if err := fresh.runWatchdog(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if len(fresh.runners) != 0 {
		t.Fatal("explicitly stopped channel restarted")
	}
}

func TestContinuousRollingReplay(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	// Accelerate three hours of four-second media around the six-digit boundary.
	for i := 0; i < 2700; i++ {
		name := filepath.Join(dir, fmt.Sprintf("seg-%05d.ts", 98199+i))
		age := time.Duration(2699-i) * 4 * time.Second
		for _, path := range []string{name, name + ".duration"} {
			data := "4 false"
			if i == 1801 {
				data = "3.5 true"
			}
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
				t.Fatal(err)
			}
		}
	}
	pruneContinuousSegments(dir, map[string]float64{"seg-100898.ts": 4}, now.Add(-120*time.Minute))
	paths, _ := filepath.Glob(filepath.Join(dir, "*.ts"))
	meta, _ := filepath.Glob(filepath.Join(dir, "*.duration"))
	if len(paths) != 1801 || len(meta) != len(paths) {
		t.Fatalf("retained %d segments, %d duration files", len(paths), len(meta))
	}
	if err := writeReplayPlaylist(dir, 4); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, replayPlaylistFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "seg-99999.ts\n#EXT-X-DISCONTINUITY\n#EXTINF:3.500,\nseg-100000.ts") {
		t.Fatal("incorrect replay order, duration or discontinuity")
	}
}

func TestSupervisorStopsRetriesAndRecoversFromCredentialFailure(t *testing.T) {
	a, ctx := newTestApp(t)
	s := createChannel(t, a, ctx, true)
	r := a.runners[s.ID]
	fakeFirstFrame(r, 100, 10, "128x72")
	if err := os.MkdirAll(r.dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"seg-00000.ts": "media", "index.m3u8": "#EXTM3U\n#EXTINF:4,\nseg-00000.ts\n"} {
		if e := os.WriteFile(filepath.Join(r.dataDir, name), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	v, e := a.destinationTool(ctx, map[string]any{"id": s.ID, "url": "rtmp://203.0.113.1/live", "stream_key": "dummy-secret", "label": "test"}, "add")
	if e != nil {
		t.Fatal(e)
	}
	id := v.(map[string]any)["destination"].(Destination).ID
	patch := map[string]any{"id": s.ID, "destination_id": id, "enabled": true}
	a.relayFactory = func(context.Context, *sdk.AppCtx, relaySecret, string, string, func(relayProgress)) error {
		return terminalRelayError{"destination rejected the publishing credentials"}
	}
	if e := a.runWatchdog(context.Background(), ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case <-a.relays[id].done:
	case <-time.After(5 * time.Second):
		t.Fatal("fatal relay did not stop")
	}
	rows, e := listDestinations(ctx, s.ProjectID, s.ID)
	if e != nil || rows[0].Status != "failed" {
		t.Fatal(rows, e)
	}
	if _, e := a.destinationTool(ctx, patch, "update"); e != nil {
		t.Fatal(e)
	}
	a.relayFactory = func(_ context.Context, _ *sdk.AppCtx, sec relaySecret, _ string, _ string, _ func(relayProgress)) error {
		return errors.New("connect failed for " + sec.URL + "/" + sec.Key)
	}
	if e := a.runWatchdog(context.Background(), ctx); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(time.Second)
	for {
		rows, e = listDestinations(ctx, s.ProjectID, s.ID)
		if e != nil {
			t.Fatal(e)
		}
		if rows[0].Status == "retrying" {
			if strings.Contains(rows[0].LastError, "dummy-secret") {
				t.Fatal("persisted raw relay error")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("relay did not enter retrying")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, e := a.toolStop(ctx, map[string]any{"id": s.ID}); e != nil {
		t.Fatal(e)
	}
	if len(a.relays) != 0 {
		t.Fatal("retry survived stop")
	}
	rows, e = listDestinations(ctx, s.ProjectID, s.ID)
	if e != nil || rows[0].Status != "idle" {
		t.Fatal(rows, e)
	}
}

func TestMain(m *testing.M) { runContinuousChild(); os.Exit(m.Run()) }

func TestOverlappingSidecarsHandOffContinuousStreams(t *testing.T) {
	_, ctx := newTestApp(t)
	old := &App{runnerFactory: newFakeRunnerFactory(t)}
	if err := old.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	s := createChannel(t, old, ctx, true)
	next := &App{runnerFactory: newFakeRunnerFactory(t)}
	if err := next.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	defer next.OnUnmount(ctx)
	if err := next.runWatchdog(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if !next.standby || len(next.runners) > 0 {
		t.Fatal("second sidecar started duplicate listener")
	}
	if err := old.OnUnmount(ctx); err != nil {
		t.Fatal(err)
	}
	if err := next.runWatchdog(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if next.standby || next.runners[s.ID] == nil || next.runners[s.ID].port != s.IngestPort {
		t.Fatal("failed handoff")
	}
}

func TestContinuousChildExitsWhenSidecarDisappears(t *testing.T) {
	cmd, lifetime, e := continuousCommand("sleep", []string{"60"}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer cmd.ExtraFiles[0].Close()
	if e = cmd.Start(); e != nil {
		lifetime.Close()
		t.Fatal(e)
	}
	lifetime.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		cmd.Process.Kill()
		t.Fatal("continuous writer survived sidecar lifetime")
	}
}

func TestMigrationFromPopulatedV030(t *testing.T) {
	db, e := sql.Open("sqlite", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	apply := func(name string) {
		raw, e := os.ReadFile(filepath.Join("migrations", name))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(raw)); e != nil {
			t.Fatal(e)
		}
	}
	apply("001_init.sql")
	apply("002_hardening.sql")
	if _, e = db.Exec(`INSERT INTO streams(project_id,name,stream_key,playback_token,storage_prefix) VALUES('p','webinar','ingest','playback','streams/1')`); e != nil {
		t.Fatal(e)
	}
	apply("003_destinations.sql")
	s, e := scanStream(db.QueryRow("SELECT " + streamColumns + " FROM streams WHERE id=1"))
	if e != nil || s.Continuous || s.DesiredRunning || !s.Record || s.StreamKey != "ingest" || s.PlaybackToken != "playback" {
		t.Fatal("migration changed existing webinar", e)
	}
}

func TestRestorePreservesHealthySiblingPort(t *testing.T) {
	a, ctx := newTestApp(t)
	one := createChannel(t, a, ctx, true)
	two := createChannel(t, a, ctx, true)
	a.runners = map[int64]*streamRunner{}
	a.ports.release(one.IngestPort)
	a.ports.release(two.IngestPort)
	a.ports.probe = func(p int) error {
		if p == one.IngestPort {
			return errors.New("occupied")
		}
		return nil
	}
	if e := a.restoreContinuous(ctx); e != nil {
		t.Fatal(e)
	}
	if a.runners[two.ID].port != two.IngestPort || a.runners[one.ID].port == one.IngestPort {
		t.Fatal("moved healthy channel")
	}
}
