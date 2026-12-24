package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync"
	"time"
)

// A command's output is kept in up to three files: <id>.log holds the start,
// and once that is full <id>.log.new holds the latest output, with
// <id>.log.old the stretch before it. Long output therefore loses its middle,
// never its end, which is where errors are.
const (
	outputHeadShare  = 4 // the start gets 1/4 of the limit, each later file 3/8
	maxLogReadBytes  = 1 << 20
	outputNewSuffix  = ".new"
	outputOldSuffix  = ".old"
	outputDrainGrace = 300 * time.Millisecond
)

type commandOutput struct {
	mu       sync.Mutex
	name     string
	file     *os.File // where the next bytes go
	headMax  int
	partMax  int
	written  int // bytes the command produced
	partSize int
	inTail   bool
	dropped  int // bytes of the middle no longer kept
	oldSize  int
	closed   bool
}

func newCommandOutput(name string, limit int) (*commandOutput, error) {
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	head := max(limit/outputHeadShare, 1)
	return &commandOutput{name: name, file: file, headMax: head, partMax: max((limit-head)/2, 1)}, nil
}

func (c *commandOutput) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	c.written += n
	for len(p) > 0 && !c.closed {
		limit := c.partMax
		if !c.inTail {
			limit = c.headMax
		}
		if c.partSize >= limit {
			if !c.rotate() {
				c.dropped += len(p)
				return n, nil // disk trouble: keep the command running
			}
			continue
		}
		chunk := p[:min(len(p), limit-c.partSize)]
		if c.file != nil {
			_, _ = c.file.Write(chunk)
		}
		c.partSize += len(chunk)
		p = p[len(chunk):]
	}
	return n, nil
}

func (c *commandOutput) rotate() bool {
	if c.file != nil {
		_ = c.file.Close()
		c.file = nil
	}
	if c.inTail {
		c.dropped += c.oldSize
		if err := os.Rename(c.name+outputNewSuffix, c.name+outputOldSuffix); err != nil {
			return false
		}
		c.oldSize = c.partSize
	}
	file, err := os.OpenFile(c.name+outputNewSuffix, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return false
	}
	c.file, c.inTail, c.partSize = file, true, 0
	return true
}

func (c *commandOutput) Written() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.written
}

func (c *commandOutput) Dropped() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dropped
}

func (c *commandOutput) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.file != nil {
		_ = c.file.Close()
		c.file = nil
	}
}

// readOutputTail returns up to maxBytes from the end of a command's output
// without reading the rest, and whether earlier output was left out. dropped
// is what commandOutput no longer keeps.
func readOutputTail(name string, maxBytes, dropped int) (string, bool, error) {
	var parts [][]byte
	room := int64(maxBytes)
	cut := false
	for _, suffix := range []string{outputNewSuffix, outputOldSuffix, ""} {
		if suffix == "" && dropped > 0 && room > 0 {
			parts = append(parts, []byte(fmt.Sprintf("\n[... %d bytes of output not kept ...]\n", dropped)))
		}
		data, more, err := readFileTail(name+suffix, room)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		room -= int64(len(data))
		cut = cut || more
		parts = append(parts, data)
	}
	var out bytes.Buffer
	for i := len(parts) - 1; i >= 0; i-- {
		out.Write(parts[i])
	}
	return out.String(), cut || dropped > 0, nil
}

func readFileTail(name string, limit int64) ([]byte, bool, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, false, err
	}
	start := max(info.Size()-limit, 0)
	data, err := io.ReadAll(io.NewSectionReader(file, start, info.Size()-start))
	return data, start > 0, err
}

func removeOutput(name string) {
	for _, suffix := range []string{"", outputNewSuffix, outputOldSuffix} {
		_ = os.Remove(name + suffix)
	}
}
