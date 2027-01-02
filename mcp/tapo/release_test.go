package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func fixture(t *testing.T, platform sdk.PlatformClient) *sdk.AppCtx {
	t.Helper()
	t.Setenv("APTEVA_PROJECT_ID", "demo")
	t.Setenv("APTEVA_SECRET", "")
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	files, _ := filepath.Glob("migrations/*.sql")
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(b)); err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.Exec("INSERT INTO cameras(project_id,name,ip,username,password_enc,online) VALUES('demo','Porch','192.0.2.1','sample','local-test',1)")
	if err != nil {
		t.Fatal(err)
	}
	globalCtx = sdk.NewAppCtxForTest(nil, db, nil, platform, nil)
	t.Cleanup(func() {
		stopFeeds(0)
		db.Close()
		globalCtx = nil
		secretKeyCache = nil
		secretKeyErr = nil
		clientCache = map[int64]*Client{}
	})
	return globalCtx
}

func TestCredentials(t *testing.T) {
	app := fixture(t, nil)
	t.Setenv("APTEVA_SECRET", "invalid")
	if s, err := encryptPassword("dummy"); err == nil || s != "" {
		t.Fatal("invalid secret accepted")
	}
	secretKeyErr = nil
	t.Setenv("APTEVA_SECRET", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err := migrateCredentials(app.AppDB()); err != nil {
		t.Fatal(err)
	}
	var s string
	if err := app.AppDB().QueryRow("SELECT password_enc FROM cameras").Scan(&s); err != nil || !strings.HasPrefix(s, "enc::") {
		t.Fatal("legacy row not encrypted")
	}
	c, err := getCameraFull(app.AppDB(), "demo", 1)
	if err != nil || c.password != "local-test" {
		t.Fatal("migration failed", err)
	}
	if err := migrateCredentials(app.AppDB()); err != nil {
		t.Fatal(err)
	}
}

func TestURLAndBundles(t *testing.T) {
	cli := NewClient("192.0.2.1", "user@a", "abc:/?#%")
	u, err := url.Parse(cli.RTSPURL("sd"))
	if err != nil {
		t.Fatal(err)
	}
	pass, _ := u.User.Password()
	if u.Hostname() != cli.IP || u.User.Username() != cli.Username || pass != cli.Password || u.Path != "/stream2" {
		t.Fatal("invalid RTSP serialization")
	}
	for _, line := range strings.Split(manifestYAML, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "entry: /ui/"); ok {
			b, err := os.ReadFile("ui/" + name)
			if err != nil || len(b) == 0 {
				t.Fatal("missing", name)
			}
		}
	}
}

type flushRecorder struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
}

func (w flushRecorder) Flush() {
	w.ResponseRecorder.Flush()
	select {
	case w.flushed <- struct{}{}:
	default:
	}
}
func TestSharedFeedPauseAndExpiry(t *testing.T) {
	app := fixture(t, nil)
	a := &App{}
	cam, err := getCameraFull(app.AppDB(), "demo", 1)
	if err != nil {
		t.Fatal(err)
	}
	key := feedKey{"demo", 1, "hd"}
	ctx, cancel := context.WithCancel(context.Background())
	f := &feed{ctx: ctx, cancel: cancel, changed: make(chan struct{}), idle: time.AfterFunc(time.Minute, cancel), last: frame{[]byte("synthetic"), time.Now()}}
	video.feeds[key] = f
	for i := 0; i < 2; i++ {
		if got, err := observe(app, cam, "hd"); err != nil || got != f {
			t.Fatal("decoder not reused")
		}
	}
	link := func() string {
		out, err := a.toolStreamGetURL(app, map[string]any{"id": 1})
		if err != nil {
			t.Fatal(err)
		}
		path := out.(map[string]any)["url"].(string)
		if strings.Contains(path, "local-test") {
			t.Fatal("credential in link")
		}
		return strings.TrimPrefix(path, "/api/apps/tapo")
	}
	expired := link()
	for code, ticket := range video.tickets {
		ticket.until = time.Now().Add(-time.Second)
		video.tickets[code] = ticket
	}
	w := httptest.NewRecorder()
	a.handleStream(w, httptest.NewRequest("GET", expired, nil))
	if w.Code != 410 {
		t.Fatal(w.Code)
	}
	active := link()
	w = httptest.NewRecorder()
	done := make(chan struct{})
	rec := flushRecorder{w, make(chan struct{}, 1)}
	go func() { a.handleStream(rec, httptest.NewRequest("GET", active, nil)); close(done) }()
	select {
	case <-rec.flushed:
	case <-time.After(2 * time.Second):
		t.Fatal("no frame delivered")
	}
	if err := setCameraPaused(app.AppDB(), "demo", 1, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream survived pause")
	}
	if !bytes.Contains(w.Body.Bytes(), []byte("synthetic")) || ctx.Err() == nil {
		t.Fatal("missing initial frame or decoder still running")
	}
	if err := setCameraPaused(app.AppDB(), "demo", 1, false); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	a.handleStream(w, httptest.NewRequest("GET", active, nil))
	if w.Code != 410 {
		t.Fatal("link survived resume")
	}
}

type fakeStorage struct{ sdk.PlatformClient }

func (fakeStorage) CallAppResult(app, method string, args map[string]any, out any) error {
	if app == "storage" && method == "files_upload" && args["content_base64"] == "//g=" && args["name"] != nil && args["visibility"] == "private" {
		return json.Unmarshal([]byte(`{"id":42}`), out)
	}
	if app == "storage" && method == "files_get_content" && args["id"] == int64(42) {
		return json.Unmarshal([]byte(`{"content_base64":"/9j/2Q=="}`), out)
	}
	return fmt.Errorf("unexpected call to %s", method)
}
func TestEventHistory(t *testing.T) {
	app := fixture(t, fakeStorage{})
	id, err := pushToStorage(app, "/porch", "porch", []byte{255, 248})
	if err != nil || id != 42 {
		t.Fatal(err)
	}
	cam := Camera{ID: 1, ProjectID: "demo"}
	for i, kind := range []string{"person", "motion", "person"} {
		ev := MotionEvent{Kind: kind, ID: fmt.Sprint(i), OccurredAt: time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC)}
		ok, n, err := insertEventIfNew(app.AppDB(), cam, ev)
		if err != nil || !ok {
			t.Fatal(err)
		}
		markCapture(app, n, "saved", id)
		if ok, _, _ := insertEventIfNew(app.AppDB(), cam, ev); ok {
			t.Fatal("duplicate event")
		}
	}
	rows, err := listEvents(app.AppDB(), "demo", 1, "2026-01-01T00:00:00Z", 50, "person", "2026-01-03T00:00:00Z")
	if err != nil || len(rows) != 1 || rows[0].CaptureStatus != "saved" {
		t.Fatal(rows, err)
	}
	w := httptest.NewRecorder()
	(&App{}).handleEventImage(w, httptest.NewRequest("GET", "/event-images/1.jpg", nil))
	if w.Code != 200 || w.Body.Len() != 4 {
		t.Fatal(w.Code)
	}
	t.Setenv("APTEVA_PROJECT_ID", "another")
	w = httptest.NewRecorder()
	(&App{}).handleEventImage(w, httptest.NewRequest("GET", "/event-images/1.jpg", nil))
	if w.Code != 404 {
		t.Fatal("wrong project")
	}
}

func TestDecoderSynthetic(t *testing.T) {
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("requires ffmpeg")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	n := 0
	runDecoder(ctx, path, []string{"-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=6", "-threads", "1", "-frames:v", "5", "-f", "mpjpeg", "pipe:1"}, nil, func(b []byte) {
		im, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil || im.Bounds().Dx() != 320 {
			t.Fatal("bad JPEG")
		}
		n++
	})
	if n < 4 {
		t.Fatalf("expected a stream, got %d frames", n)
	}
}
