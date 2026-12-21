package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/remote"
)

func (s *session) execute(ctx context.Context, q remote.Request, r *remote.Response) (err error) {
	b := s.browser
	if (q.Op == "execute" || q.Op == "stable" || q.Op == "wait") && q.Action == nil {
		return errors.New("missing browser action")
	}
	switch q.Op {
	case "execute":
		a := *q.Action
		if len(a.Files) != 0 {
			return api.BeforeInput(errors.New("remote paths are forbidden"))
		}
		if a.Type == "upload_file" {
			if s.staged == "" || s.uploaded {
				return api.BeforeInput(errors.New("no worker upload staged"))
			}
			// The page can read its File asynchronously after the change event.
			// Consume the grant now, retain the file until the next upload or close.
			s.uploaded = true
			a.Files = []string{s.staged}
		}
		// These are private wire fields. Public JSON cannot disable click guards.
		a.EnforceConsequence = true
		a.GuardDangerousCoordinate = q.GuardCoordinates
		a.WorkflowConstraints = q.Workflow
		a.Presentation = q.Presentation
		a.ClickResult = &api.ClickResult{}
		if q.NoScreenshot {
			err = b.ExecuteAction(a)
		} else {
			r.Data, err = b.Execute(a)
		}
		switch a.Type {
		case "click", "double_click":
			r.Click = a.ClickResult
		case "scroll":
			r.Scroll = b.LastScrollResult()
		case "select_option":
			r.Select = b.LastSelectResult()
		case "set_checked":
			r.Checked = b.LastCheckedResult()
		case "set_temporal":
			r.Temporal = b.LastTemporalResult()
		case "set_text":
			r.Text = b.LastTextResult()
		case "upload_file":
			r.UploadPhase = b.LastUploadPhase()
		}
	case "screenshot":
		if q.Mask != nil {
			restore, e := b.MaskForScreenshot(*q.Mask)
			if e != nil {
				return e
			}
			defer restore()
		}
		r.Data, err = b.ScreenshotWithOptions(q.Shot)
	case "semantics":
		err = b.RefreshSemantics()
	case "read":
		r.Read, err = b.ReadElement(q.Selector, q.Read)
	case "extract":
		r.Extract, err = b.ExtractDOM(q.Extract)
	case "video":
		if q.Video.MaxBytes <= 0 || q.Video.MaxBytes > 4<<20 {
			return errors.New("video response too large")
		}
		r.Video, err = b.ReadVideoFrames(q.Video)
		for _, frame := range r.Video.Frames {
			r.Frames = append(r.Frames, frame.Data)
		}
	case "media":
		r.Media, err = b.ObserveMedia()
	case "diagnostics":
		r.Diagnostics = b.PageDiagnostics(q.Since, q.Clear)
	case "environment":
		r.Environment, err = b.EffectiveEnvironment()
	case "stable":
		r.Wait, err = b.WaitForStable(q.Action.QuietMS, q.Action.TimeoutMS)
	case "wait":
		r.Wait, err = b.WaitForOutcome(q.Action.Conditions, q.Action.Match, q.Action.QuietMS, q.Action.TimeoutMS)
	case "url":
		r.URL = b.CurrentURL()
	case "tabs":
		r.Tabs, err = b.ListTabs()
	case "switch":
		err = b.SwitchTab(q.ID)
	case "close_tab":
		err = b.CloseTab(q.ID)
	case "stage":
		return s.stage(q)
	case "cursor":
		r.Cursor = b.DownloadEventCursor()
	case "events":
		r.Downloads = b.DownloadsStartedSince(q.Since)
	case "downloads":
		r.Downloads, err = b.ListDownloads(ctx)
	case "wait_download":
		r.Download, err = b.WaitForDownload(ctx, q.ID)
	case "download":
		reader, meta, e := b.OpenDownload(ctx, q.ID)
		if e != nil {
			return e
		}
		defer reader.Close()
		f, ok := reader.(io.ReadSeeker)
		if !ok || q.Offset < 0 {
			return errors.New("invalid download offset")
		}
		if _, e = f.Seek(q.Offset, io.SeekStart); e != nil {
			return e
		}
		r.Download = meta
		r.Data, err = io.ReadAll(io.LimitReader(f, remote.ChunkSize))
		r.Done = len(r.Data) < remote.ChunkSize
	default:
		return errors.New("unsupported remote operation")
	}
	if q.Op == "semantics" || q.Op == "screenshot" || q.Op == "execute" && !q.NoScreenshot {
		r.Targets = b.LastSetOfMark()
		r.Regions = b.ScrollRegions()
	}
	return err
}
func (s *session) cleanup() {
	if s.staged != "" {
		os.RemoveAll(filepath.Dir(s.staged))
		s.staged = ""
		s.uploaded = false
	}
}
func (s *session) stage(q remote.Request) error {
	if !filepath.IsLocal(q.Filename) || filepath.Base(q.Filename) != q.Filename || q.Filename == "." || len(q.Data) > remote.ChunkSize || q.Offset < 0 || q.Offset > remote.MaxUpload-int64(len(q.Data)) {
		return errors.New("invalid upload chunk")
	}
	flags := os.O_WRONLY | os.O_APPEND
	if q.Offset == 0 {
		s.cleanup()
		dir, err := os.MkdirTemp("", "computer-worker-upload-")
		if err != nil {
			return err
		}
		s.staged = filepath.Join(dir, q.Filename)
		flags |= os.O_CREATE | os.O_EXCL
	} else if s.uploaded || s.staged == "" || filepath.Base(s.staged) != q.Filename {
		return errors.New("upload name changed")
	}
	f, err := os.OpenFile(s.staged, flags, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() != q.Offset {
		return errors.New("unexpected upload offset")
	}
	_, err = f.Write(q.Data)
	return err
}
