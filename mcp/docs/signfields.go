package main

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/chromedp/cdproto/emulation"
)

// SignField is a signature marker found in an HTML template, placed on
// the printed PDF. Coordinates are fractions of the page with a
// top-left origin, the convention the Signatures app uses for fields.
//
// Template authors mark a spot with an element such as
//
//	<span data-sign-field="signature" data-sign-role="2" data-sign-label="Creator signature"></span>
//
// data-sign-field: signature | initials | date_signed | text | checkbox
// data-sign-role:  1-based signer number (default 1)
// data-sign-label: optional label shown to the signer
// data-sign-required="false" makes the field optional.
//
// The element's own box is the field. An empty inline element gets a
// default size for its type, anchored at its position.
type SignField struct {
	Role      int     `json:"role"`
	FieldType string  `json:"field_type"`
	Label     string  `json:"label,omitempty"`
	Required  bool    `json:"required"`
	Page      int     `json:"page"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Width     float64 `json:"width"`
	Height    float64 `json:"height"`
}

type markerGeometry struct {
	PaperWidth, PaperHeight     float64
	ContentWidth, ContentHeight float64
	MarginTop, MarginLeft       float64
}

var signFieldTypes = map[string][2]float64{
	// default width, height as a fraction of the page
	"signature":   {0.28, 0.045},
	"initials":    {0.10, 0.040},
	"date_signed": {0.18, 0.030},
	"text":        {0.30, 0.030},
	"checkbox":    {0.025, 0.020},
}

const signFieldScript = `(() => {
  const out = [];
  document.querySelectorAll('[data-sign-field]').forEach((el) => {
    const r = el.getBoundingClientRect();
    const page = el.closest('[data-page-index]');
    const item = {
      type: (el.getAttribute('data-sign-field') || '').trim().toLowerCase(),
      role: (el.getAttribute('data-sign-role') || '1').trim(),
      label: (el.getAttribute('data-sign-label') || '').trim(),
      required: (el.getAttribute('data-sign-required') || '').trim().toLowerCase() !== 'false',
      left: r.left + window.scrollX, top: r.top + window.scrollY, width: r.width, height: r.height,
      page: 0,
    };
    if (page) {
      const pr = page.getBoundingClientRect();
      item.page = parseInt(page.getAttribute('data-page-index'), 10) || 0;
      item.left = r.left - pr.left; item.top = r.top - pr.top;
      item.pageWidth = pr.width; item.pageHeight = pr.height;
    }
    out.push(item);
  });
  return out;
})()`

func collectSignFields(ctx context.Context, flow bool, g markerGeometry) ([]SignField, error) {
	if flow {
		// Measure with the print layout's width and media so positions
		// match what printToPDF paginates.
		if err := emulation.SetEmulatedMedia().WithMedia("print").Do(ctx); err != nil {
			return nil, fmt.Errorf("emulate print media: %w", err)
		}
		if err := emulation.SetDeviceMetricsOverride(int64(math.Round(g.ContentWidth)), int64(math.Round(g.ContentHeight)), 1, false).Do(ctx); err != nil {
			return nil, fmt.Errorf("set print viewport: %w", err)
		}
		defer emulation.ClearDeviceMetricsOverride().Do(ctx)
	}
	var raw []struct {
		Type       string  `json:"type"`
		Role       string  `json:"role"`
		Label      string  `json:"label"`
		Required   bool    `json:"required"`
		Left       float64 `json:"left"`
		Top        float64 `json:"top"`
		Width      float64 `json:"width"`
		Height     float64 `json:"height"`
		Page       int     `json:"page"`
		PageWidth  float64 `json:"pageWidth"`
		PageHeight float64 `json:"pageHeight"`
	}
	if err := evaluateBrowserValue(ctx, signFieldScript, false, &raw); err != nil {
		return nil, fmt.Errorf("locate signature markers: %w", err)
	}
	fields := make([]SignField, 0, len(raw))
	for i, m := range raw {
		defaults, ok := signFieldTypes[m.Type]
		if !ok {
			return nil, fmt.Errorf("signature marker %d has unknown data-sign-field %q (use signature, initials, date_signed, text or checkbox)", i+1, m.Type)
		}
		role := 0
		if _, err := fmt.Sscanf(m.Role, "%d", &role); err != nil || role < 1 || role > 50 {
			return nil, fmt.Errorf("signature marker %d has data-sign-role %q; use a signer number from 1", i+1, m.Role)
		}
		f := SignField{Role: role, FieldType: m.Type, Label: strings.TrimSpace(m.Label), Required: m.Required}
		if m.Page > 0 && m.PageWidth > 0 && m.PageHeight > 0 {
			f.Page = m.Page
			f.X, f.Y = m.Left/m.PageWidth, m.Top/m.PageHeight
			f.Width, f.Height = m.Width/m.PageWidth, m.Height/m.PageHeight
		} else {
			if g.ContentHeight <= 0 || g.PaperWidth <= 0 || g.PaperHeight <= 0 {
				return nil, fmt.Errorf("signature marker %d: page geometry unknown", i+1)
			}
			f.Page = int(math.Floor(m.Top/g.ContentHeight)) + 1
			f.X = (m.Left + g.MarginLeft) / g.PaperWidth
			f.Y = (m.Top - float64(f.Page-1)*g.ContentHeight + g.MarginTop) / g.PaperHeight
			f.Width, f.Height = m.Width/g.PaperWidth, m.Height/g.PaperHeight
		}
		if f.Width < 0.01 {
			f.Width = defaults[0]
		}
		if f.Height < 0.008 {
			f.Height = defaults[1]
		}
		f.X = clamp01(f.X)
		f.Y = clamp01(f.Y)
		f.Width = math.Min(f.Width, 1-f.X)
		f.Height = math.Min(f.Height, 1-f.Y)
		f.X, f.Y, f.Width, f.Height = round4(f.X), round4(f.Y), round4(f.Width), round4(f.Height)
		fields = append(fields, f)
	}
	return fields, nil
}

func clamp01(v float64) float64 {
	return math.Max(0, math.Min(1, v))
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
