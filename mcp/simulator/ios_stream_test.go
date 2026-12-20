package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBgraFrameToJPEG(t *testing.T) {
	const (
		width     = 2
		height    = 1
		rowStride = 64
	)
	raw := make([]byte, rowStride*height)
	// BGRA red, then green.
	raw[0], raw[1], raw[2], raw[3] = 0, 0, 255, 255
	raw[4], raw[5], raw[6], raw[7] = 0, 255, 0, 255

	out, err := bgraFrameToJPEG(raw, width, height, rowStride, 80)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 3 || out[0] != 0xff || out[1] != 0xd8 || out[2] != 0xff {
		n := len(out)
		if n > 8 {
			n = 8
		}
		t.Fatalf("not a jpeg: %x", out[:n])
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if got := img.Bounds().Dx(); got != width {
		t.Fatalf("width=%d, want %d", got, width)
	}
	if got := img.Bounds().Dy(); got != height {
		t.Fatalf("height=%d, want %d", got, height)
	}
}

func TestAlignUp(t *testing.T) {
	if got := alignUp(1176, 64); got != 1216 {
		t.Fatalf("alignUp(1176,64)=%d, want 1216", got)
	}
	if got := alignUp(4716, 64); got != 4736 {
		t.Fatalf("alignUp(4716,64)=%d, want 4736", got)
	}
}

func TestIOSStreamOptions(t *testing.T) {
	defaults := iosStreamOptions{30, 50, 80}
	for _, tc := range []struct {
		name                string
		fps, scale, quality string
		want                iosStreamOptions
	}{
		{"unset", "", "", "", defaults},
		{"previous", "12", "25", "65", iosStreamOptions{12, 25, 65}},
		{"upper bounds", " 60 ", "100", "95", iosStreamOptions{60, 100, 95}},
		{"lower bounds", "1", "75", "40", iosStreamOptions{1, 75, 40}},
		{"too high", "61", "125", "96", defaults},
		{"too low", "0", "0", "39", defaults},
		{"invalid", "30fps", "51", "-1", defaults},
		{"independent", "24", "25", "bad", iosStreamOptions{24, 25, 80}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := url.Values{"ios_stream_fps": {tc.fps}, "ios_stream_scale_percent": {tc.scale}, "ios_stream_jpeg_quality": {tc.quality}}
			got := parseIOSStreamOptions(settings.Get)
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			query, err := url.ParseQuery(got.query().Encode())
			if err != nil {
				t.Fatal(err)
			}
			if remote := parseIOSStreamOptions(query.Get); remote != got {
				t.Fatalf("worker got %+v, local %+v", remote, got)
			}
		})
	}
	fields := map[string]string{}
	for _, f := range (&App{}).Manifest().ConfigSchema {
		fields[f.Name] = f.Default
	}
	for name, values := range defaults.query() {
		if fields[name] != values[0] {
			t.Errorf("manifest %s = %q, want %q", name, fields[name], values[0])
		}
	}
}

func TestIOSFramesKeepNewestCompleteFrame(t *testing.T) {
	free := make(chan []byte, 3)
	for i := 0; i < cap(free); i++ {
		free <- make([]byte, 2)
	}
	frames := make(chan []byte, 1)
	// Simulate a slow consumer holding the first buffer during a burst.
	held := <-free
	err := readIOSFrames(context.Background(), bytes.NewReader([]byte{1, 1, 2, 2, 3, 3, 4}), free, frames)
	if err != io.ErrUnexpectedEOF {
		t.Fatalf("partial frame: %v", err)
	}
	if len(frames) != 1 || !bytes.Equal(<-frames, []byte{3, 3}) {
		t.Fatal("expected newest complete frame")
	}
	if !bytes.Equal(held, []byte{0, 0}) {
		t.Fatal("overwrote the frame being encoded")
	}
}

func TestIOSJPEGStrideAndQuality(t *testing.T) {
	const w, h, stride = 17, 32, 128
	raw := make([]byte, stride*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			offset := y*stride + x*4
			if y < 16 {
				raw[offset+2] = 255
			} else {
				raw[offset] = 255
			}
		}
	}
	hi, err := bgraFrameToJPEG(bytes.Clone(raw), w, h, stride, 95)
	if err != nil {
		t.Fatal(err)
	}
	lo, err := bgraFrameToJPEG(bytes.Clone(raw), w, h, stride, 40)
	if err != nil || bytes.Equal(lo, hi) {
		t.Fatalf("JPEG quality override failed: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(hi))
	if err != nil {
		t.Fatal(err)
	}
	r, _, b, _ := img.At(8, 8).RGBA()
	if r < 60000 || b > 3000 {
		t.Fatal("expected red top")
	}
	r, _, b, _ = img.At(8, 24).RGBA()
	if b < 60000 || r > 3000 {
		t.Fatal("expected blue bottom")
	}
	for _, bad := range []int{0, w*4 - 1, stride + 1} {
		if _, err := bgraFrameToJPEG(raw, w, h, bad, 80); err == nil {
			t.Errorf("accepted invalid stride %d", bad)
		}
	}
}

// Exercise the real child process and JPEG paths without a macOS dependency.
// The first IDB launch exits without producing a frame, as on a cold boot.
func TestIOSStreamRecoversAfterColdStart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("STATE", filepath.Join(dir, "attempted"))
	for name, script := range map[string]string{
		"xcrun": `#!/bin/sh
case "$4" in
 enumerate) echo "Display class: 0 Default width: 1179 Default height: 2556 bytes per row = 4736" ;;
 screenshot) printf '\377\330\377fallback' > "$6" ;;
 *) exit 1 ;;
esac
`,
		"idb": `#!/bin/sh
[ "$*" = "video-stream --udid fake --format rbga --fps 30 --scale-factor 0.50" ] || exit 1
if [ ! -f "$STATE" ]; then
 : > "$STATE"
 exit 1
fi
exec /bin/cat /dev/zero
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	source, err := startIOSVideoStream("fake", parseIOSStreamOptions(url.Values{}.Get))
	if err != nil {
		t.Fatal(err)
	}
	fallback, recovered := false, false
	source.FrameLoop(ctx, func(data []byte) error {
		if bytes.HasSuffix(data, []byte("fallback")) {
			fallback = true
			return nil
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != 589 || cfg.Height != 1278 {
			t.Errorf("unexpected frame: %+v %v", cfg, err)
		}
		recovered = true
		cancel()
		return context.Canceled
	})
	if !fallback || !recovered {
		t.Fatalf("saw fallback=%v, recovered=%v", fallback, recovered)
	}
}
