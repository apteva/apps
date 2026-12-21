// Code generated from Trading by sync-paper.sh. DO NOT EDIT.
package ruleengine

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// A decision describes the orders to carry into the NEXT observation. There
// are deliberately no caller-supplied prices, balances, fills or timestamps.
type paperTarget struct {
	Weights  map[string]float64  `json:"w"`
	Pending  map[string]float64  `json:"q"`
	Due      time.Time           `json:"due"`
	Guards   map[string]bool     `json:"blocks,omitempty"`
	Rotation *rotationDecision   `json:"rotation,omitempty"`
	Decision *allocationDecision `json:"allocation,omitempty"`
	Regime   *regimeState        `json:"regime,omitempty"`
	Ranks    map[string]float64  `json:"ranks"`
	Scores   map[string]float64  `json:"scores,omitempty"`
}
type paperPlan struct {
	Memory     string        `json:"python_state,omitempty"`
	Targets    []paperTarget `json:"targets"`
	Tracks     []sleeveTrack `json:"tracks,omitempty"`
	Hash       string        `json:"event_hash"`
	Checkpoint string        `json:"checkpoint_hash"`
}

func hedgeDigest(v any) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
func sealPaper(v any) ([]byte, error) {
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
func openPaper(blob []byte, out any, maxBytes int64) error {
	z, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		return err
	}
	defer z.Close()
	d := json.NewDecoder(io.LimitReader(z, maxBytes+1))
	d.DisallowUnknownFields()
	if err = d.Decode(out); err != nil {
		return err
	}
	if d.InputOffset() > maxBytes || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid or oversized paper packet")
	}
	return nil
}
