package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func terminalMusicFailure(status string) bool {
	switch strings.ToLower(status) {
	case "failed", "failure", "error", "cancelled", "canceled", "timeouted", "timeout", "timed_out", "rejected":
		return true
	}
	return false
}

func musicPending(status string) bool {
	switch strings.ToLower(status) {
	case "pending", "queued", "submitted", "preparing", "streaming", "processing", "running", "generating", "in_progress":
		return true
	}
	return false
}

func musicResult(x map[string]any) (generatedMedia, string, string) {
	var item generatedMedia
	var id, status string
	for i := 0; i < 5 && x != nil; i++ {
		if status == "" || terminalMusicFailure(strArg(x, "status", "")) {
			status = strArg(x, "status", "")
		}
		if id == "" {
			for _, k := range []string{"task_id", "job_id", "generation_id", "song_id", "clip_id", "id"} {
				if s := strArg(x, k, ""); s != "" {
					id = s
					break
				}
			}
		}
		if b := strArg(x, "audio_base64", strArg(x, "base64", "")); b != "" {
			mime := strArg(x, "mimeType", "audio/mpeg")
			if _, err := base64.StdEncoding.DecodeString(b); err == nil && strings.HasPrefix(mime, "audio/") {
				item = generatedMedia{B64: b, MimeType: mime, Ext: audioExtFromMime(mime)}
				break
			}
		}
		item.UpstreamURL = firstNonEmpty(strArg(x, "audio_url", ""), strArg(x, "audioUrl", ""), strArg(x, "download_url", ""), strArg(x, "mp3_url", ""), strArg(x, "wav_url", ""), strArg(x, "url", ""))
		var next map[string]any
		for _, k := range []string{"choices", "songs", "clips", "tracks", "data", "result", "song", "clip"} {
			v := x[k]
			if list, ok := v.([]any); ok && len(list) > 0 {
				v = list[0]
			}
			if v, ok := v.(map[string]any); ok {
				next = v
				break
			}
		}
		if next == nil {
			break
		}
		x = next
	}
	return item, status, id
}

// Never expose transient download URLs in job metadata or logs.
func downloadMusic(raw string) (generatedMedia, error) {
	invalid := fmt.Errorf("invalid music download")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return generatedMedia{}, invalid
	}
	host := strings.ToLower(u.Hostname())
	allowed := false
	for _, domain := range []string{"mureka.ai", "mureka.com", "mureka.cn", "suno.com", "suno.ai", "sunoaudio.com", "suno-cdn.com", "suno-cdn.ai"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			allowed = true
			break
		}
	}
	if !allowed {
		return generatedMedia{}, fmt.Errorf("unrecognized music delivery host")
	}
	c := http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Get(raw)
	if err != nil {
		return generatedMedia{}, invalid
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return generatedMedia{}, invalid
	}
	data, err := readLimitedMedia(res.Body, res.ContentLength, maxFetchedMediaBytes)
	if err != nil || len(data) == 0 {
		return generatedMedia{}, invalid
	}
	mime := strings.Split(res.Header.Get("Content-Type"), ";")[0]
	if !strings.HasPrefix(mime, "audio/") {
		mime = http.DetectContentType(data)
	}
	if !strings.HasPrefix(mime, "audio/") {
		return generatedMedia{}, invalid
	}
	return generatedMedia{B64: base64.StdEncoding.EncodeToString(data), MimeType: mime, Ext: audioExtFromMime(mime)}, nil
}

func (a *App) pollMusicJob(ctx *sdk.AppCtx, b *sdk.BoundIntegration, p pendingJob, attempts int) {
	var req map[string]any
	if json.Unmarshal([]byte(p.RequestJSON), &req) != nil {
		failJob(ctx, p, "invalid music job metadata")
		return
	}
	var tool string
	input := map[string]any{}
	switch p.Provider {
	case "mureka":
		tool = "get_song_task"
		if musicInstrumental(musicOptions(req)) {
			tool = "get_instrumental_task"
		}
		input["task_id"] = p.QueueID
	case "suno":
		tools, err := discoverSuno(ctx, b.ConnectionID)
		if err != nil {
			bumpPolling(ctx, p.ID, attempts)
			return
		}
		read := tools.read
		field := read.idField()
		if field == "" {
			failJob(ctx, p, "Suno did not advertise a status tool; check your library")
			return
		}
		input[field] = p.QueueID
		if read.InputSchema.Properties[field].Type == "array" {
			input[field] = []string{p.QueueID}
		}
		if err := read.check(input); err != nil {
			failJob(ctx, p, "unsupported Suno status schema")
			return
		}
		tool = read.Name
	default:
		failJob(ctx, p, "unknown queued music provider")
		return
	}
	res, err := ctx.PlatformAPI().ExecuteIntegrationTool(b.ConnectionID, tool, input)
	if err != nil || res == nil || !res.Success {
		if res != nil && res.Status >= 400 && res.Status < 500 && res.Status != 429 {
			failJob(ctx, p, "music status unavailable")
			return
		}
		bumpPolling(ctx, p.ID, attempts)
		return
	}
	var payload map[string]any
	if p.Provider == "suno" {
		payload, err = sunoPayload(res.Data)
	} else {
		err = json.Unmarshal(res.Data, &payload)
	}
	if err != nil {
		failJob(ctx, p, "invalid music status response")
		return
	}
	item, status, _ := musicResult(payload)
	if terminalMusicFailure(status) {
		failJob(ctx, p, "music job "+status)
		return
	}
	if musicPending(status) || (item.B64 == "" && item.UpstreamURL == "") {
		bumpPolling(ctx, p.ID, attempts)
		return
	}
	if item.B64 == "" {
		item, err = downloadMusic(item.UpstreamURL)
		if err != nil {
			bumpPolling(ctx, p.ID, attempts)
			return
		}
	}
	a.finalizeJob(ctx, p, item.B64, item.MimeType)
}
