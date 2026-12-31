package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/digitorus/pdf"
)

// maxExtractPages bounds text extraction so a hostile or huge PDF
// cannot pin the sidecar.
const maxExtractPages = 300

// extractPDFText returns the plain text of every page in reading order
// (top to bottom, left to right).
//
// The PDF library parses the file and content streams; glyph decoding,
// widths and positioning are done here because the library's own
// Page.Content() ignores ToUnicode maps on Identity-H fonts (what
// Chromium and LibreOffice emit) and has no CID widths, so every glyph
// of such a PDF lands on one x position. Lines are rebuilt from
// baselines and a space is inserted where the gap between glyphs is
// wider than a fraction of the font size.
//
// Scanned PDFs (images only) return empty pages rather than an error.
func extractPDFText(body []byte) (pages []string, err error) {
	pages, _, err = readPDFText(body)
	return
}

func readPDFText(body []byte) ([]string, int, error) {
	pages, count, err := nativePDFText(body)
	if count > maxExtractPages || !bytes.HasPrefix(body, []byte("%PDF-")) || (err == nil && strings.TrimSpace(strings.Join(pages, "")) != "") {
		return pages, count, err
	}
	if backup, e := popplerText(body, count); e == nil && strings.TrimSpace(strings.Join(backup, "")) != "" {
		return backup, len(backup), nil
	}
	return pages, count, err
}

func nativePDFText(body []byte) (pages []string, count int, err error) {
	if len(body) < 5 || !bytes.HasPrefix(body, []byte("%PDF-")) {
		return nil, 0, errors.New("not a PDF")
	}
	defer func() {
		// The reader panics on some malformed streams instead of
		// returning errors.
		if r := recover(); r != nil {
			pages = nil
			err = fmt.Errorf("read PDF text: %v", r)
		}
	}()
	reader, err := pdf.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, 0, fmt.Errorf("open PDF: %w", err)
	}
	count = reader.NumPage()
	if count <= 0 {
		return nil, 0, errors.New("missing PDF page count")
	}
	if count > maxExtractPages {
		return nil, count, fmt.Errorf("PDF has %d pages; text extraction supports up to %d", count, maxExtractPages)
	}
	if prepared := prepareASCII85(body); prepared != nil {
		reader, err = pdf.NewReader(bytes.NewReader(prepared), int64(len(prepared)))
		if err != nil {
			return nil, count, err
		}
	}
	pages = make([]string, 0, count)
	for i := 1; i <= count; i++ {
		page := reader.Page(i)
		if page.V.IsNull() {
			pages = append(pages, "")
			continue
		}
		pages = append(pages, assembleGlyphs(pageGlyphs(page)))
	}
	return pages, count, nil
}

// ─── content stream interpretation ───────────────────────────────────

type glyph struct {
	x, y, w, size float64
	s             string
}

// mat is a PDF affine matrix [a b c d e f].
type mat [6]float64

var identity = mat{1, 0, 0, 1, 0, 0}

func (m mat) mul(n mat) mat {
	return mat{
		m[0]*n[0] + m[1]*n[2],
		m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2],
		m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4],
		m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

type textState struct {
	ctm, tm, tlm        mat
	tc, tw, th, tl, tfs float64
	trise               float64
	font                *fontInfo
}

func pageGlyphs(page pdf.Page) []glyph {
	fonts := map[string]*fontInfo{}
	fontFor := func(resources pdf.Value, name string) *fontInfo {
		key := name
		if f, ok := fonts[key]; ok {
			return f
		}
		f := loadFont(resources.Key("Font").Key(name))
		fonts[key] = f
		return f
	}
	var out []glyph
	st := textState{ctm: identity, tm: identity, tlm: identity, th: 1}
	var run func(stream pdf.Value, resources pdf.Value, depth int)
	run = func(stream pdf.Value, resources pdf.Value, depth int) {
		var stack []textState
		show := func(raw string) {
			f := st.font
			if f == nil {
				f = fallbackFont
			}
			for _, code := range f.split(raw) {
				w0 := f.width(code)
				trm := mat{st.tfs * st.th, 0, 0, st.tfs, 0, st.trise}.mul(st.tm).mul(st.ctm)
				size := math.Hypot(trm[2], trm[3])
				text := f.decode(code)
				if text != "" {
					out = append(out, glyph{x: trm[4], y: trm[5], w: w0 / 1000 * math.Hypot(trm[0], trm[1]), size: size, s: text})
				}
				tx := w0/1000*st.tfs + st.tc
				if len(code) == 1 && code[0] == ' ' {
					tx += st.tw
				}
				st.tm = mat{1, 0, 0, 1, tx * st.th, 0}.mul(st.tm)
			}
		}
		pdf.Interpret(stream, func(stk *pdf.Stack, op string) {
			n := stk.Len()
			args := make([]pdf.Value, n)
			for i := n - 1; i >= 0; i-- {
				args[i] = stk.Pop()
			}
			num := func(i int) float64 {
				if i < len(args) {
					return args[i].Float64()
				}
				return 0
			}
			switch op {
			case "q":
				stack = append(stack, st)
			case "Q":
				if len(stack) > 0 {
					st = stack[len(stack)-1]
					stack = stack[:len(stack)-1]
				}
			case "cm":
				if len(args) == 6 {
					st.ctm = mat{num(0), num(1), num(2), num(3), num(4), num(5)}.mul(st.ctm)
				}
			case "BT":
				st.tm, st.tlm = identity, identity
			case "Tc":
				st.tc = num(0)
			case "Tw":
				st.tw = num(0)
			case "Tz":
				st.th = num(0) / 100
			case "TL":
				st.tl = num(0)
			case "Ts":
				st.trise = num(0)
			case "Tf":
				if len(args) == 2 {
					st.font = fontFor(resources, args[0].Name())
					st.tfs = num(1)
				}
			case "Td", "TD":
				if len(args) == 2 {
					if op == "TD" {
						st.tl = -num(1)
					}
					st.tlm = mat{1, 0, 0, 1, num(0), num(1)}.mul(st.tlm)
					st.tm = st.tlm
				}
			case "Tm":
				if len(args) == 6 {
					st.tlm = mat{num(0), num(1), num(2), num(3), num(4), num(5)}
					st.tm = st.tlm
				}
			case "T*":
				st.tlm = mat{1, 0, 0, 1, 0, -st.tl}.mul(st.tlm)
				st.tm = st.tlm
			case "Tj":
				if len(args) == 1 {
					show(args[0].RawString())
				}
			case "'", "\"":
				if op == "\"" && len(args) == 3 {
					st.tw, st.tc = num(0), num(1)
					args = args[2:]
				}
				st.tlm = mat{1, 0, 0, 1, 0, -st.tl}.mul(st.tlm)
				st.tm = st.tlm
				if len(args) == 1 {
					show(args[0].RawString())
				}
			case "TJ":
				if len(args) != 1 {
					return
				}
				arr := args[0]
				for i := 0; i < arr.Len(); i++ {
					item := arr.Index(i)
					if item.Kind() == pdf.String {
						show(item.RawString())
						continue
					}
					tx := -item.Float64() / 1000 * st.tfs * st.th
					st.tm = mat{1, 0, 0, 1, tx, 0}.mul(st.tm)
				}
			case "Do":
				if len(args) != 1 || depth >= 4 {
					return
				}
				xobj := resources.Key("XObject").Key(args[0].Name())
				if xobj.Key("Subtype").Name() != "Form" {
					return
				}
				saved := st
				if m := xobj.Key("Matrix"); m.Kind() == pdf.Array && m.Len() == 6 {
					st.ctm = mat{m.Index(0).Float64(), m.Index(1).Float64(), m.Index(2).Float64(), m.Index(3).Float64(), m.Index(4).Float64(), m.Index(5).Float64()}.mul(st.ctm)
				}
				formResources := xobj.Key("Resources")
				if formResources.IsNull() {
					formResources = resources
				}
				run(xobj, formResources, depth+1)
				st = saved
			}
		})
	}
	resources := page.Resources()
	contents := page.V.Key("Contents")
	if contents.Kind() == pdf.Array {
		for i := 0; i < contents.Len(); i++ {
			run(contents.Index(i), resources, 0)
		}
	} else if !contents.IsNull() {
		run(contents, resources, 0)
	}
	return out
}

// ─── fonts ───────────────────────────────────────────────────────────

type fontInfo struct {
	twoByte   bool
	toUnicode map[string]string
	simple    pdf.TextEncoding
	widths    map[int]float64
	dw        float64
}

var fallbackFont = &fontInfo{dw: 500}

func loadFont(v pdf.Value) *fontInfo {
	f := &fontInfo{widths: map[int]float64{}, dw: 500}
	if v.IsNull() {
		return f
	}
	if tu := v.Key("ToUnicode"); !tu.IsNull() {
		f.toUnicode = parseToUnicode(tu)
	}
	if v.Key("Subtype").Name() == "Type0" {
		f.twoByte = true
		desc := v.Key("DescendantFonts").Index(0)
		f.dw = 1000
		if dw := desc.Key("DW"); !dw.IsNull() {
			f.dw = dw.Float64()
		}
		w := desc.Key("W")
		for i := 0; i < w.Len(); {
			first := int(w.Index(i).Int64())
			if i+1 >= w.Len() {
				break
			}
			next := w.Index(i + 1)
			if next.Kind() == pdf.Array {
				for j := 0; j < next.Len(); j++ {
					f.widths[first+j] = next.Index(j).Float64()
				}
				i += 2
				continue
			}
			if i+2 >= w.Len() {
				break
			}
			last := int(next.Int64())
			width := w.Index(i + 2).Float64()
			for c := first; c <= last && c-first < 65536; c++ {
				f.widths[c] = width
			}
			i += 3
		}
		return f
	}
	first := int(v.Key("FirstChar").Int64())
	widths := v.Key("Widths")
	for i := 0; i < widths.Len(); i++ {
		f.widths[first+i] = widths.Index(i).Float64()
	}
	if f.toUnicode == nil {
		f.simple = pdf.Font{V: v}.Encoder()
	}
	return f
}

func (f *fontInfo) split(raw string) []string {
	step := 1
	if f.twoByte {
		step = 2
	}
	codes := make([]string, 0, len(raw)/step+1)
	for i := 0; i < len(raw); i += step {
		end := i + step
		if end > len(raw) {
			end = len(raw)
		}
		codes = append(codes, raw[i:end])
	}
	return codes
}

func (f *fontInfo) code(c string) int {
	n := 0
	for i := 0; i < len(c); i++ {
		n = n<<8 | int(c[i])
	}
	return n
}

func (f *fontInfo) width(c string) float64 {
	if w, ok := f.widths[f.code(c)]; ok && w > 0 {
		return w
	}
	if !f.twoByte && c == " " {
		return 250
	}
	return f.dw
}

func (f *fontInfo) decode(c string) string {
	if f.toUnicode != nil {
		if s, ok := f.toUnicode[c]; ok {
			return s
		}
		if f.twoByte {
			return ""
		}
	}
	if f.twoByte {
		return ""
	}
	if f.simple != nil {
		return f.simple.Decode(c)
	}
	return c
}

// parseToUnicode reads the bfchar and bfrange sections of a ToUnicode
// CMap into a map from raw code bytes to UTF-8 text.
func parseToUnicode(v pdf.Value) map[string]string {
	rd := v.Reader()
	if rd == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(rd, 4<<20))
	rd.Close()
	if err != nil {
		return nil
	}
	tokens := cmapTokens(string(data))
	out := map[string]string{}
	for i := 0; i < len(tokens); i++ {
		switch tokens[i] {
		case "beginbfchar":
			for i++; i+1 < len(tokens) && tokens[i] != "endbfchar"; i += 2 {
				src, ok := hexToken(tokens[i])
				if !ok {
					continue
				}
				if dst, ok := hexToken(tokens[i+1]); ok {
					out[src] = utf16BE(dst)
				}
			}
		case "beginbfrange":
			for i++; i < len(tokens) && tokens[i] != "endbfrange"; {
				if i+2 >= len(tokens) {
					break
				}
				lo, ok1 := hexToken(tokens[i])
				hi, ok2 := hexToken(tokens[i+1])
				if tokens[i+2] == "[" {
					j := i + 3
					k := 0
					for ; j < len(tokens) && tokens[j] != "]"; j++ {
						if dst, ok := hexToken(tokens[j]); ok && ok1 {
							out[addToCode(lo, k)] = utf16BE(dst)
						}
						k++
					}
					i = j + 1
					continue
				}
				dst, ok3 := hexToken(tokens[i+2])
				i += 3
				if !ok1 || !ok2 || !ok3 || len(lo) != len(hi) {
					continue
				}
				start, end := codeInt(lo), codeInt(hi)
				if end < start || end-start > 65535 {
					continue
				}
				base := []rune(utf16BE(dst))
				for c := start; c <= end; c++ {
					text := base
					if len(base) > 0 {
						text = append(append([]rune{}, base[:len(base)-1]...), base[len(base)-1]+rune(c-start))
					}
					out[intToCode(c, len(lo))] = string(text)
				}
			}
		}
	}
	return out
}

func cmapTokens(s string) []string {
	var tokens []string
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '%':
			for i < len(s) && s[i] != '\n' && s[i] != '\r' {
				i++
			}
		case c == '<' && i+1 < len(s) && s[i+1] != '<':
			j := strings.IndexByte(s[i:], '>')
			if j < 0 {
				return tokens
			}
			tokens = append(tokens, s[i:i+j+1])
			i += j + 1
		case c == '[' || c == ']':
			tokens = append(tokens, string(c))
			i++
		case c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f':
			i++
		default:
			j := i
			for j < len(s) && !strings.ContainsRune(" \n\r\t\f[]<>%", rune(s[j])) {
				j++
			}
			if j == i {
				j++
			}
			tokens = append(tokens, s[i:j])
			i = j
		}
	}
	return tokens
}

func hexToken(tok string) (string, bool) {
	if len(tok) < 2 || tok[0] != '<' || tok[len(tok)-1] != '>' {
		return "", false
	}
	hex := strings.Map(func(r rune) rune {
		if strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return r
		}
		return -1
	}, tok[1:len(tok)-1])
	if len(hex)%2 == 1 {
		hex += "0"
	}
	out := make([]byte, len(hex)/2)
	for i := range out {
		v, err := strconv.ParseUint(hex[2*i:2*i+2], 16, 8)
		if err != nil {
			return "", false
		}
		out[i] = byte(v)
	}
	return string(out), true
}

func utf16BE(b string) string {
	if len(b)%2 == 1 {
		return string([]rune(b))
	}
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	return string(utf16.Decode(units))
}

func codeInt(b string) int {
	n := 0
	for i := 0; i < len(b); i++ {
		n = n<<8 | int(b[i])
	}
	return n
}

func intToCode(n, width int) string {
	out := make([]byte, width)
	for i := width - 1; i >= 0; i-- {
		out[i] = byte(n)
		n >>= 8
	}
	return string(out)
}

func addToCode(b string, k int) string {
	return intToCode(codeInt(b)+k, len(b))
}

// ─── layout ──────────────────────────────────────────────────────────

func assembleGlyphs(items []glyph) string {
	if len(items) == 0 {
		return ""
	}
	type line struct {
		y, size float64
		items   []glyph
	}
	sorted := make([]glyph, 0, len(items))
	for _, item := range items {
		if item.s == "" || item.size <= 0 {
			continue
		}
		sorted = append(sorted, item)
	}
	sort.SliceStable(sorted, func(a, b int) bool {
		if math.Abs(sorted[a].y-sorted[b].y) > 0.01 {
			return sorted[a].y > sorted[b].y
		}
		return sorted[a].x < sorted[b].x
	})
	lines := []*line{}
	for _, item := range sorted {
		var current *line
		if n := len(lines); n > 0 {
			last := lines[n-1]
			if math.Abs(last.y-item.y) <= math.Max(1.5, 0.4*math.Max(item.size, last.size)) {
				current = last
			}
		}
		if current == nil {
			current = &line{y: item.y, size: item.size}
			lines = append(lines, current)
		}
		current.items = append(current.items, item)
	}
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		sort.SliceStable(ln.items, func(a, b int) bool { return ln.items[a].x < ln.items[b].x })
		var b strings.Builder
		end := math.Inf(-1)
		for _, item := range ln.items {
			if b.Len() > 0 && item.x-end > 0.2*item.size {
				text := b.String()
				if !strings.HasSuffix(text, " ") && !strings.HasPrefix(item.s, " ") {
					b.WriteByte(' ')
				}
			}
			b.WriteString(item.s)
			end = math.Max(end, item.x+item.w)
		}
		out = append(out, strings.TrimSpace(collapseSpaces(b.String())))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func collapseSpaces(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if r == ' ' || r == ' ' || r == '\t' {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}
