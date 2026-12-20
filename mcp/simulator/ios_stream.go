package main

// iOS screen streaming. Prefer idb's raw BGRA framebuffer stream and
// encode frames to JPEG in-process. idb's H.264/MJPEG encoder path can
// attach to the framebuffer but produce no frames on some Xcode/iOS
// runtime combinations; raw BGRA is larger but reliable. If idb is
// missing or the raw stream fails, fall back to native simctl JPEG
// screenshots.

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type iosStreamOptions struct {
	FPS, ScalePercent, JPEGQuality int
}

// Use the same validation for app settings and the private worker request.
// Public stream URLs never override installation settings.
func parseIOSStreamOptions(get func(string) string) iosStreamOptions {
	number := func(name string, min, max, fallback int) int {
		n, err := strconv.Atoi(strings.TrimSpace(get(name)))
		if err != nil || n < min || n > max {
			return fallback
		}
		return n
	}
	scale := number("ios_stream_scale_percent", 25, 100, 50)
	if scale%25 != 0 {
		scale = 50
	}
	return iosStreamOptions{
		FPS:          number("ios_stream_fps", 1, 60, 30),
		ScalePercent: scale,
		JPEGQuality:  number("ios_stream_jpeg_quality", 40, 95, 80),
	}
}

func (o iosStreamOptions) query() url.Values {
	return url.Values{
		"ios_stream_fps":           {strconv.Itoa(o.FPS)},
		"ios_stream_scale_percent": {strconv.Itoa(o.ScalePercent)},
		"ios_stream_jpeg_quality":  {strconv.Itoa(o.JPEGQuality)},
	}
}

var iosDisplayRe = regexp.MustCompile(`(?s)Display class: 0.*?Default width: ([0-9]+).*?Default height: ([0-9]+).*?bytes per row\s+=\s+([0-9]+)`)

func startIOSVideoStream(udid string, opts iosStreamOptions) (*streamSource, error) {
	if _, err := exec.LookPath("idb"); err == nil {
		return &streamSource{
			Codec:     "jpeg",
			FrameLoop: iosIDBRawStreamLoop(udid, opts),
		}, nil
	}
	return &streamSource{
		Codec:     "jpeg",
		FrameLoop: iosScreenshotStreamLoop(udid, 200*time.Millisecond),
	}, nil
}

func iosIDBRawStreamLoop(udid string, opts iosStreamOptions) func(context.Context, func([]byte) error) {
	return func(ctx context.Context, write func([]byte) error) {
		// A cold boot can temporarily delay simctl or the IDB companion.
		// Keep the socket live with screenshots and retry twice before
		// settling on the fallback for a persistently broken installation.
		fallback := iosScreenshotStreamLoop(udid, 200*time.Millisecond)
		for _, delay := range []time.Duration{3 * time.Second, 10 * time.Second, 0} {
			err := runIOSIDBRawStream(ctx, udid, opts, write)
			if err == nil || ctx.Err() != nil {
				return
			}
			if delay == 0 {
				fallback(ctx, write)
				return
			}
			untilRetry, cancel := context.WithTimeout(ctx, delay)
			fallback(untilRetry, write)
			cancel()
			if ctx.Err() != nil {
				return
			}
		}
	}
}

func runIOSIDBRawStream(ctx context.Context, udid string, opts iosStreamOptions, write func([]byte) error) error {
	width, height, nativeStride, err := iosFramebufferGeometry(ctx, udid)
	if err != nil {
		return err
	}
	scaledW := width * opts.ScalePercent / 100
	scaledH := height * opts.ScalePercent / 100
	if scaledW <= 0 || scaledH <= 0 {
		return fmt.Errorf("invalid scaled framebuffer size %dx%d", scaledW, scaledH)
	}
	rowStride := alignUp(scaledW*4, 64)
	if opts.ScalePercent == 100 {
		rowStride = nativeStride
	}
	if rowStride < scaledW*4 {
		return fmt.Errorf("invalid framebuffer stride %d", rowStride)
	}
	frameSize := rowStride * scaledH

	args := []string{"video-stream",
		"--udid", udid,
		"--format", "rbga",
		"--fps", strconv.Itoa(opts.FPS),
		"--scale-factor", strconv.FormatFloat(float64(opts.ScalePercent)/100, 'f', 2, 64),
	}
	streamCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := exec.CommandContext(streamCtx, "idb", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	// Keep draining IDB even when JPEG encoding or the tunnel is slow.
	// At most one frame waits to be encoded. Never queue stale input feedback.
	frames := make(chan []byte, 1)
	free := make(chan []byte, 3)
	for i := 0; i < cap(free); i++ {
		free <- make([]byte, frameSize)
	}
	done := make(chan struct{})
	var readErr error
	go func() {
		readErr = readIOSFrames(streamCtx, stdout, free, frames)
		close(done)
	}()
	defer func() {
		stop()
		_ = stdout.Close()
		<-done
		_ = cmd.Wait()
	}()
	// An attached IDB companion can stall without ever returning EOF.
	watchdog := time.NewTimer(idbStartupTimeout)
	defer watchdog.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-watchdog.C:
			return fmt.Errorf("idb video stream stalled")
		case <-done:
			return readErr
		case raw := <-frames:
			jpg, err := bgraFrameToJPEG(raw, scaledW, scaledH, rowStride, opts.JPEGQuality)
			free <- raw
			if err != nil {
				return err
			}
			if err := write(jpg); err != nil {
				return err
			}
			watchdog.Reset(5 * time.Second)
		}
	}
}

// Three buffers cover the reader, the pending frame and the encoder.
func readIOSFrames(ctx context.Context, src io.Reader, free, frames chan []byte) error {
	for {
		var raw []byte
		select {
		case <-ctx.Done():
			return ctx.Err()
		case raw = <-free:
		}
		if _, err := io.ReadFull(src, raw); err != nil {
			return err
		}
		select {
		case stale := <-frames:
			free <- stale
		default:
		}
		frames <- raw
	}
}

func iosFramebufferGeometry(ctx context.Context, udid string) (width, height, rowStride int, err error) {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, "xcrun", "simctl", "io", udid, "enumerate").CombinedOutput()
	if err != nil {
		return 0, 0, 0, fmt.Errorf("simctl io enumerate: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	m := iosDisplayRe.FindStringSubmatch(string(out))
	if len(m) != 4 {
		return 0, 0, 0, fmt.Errorf("simctl io enumerate did not include display class 0 geometry")
	}
	width, _ = strconv.Atoi(m[1])
	height, _ = strconv.Atoi(m[2])
	rowStride, _ = strconv.Atoi(m[3])
	return width, height, rowStride, nil
}

// The reader recycles raw only after encoding, so swap channels in place.
// Preserve the padded IOSurface stride without allocating another image.
func bgraFrameToJPEG(raw []byte, width, height, rowStride, quality int) ([]byte, error) {
	if width <= 0 || height <= 0 || rowStride/4 < width || len(raw)/rowStride < height {
		return nil, fmt.Errorf("invalid BGRA frame: %d bytes for %dx%d stride %d", len(raw), width, height, rowStride)
	}
	img := &image.RGBA{Pix: raw, Stride: rowStride, Rect: image.Rect(0, 0, width, height)}
	for y := 0; y < height; y++ {
		row := raw[y*rowStride : y*rowStride+width*4]
		for x := 0; x < len(row); x += 4 {
			row[x], row[x+2], row[x+3] = row[x+2], row[x], 0xff
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func alignUp(n, multiple int) int {
	if multiple <= 0 {
		return n
	}
	rem := n % multiple
	if rem == 0 {
		return n
	}
	return n + multiple - rem
}

func iosScreenshotStreamLoop(udid string, interval time.Duration) func(context.Context, func([]byte) error) {
	return func(ctx context.Context, write func([]byte) error) {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			started := time.Now()
			frame, err := iosScreenshotJPEGWithContext(ctx, udid)
			if err == nil {
				if err := write(frame); err != nil {
					return
				}
			}
			wait := interval - time.Since(started)
			if wait < 0 {
				wait = 0
			}
			if wait > 0 {
				ticker.Reset(wait)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}
}
