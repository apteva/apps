package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"image/png"
	"math"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
	"github.com/phpdave11/gofpdf"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/unicode/norm"
)

//go:embed fonts/MarckScript-Regular.ttf
var handwriting []byte

func parseFont(data []byte) *sfnt.Font {
	f, err := sfnt.Parse(data)
	if err != nil {
		panic(err)
	}
	return f
}

var scriptFace = parseFont(handwriting)
var textFace = parseFont(goregular.TTF)

func textFonts(p *gofpdf.Fpdf) {
	p.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	p.AddUTF8FontFromBytes("Go", "B", gobold.TTF)
}

// Use the PDF's actual advance widths and each glyph's ink bounds, including
// overhangs and descenders. Work at 100pt, then uniformly scale into the box.
func fittedText(p *gofpdf.Fpdf, text string, signature bool, x, y, w, h float64) error {
	text = norm.NFC.String(strings.Join(strings.Fields(text), " "))
	if text == "" {
		return nil
	}
	face, name, limit := textFace, "Go", 14.
	var buf sfnt.Buffer
	if signature {
		limit = 26
		face, name = scriptFace, "Script"
		for _, r := range text {
			if idx, _ := face.GlyphIndex(&buf, r); idx == 0 {
				face, name = textFace, "Go"
				break
			}
		}
	}
	p.SetFont(name, "", 100)
	left, right, top, bottom, advance := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1), 0.
	for _, r := range text {
		idx, err := face.GlyphIndex(&buf, r)
		if err != nil || idx == 0 {
			return fmt.Errorf("unsupported character %U", r)
		}
		b, _, err := face.GlyphBounds(&buf, idx, fixed.I(100), font.HintingNone)
		if err != nil {
			return err
		}
		if !b.Empty() {
			left = math.Min(left, advance+float64(b.Min.X)/64)
			right = math.Max(right, advance+float64(b.Max.X)/64)
			top = math.Min(top, float64(b.Min.Y)/64)
			bottom = math.Max(bottom, float64(b.Max.Y)/64)
		}
		advance += p.GetStringWidth(string(r))
	}
	if right <= left || bottom <= top {
		return fmt.Errorf("empty field")
	}
	scale := math.Min(limit/100, .94*math.Min(w/(right-left), h/(bottom-top)))
	// gofpdf emits font sizes to two decimal places. Round down so a
	// very long name in a narrow field cannot overshoot the bound.
	scale = math.Floor(scale*10000) / 10000
	if scale <= 0 {
		return fmt.Errorf("field too small for text")
	}
	p.SetFontSize(100 * scale)
	p.Text(x+(w-(right+left)*scale)/2, y+(h-(bottom+top)*scale)/2, text)
	return p.Error()
}

// One transparent vector layer per populated page keeps the source intact.
// Both the review and the final seal use this exact layout.
func fieldLayer(dim types.Dim, values []completionValue) (*model.Watermark, error) {
	p := gofpdf.NewCustom(&gofpdf.InitType{UnitStr: "pt", Size: gofpdf.SizeType{Wd: dim.Width, Ht: dim.Height}})
	p.SetAutoPageBreak(false, 0)
	p.AddPage()
	p.SetTextColor(23, 32, 51)
	p.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	p.AddUTF8FontFromBytes("Script", "", handwriting)
	for _, v := range values {
		x, y, w, h := v.X*dim.Width, v.Y*dim.Height, v.Width*dim.Width, v.Height*dim.Height
		if w <= 0 || h <= 0 {
			return nil, fmt.Errorf("invalid field size")
		}
		if img, ok := drawnSignatureImage(v.ValueText); ok && v.FieldType == "signature" {
			cfg, err := png.DecodeConfig(bytes.NewReader(img))
			if err != nil {
				return nil, err
			}
			scale := math.Min(w/float64(cfg.Width), h/float64(cfg.Height))
			iw, ih := scale*float64(cfg.Width), scale*float64(cfg.Height)
			opts := gofpdf.ImageOptions{ImageType: "PNG"}
			key := bytesHash(img)
			p.RegisterImageOptionsReader(key, opts, bytes.NewReader(img))
			p.ImageOptions(key, x+(w-iw)/2, y+(h-ih)/2, iw, ih, false, opts, 0, "")
		} else {
			value := v.ValueText
			if v.FieldType == "checkbox" {
				if value != "true" {
					continue
				}
				value = "X"
			}
			if err := fittedText(p, value, v.FieldType == "signature", x, y, w, h); err != nil {
				return nil, fmt.Errorf("field %d: %w", v.ID, err)
			}
		}
	}
	var layer bytes.Buffer
	if err := p.Output(&layer); err != nil {
		return nil, err
	}
	return api.PDFWatermarkForReadSeeker(bytes.NewReader(layer.Bytes()), 1, "pos:bl,scale:1 abs,rot:0", true, false, types.POINTS)
}
