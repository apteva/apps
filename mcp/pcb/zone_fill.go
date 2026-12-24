package main

import (
	"math"
	"sort"
	"sync"
)

// Pour filling. A zone polygon is only the area the designer asked for; the
// copper that is really made is computed here once and used by DRC,
// connectivity, the Gerber writer, the SVG preview and the KiCad export.
//
// The fill is the zone minus everything it must stay clear of, opened by the
// minimum trace width: all distances are first taken half that width too
// large, then the result is grown back by it. Nothing thinner than a trace
// survives, so pieces joined in the fill are joined on the board.

const (
	// thermalGapNM and thermalSpokeNM shape the relief around plated holes on
	// their own pour, so the pin can be soldered. SMD pads and vias are solid.
	thermalGapNM   = int64(250_000)
	thermalSpokeNM = int64(500_000)
	// fillMarginNM covers rounding, so checks never see a gap a few
	// nanometres short.
	fillMarginNM = 2_000
)

// fillIsland is one connected piece of pour copper: an outer outline
// (counter-clockwise) and holes (clockwise).
type fillIsland struct {
	Outer []Point
	Holes [][]Point
	index *islandIndex
}

type zoneFill struct {
	ZoneID, NetID, Layer string
	Islands              []fillIsland
	// Dropped counts pieces with no pad, via or trace of the net on them.
	// They would be floating copper, so they are not made.
	Dropped int
}

const (
	fillZone = iota
	fillBoard
	fillHard
	fillThermal
	fillSpoke
)

// zoneFills computes the copper of every zone, in zone order.
func zoneFills(def *Definition) []zoneFill { return newCopperModel(def).zoneFills() }

func (m *copperModel) zoneFills() []zoneFill {
	if m.fillsReady {
		return m.fills
	}
	m.fillsReady = true
	m.fills = make([]zoneFill, len(m.def.Zones))
	m.zoneTouch = make([][][]*copperItem, len(m.def.Zones))
	perLayer := map[string][]int{}
	for zi, zone := range m.def.Zones {
		m.fills[zi] = zoneFill{ZoneID: zone.ID, NetID: zone.NetID, Layer: zone.Layer}
		if len(zone.Polygon) >= 3 && m.layerBit[zone.Layer] != 0 {
			perLayer[zone.Layer] = append(perLayer[zone.Layer], zi)
		}
	}
	// Pours only depend on earlier pours of their own layer, so the layers
	// are computed side by side.
	var layers sync.WaitGroup
	for _, zones := range perLayer {
		layers.Add(1)
		go func() {
			defer layers.Done()
			for _, zi := range zones {
				m.fills[zi].Islands = m.fillZone(zi)
				m.zoneTouch[zi] = make([][]*copperItem, len(m.fills[zi].Islands))
				for i := range m.fills[zi].Islands {
					m.zoneTouch[zi][i] = m.islandItems(&m.fills[zi], &m.fills[zi].Islands[i])
				}
			}
		}()
	}
	layers.Wait()
	// Keep the pieces that carry the net: they touch its copper, directly or
	// through another pour of the same net.
	alive := make([][]bool, len(m.fills))
	for zi := range m.fills {
		alive[zi] = make([]bool, len(m.fills[zi].Islands))
		for i := range alive[zi] {
			alive[zi][i] = len(m.zoneTouch[zi][i]) > 0
		}
	}
	joins := m.islandJoins()
	for changed := true; changed; {
		changed = false
		for _, j := range joins {
			if alive[j[0]][j[1]] != alive[j[2]][j[3]] {
				alive[j[0]][j[1]], alive[j[2]][j[3]], changed = true, true, true
			}
		}
	}
	for zi := range m.fills {
		islands, touch := m.fills[zi].Islands[:0], m.zoneTouch[zi][:0]
		for i, ok := range alive[zi] {
			if ok {
				islands, touch = append(islands, m.fills[zi].Islands[i]), append(touch, m.zoneTouch[zi][i])
			} else {
				m.fills[zi].Dropped++
			}
		}
		m.fills[zi].Islands, m.zoneTouch[zi] = islands, touch
	}
	m.joins = m.islandJoins()
	return m.fills
}

// zoneClearance is the gap a zone keeps to another item.
func (m *copperModel) zoneClearance(zone *Zone, item *copperItem) int64 {
	need := max64(m.def.Rules.MinClearanceNM, zone.ClearanceNM)
	if class := m.classes[zone.NetID]; class != nil {
		need = max64(need, class.ClearanceNM)
	}
	return max64(need, item.clearance)
}

func (m *copperModel) fillWidth() int64 {
	if m.def.Rules.MinTraceWidthNM > 0 {
		return m.def.Rules.MinTraceWidthNM
	}
	return defaultTraceWidth
}

func (m *copperModel) fillZone(zi int) []fillIsland {
	def, zone := m.def, &m.def.Zones[zi]
	bit := m.layerBit[zone.Layer]
	width := m.fillWidth()
	half := float64(width)/2 + fillMarginNM
	area := newCopperShape(0, zone.Polygon...)
	b := &regionBuilder{}
	b.addSolid(fillZone, zone.Polygon)
	b.addSolid(fillBoard, m.outline)
	cut := func(group uint8, s *copperShape, gap float64) {
		if s.boxGap(&area) < gap {
			b.addSolid(group, growCore(s.core, s.radius+gap))
		}
	}
	outline := func(polygon []Point, gap float64) {
		for i, p := range polygon {
			s := newCopperShape(0, p, polygon[(i+1)%len(polygon)])
			cut(fillHard, &s, gap)
		}
	}
	outline(zone.Polygon, float64(width)/2)
	edge := float64(def.Rules.MinEdgeClearanceNM) + half
	outline(m.outline, edge)
	for _, cutout := range m.cutouts {
		b.addSolid(fillHard, cutout)
		outline(cutout, edge)
	}
	for i := range m.holes {
		hole := &m.holes[i]
		if hole.needsCopperGap() {
			cut(fillHard, &hole.shape, float64(def.Rules.MinCopperToHoleNM)+half)
		}
	}
	for _, item := range m.items {
		if item.layers&bit == 0 {
			continue
		}
		if item.net == zone.NetID && item.net != "" && item.conductor {
			if item.thermal {
				m.addThermal(b, zone, item, &area, half)
			}
			continue
		}
		gap := float64(m.zoneClearance(zone, item)) + half
		for s := range item.shapes {
			cut(fillHard, &item.shapes[s], gap)
		}
	}
	// Two pours of different nets on one layer: the one listed first keeps
	// its area, the later one stays clear of it.
	for other := range def.Zones[:zi] {
		o := &def.Zones[other]
		if o.Layer != zone.Layer || o.NetID == zone.NetID || len(o.Polygon) < 3 {
			continue
		}
		b.addSolid(fillHard, o.Polygon)
		outline(o.Polygon, float64(max64(m.zoneClearance(zone, &copperItem{}), m.zoneClearance(o, &copperItem{})))+half)
	}
	cores := b.run(func(w *[regionWindGroups]int32) bool {
		return w[fillZone] != 0 && w[fillBoard] != 0 && w[fillHard] == 0 && (w[fillThermal] == 0 || w[fillSpoke] > 0)
	})
	islands := []fillIsland{}
	for _, core := range cores {
		for _, grown := range growArea(core, float64(width)/2) {
			islands = append(islands, newFillIsland(grown)...)
		}
	}
	return islands
}

// addThermal opens a gap around a plated pad and bridges it with four spokes
// along the pad's own axes. A spoke that has no room is simply cut away with
// the rest; if none reaches the pour, the pad is reported as not connected.
func (m *copperModel) addThermal(b *regionBuilder, zone *Zone, item *copperItem, area *copperShape, half float64) {
	pad := m.pads[item.index]
	shape := &item.shapes[0]
	gap := float64(max64(thermalGapNM, m.zoneClearance(zone, item))) + half
	if shape.boxGap(area) >= gap {
		return
	}
	b.addSolid(fillThermal, growCore(shape.core, shape.radius+gap))
	width := m.fillWidth()
	short := min64(pad.Pad.WidthNM, pad.Pad.HeightNM)
	// The fill grows by the minimum width afterwards, so draw spokes thinner.
	spoke := max64(min64(thermalSpokeNM, short)-width, 50_000)
	angle := math.Atan2(float64(pad.Corners[1].YNM-pad.Corners[0].YNM), float64(pad.Corners[1].XNM-pad.Corners[0].XNM))
	reach := int64(gap) + width
	for _, arm := range [][2]int64{{pad.Pad.WidthNM/2 + reach, spoke / 2}, {spoke / 2, pad.Pad.HeightNM/2 + reach}} {
		b.addSolid(fillSpoke, lineContour([]Point{{XNM: -arm[0], YNM: -arm[1]}, {XNM: arm[0], YNM: -arm[1]}, {XNM: arm[0], YNM: arm[1]}, {XNM: -arm[0], YNM: arm[1]}}).transform(angle, pad.Center.XNM, pad.Center.YNM).polygon())
	}
}

// needsCopperGap marks holes that all copper must stay away from. Plated pad
// and via holes sit inside their own copper, which is checked instead.
func (h *boardHole) needsCopperGap() bool {
	return !h.plated || h.kind == "mounting hole" || h.kind == "cutout"
}

func newFillIsland(loops [][]Point) []fillIsland {
	out := []fillIsland{}
	holes := [][]Point{}
	for _, loop := range loops {
		if signedArea(loop) > 0 {
			out = append(out, fillIsland{Outer: loop})
		} else {
			holes = append(holes, loop)
		}
	}
	// One area has one outer loop; rounding could only ever add specks.
	sort.SliceStable(out, func(i, j int) bool { return signedArea(out[i].Outer) > signedArea(out[j].Outer) })
	if len(out) == 0 {
		return nil
	}
	out = out[:1]
	out[0].Holes = holes
	out[0].index = newIslandIndex(&out[0])
	return out
}

// islandIndex buckets outline edges by height for fast point and distance
// queries.
type islandIndex struct {
	box     copperShape
	step    float64
	buckets [][][2]Point
}

func newIslandIndex(island *fillIsland) *islandIndex {
	x := &islandIndex{box: newCopperShape(0, island.Outer...)}
	count := len(island.Outer)
	for _, hole := range island.Holes {
		count += len(hole)
	}
	n := min(max(count/8, 1), 4096)
	x.step = math.Max((x.box.maxY-x.box.minY)/float64(n), 1)
	x.buckets = make([][][2]Point, n)
	island.edges(func(a, b Point) {
		for k := x.bucket(float64(min64(a.YNM, b.YNM))); k <= x.bucket(float64(max64(a.YNM, b.YNM))); k++ {
			x.buckets[k] = append(x.buckets[k], [2]Point{a, b})
		}
	})
	return x
}

func (x *islandIndex) bucket(y float64) int {
	return min(max(int((y-x.box.minY)/x.step), 0), len(x.buckets)-1)
}

func (f *fillIsland) edges(visit func(a, b Point)) {
	for i, p := range f.Outer {
		visit(p, f.Outer[(i+1)%len(f.Outer)])
	}
	for _, hole := range f.Holes {
		for i, p := range hole {
			visit(p, hole[(i+1)%len(hole)])
		}
	}
}

func (f *fillIsland) contains(p Point) bool {
	x := f.index
	if float64(p.XNM) < x.box.minX || float64(p.XNM) > x.box.maxX || float64(p.YNM) < x.box.minY || float64(p.YNM) > x.box.maxY {
		return false
	}
	in := false
	for _, e := range x.buckets[x.bucket(float64(p.YNM))] {
		a, b := e[0], e[1]
		if (a.YNM > p.YNM) != (b.YNM > p.YNM) && float64(p.XNM) < float64(b.XNM-a.XNM)*float64(p.YNM-a.YNM)/float64(b.YNM-a.YNM)+float64(a.XNM) {
			in = !in
		}
	}
	return in
}

// touches reports whether a shape overlaps the island's copper.
func (f *fillIsland) touches(s *copperShape) bool {
	x := f.index
	if s.boxGap(&x.box) > 0 {
		return false
	}
	if f.contains(s.core[0]) {
		return true
	}
	hit := false
	for k := x.bucket(s.minY); k <= x.bucket(s.maxY) && !hit; k++ {
		for _, e := range x.buckets[k] {
			if len(s.core) > 2 && pointInPolygon(e[0], s.core) {
				return true
			}
			coreEdges(s.core, func(p, q Point) {
				hit = hit || segmentDistance(p, q, e[0], e[1]) <= s.radius
			})
			if hit {
				break
			}
		}
	}
	return hit
}

func (m *copperModel) islandItems(fill *zoneFill, island *fillIsland) []*copperItem {
	out := []*copperItem{}
	for _, item := range m.items {
		if item.net != fill.NetID || !item.conductor || item.layers&m.layerBit[fill.Layer] == 0 || item.box.boxGap(&island.index.box) > 0 {
			continue
		}
		for s := range item.shapes {
			if island.touches(&item.shapes[s]) {
				out = append(out, item)
				break
			}
		}
	}
	return out
}

// islandJoins lists overlapping islands of different zones of one net on one
// layer as (zone, island, zone, island).
func (m *copperModel) islandJoins() [][4]int {
	out := [][4]int{}
	for a := range m.fills {
		for b := a + 1; b < len(m.fills); b++ {
			fa, fb := &m.fills[a], &m.fills[b]
			if fa.NetID != fb.NetID || fa.Layer != fb.Layer {
				continue
			}
			for i := range fa.Islands {
				for j := range fb.Islands {
					if fa.Islands[i].overlaps(&fb.Islands[j]) {
						out = append(out, [4]int{a, i, b, j})
					}
				}
			}
		}
	}
	return out
}

func (f *fillIsland) overlaps(o *fillIsland) bool {
	if f.index.box.boxGap(&o.index.box) > 0 {
		return false
	}
	if f.contains(o.Outer[0]) || o.contains(f.Outer[0]) {
		return true
	}
	hit := false
	o.edges(func(a, b Point) {
		if !hit {
			s := newCopperShape(0, a, b)
			hit = f.touches(&s)
		}
	})
	return hit
}

// path is the island as one outline: each hole is joined to the outline on
// its left by a zero-width cut-in, the form Gerber regions and KiCad filled
// polygons use.
func (f *fillIsland) path() []Point {
	if len(f.Holes) == 0 {
		return f.Outer
	}
	type node struct {
		p    Point
		next int32
	}
	nodes := make([]node, 0, len(f.Outer)+4*len(f.Holes))
	const step = 500_000
	base := int64(math.Floor(f.index.box.minY))
	buckets := map[int64][]int32{}
	bucket := func(y int64) int64 { return (y - base) / step }
	insert := func(i int32) {
		a, b := nodes[i].p.YNM, nodes[nodes[i].next].p.YNM
		for k := bucket(min64(a, b)); k <= bucket(max64(a, b)); k++ {
			buckets[k] = append(buckets[k], i)
		}
	}
	addLoop := func(loop []Point) int32 {
		first := int32(len(nodes))
		for i, p := range loop {
			nodes = append(nodes, node{p: p, next: first + int32((i+1)%len(loop))})
		}
		return first
	}
	addLoop(f.Outer)
	for i := range f.Outer {
		insert(int32(i))
	}
	type start struct {
		loop []Point
		at   int
	}
	starts := make([]start, len(f.Holes))
	for h, hole := range f.Holes {
		starts[h].loop = hole
		for i, p := range hole {
			if q := hole[starts[h].at]; p.XNM < q.XNM || p.XNM == q.XNM && p.YNM < q.YNM {
				starts[h].at = i
			}
		}
	}
	sort.SliceStable(starts, func(i, j int) bool {
		a, b := starts[i].loop[starts[i].at], starts[j].loop[starts[j].at]
		return a.XNM < b.XNM || a.XNM == b.XNM && a.YNM < b.YNM
	})
	for _, s := range starts {
		v := s.loop[s.at]
		best, bestX := int32(-1), -math.MaxFloat64
		for _, i := range buckets[bucket(v.YNM)] {
			a, b := nodes[i].p, nodes[nodes[i].next].p
			// Half-open, so a shared vertex counts for one edge only.
			if a.YNM == b.YNM || v.YNM < min64(a.YNM, b.YNM) || v.YNM >= max64(a.YNM, b.YNM) {
				continue
			}
			x := float64(a.XNM) + float64(b.XNM-a.XNM)*float64(v.YNM-a.YNM)/float64(b.YNM-a.YNM)
			if x <= float64(v.XNM)+1 && x > bestX {
				best, bestX = i, x
			}
		}
		if best < 0 {
			continue // cannot happen: a hole lies inside its outline
		}
		loop := append(append([]Point(nil), s.loop[s.at:]...), s.loop[:s.at]...)
		first := addLoop(loop)
		last := first + int32(len(loop)) - 1
		q := Point{XNM: int64(math.Round(bestX)), YNM: v.YNM}
		// edge(best) becomes best→q→hole→v→q→old next.
		n := int32(len(nodes))
		nodes = append(nodes, node{p: q, next: first}, node{p: v, next: n + 2}, node{p: q, next: nodes[best].next})
		nodes[best].next = n
		nodes[last].next = n + 1
		for i := first; i <= last; i++ {
			insert(i)
		}
		insert(n + 2)
	}
	out := make([]Point, 0, len(nodes))
	for i := int32(0); ; {
		if len(out) == 0 || out[len(out)-1] != nodes[i].p {
			out = append(out, nodes[i].p)
		}
		if i = nodes[i].next; i == 0 {
			return out
		}
	}
}

func (z zoneFill) moved(dx, dy int64) zoneFill {
	move := func(points []Point) []Point {
		out := make([]Point, len(points))
		for i, p := range points {
			out[i] = Point{XNM: p.XNM + dx, YNM: p.YNM + dy}
		}
		return out
	}
	islands := make([]fillIsland, len(z.Islands))
	for i, island := range z.Islands {
		islands[i].Outer = move(island.Outer)
		for _, hole := range island.Holes {
			islands[i].Holes = append(islands[i].Holes, move(hole))
		}
		islands[i].index = newIslandIndex(&islands[i])
	}
	z.Islands = islands
	return z
}

// netGroup is one connected piece of a net. Wired means a trace, via or pour
// is part of it, not only pads.
type netGroup struct {
	items []*copperItem
	wired bool
}

// netGroups joins the pads, traces, vias and pours of a net that touch and
// returns the connected pieces.
func (m *copperModel) netGroups(netID string) (groups []netGroup) {
	m.zoneFills()
	if m.byNet == nil {
		m.byNet = map[string][]*copperItem{}
		for _, item := range m.items {
			if item.conductor {
				m.byNet[item.net] = append(m.byNet[item.net], item)
			}
		}
	}
	items := m.byNet[netID]
	at := map[*copperItem]int{}
	for i, item := range items {
		at[item] = i
	}
	islandAt := map[[2]int]int{}
	total := len(items)
	for zi := range m.fills {
		if m.fills[zi].NetID == netID {
			for i := range m.fills[zi].Islands {
				islandAt[[2]int{zi, i}] = total
				total++
			}
		}
	}
	u := newUnionFind(total)
	sweepBoxes(len(items), func(i int) *copperShape { return &items[i].box }, 1, func(i, j int) {
		a, b := items[i], items[j]
		if a.layers&b.layers != 0 && u.find(i) != u.find(j) && m.itemDistance(a, b, 1) < 1 {
			u.join(i, j)
		}
	})
	for key, index := range islandAt {
		for _, item := range m.zoneTouch[key[0]][key[1]] {
			u.join(index, at[item])
		}
	}
	for _, j := range m.joins {
		if a, ok := islandAt[[2]int{j[0], j[1]}]; ok {
			u.join(a, islandAt[[2]int{j[2], j[3]}])
		}
	}
	slot := map[int]int{}
	for i, item := range items {
		root := u.find(i)
		if _, ok := slot[root]; !ok {
			slot[root] = len(groups)
			groups = append(groups, netGroup{})
		}
		g := &groups[slot[root]]
		g.items = append(g.items, item)
		g.wired = g.wired || item.kind != copperPad
	}
	for _, index := range islandAt {
		if at, ok := slot[u.find(index)]; ok {
			groups[at].wired = true
		}
	}
	return groups
}

// padsConnected reports whether all plated or surface pads of a net form one
// piece of copper.
func (m *copperModel) padsConnected(netID string) bool {
	pieces := 0
	for _, group := range m.netGroups(netID) {
		for _, item := range group.items {
			if item.kind == copperPad {
				pieces++
				break
			}
		}
	}
	return pieces < 2
}
