// Package providerhttp applies common bounds to credentialed provider requests.
package providerhttp

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

func New(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("provider redirect limit exceeded")
		}
		if len(via) > 0 && (!strings.EqualFold(req.URL.Scheme, via[0].URL.Scheme) || !strings.EqualFold(req.URL.Host, via[0].URL.Host)) {
			for _, name := range []string{"Authorization", "Cookie", "X-BB-API-Key", "Steel-Api-Key", "X-Api-Key"} {
				req.Header.Del(name)
			}
		}
		return nil
	}}
}

var streamingTransport = sync.OnceValue(func() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	transport := base.Clone()
	transport.ResponseHeaderTimeout = 30 * time.Second
	return transport
})

// NewStreaming bounds the wait for a response but leaves its body to the
// request context, so passing it on to a slow reader is not cut off.
func NewStreaming() *http.Client {
	client := New(0)
	client.Transport = streamingTransport()
	return client
}

func ReadAll(r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("provider response exceeds %d bytes", limit)
	}
	return body, nil
}
