package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const defaultMemoryLimitMB = 2560

var errGeometryMemory = errors.New("geometry memory limit reached")

// runLimited runs a geometry process and kills it when its resident memory
// passes the limit, so one heavy model cannot take the whole server down.
func (e *Engine) runLimited(ctx context.Context, cmd *exec.Cmd) error {
	limit := int64(e.memoryLimitMB) << 20
	if limit <= 0 {
		return cmd.Run()
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var exceeded atomic.Bool
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if residentBytes(ctx, cmd.Process.Pid) > limit {
					exceeded.Store(true)
					_ = cmd.Process.Kill()
					return
				}
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	<-stopped
	if exceeded.Load() {
		return fmt.Errorf("%w: this model needs more than %d MB to process. Simplify it in the source CAD (remove internal detail such as solder balls and threads) or split it into smaller files", errGeometryMemory, e.memoryLimitMB)
	}
	return err
}

// residentBytes returns 0 when the usage cannot be read.
func residentBytes(ctx context.Context, pid int) int64 {
	if runtime.GOOS == "linux" {
		body, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
		if err != nil {
			return 0
		}
		fields := strings.Fields(string(body))
		if len(fields) < 2 {
			return 0
		}
		pages, _ := strconv.ParseInt(fields[1], 10, 64)
		return pages * int64(os.Getpagesize())
	}
	body, err := exec.CommandContext(ctx, "ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	kilobytes, _ := strconv.ParseInt(strings.TrimSpace(string(body)), 10, 64)
	return kilobytes << 10
}

// moveFile renames, and copies only across filesystems.
func moveFile(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if os.Rename(from, to) == nil {
		return os.Chmod(to, 0o600)
	}
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(target, source); err != nil {
		target.Close()
		return err
	}
	return target.Close()
}

// eachMeshPart decodes a preview document one part at a time.
func eachMeshPart(path string, visit func(id string, raw json.RawMessage) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return errors.New("preview document is malformed")
	}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		if key != "parts" {
			var skipped json.RawMessage
			if err := decoder.Decode(&skipped); err != nil {
				return err
			}
			continue
		}
		if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
			return errors.New("preview document has malformed parts")
		}
		for decoder.More() {
			var raw json.RawMessage
			if err := decoder.Decode(&raw); err != nil {
				return err
			}
			var item struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &item); err != nil {
				return err
			}
			if err := visit(item.ID, raw); err != nil {
				return err
			}
		}
		return nil
	}
	return errors.New("preview document has no parts")
}
