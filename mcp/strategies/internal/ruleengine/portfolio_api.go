package ruleengine

import (
	"bytes"
	stdctx "context"
	"encoding/json"
	"errors"
	"time"
)

//go:generate sh ../../../trading/sync-paper.sh

// The execution adapter is a forecast only. Trading replays targets from
// its own observations and independently verifies both hashes before commit.
type PaperBook = hedgeBook
type PaperFrame = hedgeFrame

func CompilePortfolio(raw any) (map[string]any, int, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, 0, err
	}
	var spec hedgeSpec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&spec); err != nil {
		return nil, 0, err
	}
	if err = spec.validate(); err != nil {
		return nil, 0, err
	}
	data, err = json.Marshal(spec)
	if err != nil {
		return nil, 0, err
	}
	var specMap map[string]any
	err = json.Unmarshal(data, &specMap)
	return specMap, spec.window(), err
}
func (b *hedgeBook) PaperWindow() (int, error) {
	if b.Model != hedgeModel || b.Mode != "history" && b.Mode != "forward" || b.Status != "queued" && b.Status != "active" && b.Status != "closing" {
		return 0, errors.New("invalid paper checkpoint")
	}
	if err := b.Spec.validate(); err != nil {
		return 0, err
	}
	return b.Spec.window(), nil
}
func DecodePaperFrames(data []byte) ([]PaperFrame, error) {
	var frames []hedgeFrame
	err := openPaper(data, &frames, 16<<20)
	return frames, err
}
func (b *hedgeBook) PaperTargets(frames []PaperFrame) ([]byte, error) {
	return b.PaperTargetsContext(stdctx.Background(), frames, "")
}
func (b *hedgeBook) PaperTargetsContext(ctx stdctx.Context, frames []PaperFrame, source string) ([]byte, error) {
	if _, err := b.PaperWindow(); err != nil {
		return nil, err
	}
	if b.Status == "queued" {
		b.Status = "active"
	}
	b.Error = ""
	b.Retry = time.Time{}
	first := b.Start
	if !b.Last.IsZero() {
		first = b.Last.Add(hedgeInterval)
	}
	var plan paperPlan
	var py *pythonProcess
	if b.Spec.Python != nil {
		var err error
		py, err = b.pythonProcess(ctx, source)
		if err != nil {
			return nil, err
		}
		defer py.close()
	}
	if _, err := b.evaluateWith(frames, first, &plan, py); err != nil {
		return nil, err
	}
	plan.Memory = b.Memory
	plan.Tracks = b.Tracks
	plan.Hash = b.Hash
	plan.Checkpoint = hedgeDigest(b)
	return sealPaper(plan)
}

// SealPacket and OpenPacket expose Trading's compressed exchange format to the
// other paper engines in this app.
func SealPacket(v any) ([]byte, error) { return sealPaper(v) }
func OpenPacket(blob []byte, out any, maxBytes int64) error {
	return openPaper(blob, out, maxBytes)
}
