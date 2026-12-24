package main

import (
	"fmt"
	"math"
	"strings"
)

type placedPad struct {
	ComponentID string
	PinID       string
	Pad         Pad
	Center      Point
	Corners     []Point
	Polygon     []Point
	NetID       string
}

func validateManufacturing(m *copperModel) []Check {
	def := m.def
	checks := []Check{}
	add := func(code, severity, message string, ids ...string) {
		checks = append(checks, Check{Code: code, Severity: severity, Message: message, ObjectIDs: ids})
	}
	layers := map[string]Layer{}
	for _, layer := range def.Board.Layers {
		layers[layer.ID] = layer
	}
	nets := map[string]Net{}
	for _, net := range def.Nets {
		nets[net.ID] = net
	}

	for _, component := range def.Components {
		pinIDs := map[string]bool{}
		for _, pin := range component.Pins {
			pinIDs[pin.ID] = true
		}
		if len(component.Pads) == 0 {
			add("FOOTPRINT_PAD_GEOMETRY_MISSING", "warning", "Component footprint has no native pad geometry; manufacturability and routing connectivity are incomplete", component.ID)
			continue
		}
		seen := map[string]bool{}
		for _, pad := range component.Pads {
			if !idValid(pad.ID) || seen[pad.ID] {
				code := "PAD_ID_INVALID"
				if seen[pad.ID] {
					code = "PAD_ID_DUPLICATE"
				}
				add(code, "error", "Footprint pad needs a unique stable ID", component.ID, pad.ID)
			}
			seen[pad.ID] = true
			if !pinIDs[pad.PinID] {
				add("PAD_PIN_MISSING", "error", "Footprint pad references a missing component pin", component.ID, pad.ID, pad.PinID)
			}
			if pad.WidthNM <= 0 || pad.HeightNM <= 0 {
				add("PAD_DIMENSIONS", "error", "Pad width and height must be positive", component.ID, pad.ID)
			}
			shape := strings.ToLower(strings.TrimSpace(pad.Shape))
			if shape != "rect" && shape != "roundrect" && shape != "circle" && shape != "oval" {
				add("PAD_SHAPE_UNKNOWN", "error", "Pad shape must be rect, roundrect, circle, or oval", component.ID, pad.ID)
			}
			if len(pad.Layers) == 0 {
				add("PAD_LAYERS_MISSING", "error", "Pad must declare at least one copper layer", component.ID, pad.ID)
			}
			for _, layerID := range pad.Layers {
				layer, ok := layers[layerID]
				if !ok || layer.Kind != "copper" {
					add("PAD_LAYER_INVALID", "error", "Pad layer is missing or is not copper", component.ID, pad.ID, layerID)
				}
			}
			if width, height := padDrillSize(pad); width > 0 {
				if smallest := min64(width, height); smallest < def.Rules.MinDrillNM {
					add("PAD_DRILL_TOO_SMALL", "error", fmt.Sprintf("Pad %s.%s has a %s drill; the smallest allowed is %s", component.Designator, pad.ID, mmText(float64(smallest)), mmText(float64(def.Rules.MinDrillNM))), component.ID, pad.ID)
				}
				if ring := min64(pad.WidthNM-width, pad.HeightNM-height) / 2; padIsPlated(pad) && ring < def.Rules.MinAnnularRingNM {
					add("PAD_ANNULAR_RING", "error", fmt.Sprintf("Pad %s.%s leaves %s of copper around its hole; %s is needed. Use a larger pad or a smaller hole", component.Designator, pad.ID, mmText(float64(ring)), mmText(float64(def.Rules.MinAnnularRingNM))), component.ID, pad.ID)
				}
			}
			placed := placePad(component, pad)
			outside := false
			for _, corner := range placed.Corners {
				if !inside(def.Board, corner.XNM, corner.YNM, 0) {
					outside = true
					break
				}
			}
			if outside {
				add("PAD_OUTSIDE_BOARD", "error", "Pad copper lies outside the board", component.ID, pad.ID)
			}
		}
	}

	for _, keepout := range def.Keepouts {
		validateKeepout(m, keepout, &checks)
	}
	for _, pair := range def.DifferentialPairs {
		validateDifferentialPair(def, pair, nets, &checks)
	}
	return checks
}

func placePad(component Component, pad Pad) *placedPad {
	angle := float64(component.Position.RotationUdeg) / 1e6 * math.Pi / 180
	rotate := func(x, y int64) Point {
		fx, fy := float64(x), float64(y)
		return Point{XNM: component.Position.XNM + int64(math.Round(fx*math.Cos(angle)-fy*math.Sin(angle))), YNM: component.Position.YNM + int64(math.Round(fx*math.Sin(angle)+fy*math.Cos(angle)))}
	}
	local := padLocalPolygon(pad)
	polygon := make([]Point, 0, len(local))
	for _, point := range local {
		polygon = append(polygon, rotate(pad.XNM+point.XNM, pad.YNM+point.YNM))
	}
	hw, hh := pad.WidthNM/2, pad.HeightNM/2
	return &placedPad{
		ComponentID: component.ID, PinID: pad.PinID, Pad: pad,
		Center:  rotate(pad.XNM, pad.YNM),
		Corners: []Point{rotate(pad.XNM-hw, pad.YNM-hh), rotate(pad.XNM+hw, pad.YNM-hh), rotate(pad.XNM+hw, pad.YNM+hh), rotate(pad.XNM-hw, pad.YNM+hh)},
		Polygon: polygon,
	}
}

// padLocalPolygon is the true pad outline (circle, obround, rounded rect or
// rect) in the component frame, flattened at the same resolution as the
// Gerber arcs so DRC sees the shape the fab receives.
func padLocalPolygon(pad Pad) []Point {
	if padShapeName(pad) == "circle" {
		return circlePolygon(Point{}, min64(pad.WidthNM, pad.HeightNM)/2, 32)
	}
	local := pad
	local.XNM, local.YNM = 0, 0
	return padLocalContour(local, 0).polygon()
}

// padDrillSize is the hole of a pad: the slot when one is given, else the
// round drill.
func padDrillSize(pad Pad) (width, height int64) {
	if pad.DrillWidthNM > 0 && pad.DrillHeightNM > 0 {
		return pad.DrillWidthNM, pad.DrillHeightNM
	}
	return pad.DrillNM, pad.DrillNM
}

func netHasCopper(def *Definition, netID string) bool {
	for _, trace := range def.Traces {
		if trace.NetID == netID {
			return true
		}
	}
	for _, zone := range def.Zones {
		if zone.NetID == netID {
			return true
		}
	}
	return false
}

type unionFind struct{ parent []int }

func newUnionFind(n int) *unionFind {
	u := &unionFind{parent: make([]int, n)}
	for i := range u.parent {
		u.parent[i] = i
	}
	return u
}
func (u *unionFind) find(x int) int {
	for u.parent[x] != x {
		u.parent[x] = u.parent[u.parent[x]]
		x = u.parent[x]
	}
	return x
}
func (u *unionFind) join(a, b int) {
	a, b = u.find(a), u.find(b)
	if a != b {
		u.parent[b] = a
	}
}

func validateKeepout(m *copperModel, keepout Keepout, checks *[]Check) {
	def := m.def
	add := func(code, severity, message string, ids ...string) {
		*checks = append(*checks, Check{Code: code, Severity: severity, Message: message, ObjectIDs: ids})
	}
	if !idValid(keepout.ID) || len(keepout.Polygon) < 3 {
		add("KEEPOUT_GEOMETRY", "error", "Keepout needs a stable ID and at least three polygon points", keepout.ID)
		return
	}
	kind := strings.ToLower(strings.TrimSpace(keepout.Kind))
	if kind != "antenna" && kind != "copper" && kind != "component" && kind != "all" {
		add("KEEPOUT_KIND_UNKNOWN", "error", "Keepout kind must be antenna, copper, component, or all", keepout.ID)
		return
	}
	checkCopper := kind == "antenna" || kind == "copper" || kind == "all"
	checkComponents := kind == "antenna" || kind == "component" || kind == "all"
	if checkCopper {
		area := newCopperShape(0, keepout.Polygon...)
		codes := [3]string{copperPad: "KEEPOUT_PAD", copperVia: "KEEPOUT_VIA", copperTrace: "KEEPOUT_TRACE"}
		for _, item := range m.items {
			if keepout.Layer != "" && item.layers&m.layerBit[keepout.Layer] == 0 {
				continue
			}
			for i := range item.shapes {
				if s := &item.shapes[i]; s.boxGap(&area) < 0 && s.distance(&area) < 0 {
					add(codes[item.kind], "error", fmt.Sprintf("Copper of %s enters the %s keepout %s. Move it out", item.name, kind, keepout.ID), keepout.ID, item.id)
					break
				}
			}
		}
		for _, zone := range def.Zones {
			if keepout.Layer != "" && keepout.Layer != zone.Layer {
				continue
			}
			if polygonsIntersect(zone.Polygon, keepout.Polygon) {
				add("KEEPOUT_ZONE", "error", "Copper zone enters a keepout", keepout.ID, zone.ID)
			}
		}
	}
	if checkComponents {
		for _, component := range def.Components {
			if component.ID == keepout.OwnerID {
				continue
			}
			if polygonsIntersect(bodyPolygon(component, componentBody(component)), keepout.Polygon) {
				add("KEEPOUT_COMPONENT", "error", "Component body enters a keepout", keepout.ID, component.ID)
			}
		}
	}
}

func validateDifferentialPair(def *Definition, pair DifferentialPair, nets map[string]Net, checks *[]Check) {
	add := func(code, severity, message string, ids ...string) {
		*checks = append(*checks, Check{Code: code, Severity: severity, Message: message, ObjectIDs: ids})
	}
	if !idValid(pair.ID) || pair.PositiveNetID == pair.NegativeNetID {
		add("DIFF_PAIR_INVALID", "error", "Differential pair needs a stable ID and two different nets", pair.ID)
		return
	}
	if _, ok := nets[pair.PositiveNetID]; !ok {
		add("DIFF_PAIR_NET_MISSING", "error", "Differential pair positive net is missing", pair.ID, pair.PositiveNetID)
	}
	if _, ok := nets[pair.NegativeNetID]; !ok {
		add("DIFF_PAIR_NET_MISSING", "error", "Differential pair negative net is missing", pair.ID, pair.NegativeNetID)
	}
	positive, negative := tracesForNet(def, pair.PositiveNetID), tracesForNet(def, pair.NegativeNetID)
	if len(positive) == 0 || len(negative) == 0 {
		add("DIFF_PAIR_UNROUTED", "error", "Both differential-pair nets need routed copper", pair.ID)
		return
	}
	posLength, negLength := tracesLength(positive), tracesLength(negative)
	if pair.MaxSkewNM <= 0 {
		add("DIFF_PAIR_SKEW_RULE", "error", "Differential pair max_skew_nm must be positive", pair.ID)
	} else if math.Abs(posLength-negLength) > float64(pair.MaxSkewNM) {
		add("DIFF_PAIR_SKEW", "error", fmt.Sprintf("Differential pair length skew %.3f mm exceeds %.3f mm", math.Abs(posLength-negLength)/1e6, float64(pair.MaxSkewNM)/1e6), pair.ID)
	}
	if pair.GapNM <= 0 {
		add("DIFF_PAIR_GAP_RULE", "error", "Differential pair gap_nm must be positive", pair.ID)
		return
	}
	minimum := math.MaxFloat64
	for _, a := range positive {
		for _, b := range negative {
			if a.Layer != b.Layer {
				continue
			}
			center := traceDistance(a, b)
			edge := center - float64(a.WidthNM+b.WidthNM)/2
			if edge < minimum {
				minimum = edge
			}
		}
	}
	if minimum == math.MaxFloat64 {
		add("DIFF_PAIR_LAYER", "error", "Differential-pair traces do not share a copper layer", pair.ID)
		return
	}
	tolerance := pair.GapToleranceNM
	if tolerance <= 0 {
		tolerance = max64(50_000, pair.GapNM/2)
	}
	if math.Abs(minimum-float64(pair.GapNM)) > float64(tolerance) {
		add("DIFF_PAIR_GAP", "error", fmt.Sprintf("Differential pair edge gap %.3f mm is outside %.3f ± %.3f mm", minimum/1e6, float64(pair.GapNM)/1e6, float64(tolerance)/1e6), pair.ID)
	}
}

func tracesForNet(def *Definition, netID string) []Trace {
	out := []Trace{}
	for _, trace := range def.Traces {
		if trace.NetID == netID {
			out = append(out, trace)
		}
	}
	return out
}

func tracesLength(traces []Trace) float64 {
	total := 0.0
	for _, trace := range traces {
		for i := 1; i < len(trace.Points); i++ {
			total += pointDistance(trace.Points[i-1], trace.Points[i])
		}
	}
	return total
}

func traceDistance(a, b Trace) float64 {
	minimum := math.MaxFloat64
	for i := 1; i < len(a.Points); i++ {
		for j := 1; j < len(b.Points); j++ {
			minimum = math.Min(minimum, segmentDistance(a.Points[i-1], a.Points[i], b.Points[j-1], b.Points[j]))
		}
	}
	return minimum
}

func pointToTraceDistance(point Point, trace Trace) float64 {
	minimum := math.MaxFloat64
	for i := 1; i < len(trace.Points); i++ {
		minimum = math.Min(minimum, pointSegmentDistance(point, trace.Points[i-1], trace.Points[i]))
	}
	return minimum
}

func traceIntersectsPolygon(trace Trace, polygon []Point) bool {
	for _, point := range trace.Points {
		if pointInPolygon(point, polygon) {
			return true
		}
	}
	for i := 1; i < len(trace.Points); i++ {
		for j := range polygon {
			if segmentsIntersect(trace.Points[i-1], trace.Points[i], polygon[j], polygon[(j+1)%len(polygon)]) {
				return true
			}
		}
	}
	return false
}

func polygonsIntersect(a, b []Point) bool {
	if len(a) < 3 || len(b) < 3 {
		return false
	}
	if pointInPolygon(a[0], b) || pointInPolygon(b[0], a) {
		return true
	}
	for i := range a {
		for j := range b {
			if segmentsIntersect(a[i], a[(i+1)%len(a)], b[j], b[(j+1)%len(b)]) {
				return true
			}
		}
	}
	return false
}

func pointInPolygon(point Point, polygon []Point) bool {
	inside := false
	for i, j := 0, len(polygon)-1; i < len(polygon); j, i = i, i+1 {
		a, b := polygon[i], polygon[j]
		if (a.YNM > point.YNM) != (b.YNM > point.YNM) && float64(point.XNM) < float64(b.XNM-a.XNM)*float64(point.YNM-a.YNM)/float64(b.YNM-a.YNM)+float64(a.XNM) {
			inside = !inside
		}
	}
	return inside
}

func pointDistance(a, b Point) float64 {
	return math.Hypot(float64(a.XNM-b.XNM), float64(a.YNM-b.YNM))
}

func padRadius(pad Pad) float64 { return math.Hypot(float64(pad.WidthNM), float64(pad.HeightNM)) / 2 }
func shareLayer(a, b []string) bool {
	for _, layer := range a {
		if containsString(b, layer) {
			return true
		}
	}
	return false
}
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
