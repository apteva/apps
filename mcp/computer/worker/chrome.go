package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Same verified Linux distributions as Composer's browser renderer.
const chromeRelease = "156.0.8078.80"

type artifact struct{ Name, SHA string }

var chromeArtifacts = map[string]artifact{
	"amd64": {"linux64/chrome-headless-shell-linux64.zip", "547dcd374e02961bf998f6046a267644f8502225c36bb78ca307dab32a0b3eb4"},
	"arm64": {"linux-arm64/chrome-headless-shell-linux-arm64.zip", "5bb6a00a4285c13303d3f72c5afdb70f144ea7a93eed462365a52b69631c9607"},
}

func executable(raw, fallback string) string {
	if strings.TrimSpace(raw) == "" {
		raw = fallback
	}
	if raw == "" {
		return ""
	}
	path, err := exec.LookPath(raw)
	if err != nil {
		return ""
	}
	return path
}
func resolveChrome(ctx context.Context, root, configured string) (string, error) {
	if configured != "" {
		if path := executable(configured, ""); path != "" {
			return path, nil
		}
		return "", fmt.Errorf("configured chrome_path %q is not executable", configured)
	}
	candidates := []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome-headless-shell"}
	if runtime.GOOS == "darwin" {
		candidates = append([]string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium"}, candidates...)
	}
	for _, c := range candidates {
		if path := executable(c, ""); path != "" {
			return path, nil
		}
	}
	source, ok := chromeArtifacts[runtime.GOARCH]
	if runtime.GOOS != "linux" || !ok {
		return "", errors.New("install Chrome/Chromium on this worker target or configure chrome_path")
	}
	target := filepath.Join(root, "dependencies", "chrome-headless-shell-"+chromeRelease)
	bin := filepath.Join(target, strings.TrimSuffix(filepath.Base(source.Name), ".zip"), "chrome-headless-shell")
	if executable(bin, "") != "" {
		return bin, nil
	}
	err := installDependency(ctx, target, "https://storage.googleapis.com/chrome-for-testing-public/"+chromeRelease+"/"+source.Name, source.SHA, 400<<20,
		func(archive, dir string) error { return extractZip(archive, dir, 1<<30) })
	if err != nil {
		return "", err
	}
	if executable(bin, "") == "" {
		return "", errors.New("Chrome headless shell binary missing after provisioning")
	}
	return bin, nil
}
func installDependency(ctx context.Context, target, source, sha string, limit int64, unpack func(archive, dir string) error) error {
	root := filepath.Dir(target)
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(root, ".staging-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return fmt.Errorf("dependency download unavailable: %s", filepath.Base(source))
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("dependency %s HTTP %d", filepath.Base(source), resp.StatusCode)
	}
	archive := filepath.Join(staging, "archive")
	file, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(resp.Body, limit))
	ce := file.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	if n >= limit || hex.EncodeToString(hash.Sum(nil)) != sha {
		return fmt.Errorf("dependency %s checksum mismatch", filepath.Base(source))
	}
	dir := filepath.Join(staging, "unpack")
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err = unpack(archive, dir); err != nil {
		return err
	}
	_ = os.Remove(archive)
	return os.Rename(dir, target)
}
func extractZip(archive, dir string, limit int64) error {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer r.Close()
	var total int64
	for _, f := range r.File {
		name := filepath.Clean(filepath.FromSlash(f.Name))
		if name == "." || filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe archive path %q", f.Name)
		}
		path := filepath.Join(dir, name)
		mode := f.Mode()
		if mode.IsDir() {
			if err := os.MkdirAll(path, 0700); err != nil {
				return err
			}
			continue
		}
		if !mode.IsRegular() {
			continue
		}
		if f.UncompressedSize64 > uint64(limit-total) {
			return errors.New("archive too large")
		}
		total += int64(f.UncompressedSize64)
		if total > limit {
			return errors.New("archive exceeds expanded size limit")
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		perm := os.FileMode(0600)
		if mode&0o111 != 0 {
			perm = 0700
		}
		dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
		if err != nil {
			src.Close()
			return err
		}
		_, err = io.Copy(dst, io.LimitReader(src, int64(f.UncompressedSize64)+1))
		src.Close()
		if ce := dst.Close(); err == nil {
			err = ce
		}
		if err != nil {
			return err
		}
	}
	return nil
}
