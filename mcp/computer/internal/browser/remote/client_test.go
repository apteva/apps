package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/clickguard"
)

func stub(t *testing.T, run func(Request) *Response) Call {
	t.Helper()
	return func(ctx context.Context, name, tool string, input map[string]any, out any) error {
		if name != Component || tool != "browser_rpc" {
			t.Fatal("invalid routing")
		}
		var q Request
		if e := json.Unmarshal([]byte(input["request"].(string)), &q); e != nil {
			t.Fatal(e)
		}
		r := run(q)
		if r == nil {
			return errors.New("lost response")
		}
		r.Protocol = Protocol
		b, e := json.Marshal(r)
		if e != nil {
			t.Fatal(e)
		}
		return json.Unmarshal(b, out)
	}
}
func TestRemoteGuardAndDispatchEvidence(t *testing.T) {
	calls := 0
	c := New(stub(t, func(q Request) *Response {
		calls++
		if q.Session != "private" || !q.NoScreenshot || !q.GuardCoordinates || len(q.Workflow) != 1 || q.Workflow[0].ID != "policy" || q.Presentation.Mode != "demo" {
			t.Fatalf("lost guard: %+v", q)
		}
		r := &Response{}
		if calls == 1 {
			r.Failure(api.BeforeInput(&clickguard.ConsequenceError{Code: "semantic_intent_mismatch", DetectedEffect: "publish"}))
			return r
		}
		return nil
	}), api.DisplaySize{})
	c.id = "private"
	a := api.Action{Type: "click", GuardDangerousCoordinate: true, WorkflowConstraints: []api.WorkflowConstraint{{ID: "policy"}}, Presentation: api.PresentationOptions{Mode: "demo"}}
	err := c.ExecuteAction(a)
	var guard *clickguard.ConsequenceError
	if !api.InputNotDispatched(err) || !errors.As(err, &guard) || guard.DetectedEffect != "publish" {
		t.Fatalf("guard response: %v", err)
	}
	if err := c.ExecuteAction(a); err == nil || api.InputNotDispatched(err) || calls != 2 {
		t.Fatalf("uncertain input retried or misclassified: calls=%d err=%v", calls, err)
	}
}
func TestPrivateSessionAndMaskedCapture(t *testing.T) {
	c := New(stub(t, func(q Request) *Response {
		switch q.Op {
		case "open":
			return &Response{Session: "private"}
		case "screenshot":
			if q.Mask == nil || !q.Mask.Inputs {
				t.Fatal("mask omitted")
			}
			return &Response{Data: []byte("safe")}
		case "close":
			return &Response{}
		default:
			t.Fatalf("unexpected operation %s", q.Op)
			return nil
		}
	}), api.DisplaySize{})
	if err := c.OpenSession(api.OpenOptions{SessionID: "untrusted"}); err == nil {
		t.Fatal("adopted caller-supplied handle")
	}
	if err := c.OpenSession(api.OpenOptions{}); err != nil || c.SessionID() != "" {
		t.Fatalf("open: %v", err)
	}
	restore, _ := c.MaskForScreenshot(api.ScreenshotMask{Inputs: true})
	b, e := c.Screenshot()
	restore()
	if string(b) != "safe" || e != nil || c.mask != nil {
		t.Fatal("mask or restore failed")
	}
	if e = c.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = c.Screenshot(); !errors.Is(e, api.ErrSessionExpired) {
		t.Fatalf("closed session was usable: %v", e)
	}
}
func TestDownloadUsesOpaqueIDAndOffsets(t *testing.T) {
	c := New(stub(t, func(q Request) *Response {
		if q.ID != "download" || q.Session != "private" {
			t.Fatal("unexpected file identity")
		}
		if q.Offset == 0 {
			return &Response{Data: []byte("first")}
		}
		if q.Offset != 5 {
			t.Fatal("unexpected offset")
		}
		return &Response{Data: []byte("second"), Done: true}
	}), api.DisplaySize{})
	c.id = "private"
	reader, _, err := c.OpenDownload(t.Context(), "download")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	b, err := io.ReadAll(reader)
	if err != nil || string(b) != "firstsecond" {
		t.Fatalf("download: %q, %v", b, err)
	}
}

func TestMissingWorkerOrProtocolMismatchFailsClosed(t *testing.T) {
	for _, call := range []Call{nil, func(_ context.Context, _, _ string, _ map[string]any, out any) error {
		*out.(*Response) = Response{Protocol: "other/v1", Session: "invalid"}
		return nil
	}} {
		c := New(call, api.DisplaySize{})
		if err := c.OpenSession(api.OpenOptions{}); err == nil || c.Handle() != "" {
			t.Fatal("opened without a compatible worker")
		}
	}
}
