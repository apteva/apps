package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"

	sdk "github.com/apteva/app-sdk"
)

// Generated thumbnails are kept on local disk, a few KB each, so a second
// viewer does not download and decode the original again. Entries are derived
// data: removed with their object and pruned oldest first.
const thumbnailCacheMax = 20_000

var thumbnailKinds = []string{"image", "mov", "matroska"}

func thumbnailCacheDir(ctx *sdk.AppCtx) string {
	return filepath.Join(filepath.Dir(uploadsDir(ctx)), "storage-thumbnails")
}

func thumbnailCachePath(ctx *sdk.AppCtx, objectKey, kind string) string {
	sum := sha256.Sum256([]byte("thumb-v2:" + objectKey + ":" + kind))
	return filepath.Join(thumbnailCacheDir(ctx), hex.EncodeToString(sum[:])+".jpg")
}

func readCachedThumbnail(ctx *sdk.AppCtx, objectKey, kind string) []byte {
	data, err := os.ReadFile(thumbnailCachePath(ctx, objectKey, kind))
	if err != nil || len(data) == 0 {
		return nil
	}
	return data
}

// Best effort: a full or read-only disk only costs a regeneration.
func writeCachedThumbnail(ctx *sdk.AppCtx, objectKey, kind string, data []byte) {
	dir := thumbnailCacheDir(ctx)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	f, err := os.CreateTemp(dir, "new-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return
	}
	_ = os.Rename(f.Name(), thumbnailCachePath(ctx, objectKey, kind))
}

func removeCachedThumbnails(ctx *sdk.AppCtx, objectKey string) {
	for _, kind := range thumbnailKinds {
		_ = os.Remove(thumbnailCachePath(ctx, objectKey, kind))
	}
}

func pruneThumbnailCache(ctx *sdk.AppCtx, keep int) {
	entries, err := os.ReadDir(thumbnailCacheDir(ctx))
	if err != nil || len(entries) <= keep {
		return
	}
	infos := make([]os.FileInfo, 0, len(entries))
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil {
			infos = append(infos, info)
		}
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].ModTime().Before(infos[j].ModTime()) })
	for _, info := range infos[:max(0, len(infos)-keep)] {
		_ = os.Remove(filepath.Join(thumbnailCacheDir(ctx), info.Name()))
	}
}
