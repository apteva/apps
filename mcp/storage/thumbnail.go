package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	thumbnailEdge          = 96
	thumbnailJPEGMaxPixels = 32_000_000
	videoPosterMaxBytes    = 64 << 20
)

var (
	thumbnailSlots          = make(chan struct{}, 2)
	posterFFmpeg, _         = exec.LookPath("ffmpeg")
	errThumbnailUnavailable = errors.New("thumbnail unavailable")
)

func thumbnailKind(file *File) string {
	switch strings.ToLower(filepath.Ext(file.Name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		if file.SizeBytes <= readMaxBytes {
			return "image"
		}
	case ".mp4", ".m4v", ".mov":
		if posterFFmpeg != "" && file.SizeBytes <= videoPosterMaxBytes {
			return "mov"
		}
	case ".webm":
		if posterFFmpeg != "" && file.SizeBytes <= videoPosterMaxBytes {
			return "matroska"
		}
	}
	switch strings.ToLower(strings.TrimSpace(strings.SplitN(file.ContentType, ";", 2)[0])) {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		if file.SizeBytes <= readMaxBytes {
			return "image"
		}
	}
	return ""
}

func (a *App) httpThumbnail(w http.ResponseWriter, r *http.Request, id int64) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpErr(w, http.StatusMethodNotAllowed, "GET or HEAD only")
		return
	}
	// Thumbnails are a dashboard surface. Every request (including
	// revalidation) requires authentication and resolves one project.
	if r.Header.Get("X-User-ID") == "" {
		httpErr(w, http.StatusForbidden, "authentication required")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	file, err := scanFile(globalCtx.AppReadDB().QueryRowContext(r.Context(),
		"SELECT "+fileSelectColumns+" FROM files WHERE id = ? AND project_id = ? AND deleted_at IS NULL", id, pid), false)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "could not read file metadata")
		return
	}
	if file == nil {
		httpErr(w, http.StatusNotFound, "not found")
		return
	}
	kind := thumbnailKind(file)
	if kind == "" {
		httpErr(w, http.StatusNotFound, "thumbnail unavailable")
		return
	}

	// The object key identifies the immutable original in Storage.
	sum := sha256.Sum256([]byte("thumb-v2:" + pid + ":" + fileObjectKey(file) + ":" + file.SHA256 + ":" + kind))
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	for match := range strings.SplitSeq(r.Header.Get("If-None-Match"), ",") {
		if strings.TrimPrefix(strings.TrimSpace(match), "W/") == etag {
			setThumbnailCache(w, etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	key := fileObjectKey(file)
	if data := readCachedThumbnail(globalCtx, key, kind); data != nil {
		writeThumbnail(w, r, etag, data)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	select {
	case thumbnailSlots <- struct{}{}:
		defer func() { <-thumbnailSlots }()
	case <-ctx.Done():
		httpErr(w, http.StatusServiceUnavailable, "thumbnail busy")
		return
	}
	data, err := generateThumbnail(ctx, file, kind)
	if err != nil {
		if errors.Is(err, errThumbnailUnavailable) {
			httpErr(w, http.StatusNotFound, "thumbnail unavailable")
		} else {
			httpErr(w, http.StatusServiceUnavailable, "could not generate thumbnail")
		}
		return
	}
	writeCachedThumbnail(globalCtx, key, kind, data)
	writeThumbnail(w, r, etag, data)
}

func writeThumbnail(w http.ResponseWriter, r *http.Request, etag string, data []byte) {
	setThumbnailCache(w, etag)
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "thumbnail.jpg", time.Time{}, bytes.NewReader(data))
}

func setThumbnailCache(w http.ResponseWriter, etag string) {
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", etag)
}

func generateThumbnail(ctx context.Context, file *File, kind string) ([]byte, error) {
	object, err := backend().OpenObject(ctx, fileObjectKey(file), ObjectReadOptions{})
	if err != nil {
		return nil, err
	}
	defer object.Body.Close()
	if kind != "image" {
		return videoPoster(ctx, kind, object.Body)
	}
	data, err := io.ReadAll(io.LimitReader(object.Body, readMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > readMaxBytes {
		return nil, errThumbnailUnavailable
	}
	img, err := decodeBoundedImage(data, thumbnailJPEGMaxPixels)
	if err != nil {
		return nil, errThumbnailUnavailable
	}
	return resizedJPEG(img, thumbnailEdge, 76)
}

func videoPoster(ctx context.Context, format string, source io.Reader) ([]byte, error) {
	file, err := os.CreateTemp("", "storage-poster-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	n, err := io.Copy(file, io.LimitReader(source, videoPosterMaxBytes+1))
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return nil, errors.Join(err, closeErr)
	}
	if n > videoPosterMaxBytes {
		return nil, errThumbnailUnavailable
	}

	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-threads", "1", "-max_alloc", "67108864", "-max_pixels", "20000000",
		"-protocol_whitelist", "file,pipe", "-f", format}
	if format == "mov" {
		args = append(args, "-enable_drefs", "0")
	}
	args = append(args, "-i", file.Name(), "-map", "0:v:0", "-frames:v", "1", "-threads", "1",
		"-filter_threads", "1", "-vf", "scale=96:96:force_original_aspect_ratio=decrease",
		"-an", "-c:v", "mjpeg", "-f", "image2pipe", "pipe:1")
	data, err := exec.CommandContext(ctx, posterFFmpeg, args...).Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(data) == 0 {
		return nil, errThumbnailUnavailable
	}
	return data, nil
}
