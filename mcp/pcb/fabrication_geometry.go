package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// The checks in this file compare the shapes in the fabrication files with
// the design: position, size and drill tool of every object. They work from
// the design's own numbers and share no geometry code with the writer, so a
// mistake in the writer cannot hide itself.

const (
	fabTolerance  = 1_000.0 // nm; the files are written in whole nanometres
	fabDirections = 16
)

// fabOutline describes a shape by its reach in 16 directions, its area and the
// length of its outline. Two shapes that agree in all of these are the same
// shape at the same place for a fab.
type fabOutline struct {
	reach           [fabDirections]float64
	area, perimeter float64
}

var fabAxes = func() (axes [fabDirections][2]float64) {
	for i := range axes {
		axes[i][1], axes[i][0] = math.Sincos(2 * math.Pi * float64(i) / fabDirections)
	}
	return axes
}()

func (a *fabOutline) same(b *fabOutline) bool {
	for i := range a.reach {
		if math.Abs(a.reach[i]-b.reach[i]) > fabTolerance {
			return false
		}
	}
	return math.Abs(a.perimeter-b.perimeter) <= 10*fabTolerance && math.Abs(a.area-b.area) <= fabTolerance*math.Max(a.perimeter, 1)
}

// fabBox is a rectangle with rounded corners. Circles, slots, trace pieces and
// every pad shape are fabBoxes.
type fabBox struct {
	x, y, angle          float64
	halfW, halfH, corner float64
}

func fabRound(x, y, diameter float64) fabBox {
	return fabBox{x: x, y: y, halfW: diameter / 2, halfH: diameter / 2, corner: diameter / 2}
}

func fabSlot(x0, y0, x1, y1, width float64) fabBox {
	return fabBox{x: (x0 + x1) / 2, y: (y0 + y1) / 2, angle: math.Atan2(y1-y0, x1-x0), halfW: math.Hypot(x1-x0, y1-y0)/2 + width/2, halfH: width / 2, corner: width / 2}
}

func (b fabBox) outline() fabOutline {
	out := fabOutline{
		area:      4*b.halfW*b.halfH - (4-math.Pi)*b.corner*b.corner,
		perimeter: 4*(b.halfW+b.halfH) - 8*b.corner + 2*math.Pi*b.corner,
	}
	for i, axis := range fabAxes {
		a := 2*math.Pi*float64(i)/fabDirections - b.angle
		out.reach[i] = b.x*axis[0] + b.y*axis[1] + (b.halfW-b.corner)*math.Abs(math.Cos(a)) + (b.halfH-b.corner)*math.Abs(math.Sin(a)) + b.corner
	}
	return out
}

// segmentGap is the distance from a line piece to the box, 0 when they touch.
func (b fabBox) segmentGap(x0, y0, x1, y1 float64) float64 {
	sin, cos := math.Sincos(-b.angle)
	turn := func(x, y float64) (float64, float64) {
		x, y = x-b.x, y-b.y
		return x*cos - y*sin, x*sin + y*cos
	}
	ax, ay := turn(x0, y0)
	bx, by := turn(x1, y1)
	w, h := b.halfW-b.corner, b.halfH-b.corner
	// Clip the piece against the core rectangle.
	from, to := 0.0, 1.0
	inside := true
	for _, side := range [4][2]float64{{ax + w, bx - ax}, {w - ax, ax - bx}, {ay + h, by - ay}, {h - ay, ay - by}} {
		start, slope := side[0], side[1]
		switch {
		case slope == 0:
			inside = inside && start >= 0
		case slope > 0:
			from = math.Max(from, -start/slope)
		default:
			to = math.Min(to, -start/slope)
		}
	}
	if inside && from <= to {
		return 0
	}
	// Otherwise the nearest points include an end of the piece or a corner.
	best := math.Min(math.Hypot(math.Max(math.Abs(ax)-w, 0), math.Max(math.Abs(ay)-h, 0)), math.Hypot(math.Max(math.Abs(bx)-w, 0), math.Max(math.Abs(by)-h, 0)))
	dx, dy := bx-ax, by-ay
	length := dx*dx + dy*dy
	for _, corner := range [4][2]float64{{-w, -h}, {w, -h}, {w, h}, {-w, h}} {
		t := 0.0
		if length > 0 {
			t = math.Max(0, math.Min(1, ((corner[0]-ax)*dx+(corner[1]-ay)*dy)/length))
		}
		best = math.Min(best, math.Hypot(ax+t*dx-corner[0], ay+t*dy-corner[1]))
	}
	return math.Max(0, best-b.corner)
}

// fabPath is a drawn path: straight pieces and arcs.
type fabPath struct {
	points [][2]float64
	arcs   map[int]fabArc // by index of the piece's first point
}

type fabArc struct {
	x, y      float64
	clockwise bool
}

func (p *fabPath) arc(from int, x, y float64, clockwise bool) {
	if p.arcs == nil {
		p.arcs = map[int]fabArc{}
	}
	p.arcs[from] = fabArc{x, y, clockwise}
}

func (p *fabPath) outline() fabOutline {
	out := fabOutline{}
	for i := range out.reach {
		out.reach[i] = math.Inf(-1)
	}
	add := func(x, y float64) {
		for i, axis := range fabAxes {
			out.reach[i] = math.Max(out.reach[i], x*axis[0]+y*axis[1])
		}
	}
	for i, a := range p.points {
		add(a[0], a[1])
		if i+1 == len(p.points) {
			// An open end counts as closed by a straight line for the area.
			out.area += (a[0]*p.points[0][1] - p.points[0][0]*a[1]) / 2
			break
		}
		b := p.points[i+1]
		out.area += (a[0]*b[1] - b[0]*a[1]) / 2
		arc, curved := p.arcs[i]
		if !curved {
			out.perimeter += math.Hypot(b[0]-a[0], b[1]-a[1])
			continue
		}
		radius := math.Hypot(a[0]-arc.x, a[1]-arc.y)
		start, end := math.Atan2(a[1]-arc.y, a[0]-arc.x), math.Atan2(b[1]-arc.y, b[0]-arc.x)
		if arc.clockwise {
			start, end = end, start
		}
		sweep := math.Mod(end-start+4*math.Pi, 2*math.Pi)
		if a == b {
			sweep = 2 * math.Pi
		}
		out.perimeter += radius * sweep
		bulge := radius * radius * (sweep - math.Sin(sweep)) / 2
		if arc.clockwise {
			bulge = -bulge
		}
		out.area += bulge
		for k, axis := range fabAxes {
			turn := math.Mod(2*math.Pi*float64(k)/fabDirections-start+4*math.Pi, 2*math.Pi)
			if turn <= sweep {
				out.reach[k] = math.Max(out.reach[k], arc.x*axis[0]+arc.y*axis[1]+radius)
			}
		}
	}
	out.area = math.Abs(out.area)
	return out
}

func (p *fabPath) contains(x, y float64) bool {
	in := false
	for i := range p.points {
		a, b := p.points[i], p.points[(i+1)%len(p.points)]
		if (a[1] > y) != (b[1] > y) && x < a[0]+(y-a[1])/(b[1]-a[1])*(b[0]-a[0]) {
			in = !in
		}
	}
	return in
}

// fabImage is what a Gerber file draws.
type fabImage struct {
	areas   []fabOutline // flashes and regions
	regions map[int]*fabPath
	strokes []fabStroke
	paths   []*fabPath // connected strokes
}

type fabStroke struct {
	x0, y0, x1, y1, width float64
	arc                   bool
}

type fabWanted struct {
	outline fabOutline
	name    string
}

// matchFabShapes pairs the wanted shapes with those in a file. It returns the
// file index of every wanted shape (-1: not there) and the file shapes left.
func matchFabShapes(wanted []fabWanted, actual []fabOutline) (found []int, extra []int) {
	const cell = 100 * fabTolerance
	type key [2]int64
	at := func(o *fabOutline) (float64, float64) {
		return o.reach[0] / cell, o.reach[fabDirections/4] / cell
	}
	index := map[key][]int{}
	for i := range actual {
		x, y := at(&actual[i])
		k := key{int64(math.Floor(x)), int64(math.Floor(y))}
		index[k] = append(index[k], i)
	}
	used := make([]bool, len(actual))
	found = make([]int, len(wanted))
	for w := range wanted {
		found[w] = -1
		x, y := at(&wanted[w].outline)
		for kx := int64(math.Floor(x - 0.02)); kx <= int64(math.Floor(x+0.02)) && found[w] < 0; kx++ {
			for ky := int64(math.Floor(y - 0.02)); ky <= int64(math.Floor(y+0.02)) && found[w] < 0; ky++ {
				for _, i := range index[key{kx, ky}] {
					if !used[i] && wanted[w].outline.same(&actual[i]) {
						used[i], found[w] = true, i
						break
					}
				}
			}
		}
	}
	for i, u := range used {
		if !u {
			extra = append(extra, i)
		}
	}
	return found, extra
}

// ---- what the design asks for

type fabObject struct {
	box  fabBox
	name string
	net  string
	hole bool
}

type fabDesign struct {
	def     *Definition
	order   map[string]int // copper layer -> position in the stack
	pinNets map[string]string
}

func newFabDesign(def *Definition) *fabDesign {
	d := &fabDesign{def: def, order: map[string]int{}, pinNets: map[string]string{}}
	stack := []Layer{}
	for _, layer := range def.Board.Layers {
		if layer.Kind == "copper" {
			stack = append(stack, layer)
		}
	}
	sort.SliceStable(stack, func(i, j int) bool { return stack[i].Order < stack[j].Order })
	for i, layer := range stack {
		d.order[layer.ID] = i
	}
	for _, net := range def.Nets {
		for _, node := range net.Nodes {
			d.pinNets[node.ComponentID+"\x00"+node.PinID] = net.ID
		}
	}
	return d
}

// place puts a point of a footprint on the board.
func (d *fabDesign) place(c *Component, x, y float64) (float64, float64, float64) {
	angle := float64(c.Position.RotationUdeg) / 1e6 / 180 * math.Pi
	sin, cos := math.Sincos(angle)
	return float64(c.Position.XNM) + cos*x - sin*y, float64(c.Position.YNM) + sin*x + cos*y, angle
}

// padBox is a pad grown by gx and gy on each side. ok is false when nothing
// is left of it.
func (d *fabDesign) padBox(c *Component, pad *Pad, gx, gy float64) (fabBox, bool) {
	x, y, angle := d.place(c, float64(pad.XNM), float64(pad.YNM))
	w, h := float64(pad.WidthNM), float64(pad.HeightNM)
	short := math.Min(w, h)
	corner := 0.0
	switch strings.ToLower(strings.TrimSpace(pad.Shape)) {
	case "circle":
		diameter := short + 2*math.Min(gx, gy)
		return fabRound(x, y, diameter), diameter > 0
	case "oval":
		corner = math.Min(w/2+gx, h/2+gy)
	case "roundrect":
		ratio := pad.RoundrectRatio
		if ratio <= 0 {
			ratio = 0.25
		}
		corner = math.Max(0, short*math.Min(ratio, 0.5)+math.Min(gx, gy))
	}
	box := fabBox{x: x, y: y, angle: angle, halfW: w/2 + gx, halfH: h/2 + gy}
	box.corner = math.Min(corner, math.Min(box.halfW, box.halfH))
	return box, box.halfW > 0 && box.halfH > 0
}

func (d *fabDesign) eachPad(visit func(c *Component, pad *Pad, name string)) {
	for i := range d.def.Components {
		c := &d.def.Components[i]
		for k := range c.Pads {
			visit(c, &c.Pads[k], "pad "+c.Designator+"."+c.Pads[k].ID)
		}
	}
}

func fabHasLayer(pad *Pad, layer string) bool {
	for _, id := range pad.Layers {
		if id == layer {
			return true
		}
	}
	return false
}

// padHole is the drill of a pad: round, or a slot along the longer side.
func (d *fabDesign) padHole(c *Component, pad *Pad) (fabBox, bool) {
	x, y, angle := d.place(c, float64(pad.XNM), float64(pad.YNM))
	if w, h := float64(pad.DrillWidthNM), float64(pad.DrillHeightNM); w > 0 && h > 0 {
		return fabBox{x: x, y: y, angle: angle, halfW: w / 2, halfH: h / 2, corner: math.Min(w, h) / 2}, true
	}
	return fabRound(x, y, float64(pad.DrillNM)), pad.DrillNM > 0
}

func (d *fabDesign) viaOn(via *Via, layer string) bool {
	from, okFrom := d.order[via.FromLayer]
	to, okTo := d.order[via.ToLayer]
	at, ok := d.order[layer]
	return okFrom && okTo && ok && at >= min(from, to) && at <= max(from, to)
}

// copper lists pads and vias, and trace pieces, on one layer.
func (d *fabDesign) copper(layer string) (lands, traces []fabObject) {
	d.eachPad(func(c *Component, pad *Pad, name string) {
		hole, drilled := d.padHole(c, pad)
		through := drilled && !pad.NonPlated
		bare := pad.NonPlated && drilled && float64(min64(pad.WidthNM, pad.HeightNM)) <= 2*math.Min(hole.halfW, hole.halfH)
		if bare || !through && !fabHasLayer(pad, layer) {
			return
		}
		if box, ok := d.padBox(c, pad, 0, 0); ok {
			lands = append(lands, fabObject{box: box, name: name, net: d.pinNets[c.ID+"\x00"+pad.PinID]})
		}
	})
	for i := range d.def.Vias {
		if via := &d.def.Vias[i]; via.DiameterNM > 0 && d.viaOn(via, layer) {
			lands = append(lands, fabObject{box: fabRound(float64(via.XNM), float64(via.YNM), float64(via.DiameterNM)), name: "via " + via.ID, net: via.NetID})
		}
	}
	for _, trace := range d.def.Traces {
		if trace.Layer != layer || trace.WidthNM <= 0 {
			continue
		}
		for i := 1; i < len(trace.Points); i++ {
			a, b := trace.Points[i-1], trace.Points[i]
			traces = append(traces, fabObject{box: fabSlot(float64(a.XNM), float64(a.YNM), float64(b.XNM), float64(b.YNM), float64(trace.WidthNM)), name: "trace " + trace.ID, net: trace.NetID})
		}
	}
	return lands, traces
}

func (d *fabDesign) maskOpenings(layer string) []fabObject {
	out := []fabObject{}
	board := float64(d.def.Rules.SolderMaskExpansionNM)
	if board <= 0 {
		board = 50_000
	}
	d.eachPad(func(c *Component, pad *Pad, name string) {
		if !fabHasLayer(pad, layer) {
			return
		}
		grow := board
		if pad.SolderMaskExpansionNM != 0 {
			grow = float64(pad.SolderMaskExpansionNM)
		}
		if box, ok := d.padBox(c, pad, grow, grow); ok {
			out = append(out, fabObject{box: box, name: name})
		}
	})
	if d.def.Rules.UntentedVias {
		for i := range d.def.Vias {
			if via := &d.def.Vias[i]; d.viaOn(via, layer) {
				out = append(out, fabObject{box: fabRound(float64(via.XNM), float64(via.YNM), float64(via.DiameterNM)+2*board), name: "via " + via.ID})
			}
		}
	}
	if d.def.Mechanical != nil {
		for _, hole := range d.def.Mechanical.MountingHoles {
			if hole.DiameterNM > 0 {
				out = append(out, fabObject{box: fabRound(float64(hole.XNM), float64(hole.YNM), float64(hole.DiameterNM)+2*board), name: "mounting hole " + hole.ID})
			}
		}
	}
	return out
}

func (d *fabDesign) pasteApertures(layer string) []fabObject {
	out := []fabObject{}
	d.eachPad(func(c *Component, pad *Pad, name string) {
		if pad.NoPaste || pad.DrillNM > 0 || pad.DrillWidthNM > 0 || pad.DrillHeightNM > 0 || !fabHasLayer(pad, layer) {
			return
		}
		grow := func(size int64) float64 { return float64(pad.PasteExpansionNM) + pad.PasteRatio*float64(size) }
		if box, ok := d.padBox(c, pad, grow(pad.WidthNM), grow(pad.HeightNM)); ok {
			out = append(out, fabObject{box: box, name: name})
		}
	})
	return out
}

// drills lists the holes of the plated or the non-plated program.
func (d *fabDesign) drills(plated bool) []fabObject {
	out := []fabObject{}
	d.eachPad(func(c *Component, pad *Pad, name string) {
		if box, ok := d.padHole(c, pad); ok && plated != pad.NonPlated {
			out = append(out, fabObject{box: box, name: "hole of " + name, net: d.pinNets[c.ID+"\x00"+pad.PinID], hole: true})
		}
	})
	if plated {
		for _, via := range d.def.Vias {
			if via.DrillNM > 0 {
				out = append(out, fabObject{box: fabRound(float64(via.XNM), float64(via.YNM), float64(via.DrillNM)), name: "hole of via " + via.ID, net: via.NetID, hole: true})
			}
		}
	}
	if d.def.Mechanical != nil {
		for _, hole := range d.def.Mechanical.MountingHoles {
			if hole.DiameterNM > 0 && hole.Plated == plated {
				out = append(out, fabObject{box: fabRound(float64(hole.XNM), float64(hole.YNM), float64(hole.DiameterNM)), name: "mounting hole " + hole.ID, hole: true})
			}
		}
	}
	for i := range d.def.Board.Cutouts {
		cutout := &d.def.Board.Cutouts[i]
		if box, ok := fabCutoutBox(cutout); ok && cutout.Plated && plated {
			out = append(out, fabObject{box: box, name: "plated cutout " + cutout.ID, hole: true})
		}
	}
	return out
}

// fabCutoutBox is a round or slotted cutout.
func fabCutoutBox(cutout *BoardCutout) (fabBox, bool) {
	x, y := float64(cutout.XNM), float64(cutout.YNM)
	switch cutout.Kind {
	case "polygon":
		return fabBox{}, false
	case "slot":
		w, h := float64(cutout.WidthNM), float64(cutout.HeightNM)
		return fabBox{x: x, y: y, angle: float64(cutout.RotationUdeg) / 1e6 / 180 * math.Pi, halfW: w / 2, halfH: h / 2, corner: math.Min(w, h) / 2}, math.Min(w, h) > 0
	}
	return fabRound(x, y, float64(cutout.DiameterNM)), cutout.DiameterNM > 0
}

func fabPolygon(points []Point) *fabPath {
	path := &fabPath{}
	for _, p := range points {
		path.points = append(path.points, [2]float64{float64(p.XNM), float64(p.YNM)})
	}
	if len(points) > 0 {
		path.points = append(path.points, path.points[0])
	}
	return path
}

// edges lists the milled outlines. A panel gives its own outline, because it
// adds rails and tabs.
func (d *fabDesign) edges(expect fabVerifyExpect) []fabWanted {
	out := []fabWanted{}
	if expect.Edges != nil {
		for i, c := range expect.Edges {
			path := &fabPath{points: [][2]float64{{float64(c.Start.XNM), float64(c.Start.YNM)}}}
			for k, seg := range c.Segs {
				if seg.Arc {
					path.arc(k, float64(seg.Center.XNM), float64(seg.Center.YNM), seg.CW)
				}
				path.points = append(path.points, [2]float64{float64(seg.End.XNM), float64(seg.End.YNM)})
			}
			out = append(out, fabWanted{path.outline(), fmt.Sprintf("panel outline %d", i+1)})
		}
		return out
	}
	board := d.def.Board
	if len(board.Outline) >= 3 {
		out = append(out, fabWanted{fabPolygon(board.Outline).outline(), "board outline"})
	} else {
		w, h := float64(board.WidthNM)/2, float64(board.HeightNM)/2
		out = append(out, fabWanted{fabBox{x: w, y: h, halfW: w, halfH: h, corner: math.Max(0, math.Min(float64(board.CornerRadiusNM), math.Min(w, h)))}.outline(), "board outline"})
	}
	for i := range board.Cutouts {
		cutout := &board.Cutouts[i]
		if box, ok := fabCutoutBox(cutout); ok && !cutout.Plated {
			out = append(out, fabWanted{box.outline(), "cutout " + cutout.ID})
		} else if cutout.Kind == "polygon" {
			out = append(out, fabWanted{fabPolygon(cutout.Polygon).outline(), "cutout " + cutout.ID})
		}
	}
	return out
}

// ---- comparison

type fabReporter func(code, message string, ids ...string)

func wantedFrom(objects []fabObject) []fabWanted {
	out := make([]fabWanted, len(objects))
	for i := range objects {
		out[i] = fabWanted{objects[i].box.outline(), objects[i].name}
	}
	return out
}

// compareFabShapes reports what is missing, moved or resized, and what the
// design does not have. It returns the pairing for further checks.
func compareFabShapes(add fabReporter, code, path string, wanted []fabWanted, actual []fabOutline) []int {
	found, extra := matchFabShapes(wanted, actual)
	names, seen := []string{}, map[string]bool{}
	for i, at := range found {
		if at < 0 && !seen[wanted[i].name] {
			seen[wanted[i].name] = true
			names = append(names, wanted[i].name)
		}
	}
	if len(names) > 0 {
		shown := strings.Join(names[:min(len(names), 5)], ", ")
		if len(names) > 5 {
			shown += fmt.Sprintf(" and %d more", len(names)-5)
		}
		add(code, fmt.Sprintf("%s does not have these at the designed place and size: %s. Create the fabrication files again before ordering", path, shown), path)
	}
	if len(extra) > 0 {
		o := actual[extra[0]]
		x, y := (o.reach[0]-o.reach[fabDirections/2])/2e6, (o.reach[fabDirections/4]-o.reach[3*fabDirections/4])/2e6
		add(code, fmt.Sprintf("%s has %d shapes that the design does not have, the first at %.3f, %.3f mm. Create the fabrication files again before ordering", path, len(extra), x, y), path)
	}
	return found
}

func verifyFabGeometry(def *Definition, images map[string]*fabImage, drills map[string][]fabBox, expect fabVerifyExpect, add fabReporter) {
	design := newFabDesign(def)
	fills := expect.Fills
	if fills == nil {
		fills = zoneFills(def)
	}
	layers := make([]string, 0, len(design.order))
	for layer := range design.order {
		layers = append(layers, layer)
	}
	sort.Slice(layers, func(i, j int) bool { return design.order[layers[i]] < design.order[layers[j]] })
	outlines := func(boxes []fabBox) []fabOutline {
		out := make([]fabOutline, len(boxes))
		for i := range boxes {
			out[i] = boxes[i].outline()
		}
		return out
	}
	holes := append(design.drills(true), design.drills(false)...)
	for index, layer := range layers {
		path := "gerbers/" + strings.NewReplacer(".", "_", "/", "_", " ", "_").Replace(layer) + ".gbr"
		image := images[path]
		if image == nil {
			continue
		}
		lands, traces := design.copper(layer)
		wanted := wantedFrom(lands)
		pourNets := []string{}
		for _, fill := range fills {
			if fill.Layer != layer {
				continue
			}
			for i := range fill.Islands {
				wanted = append(wanted, fabWanted{fabPolygon(fill.Islands[i].path()).outline(), "pour " + fill.ZoneID})
				pourNets = append(pourNets, fill.NetID)
			}
		}
		found := compareFabShapes(add, "FAB_COPPER_GEOMETRY", path, wanted, image.areas)
		strokes := make([]fabOutline, 0, len(image.strokes))
		for _, s := range image.strokes {
			strokes = append(strokes, fabSlot(s.x0, s.y0, s.x1, s.y1, s.width).outline())
		}
		compareFabShapes(add, "FAB_COPPER_GEOMETRY", path, wantedFrom(traces), strokes)
		if expect.Fills == nil { // a panel has no nets; its pours were checked on the single board
			foreign := append(append(append([]fabObject{}, lands...), traces...), holes...)
			for i, net := range pourNets {
				if at := found[len(lands)+i]; at >= 0 {
					design.checkPour(add, path, image.regions[at], net, foreign)
				}
			}
		}
		side := ""
		if index == 0 {
			side = "F"
		} else if index == len(layers)-1 {
			side = "B"
		}
		if image := images["gerbers/"+side+"_Mask.gbr"]; side != "" && image != nil {
			compareFabShapes(add, "FAB_MASK_GEOMETRY", "gerbers/"+side+"_Mask.gbr", wantedFrom(design.maskOpenings(layer)), image.areas)
		}
		if image := images["gerbers/"+side+"_Paste.gbr"]; side != "" && image != nil {
			compareFabShapes(add, "FAB_PASTE_GEOMETRY", "gerbers/"+side+"_Paste.gbr", wantedFrom(design.pasteApertures(layer)), image.areas)
		}
	}
	for _, side := range []string{"F", "B"} {
		if image := images["gerbers/"+side+"_SilkS.gbr"]; image != nil {
			copper := layers[:min(1, len(layers))]
			if side == "B" {
				copper = layers[max(0, len(layers)-1):]
			}
			design.checkSilk(add, "gerbers/"+side+"_SilkS.gbr", image, side == "B", copper)
		}
	}
	if boxes, ok := drills[pthDrillPath]; ok {
		compareFabShapes(add, "FAB_DRILL_GEOMETRY", pthDrillPath, wantedFrom(design.drills(true)), outlines(boxes))
	}
	if boxes, ok := drills[npthDrillPath]; ok {
		compareFabShapes(add, "FAB_DRILL_GEOMETRY", npthDrillPath, wantedFrom(design.drills(false)), outlines(boxes))
	}
	if image := images["gerbers/Edge_Cuts.gbr"]; image != nil {
		actual := []fabOutline{}
		for _, path := range image.paths {
			actual = append(actual, path.outline())
		}
		compareFabShapes(add, "FAB_OUTLINE_GEOMETRY", "gerbers/Edge_Cuts.gbr", design.edges(expect), actual)
	}
}

// checkSilk wants the outline of every part, and no other ink on the solder.
func (d *fabDesign) checkSilk(add fabReporter, path string, image *fabImage, back bool, copper []string) {
	outlines := []fabObject{}
	for i := range d.def.Components {
		c := &d.def.Components[i]
		if (c.Position.Side == "back") != back || strings.HasPrefix(c.Footprint, "Fiducial") {
			continue
		}
		body := componentBody(*c)
		x, y, angle := d.place(c, float64(body.OffsetXNM), float64(body.OffsetYNM))
		sin, cos := math.Sincos(angle)
		w, h := float64(body.WidthNM)/2, float64(body.HeightNM)/2
		corner := func(sx, sy float64) (float64, float64) {
			return x + sx*w*cos - sy*h*sin, y + sx*w*sin + sy*h*cos
		}
		for _, edge := range [4][4]float64{{-1, -1, 1, -1}, {1, -1, 1, 1}, {1, 1, -1, 1}, {-1, 1, -1, -1}} {
			x0, y0 := corner(edge[0], edge[1])
			x1, y1 := corner(edge[2], edge[3])
			outlines = append(outlines, fabObject{box: fabSlot(x0, y0, x1, y1, 150_000), name: "outline of " + c.Designator})
		}
	}
	strokes := make([]fabOutline, len(image.strokes))
	for i, s := range image.strokes {
		strokes[i] = fabSlot(s.x0, s.y0, s.x1, s.y1, s.width).outline()
	}
	found, extra := matchFabShapes(wantedFrom(outlines), strokes)
	for i, at := range found {
		if at < 0 {
			add("FAB_SILKSCREEN_GEOMETRY", fmt.Sprintf("%s does not have the %s at the designed place. Create the fabrication files again before ordering", path, outlines[i].name), path)
			return
		}
	}
	openings := []fabObject{}
	for _, layer := range copper {
		openings = append(openings, d.maskOpenings(layer)...)
	}
	for _, i := range extra {
		s := image.strokes[i]
		for k := range openings {
			box := &openings[k].box
			if r := math.Hypot(box.halfW, box.halfH) + s.width; math.Min(s.x0, s.x1) > box.x+r || math.Max(s.x0, s.x1) < box.x-r || math.Min(s.y0, s.y1) > box.y+r || math.Max(s.y0, s.y1) < box.y-r {
				continue
			}
			if box.segmentGap(s.x0, s.y0, s.x1, s.y1) < s.width/2 {
				add("FAB_SILKSCREEN_GEOMETRY", fmt.Sprintf("%s has text on %s. Create the fabrication files again before ordering", path, openings[k].name), path)
				return
			}
		}
	}
}

// checkPour measures the pour that is in the file against every object of
// another net and every hole that is not its own.
func (d *fabDesign) checkPour(add fabReporter, path string, pour *fabPath, net string, objects []fabObject) {
	if pour == nil {
		return
	}
	const cell = 2_000_000.0
	grid := map[[2]int][]int{}
	need := func(o *fabObject) float64 {
		if o.hole {
			return float64(d.def.Rules.MinCopperToHoleNM) - 2*fabTolerance
		}
		return float64(d.def.Rules.MinClearanceNM) - 2*fabTolerance
	}
	report := func(o *fabObject, gap float64) {
		add("FAB_POUR_CLEARANCE", fmt.Sprintf("In %s the pour of net %s is %.3f mm from %s. Create the fabrication files again before ordering", path, net, gap/1e6, o.name), path)
	}
	bad := make([]bool, len(objects))
	for i := range objects {
		o := &objects[i]
		if o.net == net && net != "" {
			bad[i] = true // own net: not measured
			continue
		}
		if pour.contains(o.box.x, o.box.y) {
			bad[i] = true
			report(o, 0)
			continue
		}
		r := math.Hypot(o.box.halfW, o.box.halfH) + math.Max(0, need(o))
		for x := int(math.Floor((o.box.x - r) / cell)); x <= int(math.Floor((o.box.x+r)/cell)); x++ {
			for y := int(math.Floor((o.box.y - r) / cell)); y <= int(math.Floor((o.box.y+r)/cell)); y++ {
				grid[[2]int{x, y}] = append(grid[[2]int{x, y}], i)
			}
		}
	}
	for i := 1; i < len(pour.points); i++ {
		a, b := pour.points[i-1], pour.points[i]
		for x := int(math.Floor(math.Min(a[0], b[0]) / cell)); x <= int(math.Floor(math.Max(a[0], b[0])/cell)); x++ {
			for y := int(math.Floor(math.Min(a[1], b[1]) / cell)); y <= int(math.Floor(math.Max(a[1], b[1])/cell)); y++ {
				for _, k := range grid[[2]int{x, y}] {
					if bad[k] {
						continue
					}
					if gap := objects[k].box.segmentGap(a[0], a[1], b[0], b[1]); gap < need(&objects[k]) {
						bad[k] = true
						report(&objects[k], gap)
					}
				}
			}
		}
	}
}
