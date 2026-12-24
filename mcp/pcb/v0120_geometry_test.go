package main

import (
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

// inLoops is an even-odd test written for the tests only.
func inLoops(x, y float64, loops [][]Point) bool {
	in := false
	for _, loop := range loops {
		for i, a := range loop {
			b := loop[(i+1)%len(loop)]
			if (float64(a.YNM) > y) != (float64(b.YNM) > y) &&
				x < float64(a.XNM)+(y-float64(a.YNM))*float64(b.XNM-a.XNM)/float64(b.YNM-a.YNM) {
				in = !in
			}
		}
	}
	return in
}

func loopEdgeDistance(x, y float64, loops [][]Point) float64 {
	best := math.MaxFloat64
	p := Point{XNM: int64(x), YNM: int64(y)}
	for _, loop := range loops {
		for i, a := range loop {
			best = math.Min(best, pointSegmentDistance(p, a, loop[(i+1)%len(loop)]))
		}
	}
	return best
}

func TestRegionEngineMatchesPointSampling(t *testing.T) {
	t.Parallel()
	for seed := int64(0); seed < 40; seed++ {
		r := rand.New(rand.NewSource(seed))
		// Coarse coordinates on odd seeds force shared vertices and edges.
		unit := int64(1)
		if seed%2 == 1 {
			unit = 500_000
		}
		at := func(limit int64) int64 { return r.Int63n(limit/unit+1) * unit }
		subject := []Point{{XNM: 0, YNM: 0}, {XNM: 20_000_000, YNM: 0}, {XNM: 20_000_000, YNM: 6_000_000}, {XNM: 9_000_000, YNM: 7_000_000}, {XNM: 20_000_000, YNM: 14_000_000}, {XNM: 0, YNM: 14_000_000}}
		b := &regionBuilder{}
		b.addSolid(0, subject)
		cuts := [][]Point{}
		for i := 0; i < 40; i++ {
			core := []Point{{XNM: at(20_000_000), YNM: at(14_000_000)}}
			if i%2 == 0 {
				core = append(core, Point{XNM: at(20_000_000), YNM: at(14_000_000)})
			}
			radius := float64(at(1_000_000))
			if len(core) == 1 && radius < 1000 {
				radius = 500_000
			}
			cut := growCore(core, radius)
			if len(cut) < 3 {
				continue
			}
			cuts = append(cuts, cut)
			b.addSolid(1, cut)
		}
		areas := b.run(func(w *[regionWindGroups]int32) bool { return w[0] > 0 && w[1] == 0 })
		all := [][]Point{}
		for _, area := range areas {
			outer := 0
			for _, loop := range area {
				if signedArea(loop) > 0 {
					outer++
				}
			}
			if outer != 1 {
				t.Fatalf("seed %d: area with %d outer loops", seed, outer)
			}
			all = append(all, area...)
		}
		grown := [][][]Point{}
		for _, area := range areas {
			grown = append(grown, growArea(area, 150_000)...)
		}
		for i := 0; i < 1200; i++ {
			x, y := r.Float64()*21e6-5e5, r.Float64()*15e6-5e5
			distance := loopEdgeDistance(x, y, all)
			got := inLoops(x, y, all)
			if distance > 5 {
				want := inLoops(x, y, [][]Point{subject})
				for _, cut := range cuts {
					want = want && !inLoops(x, y, [][]Point{cut})
				}
				if want != got {
					t.Fatalf("seed %d: point %.0f,%.0f inside=%v want %v", seed, x, y, got, want)
				}
			}
			// Growth: inside, or within the radius of the outline.
			if !got && math.Abs(distance-150_000) < 3_000 {
				continue
			}
			inGrown := false
			for _, area := range grown {
				inGrown = inGrown || inLoops(x, y, area)
			}
			if want := got || distance < 150_000; want != inGrown {
				t.Fatalf("seed %d: grown point %.0f,%.0f inside=%v want %v (distance %.0f)", seed, x, y, inGrown, want, distance)
			}
		}
	}
}

// ---- helpers

const mmNMTest = int64(1_000_000)

// pourBoard is a 30 x 20 mm board with a ground pour on every listed layer,
// covering the whole board, and a two-pin ground net of plated pads.
func pourBoard(layers ...string) Definition {
	d := emptyDefinition("pour")
	d.Board.WidthNM, d.Board.HeightNM = 30*mmNMTest, 20*mmNMTest
	d.Board.Layers = []Layer{{ID: "F.Cu", Kind: "copper", Order: 0}, {ID: "In1.Cu", Kind: "copper", Order: 1}, {ID: "In2.Cu", Kind: "copper", Order: 2}, {ID: "B.Cu", Kind: "copper", Order: 3}}
	d.Components = []Component{platedPin("g1", 3, 3), platedPin("g2", 27, 17), platedPin("s1", 10, 10), platedPin("s2", 20, 10)}
	d.Nets = []Net{
		{ID: "gnd", Name: "GND", Nodes: []Node{{ComponentID: "g1", PinID: "1"}, {ComponentID: "g2", PinID: "1"}}},
		{ID: "sig", Name: "SIG", Nodes: []Node{{ComponentID: "s1", PinID: "1"}, {ComponentID: "s2", PinID: "1"}}},
	}
	d.Traces = []Trace{{ID: "sig", NetID: "sig", Layer: "F.Cu", WidthNM: 300_000, Points: []Point{{XNM: 10 * mmNMTest, YNM: 10 * mmNMTest}, {XNM: 20 * mmNMTest, YNM: 10 * mmNMTest}}}}
	for _, layer := range layers {
		d.Zones = append(d.Zones, Zone{ID: "pour-" + layer, NetID: "gnd", Layer: layer, Polygon: rectangle(0, 0, 30, 20)})
	}
	return d
}

func rectangle(x0, y0, x1, y1 float64) []Point {
	at := func(x, y float64) Point { return Point{XNM: int64(x * 1e6), YNM: int64(y * 1e6)} }
	return []Point{at(x0, y0), at(x1, y0), at(x1, y1), at(x0, y1)}
}

func platedPin(id string, x, y float64) Component {
	return Component{ID: id, Designator: id, Name: id, Footprint: "Pin", Position: Position{XNM: int64(x * 1e6), YNM: int64(y * 1e6), Side: "front"}, Pins: []Pin{{ID: "1", Number: "1", Pad: "1", ElectricalType: "passive"}}, Body: &Body{WidthNM: 1_800_000, HeightNM: 1_800_000}, Pads: []Pad{{ID: "1", PinID: "1", Shape: "circle", WidthNM: 1_800_000, HeightNM: 1_800_000, DrillNM: 1_000_000, Plated: true, Layers: []string{"F.Cu", "B.Cu"}}}}
}

func surfacePart(id string, x, y float64, layer string, pads ...Point) Component {
	side := "front"
	if layer == "B.Cu" {
		side = "back"
	}
	c := Component{ID: id, Designator: id, Name: id, Footprint: "Lands", Position: Position{XNM: int64(x * 1e6), YNM: int64(y * 1e6), Side: side}}
	for i, p := range pads {
		pin := strconv.Itoa(i + 1)
		c.Pins = append(c.Pins, Pin{ID: pin, Number: pin, Pad: pin, ElectricalType: "passive"})
		c.Pads = append(c.Pads, Pad{ID: pin, PinID: pin, Shape: "rect", XNM: p.XNM, YNM: p.YNM, WidthNM: 1_000_000, HeightNM: 1_000_000, Layers: []string{layer}})
	}
	return c
}

func checksOf(d *Definition, code string) []Check {
	out := []Check{}
	for _, check := range validateDefinition(d).Checks {
		if check.Code == code {
			out = append(out, check)
		}
	}
	return out
}

func wantCheck(t *testing.T, d *Definition, code string, words ...string) {
	t.Helper()
	found := checksOf(d, code)
	for _, check := range found {
		ok := check.Severity == "error"
		for _, word := range words {
			ok = ok && (strings.Contains(check.Message, word) || containsString(check.ObjectIDs, word))
		}
		if ok {
			return
		}
	}
	t.Errorf("no %s error naming %q; got %+v (errors: %v)", code, words, found, errorCodes(d))
}

func errorCodes(d *Definition) []string {
	out := []string{}
	for _, check := range validateDefinition(d).Checks {
		if check.Severity == "error" {
			out = append(out, check.Code+" "+check.Message)
		}
	}
	return out
}

func wantClean(t *testing.T, d *Definition) {
	t.Helper()
	if errors := errorCodes(d); len(errors) != 0 {
		t.Errorf("unexpected errors: %v", errors)
	}
}

// gerberImage is a small Gerber reader for the tests only. Every object is a
// closed shape: a region, a flash or one stroke segment.
type gerberImage struct {
	regions [][][2]float64
	strokes [][5]float64 // x0 y0 x1 y1 radius
	rects   [][4]float64
}

func readGerber(t *testing.T, body []byte) *gerberImage {
	t.Helper()
	img := &gerberImage{}
	type aperture struct {
		kind string
		w, h float64
	}
	apertures := map[string]aperture{}
	var tool aperture
	var x, y float64
	mode, region := "G01", false
	var path [][2]float64
	number := func(s string, key byte) (float64, bool) {
		i := strings.IndexByte(s, key)
		if i < 0 {
			return 0, false
		}
		j := i + 1
		for j < len(s) && (s[j] == '-' || s[j] >= '0' && s[j] <= '9') {
			j++
		}
		v, err := strconv.ParseFloat(s[i+1:j], 64)
		return v, err == nil
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSuffix(strings.Trim(line, "%"), "*")
		switch {
		case strings.HasPrefix(line, "ADD"):
			spec := line[3:]
			code := spec[:2]
			for len(code) < len(spec) && spec[len(code)] >= '0' && spec[len(code)] <= '9' {
				code = spec[:len(code)+1]
			}
			spec = spec[len(code):]
			a := aperture{kind: spec[:1]}
			sizes := strings.Split(spec[2:], "X")
			a.w, _ = strconv.ParseFloat(sizes[0], 64)
			a.h = a.w
			if len(sizes) > 1 {
				a.h, _ = strconv.ParseFloat(sizes[1], 64)
			}
			a.w, a.h = a.w*1e6, a.h*1e6
			apertures["D"+code] = a
		case line == "G36":
			region, path = true, nil
		case line == "G37":
			img.regions, region = append(img.regions, path), false
		case line == "G01" || line == "G02" || line == "G03":
			mode = line
		case strings.HasPrefix(line, "LPC"):
			t.Fatal("clear polarity is not expected")
		case strings.HasPrefix(line, "D") && len(line) >= 3:
			tool = apertures[line]
		case strings.HasPrefix(line, "X"):
			nx, _ := number(line, 'X')
			ny, _ := number(line, 'Y')
			switch {
			case strings.HasSuffix(line, "D02"):
				path = [][2]float64{{nx, ny}}
			case strings.HasSuffix(line, "D01"):
				points := [][2]float64{{nx, ny}}
				if mode != "G01" {
					i, _ := number(line, 'I')
					j, _ := number(line, 'J')
					cx, cy := x+i, y+j
					a0, a1 := math.Atan2(y-cy, x-cx), math.Atan2(ny-cy, nx-cx)
					if mode == "G03" && a1 <= a0 {
						a1 += 2 * math.Pi
					} else if mode == "G02" && a1 >= a0 {
						a1 -= 2 * math.Pi
					}
					r := math.Hypot(x-cx, y-cy)
					points = nil
					for s := 1; s <= 32; s++ {
						a := a0 + (a1-a0)*float64(s)/32
						points = append(points, [2]float64{cx + r*math.Cos(a), cy + r*math.Sin(a)})
					}
				}
				for _, p := range points {
					if !region {
						img.strokes = append(img.strokes, [5]float64{x, y, p[0], p[1], tool.w / 2})
					}
					path = append(path, p)
					x, y = p[0], p[1]
				}
			case strings.HasSuffix(line, "D03"):
				switch {
				case tool.kind == "R":
					img.rects = append(img.rects, [4]float64{nx - tool.w/2, ny - tool.h/2, nx + tool.w/2, ny + tool.h/2})
				case tool.w >= tool.h:
					d := (tool.w - tool.h) / 2
					img.strokes = append(img.strokes, [5]float64{nx - d, ny, nx + d, ny, tool.h / 2})
				default:
					d := (tool.h - tool.w) / 2
					img.strokes = append(img.strokes, [5]float64{nx, ny - d, nx, ny + d, tool.w / 2})
				}
			}
			x, y = nx, ny
		}
	}
	return img
}

// copperAt lists the objects that cover a point (in millimetres).
func (img *gerberImage) copperAt(xmm, ymm float64) []string {
	x, y := xmm*1e6, ymm*1e6
	out := []string{}
	for i, region := range img.regions {
		in := false
		for k, a := range region {
			b := region[(k+1)%len(region)]
			if (a[1] > y) != (b[1] > y) && x < a[0]+(y-a[1])*(b[0]-a[0])/(b[1]-a[1]) {
				in = !in
			}
		}
		if in {
			out = append(out, fmt.Sprint("region", i))
		}
	}
	for i, r := range img.rects {
		if x >= r[0] && x <= r[2] && y >= r[1] && y <= r[3] {
			out = append(out, fmt.Sprint("rect", i))
		}
	}
	for i, s := range img.strokes {
		dx, dy := s[2]-s[0], s[3]-s[1]
		u := 0.0
		if l := dx*dx + dy*dy; l > 0 {
			u = math.Max(0, math.Min(1, ((x-s[0])*dx+(y-s[1])*dy)/l))
		}
		if math.Hypot(x-s[0]-u*dx, y-s[1]-u*dy) <= s[4] {
			out = append(out, fmt.Sprint("stroke", i))
		}
	}
	return out
}

// ringClear asserts that no copper lies on a circle.
func (img *gerberImage) ringClear(t *testing.T, what string, x, y, r float64) {
	t.Helper()
	for a := 0.0; a < 360; a += 5 {
		px, py := x+r*math.Cos(a*math.Pi/180), y+r*math.Sin(a*math.Pi/180)
		if hit := img.copperAt(px, py); len(hit) > 0 {
			t.Errorf("%s: copper %v at %.3f,%.3f", what, hit, px, py)
			return
		}
	}
}

// ---- item 1: pours clear foreign copper

func TestV0120PourClearsForeignCopperEndToEnd(t *testing.T) {
	t.Parallel()
	d := pourBoard("F.Cu", "B.Cu")
	// The trace of the other net runs through the F.Cu pour, and its via sits
	// in the B.Cu pour. Both were shorted to ground in the Gerbers.
	d.Vias = []Via{{ID: "v1", NetID: "sig", XNM: 15 * mmNMTest, YNM: 10 * mmNMTest, DiameterNM: 600_000, DrillNM: 300_000, FromLayer: "F.Cu", ToLayer: "B.Cu"}}
	wantClean(t, &d)
	files := manufacturingFiles(&d)
	top, bottom := readGerber(t, files["gerbers/F_Cu.gbr"]), readGerber(t, files["gerbers/B_Cu.gbr"])
	for x := 11.5; x < 19; x += 0.25 {
		for _, side := range []float64{-1, 1} {
			if hit := top.copperAt(x, 10+side*(0.15+0.19)); len(hit) > 0 {
				t.Fatalf("pour closer than 0.2 mm to the trace at x=%.2f: %v", x, hit)
			}
			if len(top.copperAt(x, 10+side*0.9)) == 0 {
				t.Fatalf("pour missing beside the trace at x=%.2f", x)
			}
		}
	}
	bottom.ringClear(t, "via in B.Cu pour", 15, 10, 0.3+0.19)
	bottom.ringClear(t, "foreign plated pad in B.Cu pour", 10, 10, 0.9+0.19)
	// The pour's own plated pad: a gap with four spokes.
	spokes := 0
	last := len(bottom.copperAt(3+1.1, 3)) > 0
	for a := 1.0; a <= 360; a++ {
		on := len(bottom.copperAt(3+1.1*math.Cos(a*math.Pi/180), 3+1.1*math.Sin(a*math.Pi/180))) > 0
		if on && !last {
			spokes++
		}
		last = on
	}
	if spokes != 4 {
		t.Errorf("own plated pad has %d thermal spokes, want 4", spokes)
	}
	// Every consumer shows the same fill.
	svg := string(renderSVG(&d))
	if got := strings.Count(svg, `class="pour"`); got != 2 {
		t.Errorf("preview draws %d filled pours, want 2", got)
	}
	if board := string(renderKiCadPCB(&d)); strings.Count(board, "(filled_polygon ") != 2 || !strings.Contains(board, "thru_hole_only") {
		t.Error("KiCad export lacks the filled pours")
	}
}

func TestV0120ZoneClearanceIsUsed(t *testing.T) {
	t.Parallel()
	d := pourBoard("B.Cu")
	d.Zones[0].ClearanceNM = 800_000
	wantClean(t, &d)
	readGerber(t, manufacturingFiles(&d)["gerbers/B_Cu.gbr"]).ringClear(t, "0.8 mm zone clearance", 10, 10, 0.9+0.79)
}

func TestV0120NeighbouringPoursKeepClearance(t *testing.T) {
	t.Parallel()
	d := pourBoard()
	d.Zones = []Zone{
		{ID: "a", NetID: "gnd", Layer: "B.Cu", Polygon: rectangle(1, 1, 8, 19)},
		{ID: "b", NetID: "sig", Layer: "B.Cu", Polygon: rectangle(8, 1, 22, 19)},
	}
	img := readGerber(t, manufacturingFiles(&d)["gerbers/B_Cu.gbr"])
	if len(img.copperAt(7.95, 15)) == 0 || len(img.copperAt(8.3, 15)) == 0 {
		t.Error("a pour is missing")
	}
	for x := 8.01; x < 8.19; x += 0.02 {
		if hit := img.copperAt(x, 15); len(hit) > 0 {
			t.Fatalf("pours of two nets are closer than 0.2 mm at x=%.2f: %v", x, hit)
		}
	}
}

func TestV0120SplitPourIsReported(t *testing.T) {
	t.Parallel()
	d := pourBoard("B.Cu")
	wantClean(t, &d)
	// A trace of another net across the whole board cuts the pour in two.
	d.Traces = append(d.Traces, Trace{ID: "cut", NetID: "sig", Layer: "B.Cu", WidthNM: 300_000, Points: []Point{{XNM: 15 * mmNMTest, YNM: 400_000}, {XNM: 15 * mmNMTest, YNM: 19_600_000}}},
		Trace{ID: "join", NetID: "sig", Layer: "B.Cu", WidthNM: 300_000, Points: []Point{{XNM: 10 * mmNMTest, YNM: 10 * mmNMTest}, {XNM: 15 * mmNMTest, YNM: 10 * mmNMTest}}})
	wantCheck(t, &d, "NET_COPPER_DISCONNECTED", "g1.1", "g2.1", "pour-B.Cu", "2 pieces")
	d.Traces = append(d.Traces, Trace{ID: "bridge", NetID: "gnd", Layer: "F.Cu", WidthNM: 300_000, Points: []Point{{XNM: 3 * mmNMTest, YNM: 3 * mmNMTest}, {XNM: 27 * mmNMTest, YNM: 3 * mmNMTest}, {XNM: 27 * mmNMTest, YNM: 17 * mmNMTest}}})
	wantClean(t, &d)
}

// ---- item 2: plated holes on inner layers

func TestV0120InnerPlaneShortEndToEnd(t *testing.T) {
	t.Parallel()
	d := pourBoard("In1.Cu")
	wantClean(t, &d)
	inner := readGerber(t, manufacturingFiles(&d)["gerbers/In1_Cu.gbr"])
	inner.ringClear(t, "foreign barrel through the inner plane", 10, 10, 0.9+0.19)
	if len(inner.copperAt(3, 3)) == 0 || len(inner.copperAt(10, 10)) == 0 {
		t.Error("plated pads have no land on the inner layer")
	}
	// A foreign inner trace through the barrel is a short.
	d.Zones = nil
	d.Traces = append(d.Traces,
		Trace{ID: "g", NetID: "gnd", Layer: "In2.Cu", WidthNM: 300_000, Points: []Point{{XNM: 3 * mmNMTest, YNM: 3 * mmNMTest}, {XNM: 10 * mmNMTest, YNM: 10 * mmNMTest}, {XNM: 27 * mmNMTest, YNM: 17 * mmNMTest}}})
	wantCheck(t, &d, "PAD_TRACE_CLEARANCE", "s1:1", "g", "Short")
}

// ---- item 3: copper over holes, cutouts and the edge

func TestV0120HoleThroughTraceEndToEnd(t *testing.T) {
	t.Parallel()
	d := pourBoard("F.Cu", "B.Cu")
	d.Mechanical = &MechanicalSpec{Schema: mechanicalSchema, Datum: defaultMechanicalDatum(), MountingHoles: []MechanicalHole{{ID: "m1", XNM: 15 * mmNMTest, YNM: 10 * mmNMTest, DiameterNM: 3 * mmNMTest}}}
	wantCheck(t, &d, "COPPER_HOLE_CLEARANCE", "sig", "m1", "drilled through")
	d.Mechanical.MountingHoles[0].YNM = 15 * mmNMTest
	wantClean(t, &d)
	// The pours stay 0.25 mm away from the hole.
	readGerber(t, manufacturingFiles(&d)["gerbers/F_Cu.gbr"]).ringClear(t, "mounting hole", 15, 15, 1.5+0.24)
	readGerber(t, manufacturingFiles(&d)["gerbers/F_Cu.gbr"]).ringClear(t, "board edge corner", 0, 0, 0.24)
}

func TestV0120CopperOverCutoutAndOutline(t *testing.T) {
	t.Parallel()
	d := pourBoard()
	d.Traces[0].Points = []Point{{XNM: 10 * mmNMTest, YNM: 10 * mmNMTest}, {XNM: 20 * mmNMTest, YNM: 10 * mmNMTest}}
	d.Traces = append(d.Traces, Trace{ID: "g", NetID: "gnd", Layer: "F.Cu", WidthNM: 300_000, Points: []Point{{XNM: 3 * mmNMTest, YNM: 3 * mmNMTest}, {XNM: 27 * mmNMTest, YNM: 3 * mmNMTest}, {XNM: 27 * mmNMTest, YNM: 17 * mmNMTest}}})
	wantClean(t, &d)
	cut := d
	cut.Board.Cutouts = []BoardCutout{{ID: "slot", Kind: "slot", XNM: 15 * mmNMTest, YNM: 10 * mmNMTest, WidthNM: 1 * mmNMTest, HeightNM: 5 * mmNMTest}}
	wantCheck(t, &cut, "TRACE_EDGE_CLEARANCE", "sig", "cutout slot")
	// Both trace ends lie inside the outline; the notch between them does not.
	notch := d
	notch.Board.Outline = append(rectangle(0, 0, 30, 20)[:3], rectangle(0, 0, 0, 0)[0])
	notch.Board.Outline = []Point{{}, {XNM: 30 * mmNMTest}, {XNM: 30 * mmNMTest, YNM: 20 * mmNMTest}, {XNM: 16 * mmNMTest, YNM: 20 * mmNMTest}, {XNM: 16 * mmNMTest, YNM: 8 * mmNMTest}, {XNM: 14 * mmNMTest, YNM: 8 * mmNMTest}, {XNM: 14 * mmNMTest, YNM: 20 * mmNMTest}, {YNM: 20 * mmNMTest}}
	wantCheck(t, &notch, "TRACE_EDGE_CLEARANCE", "sig", "board edge")
	// Half the trace width counts.
	near := d
	near.Traces = append([]Trace(nil), d.Traces...)
	near.Traces[0].Points = []Point{{XNM: 10 * mmNMTest, YNM: 10 * mmNMTest}, {XNM: 10 * mmNMTest, YNM: 19_700_000}, {XNM: 20 * mmNMTest, YNM: 19_700_000}, {XNM: 20 * mmNMTest, YNM: 10 * mmNMTest}}
	wantCheck(t, &near, "TRACE_EDGE_CLEARANCE", "sig")
	holes := d
	holes.Mechanical = &MechanicalSpec{Schema: mechanicalSchema, Datum: defaultMechanicalDatum(), MountingHoles: []MechanicalHole{{ID: "a", XNM: 14 * mmNMTest, YNM: 15 * mmNMTest, DiameterNM: 2 * mmNMTest}, {ID: "b", XNM: 16 * mmNMTest, YNM: 15 * mmNMTest, DiameterNM: 2 * mmNMTest}}}
	wantCheck(t, &holes, "HOLE_TO_HOLE", "a", "b")
}

// ---- item 5: partial vias

func TestV0120PartialViaIsRejected(t *testing.T) {
	t.Parallel()
	d := pourBoard("B.Cu")
	d.Vias = []Via{{ID: "blind", NetID: "gnd", XNM: 5 * mmNMTest, YNM: 15 * mmNMTest, DiameterNM: 600_000, DrillNM: 300_000, FromLayer: "F.Cu", ToLayer: "In1.Cu"}}
	wantCheck(t, &d, "VIA_SPAN_UNSUPPORTED", "blind", "F.Cu", "B.Cu")
	d.Vias[0].ToLayer = "B.Cu"
	wantClean(t, &d)
	// The router, asked for inner layers, still makes through vias.
	d.Vias, d.Zones, d.Traces = nil, nil, nil
	d.Components[2].Pads[0] = Pad{ID: "1", PinID: "1", Shape: "rect", WidthNM: 1_000_000, HeightNM: 1_000_000, Layers: []string{"F.Cu"}}
	plan, err := suggestRoutes(&d, RouteOptions{NetIDs: []string{"sig"}, Layers: []string{"In1.Cu", "F.Cu"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range plan.Operations {
		if op.Via != nil && (op.Via.FromLayer != "F.Cu" || op.Via.ToLayer != "B.Cu") {
			t.Errorf("router made a partial via %+v", *op.Via)
		}
	}
}

// ---- item 6: connectivity

func TestV0120ConnectivityUsesRealShapes(t *testing.T) {
	t.Parallel()
	d := pourBoard()
	d.Components = []Component{surfacePart("a", 5, 5, "F.Cu", Point{}), surfacePart("b", 20, 5, "F.Cu", Point{})}
	for i := range d.Components {
		d.Components[i].Pads[0].WidthNM, d.Components[i].Pads[0].HeightNM = 4_000_000, 500_000
	}
	d.Nets = []Net{{ID: "n", Name: "N", Nodes: []Node{{ComponentID: "a", PinID: "1"}, {ComponentID: "b", PinID: "1"}}}}
	// The via is within the pad's circumscribed circle but 0.95 mm above it.
	d.Vias = []Via{{ID: "v", NetID: "n", XNM: 5 * mmNMTest, YNM: 6_500_000, DiameterNM: 600_000, DrillNM: 300_000, FromLayer: "F.Cu", ToLayer: "B.Cu"}}
	d.Traces = []Trace{
		{ID: "t1", NetID: "n", Layer: "B.Cu", WidthNM: 300_000, Points: []Point{{XNM: 5 * mmNMTest, YNM: 6_500_000}, {XNM: 20 * mmNMTest, YNM: 6_500_000}}},
		{ID: "t2", NetID: "n", Layer: "F.Cu", WidthNM: 300_000, Points: []Point{{XNM: 20 * mmNMTest, YNM: 5 * mmNMTest}, {XNM: 20 * mmNMTest, YNM: 6_500_000}}},
	}
	d.Vias = append(d.Vias, Via{ID: "v2", NetID: "n", XNM: 20 * mmNMTest, YNM: 6_500_000, DiameterNM: 600_000, DrillNM: 300_000, FromLayer: "F.Cu", ToLayer: "B.Cu"})
	wantCheck(t, &d, "NET_COPPER_DISCONNECTED", "a.1", "b.1")
	// A non-plated hole does not join layers.
	peg := pourBoard()
	peg.Components[2].Pads[0].NonPlated, peg.Components[2].Pads[0].Plated = true, false
	wantCheck(t, &peg, "NET_PAD_NON_PLATED", "s1")
}
