package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tk "github.com/apteva/app-sdk/testkit"
)

func recordedTake(t *testing.T) (*engine, Recording) {
	t.Helper()
	e, _, _ := recordFixture(t, testVideo(t, 1, false))
	s := openFixture(t, e, "p")
	rec := recordingOf(t, execute(t, e, "p", "mobile_record", map[string]any{"action": "start", "session_id": s.ID}))
	execute(t, e, "p", "mobile_record", map[string]any{"action": "stop", "recording_id": rec.ID})
	return e, waitRecording(t, e, "p", rec.ID, "ready")
}

func age(t *testing.T, e *engine, rid string, d time.Duration) {
	t.Helper()
	if _, err := e.db.Exec(`UPDATE mobile_recordings SET created_at=? WHERE id=?`, time.Now().Add(-d).Unix(), rid); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedUploadIsRetriedAndConfirmed(t *testing.T) {
	for _, manual := range []bool{false, true} {
		e, rec := recordedTake(t)
		ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p"), tk.WithPlatform(&storagePlatform{}))
		app := &App{executor: e, local: e, project: "p", ctx: ctx}
		app.setUpload("p", rec.ID, uploadState{Status: "uploading"}) // the process died here
		if manual {
			if _, _, err := app.prepareRecordCall("p", "mobile_record", map[string]any{"action": "upload", "recording_id": rec.ID}); err != nil {
				t.Fatal(err)
			}
		} else {
			_, _ = ctx.AppDB().Exec(`UPDATE mobile_recording_uploads SET updated_at=?`, time.Now().Add(-time.Hour).Unix())
			app.uploadPending(context.Background(), "p", "")
		}
		deadline := time.Now().Add(5 * time.Second)
		st, _ := app.uploadState("p", rec.ID)
		for st.Status != "uploaded" && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
			st, _ = app.uploadState("p", rec.ID)
		}
		if st.Status != "uploaded" {
			t.Fatalf("manual=%v: %+v", manual, st)
		}
		app.uploadMu.Lock() // the pass has ended, so the runner knows
		app.uploadMu.Unlock()
		if left, _ := e.listRecordings("p", map[string]any{"unsaved": true}); len(left) != 0 {
			t.Fatalf("manual=%v: runner was not told about the copy", manual)
		}
	}
}

func TestSavedActionIsInternal(t *testing.T) {
	if _, _, err := (&App{}).prepareRecordCall("p", "mobile_record", map[string]any{"action": "saved", "recording_id": "x"}); errorCode(err) != "invalid_argument" {
		t.Fatal(err)
	}
}

func TestRetentionKeepsUnsavedRecordings(t *testing.T) {
	free := diskFree
	t.Cleanup(func() { diskFree = free })
	for _, c := range []struct {
		name  string
		age   time.Duration
		saved bool
		disk  uint64
		kept  bool
	}{
		{"saved, a week old", 8 * 24 * time.Hour, true, 1 << 40, false},
		{"unsaved, a week old", 8 * 24 * time.Hour, false, 1 << 40, true},
		{"unsaved, a week old, disk full", 8 * 24 * time.Hour, false, 1 << 20, false},
		{"unsaved, new, disk full", 24 * time.Hour, false, 1 << 20, true},
		{"unsaved, over a month old", 31 * 24 * time.Hour, false, 1 << 40, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _ := fixture(t)
			diskFree = func(string) (uint64, bool) { return c.disk, true }
			r := Recording{ID: "rec_a", ProjectID: "p", Kind: "capture", Status: "ready", FileName: "a.mp4", Markers: []Marker{}, Checks: []Check{}}
			if err := e.insertRecording(r); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(e.recordingPath(r), []byte("video"), 0600); err != nil {
				t.Fatal(err)
			}
			age(t, e, r.ID, c.age)
			if c.saved {
				execute(t, e, "p", "mobile_record", map[string]any{"action": "saved", "recording_id": r.ID})
			}
			e.pruneRecordings()
			if _, err := os.Stat(e.recordingPath(r)); (err == nil) != c.kept {
				t.Fatalf("kept=%v, want %v", err == nil, c.kept)
			}
		})
	}
}

func startServer(t *testing.T, s *http.Server) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve(l) }()
	t.Cleanup(func() { _ = s.Close() })
	return "http://" + l.Addr().String()
}

func TestSlowDownloadOutlivesWriteTimeout(t *testing.T) {
	e, _ := fixture(t)
	const size = 40 << 20
	r := Recording{ID: "rec_big", ProjectID: "p", Kind: "capture", Status: "ready", FileName: "x.mp4", ContentType: "video/mp4", Markers: []Marker{}, Checks: []Check{}, CreatedAt: time.Now().Unix()}
	if err := e.insertRecording(r); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.recordingPath(r), make([]byte, size), 0600); err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("t", 40)
	srv := runnerServer("", runnerHandler(e, token))
	srv.WriteTimeout = time.Second
	c, _ := newRemote(startServer(t, srv), token)
	res, err := c.stream(context.Background(), "p", "rec_big", "")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var got int64
	for {
		n, err := io.CopyN(io.Discard, res.Body, 1<<20)
		got += n
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("cut off at %d of %d MB: %v", got>>20, size>>20, err)
		}
		time.Sleep(75 * time.Millisecond)
	}
	if got != size {
		t.Fatalf("got %d bytes", got)
	}
}

type slowInstall struct {
	*fakeBackend
	wait     time.Duration
	deadline time.Duration
}

func (b *slowInstall) App(ctx context.Context, _ Session, _ string, _ map[string]any) (any, error) {
	d, _ := ctx.Deadline()
	b.deadline = time.Until(d)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(b.wait):
		return map[string]any{"ok": true}, nil
	}
}

func TestLongInstallThroughRemoteRunner(t *testing.T) {
	e, b := fixture(t)
	s := openFixture(t, e, "p")
	slow := &slowInstall{fakeBackend: b, wait: 3 * time.Second}
	e.backend = slow
	token := strings.Repeat("t", 40)
	srv := runnerServer("", runnerHandler(e, token))
	srv.WriteTimeout, srv.ReadTimeout = time.Second, time.Second
	c, _ := newRemote(startServer(t, srv), token)
	c.client.Timeout = time.Second
	if _, err := c.Execute(context.Background(), "p", "mobile_app", map[string]any{"session_id": s.ID, "action": "install", "artifact": "big.apk"}); err != nil {
		t.Fatalf("install cut off: %v", err)
	}
	if slow.deadline < 9*time.Minute {
		t.Fatalf("install limit %v", slow.deadline)
	}
	slow.wait = 0
	execute(t, e, "p", "mobile_app", map[string]any{"session_id": s.ID, "action": "launch", "app_id": "com.example"})
	if slow.deadline > time.Minute {
		t.Fatalf("other app actions got %v", slow.deadline)
	}
}

func TestInstallRaisesCommandLimit(t *testing.T) {
	old := commandLimit
	commandLimit = 200 * time.Millisecond
	t.Cleanup(func() { commandLimit = old })
	if _, err := runCommand(context.Background(), "sleep", "1"); err == nil {
		t.Fatal("ordinary commands lost their limit")
	}
	if _, err := runCommand(withCommandLimit(context.Background(), 10*time.Second), "sleep", "1"); err != nil {
		t.Fatal(err)
	}
}

func TestLongTakeIsKeptWhenFinishingIsCutShort(t *testing.T) {
	if l := processingLimit(30 * time.Minute); l < 2*time.Hour {
		t.Fatalf("a 30-minute take gets %v", l)
	}
	old := shutdownGrace
	shutdownGrace = 0
	t.Cleanup(func() { shutdownGrace = old })
	e, _, rb := recordFixture(t, "")
	src := testVideo(t, 3, false)
	rb.src = src
	path := filepath.Join(t.TempDir(), "take.mp4")
	rec := Recording{ID: "rec_cut", ProjectID: "p", Kind: "capture", Method: methodScrcpy, Status: "recording", FileName: "take.mp4", Markers: []Marker{}, Checks: []Check{}, CreatedAt: time.Now().Unix()}
	if err := e.insertRecording(rec); err != nil {
		t.Fatal(err)
	}
	fake := &fakeRecorder{src: src, path: path, done: make(chan struct{}), stopped: make(chan int, 1), closes: func() int { return 0 }}
	a := &activeRecording{rec: rec, path: path, r: fake, started: time.Now(), elapsed: 3 * time.Second, captured: make(chan struct{}), finished: make(chan struct{})}
	e.cancel() // the runner is stopping
	e.finalize(a)
	got, err := e.recording("p", "rec_cut")
	if err != nil || got.Status != "ready" || !strings.Contains(got.Error, "kept as captured") || got.DurationMS < 2900 {
		t.Fatalf("take lost: %+v %v", got, err)
	}
}

func liveFixture(t *testing.T) (*engine, *liveStream, *viewer) {
	e, _ := fixture(t)
	s := openFixture(t, e, "p")
	st := newLiveStream(e.streams, s, streamOptions{})
	v := &viewer{out: make(chan wsMessage, viewerQueue), closed: make(chan struct{})}
	v.closeOnce.Do(func() {})
	st.viewers[v] = true
	return e, st, v
}

func TestLiveVideoStopsWhenNobodyWatches(t *testing.T) {
	old := unwatchedGrace
	unwatchedGrace = 100 * time.Millisecond
	t.Cleanup(func() { unwatchedGrace = old })
	_, st, v := liveFixture(t)
	var stops atomic.Int32
	st.mu.Lock()
	st.running, st.cancel = true, func() { stops.Add(1) }
	st.mu.Unlock()
	// A viewer who comes straight back keeps the encoder.
	st.removeViewer(v, "")
	st.mu.Lock()
	st.viewers[v] = true
	st.mu.Unlock()
	time.Sleep(250 * time.Millisecond)
	if stops.Load() != 0 {
		t.Fatal("stopped although a viewer returned")
	}
	st.removeViewer(v, "")
	time.Sleep(250 * time.Millisecond)
	st.mu.Lock()
	running := st.running
	st.mu.Unlock()
	if stops.Load() != 1 || running {
		t.Fatalf("stops=%d running=%v", stops.Load(), running)
	}
}

func TestLiveVideoRetriesFailedStart(t *testing.T) {
	old := restartBackoff
	restartBackoff = []time.Duration{20 * time.Millisecond}
	scrcpyCache.Lock()
	scrcpyCache.at, scrcpyCache.path, scrcpyCache.ver, scrcpyCache.err = time.Now(), "/fake", "3.0", nil
	scrcpyCache.Unlock()
	_, st, v := liveFixture(t)
	var starts atomic.Int32
	st.hub.e.drivers.command = func(_ context.Context, _ string, a ...string) ([]byte, error) {
		if slices.Contains(a, "forward") {
			starts.Add(1)
		}
		return []byte("bad"), nil
	}
	done := make(chan struct{})
	go func() { defer close(done); st.ensureRunning() }()
	time.Sleep(300 * time.Millisecond)
	st.mu.Lock()
	delete(st.viewers, v)
	st.mu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("kept retrying with nobody watching")
	}
	restartBackoff = old
	scrcpyCache.Lock()
	scrcpyCache.at = time.Time{}
	scrcpyCache.Unlock()
	if starts.Load() < 3 {
		t.Fatalf("%d attempts", starts.Load())
	}
}

func TestSharedPhoneCleanKeepsOtherProjects(t *testing.T) {
	e, _ := fixture(t)
	own := Baseline{Apps: []string{"com.own"}, PhoneTime: 100, Coverage: baselineCoverage, WifiNetworks: []string{"A"}, Permissions: map[string][]string{"com.own": {"CAMERA"}}, Settings: map[string]string{"x": "1"}}
	other := Baseline{Apps: []string{"com.own", "com.theirs"}, PhoneTime: 200, Coverage: baselineCoverage, WifiNetworks: []string{"B"}, Permissions: map[string][]string{"com.own": {"MICROPHONE"}}, Settings: map[string]string{"x": "2"}, Accessibility: []string{"svc"}}
	for pid, b := range map[string]Baseline{"p": own, "q": other} {
		if _, err := e.db.Exec(`INSERT INTO mobile_baselines VALUES (?,?,?,?)`, pid, "android:phone", 1, jsonText(b)); err != nil {
			t.Fatal(err)
		}
	}
	b, n, err := e.sharedBaseline(Session{ProjectID: "p", DeviceID: "android:phone"})
	if err != nil || n != 1 || !slices.Contains(b.Apps, "com.theirs") || b.PhoneTime != 200 || len(b.WifiNetworks) != 2 || len(b.Permissions["com.own"]) != 2 || len(b.Accessibility) != 1 {
		t.Fatalf("%d %+v %v", n, b, err)
	}
	// The other project's app may stay or go; an unknown one is still reported.
	now := other
	now.Apps = []string{"com.own", "com.junk"}
	diff := compareBaseline(b, now)
	if len(diff) != 1 || diff[0]["app_id"] != "com.junk" {
		t.Fatalf("diff %v", diff)
	}
	s := openFixture(t, e, "p")
	_, err = e.deviceTool(context.Background(), s, map[string]any{"action": "clean", "confirm": true, "clear_data": []any{"com.theirs"}})
	if errorCode(err) != "forbidden" {
		t.Fatalf("cleared another project's app data: %v", err)
	}
}

func TestTextStepsMatchEscapedText(t *testing.T) {
	e, b := fixture(t)
	b.source = `<hierarchy><node text="Terms &amp; &quot;Conditions&quot; &lt;1&gt;"/></hierarchy>`
	for _, action := range []string{"assert_text", "wait_for_text"} {
		r := waitRun(t, e, "p", submit(t, e, []Step{{Action: action, Params: map[string]any{"text": `Terms & "Conditions" <1>`, "timeout_ms": 200}}}))
		if r.Status != "passed" {
			t.Fatalf("%s: %s %s", action, r.Status, r.Error)
		}
	}
}

func TestOldEvidenceIsPruned(t *testing.T) {
	e, _ := fixture(t)
	old := waitRun(t, e, "p", submit(t, e, []Step{{Action: "screenshot"}}))
	fresh := waitRun(t, e, "p", submit(t, e, []Step{{Action: "screenshot"}}))
	_, _ = e.db.Exec(`UPDATE mobile_artifacts SET created_at=1 WHERE run_id=?`, old.ID)
	e.pruneEvidence()
	files, _ := os.ReadDir(filepath.Join(e.dataDir, "evidence"))
	a, _ := e.run("p", old.ID)
	b, _ := e.run("p", fresh.ID)
	if len(files) != 1 || a.Results[0].ArtifactID != "" || a.Status != "passed" || b.Results[0].ArtifactID == "" {
		t.Fatalf("%d files, %+v, %+v", len(files), a.Results, b.Results)
	}
}

func TestTapAsksForSizeAndHelperIsCopiedOnce(t *testing.T) {
	d := newDrivers(runnerConfig{})
	var mu sync.Mutex
	var calls []string
	missing := false
	d.command = func(_ context.Context, _ string, a ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		c := strings.Join(a[2:], " ")
		calls = append(calls, c)
		switch {
		case strings.Contains(c, "dumpsys"):
			return []byte("  Display: mDisplayId=0\n    init=1080x2340 450dpi cur=2340x1080 app=2340x1000\n  Display: mDisplayId=2\n    init=100x100 cur=100x100"), nil
		case strings.Contains(c, "AptevaUiSource"):
			if missing {
				missing = false
				return []byte(helperMissing + "\n"), nil
			}
			return []byte(`<hierarchy><node text="a"/></hierarchy>`), nil
		}
		return nil, nil
	}
	count := func(part string) (n int) {
		for _, c := range calls {
			if strings.Contains(c, part) {
				n++
			}
		}
		return
	}
	s := Session{ID: "s", Device: Device{UDID: "phone", Driver: "adb", Platform: "android"}}
	if _, err := d.Action(context.Background(), s, "tap", map[string]any{"x": 1.0, "y": 1.0}); err != nil {
		t.Fatal(err)
	}
	if count("screencap") != 0 || calls[len(calls)-1] != "shell 'input' 'tap' '2339' '1079'" {
		t.Fatalf("%q", calls)
	}
	read := func() {
		if _, err := d.SourceOnly(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	read()
	read()
	if n := count("push "); n != 1 {
		t.Fatalf("copied %d times", n)
	}
	missing = true // someone removed it from the phone
	read()
	if n := count("push "); n != 2 {
		t.Fatalf("copied %d times after it went missing", n)
	}
}

func TestTypingAccents(t *testing.T) {
	d := newDrivers(runnerConfig{})
	value, password := "Caf", "false"
	d.command = func(_ context.Context, _ string, a ...string) ([]byte, error) {
		if strings.Contains(strings.Join(a, " "), "AptevaUiSource") {
			return []byte(`<hierarchy><node package="com.example" bounds="[0,0][1080,2340]"><node package="com.example" resource-id="name" class="android.widget.EditText" text="` + sourceEscape(value) + `" password="` + password + `" focused="true" enabled="true" bounds="[0,10][100,60]"/></node></hierarchy>`), nil
		}
		return nil, nil
	}
	sent := 0
	d.commandInput = func(_ context.Context, in []byte, _ string, _ ...string) ([]byte, error) {
		sent++
		_, rest, _ := strings.Cut(string(in), `"text":"`)
		value, _, _ = strings.Cut(rest, `"`)
		return []byte(`{"ok":true}`), nil
	}
	s := Session{ID: "s", Device: Device{UDID: "phone", Driver: "adb", Platform: "android"}}
	if _, err := d.Action(context.Background(), s, "text", map[string]any{"text": "é 100%"}); err != nil || value != "Café 100%" {
		t.Fatalf("%q %v", value, err)
	}
	password = "true"
	if _, err := d.Action(context.Background(), s, "text", map[string]any{"text": "é"}); errorCode(err) != "unsupported" || sent != 1 {
		t.Fatalf("typed into a password field: %v", err)
	}
}
