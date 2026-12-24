package main

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// moved turns a path read in KiCad's +Y down frame (already negated) into the
// native frame.
func (p *fabPath) moved(dx, dy float64) *fabPath {
	out := &fabPath{}
	for _, q := range p.points {
		out.points = append(out.points, [2]float64{q[0] + dx, q[1] + dy})
	}
	for i, arc := range p.arcs {
		out.arc(i, arc.x+dx, arc.y+dy, arc.clockwise)
	}
	return out
}

// flatten returns the closed path as points, with arcs in steps of at most
// 11.25 degrees.
func (p *fabPath) flatten() []Point {
	out := []Point{}
	add := func(x, y float64) {
		point := Point{XNM: int64(math.Round(x)), YNM: int64(math.Round(y))}
		if len(out) == 0 || out[len(out)-1] != point {
			out = append(out, point)
		}
	}
	for i := 0; i+1 < len(p.points); i++ {
		a, b := p.points[i], p.points[i+1]
		add(a[0], a[1])
		arc, curved := p.arcs[i]
		if !curved {
			continue
		}
		radius := math.Hypot(a[0]-arc.x, a[1]-arc.y)
		start := math.Atan2(a[1]-arc.y, a[0]-arc.x)
		sweep := math.Mod(math.Atan2(b[1]-arc.y, b[0]-arc.x)-start+4*math.Pi, 2*math.Pi)
		if a == b {
			sweep = 2 * math.Pi
		}
		if arc.clockwise && a != b {
			sweep -= 2 * math.Pi
		}
		steps := int(math.Ceil(math.Abs(sweep) / (math.Pi / 16)))
		for k := 1; k < steps; k++ {
			sin, cos := math.Sincos(start + sweep*float64(k)/float64(steps))
			add(arc.x+radius*cos, arc.y+radius*sin)
		}
	}
	if n := len(p.points); n > 0 {
		add(p.points[n-1][0], p.points[n-1][1])
	}
	return out
}

func (p *fabPath) reversed() *fabPath {
	n := len(p.points)
	out := &fabPath{}
	for i := n - 1; i >= 0; i-- {
		out.points = append(out.points, p.points[i])
	}
	for i, arc := range p.arcs {
		out.arc(n-2-i, arc.x, arc.y, !arc.clockwise)
	}
	return out
}

func (p *fabPath) join(q *fabPath) {
	base := len(p.points) - 1
	p.points = append(p.points, q.points[1:]...)
	for i, arc := range q.arcs {
		p.arc(base+i, arc.x, arc.y, arc.clockwise)
	}
}

// kicadXY reads a point in nanometres with +Y up.
func kicadXY(node *sexpr) [2]float64 {
	return [2]float64{math.Round(node.number(1) * 1e6), math.Round(-node.number(2) * 1e6)}
}

// kicadArc is a start-mid-end arc; three points on a line give a line.
func kicadArc(node *sexpr) *fabPath {
	a, m, b := kicadXY(node.child("start")), kicadXY(node.child("mid")), kicadXY(node.child("end"))
	path := &fabPath{points: [][2]float64{a, b}}
	mx, my, bx, by := m[0]-a[0], m[1]-a[1], b[0]-a[0], b[1]-a[1]
	cross := mx*by - my*bx
	if math.Abs(cross) < 1 {
		return path
	}
	mm, bb := mx*mx+my*my, bx*bx+by*by
	path.arc(0, a[0]+(by*mm-my*bb)/(2*cross), a[1]+(mx*bb-bx*mm)/(2*cross), cross < 0)
	return path
}

// kicadEdgeLoops joins the drawings on Edge.Cuts into closed loops, whatever
// their order and direction. open counts the pieces that close nothing.
func kicadEdgeLoops(root *sexpr) (loops []*fabPath, open int) {
	const near = 10_000.0 // KiCad joins ends within 0.01 mm
	pieces := []*fabPath{}
	line := func(points ...[2]float64) {
		for i := 1; i < len(points); i++ {
			if points[i] != points[i-1] {
				pieces = append(pieces, &fabPath{points: [][2]float64{points[i-1], points[i]}})
			}
		}
	}
	for _, node := range root.args() {
		if node.child("layer").value(1) != "Edge.Cuts" {
			continue
		}
		start, end := kicadXY(node.child("start")), kicadXY(node.child("end"))
		switch node.atom() {
		case "gr_line":
			line(start, end)
		case "gr_rect":
			line(start, [2]float64{end[0], start[1]}, end, [2]float64{start[0], end[1]}, start)
		case "gr_poly":
			points := [][2]float64{}
			for _, xy := range node.child("pts").children("xy") {
				points = append(points, kicadXY(xy))
			}
			if len(points) > 2 {
				line(append(points, points[0])...)
			}
		case "gr_arc":
			pieces = append(pieces, kicadArc(node))
		case "gr_circle":
			center := kicadXY(node.child("center"))
			circle := &fabPath{points: [][2]float64{end, end}}
			circle.arc(0, center[0], center[1], false)
			loops = append(loops, circle)
		case "gr_curve":
			open++
		}
	}
	same := func(a, b [2]float64) bool { return math.Abs(a[0]-b[0]) <= near && math.Abs(a[1]-b[1]) <= near }
	used := make([]bool, len(pieces))
	for i := range pieces {
		if used[i] {
			continue
		}
		used[i] = true
		path := &fabPath{points: [][2]float64{pieces[i].points[0]}}
		path.join(pieces[i])
		count := 1
		for !same(path.points[0], path.points[len(path.points)-1]) {
			tail, next := path.points[len(path.points)-1], -1
			for k := range pieces {
				if used[k] {
					continue
				}
				if same(tail, pieces[k].points[0]) {
					next = k
					break
				}
				if same(tail, pieces[k].points[1]) {
					pieces[k], next = pieces[k].reversed(), k
					break
				}
			}
			if next < 0 {
				break
			}
			used[next] = true
			count++
			path.join(pieces[next])
		}
		if last := len(path.points) - 1; last >= 2 && same(path.points[0], path.points[last]) {
			path.points[last] = path.points[0]
			loops = append(loops, path)
		} else {
			open += count
		}
	}
	return loops, open
}

func importKiCadPCB(name string, body []byte) (*Definition, error) {
	def, _, err := importKiCadBoard(name, body)
	return def, err
}

// importKiCadBoard reads a KiCad board. The second result lists, in plain
// words, what was changed or left out.
func importKiCadBoard(name string, body []byte) (*Definition, []string, error) {
	root, err := parseSExpressions(string(body))
	if err != nil {
		return nil, nil, err
	}
	if root.atom() != "kicad_pcb" {
		return nil, nil, errors.New("KiCad file needs a kicad_pcb root")
	}
	notes := []string{}
	count := func(n int, one, many string) {
		if n == 1 {
			notes = append(notes, "1 "+one)
		} else if n > 1 {
			notes = append(notes, fmt.Sprintf("%d %s", n, many))
		}
	}
	def := emptyDefinition(name)
	def.Board.Layers = kicadImportLayers(root)
	if thickness := mmNM(root.child("general").child("thickness").number(1)); thickness > 0 {
		def.Board.ThicknessNM = thickness
	}
	allCopper := []string{}
	for _, layer := range copperLayers(&def) {
		allCopper = append(allCopper, layer.ID)
	}
	unique := func(used map[string]bool, id string) string {
		out := id
		for n := 2; used[strings.ToLower(out)]; n++ {
			out = fmt.Sprintf("%s-%d", id, n)
		}
		used[strings.ToLower(out)] = true
		return out
	}

	// The board outline sets the origin: its lower left corner becomes 0, 0.
	loops, open := kicadEdgeLoops(root)
	count(open, "drawing on Edge.Cuts that is not part of a closed outline was left out", "drawings on Edge.Cuts that are not part of a closed outline were left out")
	dx, dy := 0.0, 0.0
	outer := -1
	for i, loop := range loops {
		if outer < 0 || loop.outline().area > loops[outer].outline().area {
			outer = i
		}
	}
	if outer >= 0 {
		box := loops[outer].outline()
		right, top, left, bottom := box.reach[0], box.reach[fabDirections/4], -box.reach[fabDirections/2], -box.reach[3*fabDirections/4]
		dx, dy = -left, -bottom
		def.Board.WidthNM, def.Board.HeightNM = int64(math.Round(right-left)), int64(math.Round(top-bottom))
		def.Board.Outline = loops[outer].moved(dx, dy).flatten()
		if n := len(def.Board.Outline); n > 1 && def.Board.Outline[n-1] == def.Board.Outline[0] {
			def.Board.Outline = def.Board.Outline[:n-1]
		}
		outside := 0
		for i, loop := range loops {
			if i == outer {
				continue
			}
			if !loops[outer].contains(loop.points[0][0], loop.points[0][1]) {
				outside++
				continue
			}
			loop = loop.moved(dx, dy)
			cutout := BoardCutout{ID: fmt.Sprintf("cutout-%d", len(def.Board.Cutouts)+1), Kind: "polygon"}
			if arc, curved := loop.arcs[0]; curved && len(loop.points) == 2 {
				cutout.Kind, cutout.XNM, cutout.YNM = "circle", int64(math.Round(arc.x)), int64(math.Round(arc.y))
				cutout.DiameterNM = int64(math.Round(2 * math.Hypot(loop.points[0][0]-arc.x, loop.points[0][1]-arc.y)))
			} else {
				cutout.Polygon = loop.flatten()
				cutout.Polygon = cutout.Polygon[:len(cutout.Polygon)-1]
			}
			def.Board.Cutouts = append(def.Board.Cutouts, cutout)
		}
		count(outside, "outline outside the largest one was left out", "outlines outside the largest one were left out")
	} else {
		notes = append(notes, "no closed board outline was found, so the default board size is used")
		for _, kind := range []string{"footprint", "via"} {
			for _, node := range root.children(kind) {
				dy = math.Max(dy, -kicadXY(node.child("at"))[1])
			}
		}
		for _, node := range root.children("segment") {
			dy = math.Max(dy, math.Max(-kicadXY(node.child("start"))[1], -kicadXY(node.child("end"))[1]))
		}
		dy = math.Max(dy, float64(def.Board.HeightNM))
	}
	point := func(p [2]float64) Point {
		return Point{XNM: int64(math.Round(p[0] + dx)), YNM: int64(math.Round(p[1] + dy))}
	}

	netIndex, usedNets := map[int]int{}, map[string]bool{}
	for _, node := range root.children("net") {
		number := int(node.number(1))
		if label := node.value(2); label != "" {
			netIndex[number] = len(def.Nets)
			def.Nets = append(def.Nets, Net{ID: unique(usedNets, kicadSafeNativeID(label, fmt.Sprintf("net-%d", number))), Name: label})
		}
	}
	// Copper without a net keeps a net of its own, so nothing is lost.
	netOf := func(node *sexpr) string {
		number := int(node.child("net").number(1))
		index, ok := netIndex[number]
		if !ok {
			index = len(def.Nets)
			netIndex[number] = index
			def.Nets = append(def.Nets, Net{ID: unique(usedNets, "no-net"), Name: "No net"})
		}
		return def.Nets[index].ID
	}

	usedComponents := map[string]bool{}
	customPads, edgeDrawings, turnedPads := 0, 0, 0
	for index, node := range root.children("footprint") {
		footprint := strings.TrimPrefix(node.value(1), "Apteva:")
		at := node.child("at")
		position := point(kicadXY(at))
		rotation := normalizeRotation(int64(math.Round(at.number(3) * 1e6)))
		designator, value := fmt.Sprintf("U%d", index+1), footprint
		texts := append(node.children("property"), node.children("fp_text")...)
		for _, text := range texts {
			switch strings.ToLower(text.value(1)) {
			case "reference":
				designator = text.value(2)
			case "value":
				value = text.value(2)
			}
		}
		if node.value(1) == "Apteva:"+kicadMountingHole || node.value(1) == "Apteva:"+kicadPlatedCutout {
			kicadImportHole(&def, node, designator, position, rotation)
			continue
		}
		id := unique(usedComponents, kicadSafeNativeID(strings.ToLower(designator), fmt.Sprintf("component-%d", index+1)))
		side, prefix := "front", "F."
		if node.child("layer").value(1) == "B.Cu" {
			side, prefix = "back", "B."
		}
		component := Component{ID: id, Designator: designator, Name: value, Value: value, Footprint: footprint, Position: Position{XNM: position.XNM, YNM: position.YNM, RotationUdeg: rotation, Side: side}}
		padIDs, pinIDs := map[string]bool{}, map[string]bool{}
		for padIndex, padNode := range node.children("pad") {
			pad, custom, turned := kicadImportPad(padNode, at.number(3), allCopper)
			if custom {
				customPads++
			}
			if turned {
				turnedPads++
			}
			pad.PinID = kicadSafeNativeID(padNode.value(1), fmt.Sprintf("pad-%d", padIndex+1))
			pad.ID = unique(padIDs, pad.PinID)
			component.Pads = append(component.Pads, pad)
			if pinIDs[pad.PinID] {
				continue
			}
			pinIDs[pad.PinID] = true
			component.Pins = append(component.Pins, Pin{ID: pad.PinID, Number: pad.PinID, Name: pad.PinID, ElectricalType: "passive", Pad: pad.ID})
			if net, ok := netIndex[int(padNode.child("net").number(1))]; ok && padNode.child("net") != nil {
				def.Nets[net].Nodes = append(def.Nets[net].Nodes, Node{ComponentID: id, PinID: pad.PinID})
			}
		}
		// Without an outline on the Fab layer the body follows the pads.
		if x0, y0, x1, y1, ok := kicadGraphicBounds(node, prefix+"Fab"); ok && x1 > x0 && y1 > y0 {
			component.Body = &Body{WidthNM: x1 - x0, HeightNM: y1 - y0, OffsetXNM: (x0 + x1) / 2, OffsetYNM: -(y0 + y1) / 2}
		}
		for _, item := range node.args() {
			if strings.HasPrefix(item.atom(), "fp_") && item.child("layer").value(1) == "Edge.Cuts" {
				edgeDrawings++
			}
		}
		def.Components = append(def.Components, component)
	}
	count(customPads, "pad with a custom or trapezoid shape was imported as a rectangle", "pads with a custom or trapezoid shape were imported as rectangles")
	count(turnedPads, "pad turned against its part was imported as its bounding rectangle", "pads turned against their part were imported as their bounding rectangles")
	count(edgeDrawings, "board-edge drawing inside a footprint was left out", "board-edge drawings inside footprints were left out")

	segments := []kicadSegment{}
	for _, node := range root.children("segment") {
		segments = append(segments, kicadSegment{netOf(node), node.child("layer").value(1), mmNM(node.child("width").number(1)), point(kicadXY(node.child("start"))), point(kicadXY(node.child("end")))})
	}
	for _, node := range root.children("arc") {
		points := kicadArc(node).moved(dx, dy).flatten()
		for i := 1; i < len(points); i++ {
			segments = append(segments, kicadSegment{netOf(node), node.child("layer").value(1), mmNM(node.child("width").number(1)), points[i-1], points[i]})
		}
	}
	def.Traces = joinKiCadSegments(segments)
	for index, node := range root.children("via") {
		at, layers := point(kicadXY(node.child("at"))), node.child("layers")
		def.Vias = append(def.Vias, Via{ID: fmt.Sprintf("kicad-via-%d", index+1), NetID: netOf(node), XNM: at.XNM, YNM: at.YNM, DiameterNM: mmNM(node.child("size").number(1)), DrillNM: mmNM(node.child("drill").lastNumber()), FromLayer: layers.value(1), ToLayer: layers.value(2)})
	}

	// The zone listed first wins where two meet; KiCad uses the priority.
	zones := root.children("zone")
	sort.SliceStable(zones, func(i, j int) bool {
		return zones[i].child("priority").number(1) > zones[j].child("priority").number(1)
	})
	usedZones := map[string]bool{}
	keepouts, plainZones := 0, 0
	for index, node := range zones {
		if node.child("keepout") != nil {
			keepouts++
			continue
		}
		if _, ok := netIndex[int(node.child("net").number(1))]; !ok {
			plainZones++
			continue
		}
		polygon := []Point{}
		for _, xy := range node.child("polygon").child("pts").children("xy") {
			polygon = append(polygon, point(kicadXY(xy)))
		}
		layers := []string{}
		for _, layer := range append(node.child("layer").args(), node.child("layers").args()...) {
			switch {
			case layer.atom() == "F&B.Cu":
				layers = append(layers, "F.Cu", "B.Cu")
			case layer.atom() == "*.Cu":
				layers = append(layers, allCopper...)
			case containsString(allCopper, layer.atom()):
				layers = append(layers, layer.atom())
			}
		}
		for _, layer := range layers {
			id := unique(usedZones, kicadSafeNativeID(node.child("name").value(1), fmt.Sprintf("kicad-zone-%d", index+1)))
			def.Zones = append(def.Zones, Zone{ID: id, NetID: netOf(node), Layer: layer, ClearanceNM: mmNM(node.child("connect_pads").child("clearance").number(1)), Polygon: polygon})
		}
	}
	count(keepouts, "keep-out area was left out", "keep-out areas were left out")
	count(plainZones, "copper zone without a net was left out", "copper zones without a net were left out")
	drawings := 0
	for _, node := range root.args() {
		if strings.HasPrefix(node.atom(), "gr_") && node.child("layer").value(1) != "Edge.Cuts" {
			drawings++
		}
	}
	count(drawings, "drawing or text was left out", "drawings and texts were left out")
	attachNativeContracts(&def)
	return &def, notes, nil
}

// kicadImportHole restores a mounting hole or plated cutout that the exporter
// wrote as a footprint.
func kicadImportHole(def *Definition, node *sexpr, id string, at Point, rotation int64) {
	pad := node.child("pad")
	drill := pad.child("drill")
	id = kicadSafeNativeID(id, "hole")
	plated := pad.value(2) == "thru_hole"
	if node.value(1) == "Apteva:"+kicadMountingHole {
		if def.Mechanical == nil {
			def.Mechanical = &MechanicalSpec{Schema: mechanicalSchema, Datum: defaultMechanicalDatum()}
		}
		def.Mechanical.MountingHoles = append(def.Mechanical.MountingHoles, MechanicalHole{ID: id, XNM: at.XNM, YNM: at.YNM, DiameterNM: mmNM(drill.lastNumber()), Plated: plated})
		return
	}
	cutout := BoardCutout{ID: id, Kind: "circle", XNM: at.XNM, YNM: at.YNM, DiameterNM: mmNM(drill.lastNumber()), Plated: true}
	if drill.value(1) == "oval" {
		cutout.Kind, cutout.DiameterNM, cutout.RotationUdeg = "slot", 0, rotation
		cutout.WidthNM, cutout.HeightNM = mmNM(drill.number(2)), mmNM(drill.number(3))
	}
	def.Board.Cutouts = append(def.Board.Cutouts, cutout)
}

// kicadImportPad reads a pad. KiCad gives its angle on the board; the part's
// own angle is taken off.
func kicadImportPad(node *sexpr, footprintAngle float64, allCopper []string) (pad Pad, custom, turned bool) {
	shape := node.value(3)
	switch shape {
	case "rect", "circle", "oval", "roundrect":
	default:
		shape, custom = "rect", true
	}
	at, size, drill := node.child("at"), node.child("size"), node.child("drill")
	paste := false
	layers := []string{}
	for _, layer := range node.child("layers").args() {
		switch {
		case layer.atom() == "*.Cu":
			layers = append([]string(nil), allCopper...)
		case layer.atom() == "F&B.Cu":
			layers = append(layers, "F.Cu", "B.Cu")
		case containsString(allCopper, layer.atom()) && !containsString(layers, layer.atom()):
			layers = append(layers, layer.atom())
		}
		paste = paste || strings.HasSuffix(layer.atom(), ".Paste")
	}
	pad = Pad{Shape: shape, XNM: mmNM(at.number(1)), YNM: -mmNM(at.number(2)), WidthNM: mmNM(size.number(1)), HeightNM: mmNM(size.number(2)), Layers: layers}
	if shape == "roundrect" {
		pad.RoundrectRatio = node.child("roundrect_rratio").number(1)
	}
	pad.SolderMaskExpansionNM = mmNM(node.child("solder_mask_margin").number(1))
	pad.PasteExpansionNM = mmNM(node.child("solder_paste_margin").number(1))
	pad.PasteRatio = node.child("solder_paste_margin_ratio").number(1)
	if drill == nil {
		pad.NoPaste = len(layers) > 0 && !paste
	} else {
		if drill.value(1) == "oval" {
			pad.DrillWidthNM, pad.DrillHeightNM = mmNM(drill.number(2)), mmNM(drill.number(3))
			if pad.DrillHeightNM == 0 {
				pad.DrillHeightNM = pad.DrillWidthNM
			}
		} else {
			pad.DrillNM = mmNM(drill.number(1))
		}
		pad.NonPlated = node.value(2) == "np_thru_hole"
		pad.Plated = !pad.NonPlated
	}
	return pad, custom, turnPad(&pad, at.number(3)-footprintAngle, node.value(1)) != ""
}

type kicadSegment struct {
	net, layer string
	width      int64
	a, b       Point
}

// joinKiCadSegments makes one trace of segments that follow each other, up to
// the next branch. KiCad stores every straight piece on its own.
func joinKiCadSegments(segments []kicadSegment) []Trace {
	type end struct {
		net, layer string
		width      int64
		at         Point
	}
	at := map[end][]int{}
	key := func(s *kicadSegment, p Point) end { return end{s.net, s.layer, s.width, p} }
	for i := range segments {
		s := &segments[i]
		at[key(s, s.a)] = append(at[key(s, s.a)], i)
		if s.b != s.a {
			at[key(s, s.b)] = append(at[key(s, s.b)], i)
		}
	}
	used := make([]bool, len(segments))
	// follow walks from a point as long as exactly one other piece goes on.
	follow := func(s *kicadSegment, from Point, room int) []Point {
		out := []Point{}
		for len(out) < room {
			next := -1
			if list := at[key(s, from)]; len(list) == 2 {
				for _, i := range list {
					if !used[i] {
						next = i
					}
				}
			}
			if next < 0 {
				break
			}
			used[next] = true
			if segments[next].a == from {
				from = segments[next].b
			} else {
				from = segments[next].a
			}
			out = append(out, from)
		}
		return out
	}
	traces := []Trace{}
	for i := range segments {
		if used[i] {
			continue
		}
		used[i] = true
		s := &segments[i]
		ahead := follow(s, s.b, 2_000)
		behind := follow(s, s.a, 2_000)
		points := make([]Point, 0, len(ahead)+len(behind)+2)
		for k := len(behind) - 1; k >= 0; k-- {
			points = append(points, behind[k])
		}
		points = append(append(points, s.a, s.b), ahead...)
		traces = append(traces, Trace{ID: fmt.Sprintf("kicad-trace-%d", len(traces)+1), NetID: s.net, Layer: s.layer, WidthNM: s.width, Points: points})
	}
	return traces
}
