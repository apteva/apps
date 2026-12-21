package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	sdk "github.com/apteva/app-sdk"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
)

var portfolioSlot = make(chan struct{}, 1)

type paperRPC func(map[string]any, any) error

func portfolioTick(ctx context.Context, app *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	pid, err := resolveProjectFromArgs(nil)
	if err != nil {
		return nil
	}
	select {
	case portfolioSlot <- struct{}{}:
		defer func() { <-portfolioSlot }()
	default:
		return nil
	}
	return processPortfolio(ctx, func(v string) (string, error) { return pythonSource(app.AppDB(), pid, v) }, func(args map[string]any, out any) error {
		args["_project_id"] = pid
		return callTrading(app, "hedge_sync", args, out)
	})
}

func processPortfolio(ctx context.Context, load func(string) (string, error), rpc paperRPC) error {
	var next struct {
		State *rules.PaperBook `json:"state"`
	}
	if err := rpc(map[string]any{"action": "paper_next"}, &next); err != nil {
		return err
	}
	b := next.State
	if b == nil {
		return nil
	}
	window, err := b.PaperWindow()
	call := func(action string, params map[string]any, out any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		params["action"] = action
		params["book"] = b.Book
		params["revision"] = b.Revision
		params["window"] = window
		return rpc(params, out)
	}
	fail := func(err error) error {
		var ack map[string]any
		if e := call("paper_error", map[string]any{"message": err.Error()}, &ack); e != nil {
			return errors.Join(err, e)
		}
		return err
	}
	if err != nil {
		return fail(err)
	}
	var source string
	if b.Spec.Python != nil {
		source, err = load(b.Spec.Python.Version)
		if err != nil {
			return fail(err)
		}
	}
	var frames []rules.PaperFrame
	total := 0
	for {
		var page struct {
			Waiting      bool
			Data         []byte
			After, Total int
		}
		params := map[string]any{"after": len(frames)}
		if len(frames) == 0 {
			params["spec"] = b.Spec
		}
		if err := call("paper_read", params, &page); err != nil {
			return fail(err)
		}
		if page.Waiting {
			return nil
		}
		if page.Total > 14401 || page.After > page.Total || page.After <= len(frames) || total > 0 && total != page.Total {
			return fail(errors.New("invalid market snapshot cursor"))
		}
		total = page.Total
		chunk, err := rules.DecodePaperFrames(page.Data)
		if err != nil {
			return fail(err)
		}
		frames = append(frames, chunk...)
		if len(frames) != page.After {
			return fail(errors.New("incomplete paper market page"))
		}
		if page.After == total {
			break
		}
	}
	data, err := b.PaperTargetsContext(ctx, frames, source)
	if err != nil {
		return fail(err)
	}
	for i := 0; i < len(data); {
		end := min(len(data), i+(128<<10))
		var ack struct {
			After     int
			Committed bool
			Hash      string `json:"sha256"`
		}
		if err := call("paper_targets", map[string]any{"after": i, "data": base64.StdEncoding.EncodeToString(data[i:end]), "final": end == len(data)}, &ack); err != nil {
			return fail(err)
		}
		if ack.After != end || ack.Committed != (end == len(data)) || ack.Committed && ack.Hash != b.Hash {
			return fail(fmt.Errorf("unconfirmed paper target page %d", i))
		}
		i = end
	}
	return nil
}
