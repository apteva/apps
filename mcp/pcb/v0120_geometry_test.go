package main

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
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

// ---- item 18: router obstacles

func TestV0120RouterAvoidsUnconnectedCopperAndHoles(t *testing.T) {
	t.Parallel()
	board := func() Definition {
		d := emptyDefinition("route")
		d.Board.WidthNM, d.Board.HeightNM = 20*mmNMTest, 10*mmNMTest
		d.Components = []Component{surfacePart("a", 3, 5, "F.Cu", Point{}), surfacePart("b", 17, 5, "F.Cu", Point{})}
		d.Nets = []Net{{ID: "n", Name: "N", Nodes: []Node{{ComponentID: "a", PinID: "1"}, {ComponentID: "b", PinID: "1"}}}}
		return d
	}
	cases := map[string]func(*Definition){
		"unconnected surface pad": func(d *Definition) { d.Components = append(d.Components, surfacePart("x", 10, 5, "F.Cu", Point{})) },
		"unconnected plated pad":  func(d *Definition) { d.Components = append(d.Components, platedPin("x", 10, 5)) },
		"non-plated peg": func(d *Definition) {
			peg := platedPin("x", 10, 5)
			peg.Pads[0].NonPlated, peg.Pads[0].Plated = true, false
			d.Components = append(d.Components, peg)
		},
		"mounting hole": func(d *Definition) {
			d.Mechanical = &MechanicalSpec{MountingHoles: []MechanicalHole{{ID: "mh", XNM: 10 * mmNMTest, YNM: 5 * mmNMTest, DiameterNM: 3_200_000}}}
		},
		"cutout": func(d *Definition) {
			d.Board.Cutouts = []BoardCutout{{ID: "slot", XNM: 10 * mmNMTest, YNM: 5 * mmNMTest, WidthNM: 2 * mmNMTest, HeightNM: 5 * mmNMTest}}
		},
		"notch in the outline": func(d *Definition) {
			at := func(x, y int64) Point { return Point{XNM: x * mmNMTest, YNM: y * mmNMTest} }
			d.Board.Outline = []Point{at(0, 0), at(20, 0), at(20, 10), at(11, 10), at(11, 3), at(9, 3), at(9, 10), at(0, 10)}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			d := board()
			change(&d)
			plan, err := suggestRoutes(&d, RouteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for _, op := range plan.Operations {
				if err := applyOperation(&d, op); err != nil {
					t.Fatal(err)
				}
			}
			if !newCopperModel(&d).padsConnected("n") {
				t.Fatalf("not routed: %+v", plan.Failures)
			}
			for _, message := range errorCodes(&d) {
				if !strings.HasPrefix(message, "MECHANICAL") {
					t.Error(message)
				}
			}
		})
	}
}

// ---- item 14: DRC time

func gridBoard(parts int, pours bool) Definition {
	d := emptyDefinition("grid")
	columns := 1
	for columns*columns < parts {
		columns++
	}
	d.Board.WidthNM, d.Board.HeightNM = int64(columns+1)*6*mmNMTest, int64(columns+1)*6*mmNMTest
	ground := Net{ID: "gnd", Name: "GND"}
	for i := 0; i < parts; i++ {
		id := fmt.Sprintf("p%d", i)
		c := Component{ID: id, Designator: id, Name: id, Footprint: "Grid", Position: Position{XNM: int64(i%columns+1) * 6 * mmNMTest, YNM: int64(i/columns+1) * 6 * mmNMTest, Side: "front"}}
		for k := int64(0); k < 4; k++ {
			pin := strconv.Itoa(int(k + 1))
			c.Pins = append(c.Pins, Pin{ID: pin, Number: pin, Pad: pin, ElectricalType: "passive"})
			c.Pads = append(c.Pads, Pad{ID: pin, PinID: pin, Shape: "roundrect", RoundrectRatio: 0.25, XNM: (k%2)*2_540_000 - 1_270_000, YNM: (k/2)*2_540_000 - 1_270_000, WidthNM: 1_500_000, HeightNM: 1_500_000, DrillNM: 800_000, Plated: true, Layers: []string{"F.Cu", "B.Cu"}})
		}
		d.Components = append(d.Components, c)
		ground.Nodes = append(ground.Nodes, Node{ComponentID: id, PinID: "1"}, Node{ComponentID: id, PinID: "3"})
		d.Nets = append(d.Nets, Net{ID: "n" + id, Name: "N" + id, Nodes: []Node{{ComponentID: id, PinID: "2"}, {ComponentID: id, PinID: "4"}}})
		x, y := c.Position.XNM+1_270_000, c.Position.YNM
		d.Traces = append(d.Traces, Trace{ID: "t" + id, NetID: "n" + id, Layer: "F.Cu", WidthNM: 250_000, Points: []Point{{XNM: x, YNM: y - 1_270_000}, {XNM: x, YNM: y + 1_270_000}}})
	}
	d.Nets = append(d.Nets, ground)
	if pours {
		for _, layer := range []string{"F.Cu", "B.Cu"} {
			d.Zones = append(d.Zones, Zone{ID: "z" + layer, NetID: "gnd", Layer: layer, Polygon: []Point{{}, {XNM: d.Board.WidthNM}, {XNM: d.Board.WidthNM, YNM: d.Board.HeightNM}, {YNM: d.Board.HeightNM}}})
		}
	}
	return d
}

// The old check of 1000 rounded pads took about a minute. The bound is far
// above the usual time so a busy machine does not fail the test.
func TestV0120LargeBoardDRCIsFast(t *testing.T) {
	t.Parallel()
	d := gridBoard(250, true)
	start := time.Now()
	wantClean(t, &d)
	if spent := time.Since(start); spent > 5*time.Second {
		t.Errorf("DRC of 1000 pads with two pours took %s", spent)
	}
	// Skipping far pairs must not hide a near one.
	d.Components[100].Position.XNM = d.Components[101].Position.XNM - 3_900_000
	d.Components[100].Position.YNM = d.Components[101].Position.YNM
	wantCheck(t, &d, "PAD_CLEARANCE", "p100", "p101")
}

// ---- item 4: back side

func TestV0120SideChangeTurnsTheFootprintOver(t *testing.T) {
	t.Parallel()
	for _, partID := range []string{"usb-c-gct-usb4105", "encoder-alps-ec11e-switch"} {
		part, ok := builtinLibraryPart(partID)
		if !ok {
			t.Fatal("missing part")
		}
		at := func(side string) Position {
			return Position{XNM: 20 * mmNMTest, YNM: 20 * mmNMTest, RotationUdeg: 90_000_000, Side: side}
		}
		place := func(side string) Component {
			d := emptyDefinition("side")
			c, err := instantiateLibraryPart(&d, part, LibraryPlacement{ComponentID: "j1", Designator: "J1", Position: at(side)})
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
		front, back := place("front"), place("back")
		d := emptyDefinition("side")
		d.Components = []Component{front}
		turn := func(side string) {
			pose := at(side)
			if err := applyOperation(&d, Operation{Type: "placement.set", ComponentID: "j1", Position: &pose}); err != nil {
				t.Fatal(err)
			}
		}
		turn("back")
		if !reflect.DeepEqual(d.Components[0], back) {
			t.Errorf("%s turned to the back differs from one placed there:\n%+v\n%+v", partID, d.Components[0], back)
		}
		turn("back") // moving again does not turn again
		turn("front")
		if !reflect.DeepEqual(d.Components[0], front) {
			t.Errorf("%s does not come back unchanged", partID)
		}
	}
}

func TestV0120PadsOnTheWrongSideAreReported(t *testing.T) {
	t.Parallel()
	d := emptyDefinition("side")
	d.Board.WidthNM, d.Board.HeightNM = 20*mmNMTest, 20*mmNMTest
	c := surfacePart("u1", 10, 10, "F.Cu", Point{XNM: -2 * mmNMTest}, Point{XNM: 2 * mmNMTest})
	d.Components = []Component{c}
	wantClean(t, &d)
	d.Components[0].Position.Side = "back" // as designs saved by 0.11 may be
	wantCheck(t, &d, "PAD_SIDE_MISMATCH", "u1", "Set its placement again")
	pose := d.Components[0].Position
	if err := applyOperation(&d, Operation{Type: "placement.set", ComponentID: "u1", Position: &pose}); err != nil {
		t.Fatal(err)
	}
	wantClean(t, &d)
	if pad := d.Components[0].Pads[0]; pad.XNM != 2*mmNMTest || pad.Layers[0] != "B.Cu" {
		t.Errorf("pad 1 after the fix: %+v", pad)
	}
}

func TestV0120PlacerModelsTheTurnedPart(t *testing.T) {
	t.Parallel()
	d := emptyDefinition("placer")
	d.Board.WidthNM, d.Board.HeightNM = 40*mmNMTest, 40*mmNMTest
	part, _ := builtinLibraryPart("encoder-alps-ec11e-switch")
	c, err := instantiateLibraryPart(&d, part, LibraryPlacement{ComponentID: "e1", Designator: "E1", Position: Position{XNM: 15 * mmNMTest, YNM: 20 * mmNMTest, Side: "front"}})
	if err != nil {
		t.Fatal(err)
	}
	d.Components = []Component{c}
	options, err := placementDefaults(&d, PlacementOptions{AllowBackSide: true})
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPlacer(&d, options)
	if err != nil {
		t.Fatal(err)
	}
	pose := Position{XNM: 25 * mmNMTest, YNM: 20 * mmNMTest, RotationUdeg: 90_000_000, Side: "back"}
	placeComponent(&d.Components[0], pose)
	for i, pad := range d.Components[0].Pads {
		if want, got := placePad(d.Components[0], pad).Center, p.padCenter(0, i, pose); want != got {
			t.Errorf("pad %s: placer has %v, board has %v", pad.ID, got, want)
		}
	}
}

// ---- item 11: assembly files

func TestV0120AssemblyKeepsHeadersAndFineRotation(t *testing.T) {
	t.Parallel()
	d := emptyDefinition("assembly")
	for i, designator := range []string{"HDR1", "HS1", "H1", "H2", "TP1"} {
		c := surfacePart(strings.ToLower(designator), float64(5+5*i), 5, "F.Cu", Point{XNM: -mmNMTest}, Point{XNM: mmNMTest})
		if designator == "H2" || designator == "TP1" {
			c = surfacePart(strings.ToLower(designator), float64(5+5*i), 5, "F.Cu", Point{})
		}
		c.Designator = designator
		d.Components = append(d.Components, c)
	}
	d.Components[0].Position.RotationUdeg = 22_500_000
	d.Components[1].Position.RotationUdeg = 359_999_900
	d.Components[2].Position.RotationUdeg = 359_600_000
	cpl, bom := string(renderJLCPlacementCSV(&d)), string(renderAssemblyBOM(&d))
	for designator, rotation := range map[string]string{"HDR1": "22.5", "HS1": "0", "H1": "359.6"} {
		line := ""
		for _, l := range strings.Split(cpl, "\n") {
			if strings.HasPrefix(l, designator+",") {
				line = strings.TrimSpace(l)
			}
		}
		if !strings.HasSuffix(line, ","+rotation) || !strings.Contains(bom, designator) {
			t.Errorf("%s: placement line %q, want rotation %s, and a BOM line in\n%s", designator, line, rotation, bom)
		}
	}
	skipped := map[string]bool{}
	for _, check := range checksOf(&d, "ASSEMBLY_PART_SKIPPED") {
		skipped[check.ObjectIDs[0]] = true
	}
	if len(skipped) != 2 || !skipped["h2"] || !skipped["tp1"] {
		t.Errorf("skipped parts named: %v", skipped)
	}
}

// ---- items 13 and 17: library parts

func TestV0120USBCIsCleanAndSliversStillCount(t *testing.T) {
	t.Parallel()
	d := emptyDefinition("usb")
	d.Board.WidthNM, d.Board.HeightNM = 30*mmNMTest, 30*mmNMTest
	part, _ := builtinLibraryPart("usb-c-gct-usb4105")
	c, err := instantiateLibraryPart(&d, part, LibraryPlacement{ComponentID: "j1", Designator: "J1", Position: Position{XNM: 15 * mmNMTest, YNM: 15 * mmNMTest, Side: "front"}})
	if err != nil {
		t.Fatal(err)
	}
	d.Components = []Component{c}
	wantClean(t, &d)
	// Two ordinary pads with 0.05 mm of mask between their openings.
	d.Components = []Component{surfacePart("u1", 15, 15, "F.Cu", Point{XNM: -575_000}, Point{XNM: 575_000})}
	d.Rules.MinClearanceNM = 100_000
	wantCheck(t, &d, "SOLDER_MASK_SLIVER", "u1")
}

func TestV0120BodyCentres(t *testing.T) {
	t.Parallel()
	place := func(id string) Component {
		d := emptyDefinition("body")
		part, ok := builtinLibraryPart(id)
		if !ok {
			t.Fatalf("no part %s", id)
		}
		c, err := instantiateLibraryPart(&d, part, LibraryPlacement{ComponentID: "x1", Designator: "X1", Position: Position{Side: "front"}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	for id, want := range map[string]Point{"usb-c-gct-usb4105": {}, "encoder-alps-ec11e-switch": {XNM: 7_500_000, YNM: -2_500_000}, "jst-sh-4-qwiic": {YNM: -450_000}} {
		body := componentBody(place(id))
		if body.OffsetXNM != want.XNM || body.OffsetYNM != want.YNM {
			t.Errorf("%s: body centre %d,%d want %v", id, body.OffsetXNM, body.OffsetYNM, want)
		}
	}
	// A DHT22 saved in the old +Y down frame, with no body offset.
	old := place(dht22PartID(t))
	want := *old.Body
	for i := range old.Pads {
		old.Pads[i].YNM = -old.Pads[i].YNM
	}
	for i := range old.FootprintSpec.Courtyard {
		old.FootprintSpec.Courtyard[i].YNM = -old.FootprintSpec.Courtyard[i].YNM
	}
	old.FootprintSpec.BodyCentre, old.FootprintSpec.Revision = nil, legacyLibraryRevision
	for name, offset := range map[string]int64{"unset": 0, "stamped": -want.OffsetYNM} {
		c := old
		c.Pads = append([]Pad(nil), old.Pads...)
		spec := *old.FootprintSpec
		spec.Courtyard = append([]Point(nil), spec.Courtyard...)
		c.FootprintSpec = &spec
		c.Body = &Body{WidthNM: want.WidthNM, HeightNM: want.HeightNM, OffsetYNM: offset}
		if !reframeLibraryComponent(&c) {
			t.Fatal("not reframed")
		}
		if *c.Body != want {
			t.Errorf("%s: reframed body %+v want %+v", name, *c.Body, want)
		}
	}
}

func dht22PartID(t *testing.T) string {
	t.Helper()
	for _, part := range builtinLibraryParts() {
		if strings.Contains(strings.ToLower(part.ID), "dht22") {
			return part.ID
		}
	}
	t.Fatal("no DHT22 in the library")
	return ""
}

// ---- item 7: the fabrication check compares geometry

// everythingBoard has library parts at odd angles on both sides, pours, vias,
// a slot, cutouts and rounded corners.
func everythingBoard(t *testing.T) Definition {
	t.Helper()
	d := pourBoard("F.Cu", "In1.Cu", "B.Cu")
	d.Board.WidthNM, d.Board.HeightNM, d.Board.CornerRadiusNM = 80*mmNMTest, 60*mmNMTest, 3*mmNMTest
	for i := range d.Zones {
		d.Zones[i].Polygon = rectangle(0, 0, 80, 60)
	}
	d.Board.Layers = append(d.Board.Layers, Layer{ID: "F.SilkS", Kind: "silkscreen", Order: 10}, Layer{ID: "B.SilkS", Kind: "silkscreen", Order: 11})
	d.Vias = []Via{{ID: "v1", NetID: "gnd", XNM: 5 * mmNMTest, YNM: 30 * mmNMTest, DiameterNM: 700_000, DrillNM: 300_000, FromLayer: "F.Cu", ToLayer: "B.Cu"}}
	d.Board.Cutouts = []BoardCutout{
		{ID: "round", Kind: "circle", XNM: 70 * mmNMTest, YNM: 50 * mmNMTest, DiameterNM: 4 * mmNMTest},
		{ID: "slot", Kind: "slot", XNM: 60 * mmNMTest, YNM: 50 * mmNMTest, WidthNM: 6 * mmNMTest, HeightNM: 2 * mmNMTest, RotationUdeg: 30_000_000},
		{ID: "plated-slot", Kind: "slot", XNM: 50 * mmNMTest, YNM: 50 * mmNMTest, WidthNM: 6 * mmNMTest, HeightNM: 2 * mmNMTest, RotationUdeg: 75_000_000, Plated: true},
		{ID: "poly", Kind: "polygon", Polygon: rectangle(40, 48, 43, 52)},
	}
	d.Mechanical = &MechanicalSpec{MountingHoles: []MechanicalHole{{ID: "mh", XNM: 75 * mmNMTest, YNM: 5 * mmNMTest, DiameterNM: 3_200_000}}}
	for i, id := range []string{"usb-c-gct-usb4105", "encoder-alps-ec11e-switch", "jst-sh-4-qwiic"} {
		part, ok := builtinLibraryPart(id)
		if !ok {
			t.Fatal(id)
		}
		side := []string{"front", "back"}[i%2]
		c, err := instantiateLibraryPart(&d, part, LibraryPlacement{ComponentID: fmt.Sprintf("x%d", i), Designator: fmt.Sprintf("X%d", i), Position: Position{XNM: int64(15+22*i) * mmNMTest, YNM: 32 * mmNMTest, RotationUdeg: int64(i+1) * 37_123_456, Side: side}})
		if err != nil {
			t.Fatal(err)
		}
		d.Components = append(d.Components, c)
	}
	attachNativeContracts(&d)
	return d
}

func TestV0120FabCheckComparesGeometry(t *testing.T) {
	t.Parallel()
	d := everythingBoard(t)
	if report := verifyManufacturingFiles(&d, manufacturingFiles(&d)); report.Status != "passed" {
		t.Fatalf("correct files fail: %+v", report.Checks)
	}
	for _, separation := range []string{"vscore", "tabs"} {
		_, report, err := panelizeFiles(&d, PanelOptions{Rows: 2, Columns: 2, SpacingNM: 2 * mmNMTest, RailWidthNM: 7 * mmNMTest, Separation: separation})
		if err != nil {
			t.Fatal(err)
		}
		if report.Verification.Status != "passed" {
			t.Fatalf("panel (%s) fails: %+v", separation, report.Verification.Checks)
		}
	}
	front := "gerbers/F_Cu.gbr"
	cases := []struct{ name, file, from, to, code string }{
		{"hole moved", pthDrillPath, "X5.000000Y30.000000", "X10.000000Y30.000000", "FAB_DRILL_GEOMETRY"},
		{"tool size", pthDrillPath, "C0.300000", "C2.000000", "FAB_DRILL_GEOMETRY"},
		{"trace start moved", front, "X10000000Y10000000D02*", "X11000000Y10000000D02*", "FAB_COPPER_GEOMETRY"},
		{"via land moved", front, "X5000000Y30000000D03*", "X5100000Y30000000D03*", "FAB_COPPER_GEOMETRY"},
		{"pad size", front, "C,1.800000", "C,1.700000", "FAB_COPPER_GEOMETRY"},
		{"trace width", front, "C,0.300000", "C,0.250000", "FAB_COPPER_GEOMETRY"},
		{"mask opening moved", "gerbers/F_Mask.gbr", "X75000000Y5000000D03*", "X75000000Y5200000D03*", "FAB_MASK_GEOMETRY"},
		{"outline corner moved", "gerbers/Edge_Cuts.gbr", "X77000000Y0D01*", "X76000000Y0D01*", "FAB_OUTLINE_GEOMETRY"},
		{"cutout moved", "gerbers/Edge_Cuts.gbr", "X40000000Y48000000", "X39000000Y48000000", "FAB_OUTLINE_GEOMETRY"},
		{"clear polarity", front, "%LPD*%", "%LPC*%", "FAB_GERBER_UNKNOWN"},
	}
	for _, c := range cases {
		files := manufacturingFiles(&d)
		body := string(files[c.file])
		if !strings.Contains(body, c.from) {
			t.Errorf("%s: %q is not in the file", c.name, c.from)
			continue
		}
		files[c.file] = []byte(strings.ReplaceAll(body, c.from, c.to))
		found := false
		for _, check := range verifyManufacturingFiles(&d, files).Checks {
			found = found || check.Code == c.code
		}
		if !found {
			t.Errorf("%s: not reported as %s", c.name, c.code)
		}
	}
	// The files of 0.11 drew the raw pour polygon over everything.
	raw := zoneFills(&d)
	for i := range raw {
		raw[i].Islands = []fillIsland{{Outer: rectangle(0.5, 0.5, 79.5, 59.5)}}
	}
	found := map[string]bool{}
	for _, check := range verifyManufacturingFiles(&d, manufacturingFilesWith(&d, &fabExtras{Fills: raw})).Checks {
		found[check.Code] = true
	}
	if !found["FAB_COPPER_GEOMETRY"] {
		t.Error("uncleared pour passes the fabrication check")
	}
	// Even a wrong shared fill is caught, because the pour is measured again.
	design, codes := newFabDesign(&d), map[string]bool{}
	lands, _ := design.copper("F.Cu")
	design.checkPour(func(code, message string, ids ...string) { codes[code+message] = true }, front, fabPolygon(rectangle(0.5, 0.5, 79.5, 59.5)), "gnd", lands)
	text := fmt.Sprint(codes)
	if !strings.Contains(text, "pad s1.1") || !strings.Contains(text, "pad X0.") || strings.Contains(text, "pad g1.1") {
		t.Errorf("pour over foreign pads: %s", text)
	}
}

// ---- item 10: KiCad export

func TestV0120KiCadExportKeepsAnglesHolesAndEdges(t *testing.T) {
	t.Parallel()
	d := everythingBoard(t)
	d.Rules.SolderMaskExpansionNM = 0
	text := string(renderKiCadPCB(&d))
	if report := verifyKiCadPCB(&d, []byte(text)); report.Status != "passed" {
		t.Fatalf("correct export fails: %+v", report.Checks)
	}
	// X1 is on the back: its drawings must not be on the front.
	back := text[strings.Index(text, `"X1"`):]
	back = back[:strings.Index(back, "(pad ")]
	if strings.Contains(back, `"F.`) || !strings.Contains(back, `"B.Fab"`) {
		t.Errorf("back part has front drawings: %s", back)
	}
	for name, change := range map[string][3]string{
		"pad angle":     {" 37.123456) (size", ") (size", "KICAD_PAD_GEOMETRY"},
		"mounting hole": {"(drill 3.200000)", "(drill 3.000000)", "KICAD_HOLE_GEOMETRY"},
		"cutout":        {"(gr_circle", "(gr_text", "KICAD_EDGE_GEOMETRY"},
		"part moved":    {`"B.Cu") (at 37.0`, `"B.Cu") (at 36.0`, "KICAD_PAD_GEOMETRY"},
	} {
		if !strings.Contains(text, change[0]) {
			t.Errorf("%s: %q is not in the export", name, change[0])
			continue
		}
		found := false
		for _, check := range verifyKiCadPCB(&d, []byte(strings.ReplaceAll(text, change[0], change[1]))).Checks {
			found = found || check.Code == change[2]
		}
		if !found {
			t.Errorf("%s: change not noticed", name)
		}
	}
	// Reading the file back gives the same copper and the same holes.
	imported, notes, err := importKiCadBoard("back", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Errorf("notes on our own file: %v", notes)
	}
	was, is := newFabDesign(&d), newFabDesign(imported)
	pairs := map[string][2][]fabObject{"plated": {was.drills(true), is.drills(true)}, "non-plated": {was.drills(false), is.drills(false)}}
	for _, layer := range []string{"F.Cu", "In1.Cu", "B.Cu"} {
		a, _ := was.copper(layer)
		b, _ := is.copper(layer)
		pairs[layer] = [2][]fabObject{a, b}
	}
	for name, pair := range pairs {
		actual := []fabOutline{}
		for _, o := range pair[1] {
			actual = append(actual, o.box.outline())
		}
		compareFabShapes(func(_, message string, _ ...string) { t.Error(message) }, "", name, wantedFrom(pair[0]), actual)
	}
}

// ---- item 15: KiCad import

func TestV0120KiCadImportOfForeignBoard(t *testing.T) {
	t.Parallel()
	board := `(kicad_pcb (version 20240108) (generator "pcbnew") (general (thickness 1.2))
 (layers (0 "F.Cu" signal) (31 "B.Cu" signal) (44 "Edge.Cuts" user))
 (net 0 "") (net 1 "USB_D+") (net 2 "USB_D-") (net 3 "GND")
 (footprint "Lib:Two" (layer "F.Cu") (at 110 60 45) (property "Reference" "R1")
  (fp_rect (start -2 -1) (end 2 1) (layer "F.Fab"))
  (pad "1" smd rect (at -1 0 45) (size 1 2) (layers "F.Cu" "F.Paste" "F.Mask") (net 1 "USB_D+"))
  (pad "2" smd rect (at 1 0 135) (size 1 2) (layers "F.Cu" "F.Paste" "F.Mask") (net 2 "USB_D-"))
  (pad "2" smd rect (at 3 0 45) (size 1 2) (layers "F.Cu" "F.Mask") (net 2 "USB_D-")))
 (segment (start 110 65) (end 112 65) (width 0.2) (layer "F.Cu") (net 3))
 (segment (start 114 67) (end 112 65) (width 0.2) (layer "F.Cu") (net 3))
 (segment (start 114 67) (end 116 67) (width 0.2) (layer "F.Cu") (net 3))
 (arc (start 116 67) (mid 117.414214 67.585786) (end 118 69) (width 0.2) (layer "F.Cu") (net 3))
 (zone (net 3) (net_name "GND") (layers "F&B.Cu") (name "pour") (connect_pads (clearance 0.3)) (polygon (pts (xy 101 51) (xy 119 51) (xy 119 79) (xy 101 79))))
 (zone (net 0) (net_name "") (layer "F.Cu") (keepout (tracks not_allowed)) (polygon (pts (xy 101 51) (xy 102 51) (xy 102 52))))
 (gr_text "hello" (at 105 55) (layer "F.SilkS"))
 (gr_line (start 120 80) (end 120 52) (layer "Edge.Cuts"))
 (gr_line (start 102 50) (end 118 50) (layer "Edge.Cuts"))
 (gr_line (start 100 80) (end 120 80) (layer "Edge.Cuts"))
 (gr_arc (start 118 50) (mid 119.414214 50.585786) (end 120 52) (layer "Edge.Cuts"))
 (gr_arc (start 100 52) (mid 100.585786 50.585786) (end 102 50) (layer "Edge.Cuts"))
 (gr_line (start 100 80) (end 100 52) (layer "Edge.Cuts"))
 (gr_rect (start 105 70) (end 108 72) (layer "Edge.Cuts"))
 (gr_circle (center 115 75) (end 116 75) (layer "Edge.Cuts")))`
	d, notes, err := importKiCadBoard("foreign", []byte(board))
	if err != nil {
		t.Fatal(err)
	}
	if d.Nets[0].ID == d.Nets[1].ID || len(d.Nets) != 3 {
		t.Errorf("nets %+v", d.Nets)
	}
	if d.Board.WidthNM != 20*mmNMTest || d.Board.HeightNM != 30*mmNMTest || d.Board.ThicknessNM != 1_200_000 {
		t.Errorf("board %d x %d x %d", d.Board.WidthNM, d.Board.HeightNM, d.Board.ThicknessNM)
	}
	area := math.Abs(signedArea(d.Board.Outline)) / 1e12
	if want := 600 - 2*(4-math.Pi); math.Abs(area-want) > 0.05 {
		t.Errorf("outline area %.3f, want %.3f", area, want)
	}
	if len(d.Board.Cutouts) != 2 {
		t.Fatalf("cutouts %+v", d.Board.Cutouts)
	}
	for _, cutout := range d.Board.Cutouts {
		if cutout.Kind == "circle" && (cutout.XNM != 15*mmNMTest || cutout.YNM != 5*mmNMTest || cutout.DiameterNM != 2*mmNMTest) {
			t.Errorf("round cutout %+v", cutout)
		}
	}
	r1 := d.Components[0]
	if r1.Position.XNM != 10*mmNMTest || r1.Position.YNM != 20*mmNMTest || r1.Body.WidthNM != 4*mmNMTest {
		t.Errorf("R1 at %+v body %+v", r1.Position, r1.Body)
	}
	if p := r1.Pads[0]; p.WidthNM != mmNMTest || p.HeightNM != 2*mmNMTest {
		t.Errorf("pad 1 keeps its size against the part: %+v", p)
	}
	if p := r1.Pads[1]; p.WidthNM != 2*mmNMTest || p.HeightNM != mmNMTest {
		t.Errorf("pad 2 is turned 90 degrees against the part: %+v", p)
	}
	if r1.Pads[1].ID == r1.Pads[2].ID || r1.Pads[1].PinID != r1.Pads[2].PinID || len(r1.Pins) != 2 {
		t.Errorf("two pads of pin 2: %+v, pins %+v", r1.Pads, r1.Pins)
	}
	if len(d.Traces) != 1 || len(d.Traces[0].Points) < 8 {
		t.Errorf("track pieces were not joined: %+v", d.Traces)
	}
	if len(d.Zones) != 2 || d.Zones[0].ClearanceNM != 300_000 || d.Zones[0].NetID != "GND" {
		t.Errorf("zones %+v", d.Zones)
	}
	if text := strings.Join(notes, "; "); !strings.Contains(text, "1 keep-out area") || !strings.Contains(text, "1 drawing or text") {
		t.Errorf("notes %q", text)
	}
}

func TestV0120KiCadImportOfManySegments(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString(`(kicad_pcb (net 1 "A") (gr_rect (start 0 0) (end 100 100) (layer "Edge.Cuts"))`)
	for i := 0; i < 3000; i++ {
		fmt.Fprintf(&b, ` (segment (start %.2f 50) (end %.2f 50) (width 0.2) (layer "F.Cu") (net 1))`, 1+float64(i)*0.03, 1+float64(i+1)*0.03)
	}
	b.WriteString(")")
	d, err := importKiCadPCB("long", []byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if err := structuralLimits(d); err != nil {
		t.Errorf("%d traces: %v", len(d.Traces), err)
	}
}

// ---- item 16: damaged files

func TestV0120KiCadReadersSurviveDamagedFiles(t *testing.T) {
	t.Parallel()
	readers := func(body string) (err error) {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("reader crashed: %v on %.200s", r, body)
			}
		}()
		_, err = importKiCadPCB("x", []byte(body))
		_, _ = importKiCadFootprint([]byte(body))
		_, _ = parseKiCadSchematic([]byte(body))
		return err
	}
	for _, body := range []string{
		`(kicad_pcb (footprint "a" (pad "1" smd rect)))`, `(kicad_pcb (footprint) (net) (segment) (via) (zone) (arc) (gr_line) (gr_arc (layer "Edge.Cuts")))`,
		`(kicad_sch (wire) (symbol) (junction) (label) (paper) (title_block) (lib_symbols (symbol)))`, `(footprint "a" (pad))`, `()`, `(`, `)`, ``, `(())`,
	} {
		_ = readers(body)
	}
	if err := readers(strings.Repeat("(a ", 5_000_000)); err == nil || !strings.Contains(err.Error(), "nested") {
		t.Errorf("deep nesting: %v", err)
	}
	// A quoted parenthesis is text.
	d, err := importKiCadPCB("x", []byte(`(kicad_pcb (net 1 ")") (net 2 "(") (net 3 "C"))`))
	if err != nil || len(d.Nets) != 3 || d.Nets[0].Name != ")" {
		t.Errorf("quoted parentheses: %v %+v", err, d)
	}
	example := dht22SensorNodeExample()
	sch, err := os.ReadFile("testdata/led_resistor.kicad_sch")
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewSource(1))
	remove := regexp.MustCompile(`\([a-z_]+ [^()]*\)`)
	for _, source := range []string{string(renderKiCadPCB(&example)), string(sch)} {
		spots := remove.FindAllStringIndex(source, -1)
		for i := 0; i < 60; i++ {
			body := source
			for k := 0; k < 4; k++ {
				spot := spots[r.Intn(len(spots))]
				if spot[1] < len(body) {
					body = body[:spot[0]] + body[spot[1]:]
				}
			}
			_ = readers(body)
		}
	}
}

func TestV0120SchematicUsesLibName(t *testing.T) {
	t.Parallel()
	symbol := func(name string, x int) string {
		return fmt.Sprintf(`(symbol "%s" (symbol "%s_1_1" (pin passive line (at %d 0 0) (length 1) (name "A") (number "1"))))`, name, name, x)
	}
	doc, err := parseKiCadSchematic([]byte(`(kicad_sch (lib_symbols ` + symbol("Device:R", 1) + symbol("R_1", 5) + `) (symbol (lib_name "R_1") (lib_id "Device:R") (at 50 50 0) (property "Reference" "R1")))`))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Placed) != 1 || doc.Placed[0].LibID != "R_1" {
		t.Errorf("symbol taken from %+v", doc.Placed)
	}
}

// ---- item 8: net classes

func TestV0120NetClassesAreEnforced(t *testing.T) {
	t.Parallel()
	d := pourBoard()
	at := func(x, y float64) Point { return Point{XNM: int64(x * 1e6), YNM: int64(y * 1e6)} }
	d.Traces = []Trace{
		{ID: "power", NetID: "gnd", Layer: "F.Cu", WidthNM: 300_000, Points: []Point{at(3, 3), at(3, 9.4), at(27, 9.4), at(27, 17)}},
		{ID: "sig", NetID: "sig", Layer: "F.Cu", WidthNM: 300_000, Points: []Point{at(10, 10), at(10, 12), at(20, 12), at(20, 10)}},
	}
	d.Components[2].Position.YNM, d.Components[3].Position.YNM = 11*mmNMTest, 11*mmNMTest
	d.Traces[1].Points = []Point{at(10, 11), at(20, 11)}
	wantClean(t, &d) // 1.3 mm between the traces
	d.NetClasses = []NetClass{{ID: "mains", NetIDs: []string{"gnd"}, ClearanceNM: 2 * mmNMTest, TraceWidthNM: 500_000}}
	wantCheck(t, &d, "TRACE_CLEARANCE", "power", "sig", "2 mm")
	if width := checksOf(&d, "TRACE_CLASS_WIDTH"); len(width) != 1 || width[0].ObjectIDs[0] != "power" {
		t.Errorf("trace width below its class: %+v", width)
	}
}

// ---- item 9: drills

func TestV0120SmallDrillsAndSlots(t *testing.T) {
	t.Parallel()
	d := pourBoard()
	d.Vias = []Via{{ID: "tiny", NetID: "gnd", XNM: 5 * mmNMTest, YNM: 15 * mmNMTest, DiameterNM: 500_000, DrillNM: 100_000, FromLayer: "F.Cu", ToLayer: "B.Cu"}}
	wantCheck(t, &d, "VIA_DRILL_TOO_SMALL", "tiny", "0.2 mm")
	d = pourBoard()
	pad := &d.Components[0].Pads[0]
	pad.DrillNM, pad.DrillWidthNM, pad.DrillHeightNM = 0, 1_000_000, 150_000
	wantCheck(t, &d, "PAD_DRILL_TOO_SMALL", "g1")
	pad.DrillWidthNM, pad.DrillHeightNM = 1_700_000, 500_000 // 0.05 mm ring at the slot's ends
	wantCheck(t, &d, "PAD_ANNULAR_RING", "g1")
}

// ---- item 12: parts on top of each other

func TestV0120PartsThatOverlap(t *testing.T) {
	t.Parallel()
	d := emptyDefinition("bodies")
	d.Board.WidthNM, d.Board.HeightNM = 40*mmNMTest, 40*mmNMTest
	part, _ := builtinLibraryPart("usb-c-gct-usb4105")
	place := func(id string, x, y float64, side string) Component {
		empty := emptyDefinition("part")
		c, err := instantiateLibraryPart(&empty, part, LibraryPlacement{ComponentID: id, Designator: strings.ToUpper(id), Position: Position{XNM: int64(x * 1e6), YNM: int64(y * 1e6), Side: side}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	// Reaching over the board edge is what an edge connector does.
	d.Components = []Component{place("j1", 10, 20, "front"), place("j2", 21, 20, "front")}
	d.Components[0].Body.OffsetYNM = 22 * mmNMTest
	wantClean(t, &d)
	d.Components = []Component{place("j1", 10, 20, "front"), place("j2", 20, 20, "front")}
	wantCheck(t, &d, "COURTYARD_OVERLAP", "J1", "J2", "Move one")
	d.Components = []Component{place("j1", 10, 20, "front"), place("j2", 18, 20, "front")}
	wantCheck(t, &d, "COMPONENT_BODY_OVERLAP", "J1", "J2")
	d.Components = []Component{place("j1", 10, 20, "front"), place("j2", 10.64, 30, "back")}
	d.Components[1].Position.YNM = 28 * mmNMTest
	if found := append(checksOf(&d, "COURTYARD_OVERLAP"), checksOf(&d, "COMPONENT_BODY_OVERLAP")...); len(found) != 0 {
		t.Errorf("parts on two sides: %+v", found)
	}
	// Guessed bodies only warn.
	d.Components = []Component{surfacePart("a", 10, 10, "F.Cu", Point{}), surfacePart("b", 11.4, 10, "F.Cu", Point{})}
	wantClean(t, &d)
	if found := checksOf(&d, "COMPONENT_BODY_OVERLAP"); len(found) != 1 || found[0].Severity != "warning" {
		t.Errorf("guessed bodies: %+v", found)
	}
}

// ---- item 19: schematic pins

func TestV0120SchematicWithRepeatedPinNumbers(t *testing.T) {
	t.Parallel()
	d := emptyDefinition("pins")
	for _, id := range []string{"j1", "u1"} {
		c := surfacePart(id, 10, 10, "F.Cu", Point{}, Point{XNM: 2 * mmNMTest}, Point{XNM: 4 * mmNMTest}, Point{XNM: 6 * mmNMTest})
		c.Designator = strings.ToUpper(id)
		for i := range c.Pins {
			c.Pins[i].ID, c.Pins[i].Number = []string{"gnd-a", "gnd-b", "vcc", "sig"}[i], []string{"1", "1", "2", "3"}[i]
			c.Pads[i].PinID = c.Pins[i].ID
		}
		d.Components = append(d.Components, c)
	}
	for _, pin := range []string{"gnd-a", "gnd-b", "vcc", "sig"} {
		d.Nets = append(d.Nets, Net{ID: pin, Name: pin, Nodes: []Node{{ComponentID: "j1", PinID: pin}, {ComponentID: "u1", PinID: pin}}})
	}
	d.Schematic = generateSchematic(&d)
	for _, check := range schematicChecks(&d) {
		if check.Severity != "info" {
			t.Errorf("%s: %s %v", check.Code, check.Message, check.ObjectIDs)
		}
	}
}

// ---- item 20: silkscreen, report order, solids

func TestV0120DesignatorsArePrintedOffThePads(t *testing.T) {
	t.Parallel()
	d := everythingBoard(t)
	files := manufacturingFiles(&d)
	for _, side := range []struct {
		file, mask string
		back       bool
		want       int
	}{{"gerbers/F_SilkS.gbr", "F.Cu", false, 6}, {"gerbers/B_SilkS.gbr", "B.Cu", true, 1}} {
		texts, omitted := silkDesignators(&d, side.back)
		if len(texts) != side.want || len(omitted) != 0 {
			t.Fatalf("%s: %d names, %d without room", side.file, len(texts), len(omitted))
		}
		_, image, _ := parseGerberForVerification(side.file, files[side.file], d.Board)
		drawn := map[[4]float64]bool{}
		for _, s := range image.strokes {
			drawn[[4]float64{s.x0, s.y0, s.x1, s.y1}] = true
		}
		openings := newFabDesign(&d).maskOpenings(side.mask)
		for _, text := range texts {
			for _, stroke := range text.strokes {
				for i := 1; i < len(stroke); i++ {
					line := [4]float64{float64(stroke[i-1].XNM), float64(stroke[i-1].YNM), float64(stroke[i].XNM), float64(stroke[i].YNM)}
					if !drawn[line] {
						t.Fatalf("%s: a stroke of %s is not in the file", side.file, d.Components[text.component].Designator)
					}
					for _, o := range openings {
						if gap := o.box.segmentGap(line[0], line[1], line[2], line[3]) - 75_000; gap < 100_000 {
							t.Fatalf("%s: %s is %.0f nm from %s", side.file, d.Components[text.component].Designator, gap, o.name)
						}
					}
				}
			}
		}
	}
	for letter, glyph := range silkGlyphs {
		for _, spot := range strings.Fields(strings.ReplaceAll(glyph, "|", " ")) {
			if len(spot) != 2 || spot[0] > '4' || spot[1] > '6' {
				t.Errorf("glyph %c: point %s is outside the letter", letter, spot)
			}
		}
	}
	// No place at all: said, not printed over the pad.
	small := emptyDefinition("small")
	small.Board.WidthNM, small.Board.HeightNM = 3*mmNMTest, 3*mmNMTest
	small.Components = []Component{surfacePart("R1", 1.5, 1.5, "F.Cu", Point{})}
	if found := checksOf(&small, "SILKSCREEN_NO_ROOM"); len(found) != 1 || found[0].Severity != "info" {
		t.Errorf("no room: %+v", found)
	}
}

func TestV0120ReportOrderIsStable(t *testing.T) {
	t.Parallel()
	d := emptyDefinition("order")
	for i := 0; i < 12; i++ {
		c := surfacePart(fmt.Sprintf("u%d", i), float64(5+7*(i%4)), float64(5+7*(i/4)), "F.Cu", Point{}, Point{XNM: 2 * mmNMTest}, Point{YNM: 2 * mmNMTest})
		c.Pins[0].ElectricalType, c.Pins[1].ElectricalType, c.Pins[2].ElectricalType = "input", "output", "no_connect"
		d.Components = append(d.Components, c)
	}
	first := validateDefinition(&d).Checks
	for i := 0; i < 10; i++ {
		if !reflect.DeepEqual(first, validateDefinition(&d).Checks) {
			t.Fatal("two runs give the checks in a different order")
		}
	}
	if found := checksOf(&d, "PIN_UNCONNECTED"); len(found) != 24 {
		t.Errorf("%d unconnected pins, want 24 (no_connect pins are meant to be open)", len(found))
	}
}

func TestV0120SolidsAreClosedAndOutwards(t *testing.T) {
	t.Parallel()
	volume := func(triangles []solidTriangle) float64 {
		sum := 0.0
		edges := map[[2]solidPoint]int{}
		for _, t := range triangles {
			sum += (t.A.X*(t.B.Y*t.C.Z-t.B.Z*t.C.Y) - t.A.Y*(t.B.X*t.C.Z-t.B.Z*t.C.X) + t.A.Z*(t.B.X*t.C.Y-t.B.Y*t.C.X)) / 6
			for _, e := range [][2]solidPoint{{t.A, t.B}, {t.B, t.C}, {t.C, t.A}} {
				edges[e]++
				edges[[2]solidPoint{e[1], e[0]}]--
			}
		}
		for e, n := range edges {
			if n != 0 {
				t.Errorf("open edge %v", e)
				break
			}
		}
		return sum
	}
	box := ComponentEnvelope{WidthNM: 10 * mmNMTest, DepthNM: 10 * mmNMTest, ZMinNM: 0, ZMaxNM: 2 * mmNMTest, RotationUdeg: 30_000_000}
	if v := volume(orientedBoxTriangles(box)); math.Abs(v-200) > 1e-6 {
		t.Errorf("box volume %.3f, want 200", v)
	}
	at := func(x, y int64) Point { return Point{XNM: x * mmNMTest, YNM: y * mmNMTest} }
	u := []Point{at(0, 0), at(50, 0), at(50, 40), at(40, 40), at(40, 10), at(10, 10), at(10, 40), at(0, 40)}
	for name, outline := range map[string][]Point{"counter-clockwise": u, "clockwise": reversedPoints(append([]Point(nil), u...))} {
		if v := volume(prismTriangles(outline, 0, 1)); math.Abs(v-1100) > 1e-6 {
			t.Errorf("%s U-shaped board: volume %.3f, want 1100", name, v)
		}
	}
}
