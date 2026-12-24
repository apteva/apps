package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type KiCadVerification struct {
	Schema string         `json:"schema"`
	Engine string         `json:"engine"`
	Status string         `json:"status"`
	Errors int            `json:"errors"`
	Checks []Check        `json:"checks"`
	Counts map[string]int `json:"counts"`
	SHA256 string         `json:"sha256"`
}

func renderKiCadPCB(def *Definition) []byte {
	var out bytes.Buffer
	f := func(format string, args ...any) { fmt.Fprintf(&out, format, args...) }
	// KiCad's board frame is +Y down; ours is +Y up (Gerber). Flip about the
	// board's top edge so coordinates stay positive. Footprint-local pad Y is
	// negated. Rotation keeps its sign: KiCad angles are counter-clockwise as
	// seen on screen, which after the flip is counter-clockwise in our frame.
	flipH := boardTopNM(def)
	ky := func(y int64) float64 { return nmMM(flipH - y) }
	f("(kicad_pcb (version 20240108) (generator pcb-studio-0.9)\n")
	f("  (general (thickness %.6f))\n", float64(def.Board.ThicknessNM)/1e6)
	f("  (paper \"A4\")\n  (layers\n")
	for _, layer := range kicadLayers(def) {
		f("    (%d \"%s\" %s)\n", layer.Number, layer.ID, layer.Kind)
	}
	f("  )\n  (setup (pad_to_mask_clearance 0))\n")
	netNumber := map[string]int{}
	for index, net := range def.Nets {
		netNumber[net.ID] = index + 1
		f("  (net %d \"%s\")\n", index+1, kicadEscape(net.Name))
	}
	netByNode := map[string]Net{}
	for _, net := range def.Nets {
		for _, node := range net.Nodes {
			netByNode[node.ComponentID+":"+node.PinID] = net
		}
	}
	for _, component := range def.Components {
		layer := "F.Cu"
		if component.Position.Side == "back" {
			layer = "B.Cu"
		}
		footprint := component.Footprint
		if footprint == "" {
			footprint = "Apteva_Unmapped"
		}
		f("  (footprint \"Apteva:%s\" (layer \"%s\") (at %.6f %.6f %.6f)\n", kicadEscape(footprint), layer, nmMM(component.Position.XNM), ky(component.Position.YNM), float64(component.Position.RotationUdeg)/1e6)
		// Drawings of a part on the back belong to the back layers, and its
		// texts are mirrored so they read from that side.
		prefix, effects := "F.", ""
		if layer == "B.Cu" {
			prefix, effects = "B.", " (effects (font (size 1 1) (thickness 0.15)) (justify mirror))"
		}
		f("    (property \"Reference\" \"%s\" (at 0 -2 0) (layer \"%sSilkS\")%s)\n", kicadEscape(component.Designator), prefix, effects)
		f("    (property \"Value\" \"%s\" (at 0 2 0) (layer \"%sFab\")%s)\n", kicadEscape(firstNonEmpty(component.Value, component.Name)), prefix, effects)
		body := componentBody(component)
		f("    (fp_rect (start %.6f %.6f) (end %.6f %.6f) (stroke (width 0.1) (type default)) (fill none) (layer \"%sFab\"))\n", nmMM(body.OffsetXNM-body.WidthNM/2), nmMM(-body.OffsetYNM-body.HeightNM/2), nmMM(body.OffsetXNM+body.WidthNM/2), nmMM(-body.OffsetYNM+body.HeightNM/2), prefix)
		// KiCad stores the pad position relative to the footprint, but the
		// pad angle relative to the board.
		angle := ""
		if degrees := float64(normalizeRotation(component.Position.RotationUdeg)) / 1e6; degrees != 0 {
			angle = fmt.Sprintf(" %.6f", degrees)
		}
		for _, pad := range component.Pads {
			typeName := "smd"
			layers := "\"F.Cu\" \"F.Paste\" \"F.Mask\""
			if !containsString(pad.Layers, "F.Cu") && containsString(pad.Layers, "B.Cu") {
				layers = "\"B.Cu\" \"B.Paste\" \"B.Mask\""
			}
			if pad.NoPaste {
				layers = strings.Replace(strings.Replace(layers, " \"F.Paste\"", "", 1), " \"B.Paste\"", "", 1)
			}
			if pad.DrillNM > 0 || pad.DrillWidthNM > 0 {
				typeName, layers = "thru_hole", "\"*.Cu\" \"*.Mask\""
				if pad.NonPlated {
					typeName = "np_thru_hole"
				}
			}
			shape := kicadPadShape(pad.Shape)
			net := netByNode[component.ID+":"+pad.PinID]
			f("    (pad \"%s\" %s %s (at %.6f %.6f%s) (size %.6f %.6f)", kicadEscape(pad.ID), typeName, shape, nmMM(pad.XNM), nmMM(-pad.YNM), angle, nmMM(pad.WidthNM), nmMM(pad.HeightNM))
			if pad.DrillWidthNM > 0 && pad.DrillHeightNM > 0 {
				f(" (drill oval %.6f %.6f)", nmMM(pad.DrillWidthNM), nmMM(pad.DrillHeightNM))
			} else if pad.DrillNM > 0 {
				f(" (drill %.6f)", nmMM(pad.DrillNM))
			}
			f(" (layers %s)", layers)
			if shape == "roundrect" {
				ratio := pad.RoundrectRatio
				if ratio <= 0 {
					ratio = defaultRoundrectRatio
				}
				f(" (roundrect_rratio %.4f)", ratio)
			}
			if pad.SolderMaskExpansionNM != 0 {
				f(" (solder_mask_margin %.6f)", nmMM(pad.SolderMaskExpansionNM))
			}
			if pad.PasteExpansionNM != 0 {
				f(" (solder_paste_margin %.6f)", nmMM(pad.PasteExpansionNM))
			}
			if pad.PasteRatio != 0 {
				f(" (solder_paste_margin_ratio %.4f)", pad.PasteRatio)
			}
			if net.ID != "" {
				f(" (net %d \"%s\")", netNumber[net.ID], kicadEscape(net.Name))
			}
			f(")\n")
		}
		f("  )\n")
	}
	for _, trace := range def.Traces {
		for index := 1; index < len(trace.Points); index++ {
			a, b := trace.Points[index-1], trace.Points[index]
			f("  (segment (start %.6f %.6f) (end %.6f %.6f) (width %.6f) (layer \"%s\") (net %d))\n", nmMM(a.XNM), ky(a.YNM), nmMM(b.XNM), ky(b.YNM), nmMM(trace.WidthNM), kicadEscape(trace.Layer), netNumber[trace.NetID])
		}
	}
	copper := copperLayers(def)
	for _, via := range def.Vias {
		kind := ""
		if len(copper) > 2 && !(layerBetween(def, copper[0].ID, via.FromLayer, via.ToLayer) && layerBetween(def, copper[len(copper)-1].ID, via.FromLayer, via.ToLayer)) {
			kind = " blind"
		}
		f("  (via%s (at %.6f %.6f) (size %.6f) (drill %.6f) (layers \"%s\" \"%s\") (net %d))\n", kind, nmMM(via.XNM), ky(via.YNM), nmMM(via.DiameterNM), nmMM(via.DrillNM), kicadEscape(via.FromLayer), kicadEscape(via.ToLayer), netNumber[via.NetID])
	}
	model := newCopperModel(def)
	points := func(list []Point) {
		for _, point := range list {
			f(" (xy %.6f %.6f)", nmMM(point.XNM), ky(point.YNM))
		}
	}
	for index, fill := range model.zoneFills() {
		zone := def.Zones[index]
		f("  (zone (net %d) (net_name \"%s\") (layer \"%s\") (name \"%s\") (hatch edge 0.5)", netNumber[zone.NetID], kicadEscape(netName(def, zone.NetID)), kicadEscape(zone.Layer), kicadEscape(zone.ID))
		// Zones listed first win where two meet, as in the native fill.
		if priority := len(def.Zones) - 1 - index; priority > 0 {
			f(" (priority %d)", priority)
		}
		f(" (connect_pads thru_hole_only (clearance %.6f)) (min_thickness %.6f) (filled_areas_thickness no) (fill yes (thermal_gap %.6f) (thermal_bridge_width %.6f)) (polygon (pts", nmMM(model.zoneClearance(&zone, &copperItem{})), nmMM(model.fillWidth()), nmMM(thermalGapNM), nmMM(thermalSpokeNM))
		points(zone.Polygon)
		f("))")
		for i := range fill.Islands {
			f(" (filled_polygon (layer \"%s\") (pts", kicadEscape(zone.Layer))
			points(fill.Islands[i].path())
			f("))")
		}
		f(")\n")
	}
	hole := func(kind, id string, at Point, w, h int64, rotation int64, plated bool) {
		pad, drill, shape := "np_thru_hole", fmt.Sprintf("%.6f", nmMM(w)), "circle"
		if plated {
			pad = "thru_hole"
		}
		if w != h {
			drill, shape = fmt.Sprintf("oval %.6f %.6f", nmMM(w), nmMM(h)), "oval"
		}
		angle := float64(normalizeRotation(rotation)) / 1e6
		f("  (footprint \"Apteva:%s\" (layer \"F.Cu\") (at %.6f %.6f %.6f)\n", kind, nmMM(at.XNM), ky(at.YNM), angle)
		f("    (property \"Reference\" \"%s\" (at 0 -2 0) (layer \"F.Fab\"))\n", kicadEscape(id))
		f("    (pad \"\" %s %s (at 0 0 %.6f) (size %.6f %.6f) (drill %s) (layers \"*.Cu\" \"*.Mask\"))\n  )\n", pad, shape, angle, nmMM(w), nmMM(h), drill)
	}
	if def.Mechanical != nil {
		for _, h := range def.Mechanical.MountingHoles {
			if h.DiameterNM > 0 {
				hole(kicadMountingHole, h.ID, Point{XNM: h.XNM, YNM: h.YNM}, h.DiameterNM, h.DiameterNM, 0, h.Plated)
			}
		}
	}
	// Plated cutouts are drilled, so KiCad needs them as pads.
	for _, cutout := range def.Board.Cutouts {
		if _, ok := cutoutDrillFeature(cutout); ok {
			w, h := cutout.WidthNM, cutout.HeightNM
			if cutout.Kind == "circle" {
				w, h = cutout.DiameterNM, cutout.DiameterNM
			}
			hole(kicadPlatedCutout, cutout.ID, Point{XNM: cutout.XNM, YNM: cutout.YNM}, w, h, cutout.RotationUdeg, true)
		}
	}
	const edge = "(stroke (width 0.1) (type default)) (layer \"Edge.Cuts\"))\n"
	for _, c := range boardEdgeContours(def.Board) {
		at := c.Start
		for _, seg := range c.Segs {
			switch {
			case seg.Arc && seg.End == at:
				f("  (gr_circle (center %.6f %.6f) (end %.6f %.6f) (fill none) "+edge, nmMM(seg.Center.XNM), ky(seg.Center.YNM), nmMM(at.XNM), ky(at.YNM))
			case seg.Arc:
				arc := contour{Start: at, Segs: []contourSeg{seg}}.polygon()
				middle := arc[len(arc)/2]
				f("  (gr_arc (start %.6f %.6f) (mid %.6f %.6f) (end %.6f %.6f) "+edge, nmMM(at.XNM), ky(at.YNM), nmMM(middle.XNM), ky(middle.YNM), nmMM(seg.End.XNM), ky(seg.End.YNM))
			default:
				f("  (gr_line (start %.6f %.6f) (end %.6f %.6f) "+edge, nmMM(at.XNM), ky(at.YNM), nmMM(seg.End.XNM), ky(seg.End.YNM))
			}
			at = seg.End
		}
	}
	f(")\n")
	return out.Bytes()
}

// Footprints that stand for holes of the board itself.
const (
	kicadMountingHole = "MountingHole"
	kicadPlatedCutout = "PlatedCutout"
)

type kicadLayer struct {
	Number   int
	ID, Kind string
}

// kicadKnownLayers is the KiCad 8 (file version 20240108) layer table:
// F.Cu = 0, In1.Cu..In30.Cu = 1..30, B.Cu = 31, then technical layers.
func kicadKnownLayers() map[string]kicadLayer {
	known := map[string]kicadLayer{"F.Cu": {0, "F.Cu", "signal"}, "B.Cu": {31, "B.Cu", "signal"}, "B.Paste": {34, "B.Paste", "user"}, "F.Paste": {35, "F.Paste", "user"}, "F.SilkS": {37, "F.SilkS", "user \"F.Silkscreen\""}, "B.SilkS": {36, "B.SilkS", "user \"B.Silkscreen\""}, "F.Mask": {39, "F.Mask", "user"}, "B.Mask": {38, "B.Mask", "user"}, "Edge.Cuts": {44, "Edge.Cuts", "user"}, "B.Fab": {48, "B.Fab", "user"}, "F.Fab": {49, "F.Fab", "user"}}
	for i := 1; i <= 30; i++ {
		id := fmt.Sprintf("In%d.Cu", i)
		known[id] = kicadLayer{i, id, "signal"}
	}
	return known
}

func kicadLayers(def *Definition) []kicadLayer {
	known := kicadKnownLayers()
	seen := map[string]bool{}
	out := []kicadLayer{}
	for _, layer := range def.Board.Layers {
		if item, ok := known[layer.ID]; ok && !seen[layer.ID] {
			seen[layer.ID] = true
			out = append(out, item)
		}
	}
	for _, id := range []string{"F.Cu", "B.Cu", "F.Paste", "B.Paste", "F.SilkS", "B.SilkS", "F.Mask", "B.Mask", "Edge.Cuts", "B.Fab", "F.Fab"} {
		if !seen[id] {
			out = append(out, known[id])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

// kicadCopperLayerName reports whether a KiCad layer name is copper and its
// stack position (F.Cu first, inner layers by number, B.Cu last).
func kicadCopperLayerRank(name string) (int, bool) {
	switch name {
	case "F.Cu":
		return 0, true
	case "B.Cu":
		return 1000, true
	}
	var n int
	if _, err := fmt.Sscanf(name, "In%d.Cu", &n); err == nil && n >= 1 && n <= 30 && name == fmt.Sprintf("In%d.Cu", n) {
		return n, true
	}
	return 0, false
}

// kicadImportLayers reads the (layers ...) table into native layers: every
// copper layer in stack order, then silkscreen and Edge.Cuts.
func kicadImportLayers(root *sexpr) []Layer {
	table := root.child("layers")
	copper := []string{}
	silk := []string{}
	if table != nil {
		for _, entry := range table.args() {
			name := entry.value(1)
			if _, ok := kicadCopperLayerRank(name); ok {
				copper = append(copper, name)
			} else if name == "F.SilkS" || name == "B.SilkS" {
				silk = append(silk, name)
			}
		}
	}
	if len(copper) == 0 {
		copper = []string{"F.Cu", "B.Cu"}
	}
	if len(silk) == 0 {
		silk = []string{"F.SilkS"}
	}
	sort.SliceStable(copper, func(i, j int) bool {
		a, _ := kicadCopperLayerRank(copper[i])
		b, _ := kicadCopperLayerRank(copper[j])
		return a < b
	})
	sort.Strings(silk)
	sort.SliceStable(silk, func(i, j int) bool { return silk[i] == "F.SilkS" })
	layers := []Layer{}
	for _, id := range copper {
		layers = append(layers, Layer{ID: id, Kind: "copper", Order: len(layers)})
	}
	for _, id := range silk {
		layers = append(layers, Layer{ID: id, Kind: "silkscreen", Order: len(layers)})
	}
	return append(layers, Layer{ID: "Edge.Cuts", Kind: "mechanical", Order: len(layers)})
}

func verifyKiCadPCB(def *Definition, body []byte) *KiCadVerification {
	sum := sha256.Sum256(body)
	report := &KiCadVerification{Schema: kicadExchangeSchema, Engine: engineVersion, Status: "passed", Checks: []Check{}, Counts: map[string]int{}, SHA256: hex.EncodeToString(sum[:])}
	add := func(code, message string) {
		report.Checks = append(report.Checks, Check{Code: code, Severity: "error", Message: message})
		report.Errors++
		report.Status = "failed"
	}
	root, err := parseSExpressions(string(body))
	if err != nil {
		add("KICAD_SYNTAX", err.Error())
		return report
	}
	if root.atom() != "kicad_pcb" {
		add("KICAD_ROOT", "Exchange file does not contain a kicad_pcb root")
		return report
	}
	report.Counts["nets"] = len(root.children("net"))
	report.Counts["footprints"] = len(root.children("footprint"))
	report.Counts["segments"] = len(root.children("segment"))
	report.Counts["vias"] = len(root.children("via"))
	report.Counts["edge_lines"] = countLayerNodes(root, "gr_line", "Edge.Cuts")
	if table := root.child("layers"); table != nil {
		for _, entry := range table.args() {
			if _, ok := kicadCopperLayerRank(entry.value(1)); ok {
				report.Counts["copper_layers"]++
			}
		}
	}
	pads := 0
	for _, footprint := range root.children("footprint") {
		pads += len(footprint.children("pad"))
	}
	report.Counts["pads"] = pads
	expectedSegments := 0
	for _, trace := range def.Traces {
		if len(trace.Points) > 1 {
			expectedSegments += len(trace.Points) - 1
		}
	}
	holes := 0
	if def.Mechanical != nil {
		for _, hole := range def.Mechanical.MountingHoles {
			if hole.DiameterNM > 0 {
				holes++
			}
		}
	}
	for _, cutout := range def.Board.Cutouts {
		if _, ok := cutoutDrillFeature(cutout); ok {
			holes++
		}
	}
	expectedPads := holes
	for _, component := range def.Components {
		expectedPads += len(component.Pads)
	}
	for _, want := range []struct {
		kind  string
		count int
	}{{"nets", len(def.Nets)}, {"footprints", len(def.Components) + holes}, {"pads", expectedPads}, {"segments", expectedSegments}, {"vias", len(def.Vias)}, {"copper_layers", max(2, copperLayerCount(def))}} {
		if report.Counts[want.kind] != want.count {
			add("KICAD_COUNT_"+strings.ToUpper(want.kind), fmt.Sprintf("KiCad %s count %d does not match native count %d", want.kind, report.Counts[want.kind], want.count))
		}
	}
	verifyKiCadGeometry(def, root, func(code, message string, _ ...string) { add(code, message) })
	return report
}

// verifyKiCadGeometry places the pads, holes and edges of the file the way
// KiCad does and compares them with the design.
func verifyKiCadGeometry(def *Definition, root *sexpr, add fabReporter) {
	top := float64(boardTopNM(def))
	design := newFabDesign(def)
	var wantedPads, wantedHoles []fabObject
	design.eachPad(func(c *Component, pad *Pad, name string) {
		if box, ok := design.padBox(c, pad, 0, 0); ok {
			wantedPads = append(wantedPads, fabObject{box: box, name: name})
		}
		if box, ok := design.padHole(c, pad); ok {
			wantedHoles = append(wantedHoles, fabObject{box: box, name: "hole of " + name})
		}
	})
	for _, plated := range []bool{true, false} {
		for _, hole := range design.drills(plated) {
			if !strings.HasPrefix(hole.name, "hole of ") {
				wantedPads, wantedHoles = append(wantedPads, hole), append(wantedHoles, hole)
			}
		}
	}
	var pads, holes []fabOutline
	for _, footprint := range root.children("footprint") {
		at := footprint.child("at")
		sin, cos := math.Sincos(at.number(3) * math.Pi / 180)
		for _, node := range footprint.children("pad") {
			spot, size, drill := node.child("at"), node.child("size"), node.child("drill")
			x, y := spot.number(1), spot.number(2)
			box := fabBox{
				x: (at.number(1) + x*cos + y*sin) * 1e6, y: top - (at.number(2)-x*sin+y*cos)*1e6,
				angle: spot.number(3) * math.Pi / 180, halfW: size.number(1) * 5e5, halfH: size.number(2) * 5e5,
			}
			short := math.Min(box.halfW, box.halfH)
			switch node.value(3) {
			case "circle":
				box.halfW, box.halfH, box.corner = short, short, short
			case "oval":
				box.corner = short
			case "roundrect":
				box.corner = 2 * short * node.child("roundrect_rratio").number(1)
			}
			pads = append(pads, box.outline())
			if drill == nil {
				continue
			}
			box.halfW, box.halfH = drill.lastNumber()*5e5, drill.lastNumber()*5e5
			if drill.value(1) == "oval" {
				box.halfW, box.halfH = drill.number(2)*5e5, drill.number(3)*5e5
			}
			box.corner = math.Min(box.halfW, box.halfH)
			holes = append(holes, box.outline())
		}
	}
	const file = "The KiCad file"
	compareFabShapes(add, "KICAD_PAD_GEOMETRY", file, wantedFrom(wantedPads), pads)
	compareFabShapes(add, "KICAD_HOLE_GEOMETRY", file, wantedFrom(wantedHoles), holes)
	loops, _ := kicadEdgeLoops(root)
	edges := []fabOutline{}
	for _, loop := range loops {
		edges = append(edges, loop.moved(0, top).outline())
	}
	compareFabShapes(add, "KICAD_EDGE_GEOMETRY", file, design.edges(fabVerifyExpect{}), edges)
}

// boardTopNM is the Y about which the board is flipped between KiCad
// (+Y down) and the native frame (+Y up): the top of the board outline.
func boardTopNM(def *Definition) int64 {
	h := def.Board.HeightNM
	for _, point := range boardPolygon(def.Board) {
		h = max64(h, point.YNM)
	}
	return h
}

type sexpr struct {
	Atom string
	List []*sexpr
}

func (s *sexpr) atom() string {
	if s == nil {
		return ""
	}
	return s.Atom
}
func (s *sexpr) value(index int) string {
	if s == nil || index >= len(s.List) {
		return ""
	}
	return s.List[index].atom()
}
func (s *sexpr) number(index int) float64 {
	value, err := strconv.ParseFloat(s.value(index), 64)
	if err != nil || math.Abs(value) > 1e9 || math.IsNaN(value) {
		return 0
	}
	return value
}
func (s *sexpr) lastNumber() float64 {
	if s == nil {
		return 0
	}
	for i := len(s.List) - 1; i >= 1; i-- {
		if value, err := strconv.ParseFloat(s.List[i].atom(), 64); err == nil {
			return value
		}
	}
	return 0
}

// args are the entries after the name.
func (s *sexpr) args() []*sexpr {
	if s == nil || len(s.List) == 0 {
		return nil
	}
	return s.List[1:]
}
func (s *sexpr) child(name string) *sexpr {
	if s == nil {
		return nil
	}
	for _, item := range s.List {
		if item.atom() == name {
			return item
		}
	}
	return nil
}
func (s *sexpr) children(name string) []*sexpr {
	out := []*sexpr{}
	if s == nil {
		return out
	}
	for _, item := range s.List {
		if item.atom() == name {
			out = append(out, item)
		}
	}
	return out
}

// maxSexprDepth is far beyond what KiCad writes (about 10 levels).
const maxSexprDepth = 200

func parseSExpressions(source string) (*sexpr, error) {
	tokens, err := sexprTokens(source)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 || tokens[0].kind != '(' {
		return nil, errors.New("expected opening parenthesis")
	}
	var root *sexpr
	open := []*sexpr{}
	for _, token := range tokens {
		if root != nil && len(open) == 0 {
			return nil, errors.New("multiple KiCad root expressions")
		}
		switch token.kind {
		case '(':
			if len(open) == maxSexprDepth {
				return nil, fmt.Errorf("KiCad file is nested deeper than %d levels", maxSexprDepth)
			}
			node := &sexpr{}
			if root == nil {
				root = node
			} else {
				parent := open[len(open)-1]
				parent.List = append(parent.List, node)
			}
			open = append(open, node)
		case ')':
			node := open[len(open)-1]
			open = open[:len(open)-1]
			if len(node.List) > 0 && node.List[0].List == nil {
				node.Atom = node.List[0].Atom
			}
		default:
			parent := open[len(open)-1]
			parent.List = append(parent.List, &sexpr{Atom: token.text})
		}
	}
	if len(open) > 0 {
		return nil, errors.New("unterminated KiCad expression")
	}
	return root, nil
}

// sexprToken is a parenthesis (kind is the character) or an atom (kind 0).
// Quoted text is always an atom, also when the text is a parenthesis.
type sexprToken struct {
	kind byte
	text string
}

func sexprTokens(source string) ([]sexprToken, error) {
	tokens := []sexprToken{}
	for index := 0; index < len(source); {
		switch c := source[index]; {
		case unicode.IsSpace(rune(c)):
			index++
		case c == ';':
			for index < len(source) && source[index] != '\n' {
				index++
			}
		case c == '(' || c == ')':
			tokens = append(tokens, sexprToken{kind: c})
			index++
		case c == '"':
			index++
			var value strings.Builder
			closed := false
			for index < len(source) && !closed {
				if source[index] == '\\' && index+1 < len(source) {
					index++
					value.WriteByte(source[index])
				} else if source[index] == '"' {
					closed = true
				} else {
					value.WriteByte(source[index])
				}
				index++
			}
			if !closed {
				return nil, errors.New("unterminated KiCad string")
			}
			tokens = append(tokens, sexprToken{text: value.String()})
		default:
			start := index
			for index < len(source) && !unicode.IsSpace(rune(source[index])) && source[index] != '(' && source[index] != ')' {
				index++
			}
			tokens = append(tokens, sexprToken{text: source[start:index]})
		}
	}
	return tokens, nil
}

func countLayerNodes(root *sexpr, kind, layer string) int {
	count := 0
	for _, node := range root.children(kind) {
		if node.child("layer").value(1) == layer {
			count++
		}
	}
	return count
}
func kicadPadShape(shape string) string {
	if shape == "rect" || shape == "circle" || shape == "oval" {
		return shape
	}
	return "roundrect"
}
func kicadEscape(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "\\", "\\\\"), "\"", "\\\"")
}
func nmMM(value int64) float64 { return float64(value) / 1e6 }
func mmNM(value float64) int64 { return int64(mathRound(value * 1e6)) }
func mathRound(value float64) float64 {
	if value < 0 {
		return float64(int64(value - .5))
	}
	return float64(int64(value + .5))
}
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
func netName(def *Definition, id string) string {
	for _, net := range def.Nets {
		if net.ID == id {
			return net.Name
		}
	}
	return id
}

var invalidNativeID = regexp.MustCompile(`[^A-Za-z0-9_.:-]+`)

func kicadSafeNativeID(value, fallback string) string {
	value = strings.Trim(invalidNativeID.ReplaceAllString(value, "-"), "-")
	if idValid(value) {
		return value
	}
	return fallback
}

func kicadVerificationJSON(report *KiCadVerification) []byte {
	body, _ := json.MarshalIndent(report, "", "  ")
	return append(body, '\n')
}
