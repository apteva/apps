package main

import (
	"math"
	"sort"
)

// This file is a small polygon boolean engine for copper pours. It sweeps
// horizontal slabs between all vertex and crossing heights; inside one slab
// no two edges cross, so the wanted region is a list of trapezoids. Outlines
// are stitched by pairing the trapezoid corners at each slab boundary, which
// closes every loop by construction, whatever the input looks like.

const (
	regionWindGroups = 5
	// regionTieNM is the distance below which two abscissae are one point.
	regionTieNM = 0.5
	// regionSliverNM is the width below which a trapezoid is rounding noise.
	regionSliverNM = 1e-3
)

type regionEdge struct {
	x0, y0, x1, y1 float64 // y0 < y1
	group          uint8
	wind           int32 // change of the group's winding when crossed left to right
}

func (e *regionEdge) at(y float64) float64 {
	switch {
	case y <= e.y0:
		return e.x0
	case y >= e.y1:
		return e.x1
	}
	return e.x0 + (e.x1-e.x0)*(y-e.y0)/(e.y1-e.y0)
}

type regionBuilder struct{ edges []regionEdge }

// add appends one closed polygon to a winding group. Counter-clockwise
// polygons count +1 inside.
func (b *regionBuilder) add(group uint8, polygon []Point) {
	for i, p := range polygon {
		q := polygon[(i+1)%len(polygon)]
		if p.YNM == q.YNM {
			continue
		}
		if p.YNM < q.YNM {
			b.edges = append(b.edges, regionEdge{x0: float64(p.XNM), y0: float64(p.YNM), x1: float64(q.XNM), y1: float64(q.YNM), group: group, wind: -1})
		} else {
			b.edges = append(b.edges, regionEdge{x0: float64(q.XNM), y0: float64(q.YNM), x1: float64(p.XNM), y1: float64(p.YNM), group: group, wind: 1})
		}
	}
}

// addSolid is add with the orientation normalised, so the inside is +1.
func (b *regionBuilder) addSolid(group uint8, polygon []Point) {
	if signedArea(polygon) < 0 {
		polygon = reversedPoints(polygon)
	}
	b.add(group, polygon)
}

func signedArea(polygon []Point) float64 {
	sum := 0.0
	if len(polygon) == 0 {
		return 0
	}
	o := polygon[0]
	for i, p := range polygon {
		q := polygon[(i+1)%len(polygon)]
		sum += float64(p.XNM-o.XNM)*float64(q.YNM-o.YNM) - float64(q.XNM-o.XNM)*float64(p.YNM-o.YNM)
	}
	return sum / 2
}

func reversedPoints(points []Point) []Point {
	out := make([]Point, len(points))
	for i, p := range points {
		out[len(points)-1-i] = p
	}
	return out
}

type regionInterval struct {
	left, right    int32 // edge indices
	lb, rb, lt, rt float64
	pl, pr         int32 // outline pieces
}

type regionPiece struct {
	next    int32
	xa, xd  float64
	y       float64
	visited bool
}

type regionEvent struct {
	x     float64
	upper bool
	right bool
	index int32
}

// run evaluates the region where inside(winding numbers) holds. Each result
// is one connected area: its loops, outer ones counter-clockwise, holes
// clockwise. Areas that touch in a single point are separate.
func (b *regionBuilder) run(inside func(*[regionWindGroups]int32) bool) [][][]Point {
	edges := b.edges
	if len(edges) == 0 {
		return nil
	}
	ys := make([]float64, 0, 2*len(edges))
	order := make([]int32, len(edges))
	for i := range edges {
		ys = append(ys, edges[i].y0, edges[i].y1)
		order[i] = int32(i)
	}
	sort.Float64s(ys)
	unique := ys[:1]
	for _, y := range ys[1:] {
		if y != unique[len(unique)-1] {
			unique = append(unique, y)
		}
	}
	ys = unique
	sort.Slice(order, func(i, j int) bool {
		if edges[order[i]].y0 != edges[order[j]].y0 {
			return edges[order[i]].y0 < edges[order[j]].y0
		}
		return order[i] < order[j]
	})

	pieces := []regionPiece{}
	parent := []int32{}
	find := func(x int32) int32 {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	join := func(x, y int32) {
		x, y = find(x), find(y)
		if x != y {
			parent[max(x, y)] = min(x, y)
		}
	}
	newPiece := func() int32 {
		pieces = append(pieces, regionPiece{next: -1})
		parent = append(parent, int32(len(pieces)-1))
		return int32(len(pieces) - 1)
	}

	lower, upper := []regionInterval{}, []regionInterval{}
	events := []regionEvent{}
	level := func(y float64) {
		events = events[:0]
		i, j := 0, 0 // event cursors: 2k = left, 2k+1 = right side of interval k
		lx := func(k int) float64 {
			if k%2 == 0 {
				return lower[k/2].lt
			}
			return lower[k/2].rt
		}
		ux := func(k int) float64 {
			if k%2 == 0 {
				return upper[k/2].lb
			}
			return upper[k/2].rb
		}
		for i < 2*len(lower) || j < 2*len(upper) {
			takeLower := j >= 2*len(upper)
			if !takeLower && i < 2*len(lower) {
				a, c := lx(i), ux(j)
				if math.Abs(a-c) < regionTieNM {
					// Ends before starts, so areas meeting in a point stay apart.
					takeLower = i%2 == 1 || j%2 == 0
				} else {
					takeLower = a < c
				}
			}
			if takeLower {
				events = append(events, regionEvent{x: lx(i), right: i%2 == 1, index: int32(i / 2)})
				i++
			} else {
				events = append(events, regionEvent{x: ux(j), upper: true, right: j%2 == 1, index: int32(j / 2)})
				j++
			}
		}
		for k := 0; k+1 < len(events); k += 2 {
			a, c := events[k], events[k+1]
			if a.upper != c.upper && a.right == c.right && eventEdge(lower, upper, a) == eventEdge(lower, upper, c) {
				if a.upper {
					a, c = c, a
				}
				*eventPiece(lower, upper, c) = *eventPiece(lower, upper, a)
				continue
			}
			for _, e := range []regionEvent{a, c} {
				if p := eventPiece(lower, upper, e); *p < 0 {
					*p = newPiece()
				}
			}
			// The outline keeps the region on its left: right sides run up,
			// left sides run down.
			arrive, depart := a, c
			if a.upper == a.right {
				arrive, depart = c, a
			}
			pa, pd := *eventPiece(lower, upper, arrive), *eventPiece(lower, upper, depart)
			pieces[pa].next, pieces[pa].xa, pieces[pa].xd, pieces[pa].y = pd, arrive.x, depart.x, y
			join(pa, pd)
		}
		for k := range upper {
			join(upper[k].pl, upper[k].pr)
		}
		for i, j = 0, 0; i < len(lower) && j < len(upper); {
			if math.Min(lower[i].rt, upper[j].rb)-math.Max(lower[i].lt, upper[j].lb) > regionTieNM {
				join(lower[i].pl, upper[j].pl)
			}
			if lower[i].rt < upper[j].rb {
				i++
			} else {
				j++
			}
		}
	}

	type active struct {
		edge   int32
		lo, hi float64
	}
	live, scratch := []active{}, []active{}
	stops := []float64{}
	next := 0
	for k := 0; k+1 < len(ys); k++ {
		y0, y1 := ys[k], ys[k+1]
		kept := live[:0]
		for _, a := range live {
			if edges[a.edge].y1 > y0 {
				kept = append(kept, a)
			}
		}
		live = kept
		for next < len(order) && edges[order[next]].y0 == y0 {
			live = append(live, active{edge: order[next]})
			next++
		}
		for i := range live {
			e := &edges[live[i].edge]
			live[i].lo, live[i].hi = e.at(y0), e.at(y1)
		}
		before := func(a, b active) bool {
			if a.lo != b.lo {
				return a.lo < b.lo
			}
			if a.hi != b.hi {
				return a.hi < b.hi
			}
			return a.edge < b.edge
		}
		for i := 1; i < len(live); i++ {
			for j := i; j > 0 && before(live[j], live[j-1]); j-- {
				live[j], live[j-1] = live[j-1], live[j]
			}
		}
		// Every inversion between bottom and top order is a crossing.
		stops = append(stops[:0], y0)
		scratch = append(scratch[:0], live...)
		for i := 1; i < len(scratch); i++ {
			for j := i; j > 0 && scratch[j-1].hi-scratch[j].hi > regionSliverNM; j-- {
				a, c := scratch[j-1], scratch[j]
				if da, db := c.lo-a.lo, a.hi-c.hi; da > regionSliverNM {
					stops = append(stops, y0+(y1-y0)*da/(da+db))
				}
				scratch[j-1], scratch[j] = c, a
			}
		}
		sort.Float64s(stops)
		stops = append(stops, y1)
		for s := 0; s+1 < len(stops); s++ {
			bottom, top := stops[s], stops[s+1]
			if top <= bottom {
				continue
			}
			list := live
			if len(stops) > 2 {
				scratch = append(scratch[:0], live...)
				for i := range scratch {
					e := &edges[scratch[i].edge]
					scratch[i].lo, scratch[i].hi = e.at(bottom), e.at(top)
				}
				for i := 1; i < len(scratch); i++ {
					for j := i; j > 0 && scratch[j].lo+scratch[j].hi < scratch[j-1].lo+scratch[j-1].hi; j-- {
						scratch[j], scratch[j-1] = scratch[j-1], scratch[j]
					}
				}
				list = scratch
			}
			upper = upper[:0]
			var wind [regionWindGroups]int32
			on := false
			var start active
			for _, a := range list {
				e := &edges[a.edge]
				wind[e.group] += e.wind
				now := inside(&wind)
				if now == on {
					continue
				}
				if on = now; on {
					start = a
					continue
				}
				if a.lo-start.lo < regionSliverNM && a.hi-start.hi < regionSliverNM {
					continue
				}
				if n := len(upper); n > 0 && start.lo-upper[n-1].rb < regionSliverNM && start.hi-upper[n-1].rt < regionSliverNM {
					upper[n-1].right, upper[n-1].rb, upper[n-1].rt = a.edge, a.lo, a.hi
					continue
				}
				upper = append(upper, regionInterval{left: start.edge, right: a.edge, lb: start.lo, rb: a.lo, lt: start.hi, rt: a.hi, pl: -1, pr: -1})
			}
			level(bottom)
			lower, upper = upper, lower
		}
	}
	upper = upper[:0]
	level(ys[len(ys)-1])

	areas := map[int32]int{}
	out := [][][]Point{}
	for first := range pieces {
		if pieces[first].visited || pieces[first].next < 0 {
			continue
		}
		loop := []Point{}
		for p := int32(first); p >= 0 && !pieces[p].visited; p = pieces[p].next {
			pieces[p].visited = true
			y := int64(math.Round(pieces[p].y))
			loop = append(loop, Point{XNM: int64(math.Round(pieces[p].xa)), YNM: y}, Point{XNM: int64(math.Round(pieces[p].xd)), YNM: y})
		}
		loop = cleanLoop(loop)
		if len(loop) < 3 {
			continue
		}
		root := find(int32(first))
		slot, ok := areas[root]
		if !ok {
			slot = len(out)
			areas[root] = slot
			out = append(out, nil)
		}
		out[slot] = append(out[slot], loop)
	}
	return out
}

func eventEdge(lower, upper []regionInterval, e regionEvent) int32 {
	list := lower
	if e.upper {
		list = upper
	}
	if e.right {
		return list[e.index].right
	}
	return list[e.index].left
}

func eventPiece(lower, upper []regionInterval, e regionEvent) *int32 {
	list := lower
	if e.upper {
		list = upper
	}
	if e.right {
		return &list[e.index].pr
	}
	return &list[e.index].pl
}

// cleanLoop drops repeated and exactly collinear points.
func cleanLoop(loop []Point) []Point {
	for {
		out := make([]Point, 0, len(loop))
		for _, p := range loop {
			if len(out) > 0 && out[len(out)-1] == p {
				continue
			}
			if len(out) > 1 {
				a, b := out[len(out)-2], out[len(out)-1]
				if (b.XNM-a.XNM)*(p.YNM-b.YNM) == (b.YNM-a.YNM)*(p.XNM-b.XNM) {
					out = out[:len(out)-1]
					if out[len(out)-1] == p {
						continue
					}
				}
			}
			out = append(out, p)
		}
		for len(out) > 1 && out[0] == out[len(out)-1] {
			out = out[:len(out)-1]
		}
		if len(out) == len(loop) || len(out) < 3 {
			return out
		}
		loop = out
	}
}

// convexHull returns the counter-clockwise hull without collinear points.
func convexHull(points []Point) []Point {
	points = append([]Point(nil), points...)
	sort.Slice(points, func(i, j int) bool {
		if points[i].XNM != points[j].XNM {
			return points[i].XNM < points[j].XNM
		}
		return points[i].YNM < points[j].YNM
	})
	cross := func(o, a, b Point) int64 {
		return (a.XNM-o.XNM)*(b.YNM-o.YNM) - (a.YNM-o.YNM)*(b.XNM-o.XNM)
	}
	hull := []Point{}
	for pass := 0; pass < 2; pass++ {
		base := len(hull)
		for _, p := range points {
			for len(hull) >= base+2 && cross(hull[len(hull)-2], hull[len(hull)-1], p) <= 0 {
				hull = hull[:len(hull)-1]
			}
			hull = append(hull, p)
		}
		hull = hull[:len(hull)-1]
		for i, j := 0, len(points)-1; i < j; i, j = i+1, j-1 {
			points[i], points[j] = points[j], points[i]
		}
	}
	return hull
}

// growCore is the convex polygon that contains every point within radius of
// the convex core, never more than about 0.01 mm outside it.
func growCore(core []Point, radius float64) []Point {
	if radius <= 0 {
		return convexHull(core)
	}
	steps := 12
	if radius > 10_000 {
		steps = max(12, int(math.Ceil(math.Pi/math.Acos(radius/(radius+10_000))/4))*4)
	}
	outer := radius/math.Cos(math.Pi/float64(steps)) + 1
	points := make([]Point, 0, len(core)*steps)
	for _, c := range core {
		for i := 0; i < steps; i++ {
			angle := 2 * math.Pi * (float64(i) + 0.5) / float64(steps)
			points = append(points, Point{XNM: c.XNM + int64(math.Round(outer*math.Cos(angle))), YNM: c.YNM + int64(math.Round(outer*math.Sin(angle)))})
		}
	}
	return convexHull(points)
}

// growArea grows one area (outer loops counter-clockwise, holes clockwise)
// by radius with round corners.
func growArea(loops [][]Point, radius float64) [][][]Point {
	b := &regionBuilder{}
	for _, loop := range loops {
		n := len(loop)
		path := make([]Point, 0, n+n/2)
		at := func(p Point, nx, ny float64) {
			path = append(path, Point{XNM: p.XNM + int64(math.Round(nx)), YNM: p.YNM + int64(math.Round(ny))})
		}
		for i, p := range loop {
			a, c := loop[(i+n-1)%n], loop[(i+1)%n]
			ux, uy := float64(p.XNM-a.XNM), float64(p.YNM-a.YNM)
			vx, vy := float64(c.XNM-p.XNM), float64(c.YNM-p.YNM)
			lu, lv := math.Hypot(ux, uy), math.Hypot(vx, vy)
			ux, uy, vx, vy = ux/lu, uy/lu, vx/lv, vy/lv
			// Outward normals: the region is on the left.
			n1x, n1y, n2x, n2y := uy*radius, -ux*radius, vy*radius, -vx*radius
			turn := math.Atan2(ux*vy-uy*vx, ux*vx+uy*vy)
			half := math.Tan(math.Abs(turn) / 2)
			switch {
			case math.Abs(turn) < math.Pi/12 && (turn > 0 || radius*half < 0.49*math.Min(lu, lv)),
				turn < 0 && math.Abs(turn) < math.Pi*0.9 && radius*half < 0.49*math.Min(lu, lv):
				scale := 1 / (1 + math.Cos(turn))
				at(p, (n1x+n2x)*scale, (n1y+n2y)*scale)
			case turn < 0:
				at(p, n1x, n1y)
				path = append(path, p)
				at(p, n2x, n2y)
			default:
				steps := int(math.Ceil(turn / (math.Pi / 8)))
				from := math.Atan2(n1y, n1x)
				for s := 0; s <= steps; s++ {
					angle := from + turn*float64(s)/float64(steps)
					at(p, radius*math.Cos(angle), radius*math.Sin(angle))
				}
			}
		}
		b.add(0, path)
	}
	return b.run(func(w *[regionWindGroups]int32) bool { return w[0] > 0 })
}
