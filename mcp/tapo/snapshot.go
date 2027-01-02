// Single-frame fallback for installs with a separate FFmpeg app.
package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// snapshotViaFfmpegApp returns a JPEG of the current camera view by
// asking the `ffmpeg` app to grab one frame from the RTSP stream.
// Returns a clear, actionable error when ffmpeg isn't installed —
// the platform's CallApp surface conveys "no such app" via an error
// string so we can rewrite it for the operator.
func snapshotViaFfmpegApp(ctx *sdk.AppCtx, cli *Client, quality string) ([]byte, error) {
	if ctx == nil || ctx.PlatformAPI() == nil {
		return nil, errors.New("snapshot: platform unavailable")
	}
	rtspURL := cli.RTSPURL(quality)
	var out struct {
		BytesBase64 string `json:"bytes_base64"`
		SizeBytes   int    `json:"size_bytes"`
		ContentType string `json:"content_type"`
	}
	if err := ctx.PlatformAPI().CallAppResult("ffmpeg", "ffmpeg_grab_frame", map[string]any{
		"url":             rtspURL,
		"format":          "jpeg",
		"timeout_seconds": 10,
	}, &out); err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "not installed") ||
			strings.Contains(msg, "not found") ||
			strings.Contains(msg, "no such app") {
			return nil, errors.New("install FFmpeg locally or bind the FFmpeg app")
		}
		return nil, errors.New("frame capture failed, check camera and RTSP settings")
	}
	if out.BytesBase64 == "" {
		return nil, errors.New("snapshot: ffmpeg returned empty payload")
	}
	jpg, err := base64.StdEncoding.DecodeString(out.BytesBase64)
	if err != nil {
		return nil, fmt.Errorf("snapshot: b64 decode: %w", err)
	}
	return jpg, nil
}
