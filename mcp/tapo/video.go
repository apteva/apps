package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type feedKey struct {
	project string
	id      int64
	quality string
}
type frame struct {
	data []byte
	at   time.Time
}
type feed struct {
	ctx     context.Context
	cancel  context.CancelFunc
	changed chan struct{}
	last    frame
	idle    *time.Timer
	err     error
}
type ticket struct {
	key   feedKey
	until time.Time
}

var video = struct {
	sync.Mutex
	feeds   map[feedKey]*feed
	tickets map[string]ticket
}{feeds: make(map[feedKey]*feed), tickets: make(map[string]ticket)}
var errStopped = errors.New("camera paused or unavailable")
var errVideo = errors.New("video unavailable, check FFmpeg and camera credentials")

func stopFeeds(id int64) {
	video.Lock()
	defer video.Unlock()
	for k, f := range video.feeds {
		if id == 0 || k.id == id {
			f.idle.Stop()
			f.cancel()
			delete(video.feeds, k)
		}
	}
	for code, t := range video.tickets {
		if id == 0 || t.key.id == id {
			delete(video.tickets, code)
		}
	}
}

// A decoder belongs to the camera, not to the first HTTP request. Slow consumers
// skip frames instead of holding a queue of old images.
func observe(app *sdk.AppCtx, cam *Camera, quality string) (*feed, error) {
	k := feedKey{cam.ProjectID, cam.ID, quality}
	video.Lock()
	defer video.Unlock()
	if f := video.feeds[k]; f != nil && f.idle.Stop() {
		f.idle.Reset(12 * time.Second)
		return f, nil
	}
	if cam.Paused || isCameraPaused(app.AppDB(), k.project, k.id) {
		return nil, errStopped
	}
	cli, err := clientFor(cam)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &feed{ctx: ctx, cancel: cancel, changed: make(chan struct{})}
	f.idle = time.AfterFunc(12*time.Second, func() {
		video.Lock()
		defer video.Unlock()
		if video.feeds[k] == f {
			delete(video.feeds, k)
		}
		cancel()
	})
	video.feeds[k] = f
	go f.run(app, cli, quality)
	return f, nil
}

func (f *feed) run(app *sdk.AppCtx, cli *Client, quality string) {
	publish := func(data []byte) {
		video.Lock()
		defer video.Unlock()
		if f.ctx.Err() != nil {
			return
		}
		f.last = frame{data, time.Now()}
		close(f.changed)
		f.changed = make(chan struct{})
	}
	if path, err := exec.LookPath("ffmpeg"); err == nil {
		decode(f.ctx, path, cli.RTSPURL(quality), publish)
	} else {
		for f.ctx.Err() == nil {
			data, err := snapshotViaFfmpegApp(app, cli, quality)
			if err != nil {
				break
			}
			publish(data)
			select {
			case <-f.ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
	video.Lock()
	defer video.Unlock()
	f.err = errVideo
	close(f.changed)
	for k, current := range video.feeds {
		if current == f {
			delete(video.feeds, k)
		}
	}
}

// FFmpeg frames are length-delimited multipart JPEGs. Never log the input URL
// or forward process stderr, which can include camera credentials.
func decode(ctx context.Context, path, input string, publish func([]byte)) {
	// Feed the URL through a one-entry playlist on stdin. The password
	// never appears in the process listing. Only accept internal camera URLs.
	u, err := url.Parse(input)
	if err != nil || u.Scheme != "rtsp" || net.ParseIP(u.Hostname()) == nil || strings.ContainsAny(input, "'\r\n") {
		return
	}
	playlist := "ffconcat version 1.0\nfile '" + input + "'\noption rtsp_transport tcp\noption timeout 8000000\noption analyzeduration 500000\noption probesize 524288\n"
	args := []string{"-nostdin", "-loglevel", "error", "-f", "concat", "-safe", "0", "-protocol_whitelist", "rtsp,rtp,pipe,tcp,udp", "-analyzeduration", "500000", "-probesize", "524288", "-threads", "1", "-i", "pipe:0", "-an", "-vf", "fps=6", "-threads", "1", "-q:v", "5", "-f", "mpjpeg", "pipe:1"}
	runDecoder(ctx, path, args, strings.NewReader(playlist), publish)
}
func runDecoder(parent context.Context, path string, args []string, stdin io.Reader, publish func([]byte)) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = stdin
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if cmd.Start() != nil {
		return
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	reader := multipart.NewReader(out, "ffmpeg")
	watchdog := time.AfterFunc(11*time.Second, cancel)
	defer watchdog.Stop()
	for ctx.Err() == nil {
		part, err := reader.NextPart()
		if err != nil {
			return
		}
		data, err := io.ReadAll(io.LimitReader(part, snapshotMaxBytes+1))
		if err != nil || len(data) > snapshotMaxBytes || len(data) < 4 || data[0] != 255 || data[1] != 216 {
			return
		}
		watchdog.Reset(11 * time.Second)
		publish(data)
	}
}
func (f *feed) next(ctx context.Context, after time.Time) (frame, error) {
	for {
		video.Lock()
		cur, changed, err := f.last, f.changed, f.err
		video.Unlock()
		if f.ctx.Err() != nil {
			return frame{}, errStopped
		}
		if ctx.Err() != nil {
			return frame{}, ctx.Err()
		}
		if err != nil {
			return frame{}, err
		}
		if cur.at.After(after) && time.Since(cur.at) < 1500*time.Millisecond {
			return cur, nil
		}
		select {
		case <-ctx.Done():
			return frame{}, ctx.Err()
		case <-f.ctx.Done():
			return frame{}, errStopped
		case <-changed:
		}
	}
}
func capture(app *sdk.AppCtx, cam *Camera, q string) ([]byte, error) {
	f, err := observe(app, cam, q)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	im, err := f.next(ctx, time.Time{})
	return im.data, err
}
func (a *App) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	cam, err := getCameraFull(globalCtx.AppDB(), projectScope(globalCtx), pathInt(r.URL.Path, "/snapshots/"))
	if err != nil {
		http.Error(w, "camera unavailable", 404)
		return
	}
	q := "hd"
	if r.URL.Query().Get("quality") == "sd" {
		q = "sd"
	}
	f, err := observe(globalCtx, cam, q)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	im, err := f.next(ctx, time.Time{})
	if err != nil || f.ctx.Err() != nil {
		http.Error(w, errVideo.Error(), 502)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Time", im.at.UTC().Format(time.RFC3339Nano))
	_, _ = w.Write(im.data)
}

func (a *App) toolStreamGetURL(app *sdk.AppCtx, args map[string]any) (any, error) {
	id := intArg(args, "id")
	pid := projectScope(app)
	q := strArg(args, "quality")
	if q == "" {
		q = "hd"
	}
	if q != "hd" && q != "sd" {
		return nil, errors.New("quality must be hd or sd")
	}
	if p := strArg(args, "protocol"); p != "" && p != "mjpeg" {
		return nil, errors.New("only authenticated mjpeg links are supported")
	}
	ttl := intArg(args, "ttl_seconds")
	if _, specified := args["ttl_seconds"]; !specified {
		ttl = int64(configInt(app, "stream_url_default_ttl_seconds", 3600))
	}
	if ttl < 1 || ttl > 86400 {
		return nil, errors.New("ttl_seconds must be 1–86400")
	}
	video.Lock()
	defer video.Unlock()
	if isCameraPaused(app.AppDB(), pid, id) {
		return nil, errStopped
	}
	for code, t := range video.tickets {
		if time.Now().After(t.until) {
			delete(video.tickets, code)
		}
	}
	if len(video.tickets) >= 1024 {
		return nil, errors.New("too many stream links")
	}
	code := rand.Text()
	until := time.Now().Add(time.Duration(ttl) * time.Second)
	video.tickets[code] = ticket{feedKey{pid, id, q}, until}
	link := "/api/apps/tapo/streams/" + code + ".mjpg"
	if install := os.Getenv("APTEVA_INSTALL_ID"); install != "" {
		link += "?install_id=" + url.QueryEscape(install)
	}
	return map[string]any{"camera_id": id, "url": link, "protocol": "mjpeg", "quality": q, "expires_at": until.UTC().Format(time.RFC3339Nano)}, nil
}
func (a *App) handleStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	code := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/streams/"), ".mjpg")
	video.Lock()
	t, ok := video.tickets[code]
	video.Unlock()
	if !ok || time.Now().After(t.until) || t.key.project != projectScope(globalCtx) {
		http.Error(w, "invalid or expired link", 410)
		return
	}
	cam, err := getCameraFull(globalCtx.AppDB(), t.key.project, t.key.id)
	if err != nil || cam.Paused {
		w.WriteHeader(409)
		return
	}
	f, err := observe(globalCtx, cam, t.key.quality)
	if err != nil {
		w.WriteHeader(409)
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), t.until)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	var last time.Time
	for {
		im, err := f.next(ctx, last)
		video.Lock()
		_, valid := video.tickets[code]
		if valid && err == nil {
			f.idle.Reset(12 * time.Second)
		}
		video.Unlock()
		if err != nil || !valid || ctx.Err() != nil || f.ctx.Err() != nil {
			if last.IsZero() {
				w.WriteHeader(503)
			}
			return
		}
		if last.IsZero() {
			w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
		}
		last = im.at
		if _, err := fmt.Fprintf(w, "--frame\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(im.data)); err != nil {
			return
		}
		if _, err := w.Write(im.data); err != nil {
			return
		}
		if _, err := io.WriteString(w, "\r\n"); err != nil {
			return
		}
		if http.NewResponseController(w).Flush() != nil {
			return
		}
	}
}
