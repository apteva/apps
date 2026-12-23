// Package providertest fakes a cloud browser provider that fails in the ways
// that used to leak credentials or hang an open. It is only used by tests.
package providertest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// Mode selects how the provider behaves after it has created the session.
type Mode int

const (
	RefuseDial   Mode = iota // the CDP endpoint answers 503
	SilentCDP                // the CDP endpoint connects, then never replies
	RefuseCreate             // creation fails, echoing the request credentials
	AnswerCDP                // the CDP endpoint has one page and accepts every command
)

// APIKey, ConnectToken and ProxyPassword must never appear in an error or log.
const (
	APIKey        = "SECRET-API-KEY"
	ConnectToken  = "SECRET-CONNECT-TOKEN"
	ProxyPassword = "SECRET-PROXY-PASSWORD"
)

// Server starts a provider. created receives the server's websocket base URL
// and returns the JSON body describing the new session.
func Server(t *testing.T, mode Mode, created func(wsBase string) string) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wsBase := strings.Replace(server.URL, "http", "ws", 1)
		switch {
		case r.URL.Path == "/sessions" && mode == RefuseCreate:
			body, _ := io.ReadAll(r.Body)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"message":"bad proxy http://user:`+ProxyPassword+`@proxy.test key `+APIKey+`","request":`+string(body)+`}`)
		case r.URL.Path == "/sessions":
			_, _ = io.WriteString(w, created(wsBase))
		case strings.HasPrefix(r.URL.Path, "/sessions/") && mode == AnswerCDP:
			_, _ = io.WriteString(w, created(wsBase))
		case strings.HasPrefix(r.URL.Path, "/cdp") && mode == AnswerCDP:
			if conn, _, _, err := ws.UpgradeHTTP(r, w); err == nil {
				go answerCDP(conn)
			}
		case strings.HasPrefix(r.URL.Path, "/cdp") && mode == SilentCDP:
			conn, _, _, err := ws.UpgradeHTTP(r, w)
			if err != nil {
				return
			}
			go func(conn net.Conn) { _, _ = io.Copy(io.Discard, conn); _ = conn.Close() }(conn)
		default:
			http.Error(w, `{"connect_token":"`+ConnectToken+`"}`, http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func answerCDP(conn net.Conn) {
	defer conn.Close()
	for {
		raw, err := wsutil.ReadClientText(conn)
		if err != nil {
			return
		}
		var command struct {
			ID        int64  `json:"id"`
			Method    string `json:"method"`
			SessionID string `json:"sessionId,omitempty"`
		}
		if json.Unmarshal(raw, &command) != nil {
			return
		}
		result := `{}`
		switch command.Method {
		case "Target.getTargets":
			result = `{"targetInfos":[{"targetId":"page","type":"page","title":"","url":"https://example.com/","attached":false,"canAccessOpener":false}]}`
		case "Target.createTarget":
			result = `{"targetId":"new"}`
		case "Target.attachToTarget":
			result = `{"sessionId":"cdp-session"}`
		case "Page.getFrameTree":
			result = `{"frameTree":{"frame":{"id":"page","loaderId":"loader","url":"https://example.com/"}}}`
		case "DOM.getDocument":
			result = `{"root":{"nodeId":1,"backendNodeId":1,"nodeType":9,"nodeName":"#document","localName":"","nodeValue":""}}`
		case "Runtime.evaluate":
			result = `{"result":{"type":"object","className":"Window"}}`
		}
		reply := fmt.Sprintf(`{"id":%d,"sessionId":%q,"result":%s}`, command.ID, command.SessionID, result)
		if wsutil.WriteServerText(conn, []byte(reply)) != nil {
			return
		}
	}
}

// Computer is the part of a provider backend these checks drive.
type Computer interface {
	OpenSession(api.OpenOptions) error
	BindRequest(context.Context) func()
	Close() error
}

// CheckErrorsAreSafe opens and closes against a failing provider and rejects
// any credential in the returned errors or on stderr.
func CheckErrorsAreSafe(t *testing.T, c Computer, options api.OpenOptions) {
	t.Helper()
	var openErr, closeErr error
	logged := captureStderr(t, func() {
		openErr = c.OpenSession(options)
		closeErr = c.Close()
	})
	if openErr == nil {
		t.Fatal("open unexpectedly succeeded")
	}
	text := openErr.Error() + "\n" + logged
	if closeErr != nil {
		text += "\n" + closeErr.Error()
	}
	for _, secret := range []string{APIKey, ConnectToken, ProxyPassword} {
		if strings.Contains(text, secret) {
			t.Fatalf("credential %s exposed: %s", secret, text)
		}
	}
	for err := openErr; err != nil; err = errors.Unwrap(err) {
		if strings.Contains(err.Error(), APIKey) {
			t.Fatalf("credential exposed by unwrapping: %v", err)
		}
	}
}

// CheckOpenHonorsDeadline requires an open to stop soon after its caller does,
// and to have reported the provider session first.
func CheckOpenHonorsDeadline(t *testing.T, c Computer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	defer c.BindRequest(ctx)()
	reported := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- c.OpenSession(api.OpenOptions{OnProviderSession: func(id string) error { reported <- id; return nil }})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("open error = %v, want the caller's deadline", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("open still blocked 15 s after the caller's 300 ms deadline")
	}
	select {
	case id := <-reported:
		if id != "s1" {
			t.Fatalf("reported provider session %q", id)
		}
	default:
		t.Fatal("provider session was not reported before connecting")
	}
}

func captureStderr(t *testing.T, run func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stderr
	os.Stderr = writer
	captured := make(chan string, 1)
	go func() { raw, _ := io.ReadAll(reader); captured <- string(raw) }()
	func() {
		defer func() { os.Stderr = previous; _ = writer.Close() }()
		run()
	}()
	return <-captured
}
