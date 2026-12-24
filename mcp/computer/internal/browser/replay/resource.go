package replay

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ResourceStreamer is implemented by providers that can hand over media
// without holding a whole segment in memory.
type ResourceStreamer interface {
	OpenResource(ctx context.Context, providerSessionID, token string) (*Resource, error)
}

// Resource is an open provider response. The caller closes it.
type Resource struct {
	io.Reader
	io.Closer
	ContentType string
	// Size is -1 when the provider did not announce it.
	Size int64
	// URL is where the resource was served from, after redirects.
	URL string
	// Playlist resources hold URLs that must be rewritten before they are
	// passed on; everything else can be copied through.
	Playlist bool
}

// NewResource wraps a successful provider response, reading at most limit bytes.
func NewResource(resp *http.Response, limit int64) (*Resource, error) {
	if resp.ContentLength > limit {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("provider response exceeds %d bytes", limit)
	}
	contentType := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	reader := bufio.NewReader(&boundedReader{reader: resp.Body, left: limit})
	head, _ := reader.Peek(64) // A read error resurfaces on the first Read.
	r := &Resource{Reader: reader, Closer: resp.Body, ContentType: contentType, Size: resp.ContentLength}
	r.Playlist = strings.Contains(strings.ToLower(contentType), "mpegurl") || bytes.HasPrefix(bytes.TrimSpace(head), []byte("#EXTM3U"))
	if resp.Request != nil && resp.Request.URL != nil {
		r.URL = resp.Request.URL.String()
	}
	return r, nil
}

// boundedReader fails instead of silently ending when a body is too long.
type boundedReader struct {
	reader io.Reader
	left   int64
}

func (b *boundedReader) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.left -= int64(n)
	if b.left < 0 {
		return 0, fmt.Errorf("provider response is too large")
	}
	return n, err
}
