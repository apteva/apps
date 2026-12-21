// Package remote carries typed Computer operations across the private component
// boundary. The worker owns Chrome, CDP and filesystem paths. The parent owns
// authorization, browser_session IDs, input recovery and the context catalog.
package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/checkedinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/clickguard"
	"github.com/apteva/apps/mcp/computer/internal/browser/navigation"
	"github.com/apteva/apps/mcp/computer/internal/browser/selectinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/temporalinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/textinput"
)

const Protocol = "apteva.computer-browser/v1"
const Component = "browser"
const ChunkSize = 512 << 10
const MaxUpload = 100 << 20

type Call func(context.Context, string, string, map[string]any, any) error

type Request struct {
	Op          string           `json:",omitzero"`
	Session     string           `json:",omitzero"`
	Display     api.DisplaySize  `json:",omitzero"`
	Options     *api.OpenOptions `json:",omitzero"`
	Diagnostics bool             `json:",omitzero"`
	Action      *api.Action      `json:",omitzero"`
	// These internal fields intentionally have json:"-" on public Action.
	GuardCoordinates bool                     `json:",omitzero"`
	Workflow         []api.WorkflowConstraint `json:",omitzero"`
	Presentation     api.PresentationOptions  `json:",omitzero"`
	NoScreenshot     bool                     `json:",omitzero"`
	Shot             api.ScreenshotOptions    `json:",omitzero"`
	Mask             *api.ScreenshotMask      `json:",omitzero"`
	Selector         string                   `json:",omitzero"`
	Read             api.ElementReadOptions   `json:",omitzero"`
	Extract          api.ExtractOptions       `json:",omitzero"`
	Video            api.VideoFrameOptions    `json:",omitzero"`
	ID               string                   `json:",omitzero"`
	Since            uint64                   `json:",omitzero"`
	Clear            bool                     `json:",omitzero"`
	Offset           int64                    `json:",omitzero"`
	Data             []byte                   `json:",omitzero"`
	Filename         string                   `json:",omitzero"`
}
type Response struct {
	Protocol    string                       `json:",omitzero"`
	Session     string                       `json:",omitzero"`
	Error       string                       `json:",omitzero"`
	BeforeInput bool                         `json:",omitzero"`
	Expired     bool                         `json:",omitzero"`
	Consequence *clickguard.ConsequenceError `json:",omitzero"`
	Navigation  *api.NavigationDiagnostics   `json:",omitzero"`
	Click       *api.ClickResult             `json:",omitzero"`
	URL         string                       `json:",omitzero"`
	Active      string                       `json:",omitzero"`
	Tabs        []api.TabInfo                `json:",omitzero"`
	Data        []byte                       `json:",omitzero"`
	Wait        api.WaitResult               `json:",omitzero"`
	Media       api.MediaObservation         `json:",omitzero"`
	Read        api.ElementReadResult        `json:",omitzero"`
	Extract     api.ExtractResult            `json:",omitzero"`
	Environment api.EffectiveEnvironment     `json:",omitzero"`
	Diagnostics api.PageDiagnostics          `json:",omitzero"`
	Video       api.VideoFrameResult         `json:",omitzero"`
	Frames      [][]byte                     `json:",omitzero"`
	Targets     []api.SetOfMarkTarget        `json:",omitzero"`
	Regions     []api.ScrollRegion           `json:",omitzero"`
	Scroll      *api.ScrollResult            `json:",omitzero"`
	Select      *selectinput.Result          `json:",omitzero"`
	Checked     *checkedinput.Result         `json:",omitzero"`
	Temporal    *temporalinput.Result        `json:",omitzero"`
	Text        *textinput.SetResult         `json:",omitzero"`
	UploadPhase string                       `json:",omitzero"`
	Downloads   []api.Download               `json:",omitzero"`
	Download    api.Download                 `json:",omitzero"`
	Cursor      uint64                       `json:",omitzero"`
	Done        bool                         `json:",omitzero"`
}

func (r *Response) Failure(err error) {
	if err == nil {
		return
	}
	r.Error = err.Error()
	r.BeforeInput = api.InputNotDispatched(err)
	r.Expired = errors.Is(err, api.ErrSessionExpired)
	errors.As(err, &r.Consequence)
	var nav *navigation.Failure
	if errors.As(err, &nav) {
		r.Navigation = nav.Diagnostics
		r.Error = nav.Cause.Error()
	}
}
func invoke(ctx context.Context, call Call, q Request) (Response, error) {
	var r Response
	if call == nil {
		return r, errors.New("remote browser component unavailable")
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return r, err
	}
	if err = call(ctx, Component, "browser_rpc", map[string]any{"request": string(raw)}, &r); err != nil {
		// No fallback or automatic retry. A lost response can mean a committed input.
		return Response{}, fmt.Errorf("remote browser component call failed (check deployment and availability): %w", err)
	}
	if r.Protocol != Protocol {
		return Response{}, errors.New("invalid remote browser response or protocol mismatch")
	}
	switch {
	case r.Expired:
		return r, api.ErrSessionExpired
	case r.Consequence != nil:
		err = r.Consequence
	case r.Navigation != nil:
		err = &navigation.Failure{Diagnostics: r.Navigation, Cause: errors.New(r.Error)}
	case r.Error != "":
		err = errors.New(r.Error)
	}
	if r.BeforeInput {
		err = api.BeforeInput(err)
	}
	return r, err
}
func Purge(ctx context.Context, call Call, id string) (bool, error) {
	r, err := invoke(ctx, call, Request{Op: "purge", ID: id})
	return r.Done, err
}
