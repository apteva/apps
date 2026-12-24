package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// copperShape is a convex core (point, segment or polygon) grown by radius:
// every pad, via and trace segment has this form, so distances are exact.
type copperShape struct {
	core                   []Point
	radius                 float64
	minX, minY, maxX, maxY float64
}

func newCopperShape(radius float64, core ...Point) copperShape {
	s := copperShape{core: core, radius: radius, minX: math.MaxFloat64, minY: math.MaxFloat64, maxX: -math.MaxFloat64, maxY: -math.MaxFloat64}
	for _, p := range core {
		s.minX, s.maxX = math.Min(s.minX, float64(p.XNM)-radius), math.Max(s.maxX, float64(p.XNM)+radius)
		s.minY, s.maxY = math.Min(s.minY, float64(p.YNM)-radius), math.Max(s.maxY, float64(p.YNM)+radius)
	}
	return s
}

func (s *copperShape) boxGap(o *copperShape) float64 {
	return math.Max(math.Max(o.minX-s.maxX, s.minX-o.maxX), math.Max(o.minY-s.maxY, s.minY-o.maxY))
}

// distance is the edge-to-edge gap; overlapping shapes give 0 or less.
func (s *copperShape) distance(o *copperShape) float64 {
	return coreDistance(s.core, o.core) - s.radius - o.radius
}

func coreDistance(a, b []Point) float64 {
	if len(a) == 1 && len(b) == 1 {
		return pointDistance(a[0], b[0])
	}
	if len(a) > 2 && pointInPolygon(b[0], a) || len(b) > 2 && pointInPolygon(a[0], b) {
		return 0
	}
	best := math.MaxFloat64
	coreEdges(a, func(p, q Point) {
		coreEdges(b, func(r, s Point) { best = math.Min(best, segmentDistance(p, q, r, s)) })
	})
	return best
}

func coreEdges(core []Point, visit func(p, q Point)) {
	switch len(core) {
	case 0:
	case 1:
		visit(core[0], core[0])
	case 2:
		visit(core[0], core[1])
	default:
		for i, p := range core {
			visit(p, core[(i+1)%len(core)])
		}
	}
}

// padShape is the exact copper of a pad in board coordinates.
func padShape(component Component, pad Pad) copperShape {
	w, h := pad.WidthNM, pad.HeightNM
	radius := padCornerRadius(pad)
	if padShapeName(pad) == "circle" {
		w = min64(w, h)
		h, radius = w, w/2
	}
	dx, dy := max64(0, w/2-radius), max64(0, h/2-radius)
	local := []Point{{XNM: -dx, YNM: -dy}, {XNM: dx, YNM: -dy}, {XNM: dx, YNM: dy}, {XNM: -dx, YNM: dy}}
	if dx == 0 && dy == 0 {
		local = local[:1]
	} else if dx == 0 || dy == 0 {
		local = []Point{{XNM: -dx, YNM: -dy}, {XNM: dx, YNM: dy}}
	}
	core := make([]Point, len(local))
	for i, p := range local {
		core[i] = placePad(component, Pad{XNM: pad.XNM + p.XNM, YNM: pad.YNM + p.YNM}).Center
	}
	return newCopperShape(float64(radius), core...)
}

const (
	copperPad = iota
	copperVia
	copperTrace
)

// copperItem is one piece of native copper. Plated holes run through the
// whole board, so a plated pad or via has copper on every copper layer.
type copperItem struct {
	kind      int
	index     int // into the model's pads, or the definition's vias or traces
	net       string
	id        string
	name      string
	layers    uint64
	clearance int64 // net-class clearance, 0 when the class sets none
	class     string
	shapes    []copperShape
	box       copperShape
	conductor bool // false for non-plated pads: they join nothing
	thermal   bool // plated hole pad: connects to its own pour by spokes
}

// boardHole is one drilled hole or slot.
type boardHole struct {
	shape  copperShape
	plated bool
	net    string
	kind   string // pad, via, mounting hole, cutout
	id     string
	name   string
	pin    string // component:pin for pads, so coincident lands of one pin match
}

// copperModel is the one description of the board's copper that DRC,
// connectivity, pour filling and the writers share.
type copperModel struct {
	def        *Definition
	layers     []Layer
	layerBit   map[string]uint64
	pads       []*placedPad
	items      []*copperItem
	holes      []boardHole
	outline    []Point
	cutouts    [][]Point
	cutoutIDs  []string
	classes    map[string]*NetClass
	padItem    []*copperItem
	fills      []zoneFill
	zoneTouch  [][][]*copperItem // per zone, per island
	fillsReady bool
	joins      [][4]int
	byNet      map[string][]*copperItem
}

func isPlatedHolePad(pad Pad) bool {
	return !pad.NonPlated && (pad.DrillNM > 0 || pad.DrillWidthNM > 0 && pad.DrillHeightNM > 0)
}

// padHasNoCopper marks non-plated pads whose hole removes all their copper.
func padHasNoCopper(pad Pad) bool {
	return pad.NonPlated && min64(pad.WidthNM, pad.HeightNM) <= max64(pad.DrillNM, min64(pad.DrillWidthNM, pad.DrillHeightNM))
}

// padOnLayer reports whether the pad has copper on a copper layer. A plated
// barrel passes every layer, whatever layers the pad declares.
func padOnLayer(pad Pad, layerID string) bool {
	if padHasNoCopper(pad) {
		return false
	}
	return isPlatedHolePad(pad) || containsString(pad.Layers, layerID)
}

func holeShape(f drillFeature) copperShape {
	if f.Slot {
		return newCopperShape(float64(f.Diameter)/2, f.Start, f.End)
	}
	return newCopperShape(float64(f.Diameter)/2, f.Start)
}

func newCopperModel(def *Definition) *copperModel {
	def = withFabProfile(def)
	m := &copperModel{def: def, layers: copperLayers(def), layerBit: map[string]uint64{}, classes: map[string]*NetClass{}}
	all := uint64(0)
	for i, layer := range m.layers {
		if i < 64 {
			m.layerBit[layer.ID] = 1 << uint(i)
			all |= 1 << uint(i)
		}
	}
	for i := range def.NetClasses {
		for _, netID := range def.NetClasses[i].NetIDs {
			if m.classes[netID] == nil {
				m.classes[netID] = &def.NetClasses[i]
			}
		}
	}
	m.pads = routingPads(def)
	m.padItem = make([]*copperItem, len(m.pads))
	names := map[string]string{}
	add := func(item *copperItem) {
		item.box = item.shapes[0]
		for _, s := range item.shapes[1:] {
			item.box.minX, item.box.maxX = math.Min(item.box.minX, s.minX), math.Max(item.box.maxX, s.maxX)
			item.box.minY, item.box.maxY = math.Min(item.box.minY, s.minY), math.Max(item.box.maxY, s.maxY)
		}
		if class := m.classes[item.net]; class != nil && item.net != "" {
			item.clearance, item.class = class.ClearanceNM, class.ID
		}
		m.items = append(m.items, item)
	}
	pi := 0
	for _, component := range def.Components {
		label := component.Designator
		if label == "" {
			label = component.ID
		}
		names[component.ID] = label
		for _, pad := range component.Pads {
			placed := m.pads[pi]
			id, name := component.ID+":"+pad.ID, "pad "+label+"."+pad.ID
			if feature, ok := padDrillFeature(component, pad); ok {
				m.holes = append(m.holes, boardHole{shape: holeShape(feature), plated: !pad.NonPlated, net: placed.NetID, kind: "pad", id: id, name: name, pin: component.ID + ":" + pad.PinID})
			}
			if !padHasNoCopper(pad) && pad.WidthNM > 0 && pad.HeightNM > 0 {
				item := &copperItem{kind: copperPad, index: pi, net: placed.NetID, id: id, name: name, conductor: !pad.NonPlated, thermal: isPlatedHolePad(pad), shapes: []copperShape{padShape(component, pad)}}
				for _, layer := range m.layers {
					if padOnLayer(pad, layer.ID) {
						item.layers |= m.layerBit[layer.ID]
					}
				}
				add(item)
				m.padItem[pi] = item
			}
			pi++
		}
	}
	for i, via := range def.Vias {
		at := Point{XNM: via.XNM, YNM: via.YNM}
		if via.DrillNM > 0 {
			m.holes = append(m.holes, boardHole{shape: newCopperShape(float64(via.DrillNM)/2, at), plated: true, net: via.NetID, kind: "via", id: via.ID, name: "via " + via.ID})
		}
		if via.DiameterNM > 0 {
			add(&copperItem{kind: copperVia, index: i, net: via.NetID, id: via.ID, name: "via " + via.ID, layers: all, conductor: true, shapes: []copperShape{newCopperShape(float64(via.DiameterNM)/2, at)}})
		}
	}
	for i, trace := range def.Traces {
		if len(trace.Points) < 2 || trace.WidthNM <= 0 {
			continue
		}
		item := &copperItem{kind: copperTrace, index: i, net: trace.NetID, id: trace.ID, name: "trace " + trace.ID, layers: m.layerBit[trace.Layer], conductor: true}
		for k := 1; k < len(trace.Points); k++ {
			item.shapes = append(item.shapes, newCopperShape(float64(trace.WidthNM)/2, trace.Points[k-1], trace.Points[k]))
		}
		add(item)
	}
	if def.Mechanical != nil {
		for _, hole := range def.Mechanical.MountingHoles {
			if hole.DiameterNM > 0 {
				m.holes = append(m.holes, boardHole{shape: newCopperShape(float64(hole.DiameterNM)/2, Point{XNM: hole.XNM, YNM: hole.YNM}), plated: hole.Plated, kind: "mounting hole", id: hole.ID, name: "mounting hole " + hole.ID})
			}
		}
	}
	for _, cutout := range def.Board.Cutouts {
		if feature, ok := cutoutDrillFeature(cutout); ok {
			m.holes = append(m.holes, boardHole{shape: holeShape(feature), plated: true, kind: "cutout", id: cutout.ID, name: "cutout " + cutout.ID})
			continue
		}
		if polygon := boardCutoutContour(cutout); len(polygon) >= 3 {
			m.cutouts = append(m.cutouts, polygon)
			m.cutoutIDs = append(m.cutoutIDs, cutout.ID)
		}
	}
	m.outline = boardEdgeContour(def.Board).polygon()
	return m
}

// clearance is the copper gap two items need: the board rule, or a larger
// net-class clearance of either net.
func (m *copperModel) clearance(a, b *copperItem) (int64, string) {
	need, source := m.def.Rules.MinClearanceNM, "the board rule"
	if a.clearance > need {
		need, source = a.clearance, "net class "+a.class
	}
	if b.clearance > need {
		need, source = b.clearance, "net class "+b.class
	}
	return need, source
}

// sweepShapes calls visit for every pair whose boxes are closer than gap.
// The order of visits is deterministic.
func sweepBoxes(n int, box func(int) *copperShape, gap float64, visit func(i, j int)) {
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool { return box(order[i]).minX < box(order[j]).minX })
	for i, a := range order {
		ba := box(a)
		for _, b := range order[i+1:] {
			bb := box(b)
			if bb.minX-ba.maxX >= gap {
				break
			}
			if bb.minY-ba.maxY >= gap || ba.minY-bb.maxY >= gap {
				continue
			}
			visit(min(a, b), max(a, b))
		}
	}
}

func (m *copperModel) itemDistance(a, b *copperItem, limit float64) float64 {
	best := math.MaxFloat64
	for i := range a.shapes {
		sa := &a.shapes[i]
		if sa.boxGap(&b.box) >= limit {
			continue
		}
		for j := range b.shapes {
			if sb := &b.shapes[j]; sa.boxGap(sb) < limit {
				best = math.Min(best, sa.distance(sb))
			}
		}
	}
	return best
}

// boardOffset is the smallest distance from a shape to the board profile
// (outline and milled cutouts); 0 or less when it reaches or crosses it. The
// name says which edge is nearest.
func (m *copperModel) edgeDistance(s *copperShape) (float64, string) {
	best, name := math.MaxFloat64, ""
	try := func(polygon []Point, wantInside bool, label string) {
		if len(polygon) < 3 {
			return
		}
		distance := math.MaxFloat64
		if pointInPolygon(s.core[0], polygon) != wantInside {
			distance = 0
		}
		coreEdges(s.core, func(p, q Point) {
			for i, a := range polygon {
				if distance > 0 {
					distance = math.Min(distance, segmentDistance(p, q, a, polygon[(i+1)%len(polygon)]))
				}
			}
		})
		if distance-s.radius < best {
			best, name = distance-s.radius, label
		}
	}
	try(m.outline, true, "the board edge")
	for i, cutout := range m.cutouts {
		try(cutout, false, "cutout "+m.cutoutIDs[i])
	}
	return best, name
}

func mmText(nm float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.3f", math.Max(0, nm)/1e6), "0"), ".") + " mm"
}
