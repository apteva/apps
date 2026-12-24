package remote

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/checkedinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/fileupload"
	"github.com/apteva/apps/mcp/computer/internal/browser/selectinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/temporalinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/textinput"
)

// Computer is serialized by the parent session's action lock. The private
// worker handle never becomes a resumable provider ID or an agent argument.
type Computer struct {
	call        Call
	ctx         context.Context
	display     api.DisplaySize
	id, active  string
	diagnostics bool
	mask        *api.ScreenshotMask
	last        Response
	targets     []api.SetOfMarkTarget
	regions     []api.ScrollRegion
}

func New(call Call, display api.DisplaySize) *Computer {
	return &Computer{call: call, ctx: context.Background(), display: display}
}
func (c *Computer) BindRequest(ctx context.Context) func() {
	old := c.ctx
	c.ctx = ctx
	return func() { c.ctx = old }
}
func (c *Computer) DisplaySize() api.DisplaySize { return c.display }
func (*Computer) SessionType() string            { return "remote" }
func (*Computer) SessionID() string              { return "" }
func (c *Computer) OpenSession(o api.OpenOptions) error {
	if c.id != "" || o.SessionID != "" {
		return errors.New("remote browser cannot attach to a live session; open a saved context")
	}
	r, e := invoke(c.ctx, c.call, Request{Op: "open", Options: &o, Display: c.display, Diagnostics: c.diagnostics})
	if e != nil {
		return e
	}
	if r.Session == "" {
		return errors.New("remote browser returned no session")
	}
	c.id, c.active = r.Session, r.Active
	return o.ReportProviderSession(c.id)
}
func (c *Computer) Close() error {
	if c.id == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := Release(ctx, c.call, c.id); err != nil {
		return err
	}
	c.id = ""
	return nil
}

// Release closes a worker session by its private handle. A session the worker
// no longer has counts as released.
func Release(ctx context.Context, call Call, id string) error {
	_, err := invoke(ctx, call, Request{Op: "close", Session: id})
	if errors.Is(err, api.ErrSessionExpired) {
		return nil
	}
	return err
}
func (c *Computer) send(q Request) (Response, error) {
	if c.id == "" {
		return Response{}, api.ErrSessionExpired
	}
	q.Session = c.id
	r, err := invoke(c.ctx, c.call, q)
	if r.Active != "" {
		c.active = r.Active
	}
	if q.Op == "semantics" || q.Op == "screenshot" || q.Op == "execute" && !q.NoScreenshot {
		c.targets, c.regions = r.Targets, r.Regions
	}
	return r, err
}
func (c *Computer) ExecuteAction(a api.Action) error {
	a.NoScreenshot = true
	_, e := c.Execute(a)
	return e
}
func (c *Computer) Execute(a api.Action) ([]byte, error) {
	c.last = Response{}
	if a.Type == "upload_file" {
		c.last.UploadPhase = fileupload.PhaseStaging
		if len(a.Files) != 1 {
			return nil, errors.New("remote upload requires one staged file")
		}
		if err := c.upload(a.Files[0]); err != nil {
			return nil, err
		}
	}
	a.Files = nil
	r, e := c.send(Request{Op: "execute", Action: &a, NoScreenshot: a.NoScreenshot, GuardCoordinates: a.GuardDangerousCoordinate, Workflow: a.WorkflowConstraints, Presentation: a.Presentation})
	if a.ClickResult != nil && r.Click != nil {
		*a.ClickResult = *r.Click
	}
	data := r.Data
	r.Data = nil
	c.last = r
	return data, e
}
func (c *Computer) LastUploadPhase() string                   { return c.last.UploadPhase }
func (c *Computer) LastScrollResult() *api.ScrollResult       { return c.last.Scroll }
func (c *Computer) LastSelectResult() *selectinput.Result     { return c.last.Select }
func (c *Computer) LastCheckedResult() *checkedinput.Result   { return c.last.Checked }
func (c *Computer) LastTemporalResult() *temporalinput.Result { return c.last.Temporal }
func (c *Computer) LastTextResult() *textinput.SetResult      { return c.last.Text }
func (c *Computer) LastSetOfMark() []api.SetOfMarkTarget      { return c.targets }
func (c *Computer) ScrollRegions() []api.ScrollRegion         { return c.regions }
func (c *Computer) RefreshSemantics() error                   { _, e := c.send(Request{Op: "semantics"}); return e }
func (c *Computer) Screenshot() ([]byte, error) {
	return c.ScreenshotWithOptions(api.ScreenshotOptions{Annotate: true})
}
func (c *Computer) ScreenshotWithOptions(o api.ScreenshotOptions) ([]byte, error) {
	r, e := c.send(Request{Op: "screenshot", Shot: o, Mask: c.mask})
	return r.Data, e
}
func (c *Computer) MaskForScreenshot(mask api.ScreenshotMask) (func(), error) {
	// Mask and capture are a single worker operation, even if the caller disconnects.
	c.mask = &mask
	return func() { c.mask = nil }, nil
}
func (c *Computer) CurrentURL() string  { r, _ := c.send(Request{Op: "url"}); return r.URL }
func (c *Computer) ActiveTabID() string { return c.active }
func (c *Computer) ListTabs() ([]api.TabInfo, error) {
	r, e := c.send(Request{Op: "tabs"})
	return r.Tabs, e
}
func (c *Computer) SwitchTab(id string) error {
	_, e := c.send(Request{Op: "switch", ID: id})
	return e
}
func (c *Computer) CloseTab(id string) error {
	_, e := c.send(Request{Op: "close_tab", ID: id})
	return e
}
func (c *Computer) ReadElement(s string, o api.ElementReadOptions) (api.ElementReadResult, error) {
	r, e := c.send(Request{Op: "read", Selector: s, Read: o})
	return r.Read, e
}
func (c *Computer) ExtractDOM(o api.ExtractOptions) (api.ExtractResult, error) {
	r, e := c.send(Request{Op: "extract", Extract: o})
	return r.Extract, e
}
func (c *Computer) EffectiveEnvironment() (api.EffectiveEnvironment, error) {
	r, e := c.send(Request{Op: "environment"})
	return r.Environment, e
}
func (c *Computer) EnablePageDiagnostics() { c.diagnostics = true }
func (c *Computer) PageDiagnostics(since uint64, clear bool) api.PageDiagnostics {
	r, _ := c.send(Request{Op: "diagnostics", Since: since, Clear: clear})
	return r.Diagnostics
}
func (c *Computer) WaitForStable(quiet, timeout int) (api.WaitResult, error) {
	r, e := c.send(Request{Op: "stable", Action: &api.Action{QuietMS: quiet, TimeoutMS: timeout}})
	return r.Wait, e
}
func (c *Computer) WaitForOutcome(conditions []api.WaitCondition, match string, quiet, timeout int) (api.WaitResult, error) {
	r, e := c.send(Request{Op: "wait", Action: &api.Action{Conditions: conditions, Match: match, QuietMS: quiet, TimeoutMS: timeout}})
	return r.Wait, e
}
func (c *Computer) ObserveMedia() (api.MediaObservation, error) {
	r, e := c.send(Request{Op: "media"})
	return r.Media, e
}
func (c *Computer) ReadVideoFrames(opts api.VideoFrameOptions) (api.VideoFrameResult, error) {
	if opts.MaxBytes <= 0 || opts.MaxBytes > 4<<20 {
		opts.MaxBytes = 4 << 20
	}
	r, e := c.send(Request{Op: "video", Video: opts})
	if e != nil {
		return r.Video, e
	}
	if len(r.Frames) != len(r.Video.Frames) {
		return api.VideoFrameResult{}, errors.New("remote video response incomplete")
	}
	for i := range r.Frames {
		r.Video.Frames[i].Data = r.Frames[i]
	}
	return r.Video, nil
}
func (c *Computer) DownloadEventCursor() uint64 {
	r, _ := c.send(Request{Op: "cursor"})
	return r.Cursor
}
func (c *Computer) DownloadsStartedSince(cursor uint64) []api.Download {
	r, _ := c.send(Request{Op: "events", Since: cursor})
	return r.Downloads
}
func (c *Computer) ListDownloads(ctx context.Context) ([]api.Download, error) {
	r, e := invoke(ctx, c.call, Request{Session: c.id, Op: "downloads"})
	return r.Downloads, e
}
func (c *Computer) WaitForDownload(ctx context.Context, id string) (api.Download, error) {
	r, e := invoke(ctx, c.call, Request{Session: c.id, Op: "wait_download", ID: id})
	return r.Download, e
}
func (c *Computer) OpenDownload(ctx context.Context, id string) (io.ReadCloser, api.Download, error) {
	q := Request{Session: c.id, Op: "download", ID: id}
	r, e := invoke(ctx, c.call, q)
	if e != nil {
		return nil, r.Download, e
	}
	return &downloadStream{ctx: ctx, call: c.call, q: q, chunk: r.Data, done: r.Done}, r.Download, nil
}

type downloadStream struct {
	ctx   context.Context
	call  Call
	q     Request
	chunk []byte
	done  bool
}

func (d *downloadStream) Close() error { d.chunk = nil; d.done = true; return nil }
func (d *downloadStream) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if len(d.chunk) == 0 {
		if d.done {
			return 0, io.EOF
		}
		r, err := invoke(d.ctx, d.call, d.q)
		if err != nil {
			return 0, err
		}
		d.chunk, d.done = r.Data, r.Done
		if len(d.chunk) == 0 {
			if d.done {
				return 0, io.EOF
			}
			return 0, io.ErrUnexpectedEOF
		}
	}
	n := copy(b, d.chunk)
	d.chunk = d.chunk[n:]
	d.q.Offset += int64(n)
	return n, nil
}
func (c *Computer) upload(path string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() || info.Size() > MaxUpload {
		return errors.New("remote upload exceeds 100 MiB or is not a regular file")
	}
	buf := make([]byte, ChunkSize)
	for off := int64(0); ; {
		n, err := io.ReadFull(f, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return err
		}
		_, e = c.send(Request{Op: "stage", Filename: filepath.Base(path), Offset: off, Data: buf[:n]})
		if e != nil {
			return e
		}
		off += int64(n)
		if off == info.Size() {
			return nil
		}
		if n == 0 || off > info.Size() {
			return errors.New("upload changed while staging")
		}
	}
}

// Handle is only for the parent installation's private restart checkpoint.
func (c *Computer) Handle() string { return c.id }

// Reconnect probes the original worker session. It never navigates, starts a
// new process or sends input if the previous generation has gone away.
func Reconnect(ctx context.Context, call Call, id string, display api.DisplaySize) (*Computer, error) {
	if id == "" {
		return nil, api.ErrSessionExpired
	}
	r, err := invoke(ctx, call, Request{Op: "tabs", Session: id})
	if err != nil {
		return nil, err
	}
	if r.Active == "" {
		return nil, errors.New("remote browser has no active tab")
	}
	c := New(call, display)
	c.id, c.active = id, r.Active
	return c, nil
}
