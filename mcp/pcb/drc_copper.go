package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// copperChecks are the checks on finished copper: clearances between nets,
// to the board profile and to holes, hole spacing, pours and connectivity.
// All of them read the shared copper model.
func copperChecks(m *copperModel) []Check {
	checks := []Check{}
	for _, group := range [][]Check{m.clearanceChecks(), m.edgeChecks(), m.holeChecks(), m.viaChecks(), m.zoneChecks(), m.netChecks(), m.maskChecks()} {
		sort.SliceStable(group, func(i, j int) bool {
			if group[i].Code != group[j].Code {
				return group[i].Code < group[j].Code
			}
			return strings.Join(group[i].ObjectIDs, "\x00") < strings.Join(group[j].ObjectIDs, "\x00")
		})
		checks = append(checks, group...)
	}
	return checks
}

func drcError(code, message string, ids ...string) Check {
	return Check{Code: code, Severity: "error", Message: message, ObjectIDs: ids}
}

func (m *copperModel) clearanceChecks() []Check {
	checks := []Check{}
	limit := m.def.Rules.MinClearanceNM
	for _, item := range m.items {
		limit = max64(limit, item.clearance)
	}
	codes := [3][3]string{
		copperPad:   {copperPad: "PAD_CLEARANCE", copperVia: "VIA_PAD_CLEARANCE", copperTrace: "PAD_TRACE_CLEARANCE"},
		copperVia:   {copperVia: "VIA_CLEARANCE", copperTrace: "VIA_TRACE_CLEARANCE"},
		copperTrace: {copperTrace: "TRACE_CLEARANCE"},
	}
	sweepBoxes(len(m.items), func(i int) *copperShape { return &m.items[i].box }, float64(limit), func(i, j int) {
		a, b := m.items[i], m.items[j]
		// A netless pad (unconnected pin) still shorts other copper it
		// touches, but two netless pads have nothing to short.
		if a.net == b.net || a.layers&b.layers == 0 {
			return
		}
		if a.kind > b.kind {
			a, b = b, a
		}
		if a.kind == copperPad && b.kind == copperPad {
			if pa, pb := m.pads[a.index], m.pads[b.index]; pa.ComponentID == pb.ComponentID && pa.PinID == pb.PinID {
				return
			}
		}
		need, source := m.clearance(a, b)
		gap := m.itemDistance(a, b, float64(need))
		if gap >= float64(need) {
			return
		}
		ids := []string{a.id, b.id}
		if a.kind == copperPad && b.kind == copperVia {
			ids = []string{b.id, a.id}
		}
		if gap <= 0 {
			checks = append(checks, drcError(codes[a.kind][b.kind], fmt.Sprintf("Short circuit: %s (%s) touches %s (%s). Move or re-route one of them", a.name, m.netLabel(a.net), b.name, m.netLabel(b.net)), ids...))
			return
		}
		checks = append(checks, drcError(codes[a.kind][b.kind], fmt.Sprintf("%s (%s) is %s from %s (%s); %s asks for %s. Move them apart or re-route", a.name, m.netLabel(a.net), mmText(gap), b.name, m.netLabel(b.net), source, mmText(float64(need))), ids...))
	})
	for _, item := range m.items {
		if class := m.classes[item.net]; item.kind == copperTrace && class != nil && class.TraceWidthNM > 0 {
			if width := m.def.Traces[item.index].WidthNM; width < class.TraceWidthNM {
				// A warning: necking down to reach a fine-pitch pad is normal.
				checks = append(checks, Check{Code: "TRACE_CLASS_WIDTH", Severity: "warning", Message: fmt.Sprintf("%s (%s) is %s wide; net class %s asks for %s. Widen it unless it is a short neck to a pad", item.name, m.netLabel(item.net), mmText(float64(width)), class.ID, mmText(float64(class.TraceWidthNM))), ObjectIDs: []string{item.id, class.ID}})
			}
		}
	}
	return checks
}

func (m *copperModel) netLabel(netID string) string {
	if netID == "" {
		return "no net"
	}
	for i := range m.def.Nets {
		if m.def.Nets[i].ID == netID && m.def.Nets[i].Name != "" {
			return "net " + m.def.Nets[i].Name
		}
	}
	return "net " + netID
}

func (m *copperModel) edgeChecks() []Check {
	checks := []Check{}
	codes := [3]string{copperPad: "PAD_EDGE_CLEARANCE", copperVia: "VIA_EDGE_CLEARANCE", copperTrace: "TRACE_EDGE_CLEARANCE"}
	need := float64(m.def.Rules.MinEdgeClearanceNM)
	for _, item := range m.items {
		gap, edge := math.MaxFloat64, ""
		for i := range item.shapes {
			if g, e := m.edgeDistance(&item.shapes[i]); g < gap {
				gap, edge = g, e
			}
		}
		if gap >= need && gap > 0 {
			continue
		}
		if gap <= 0 {
			checks = append(checks, drcError(codes[item.kind], fmt.Sprintf("Copper of %s runs into %s. Move it inside the board, at least %s from the edge", item.name, edge, mmText(need)), item.id))
			continue
		}
		checks = append(checks, drcError(codes[item.kind], fmt.Sprintf("Copper of %s is %s from %s; the rule is %s. Move it inward", item.name, mmText(gap), edge, mmText(need)), item.id))
	}
	return checks
}

func (m *copperModel) holeChecks() []Check {
	checks := []Check{}
	rule := float64(m.def.Rules.MinCopperToHoleNM)
	for h := range m.holes {
		hole := &m.holes[h]
		if !hole.needsCopperGap() {
			continue
		}
		for _, item := range m.items {
			need := rule
			if item.kind == copperPad && hole.kind == "pad" {
				if item.id == hole.id {
					continue
				}
				if m.pads[item.index].ComponentID+":"+m.pads[item.index].PinID != hole.pin && strings.HasPrefix(hole.pin, m.pads[item.index].ComponentID+":") {
					// Locating pegs next to the part's own lands are set by its
					// maker, often closer than the general rule. What the fab
					// needs there is that a wandering drill does not cut the
					// land: the same allowance as an annular ring.
					need = math.Min(need, float64(m.def.Rules.MinAnnularRingNM))
				}
			}
			if item.box.boxGap(&hole.shape) >= need {
				continue
			}
			gap := math.MaxFloat64
			for i := range item.shapes {
				gap = math.Min(gap, item.shapes[i].distance(&hole.shape))
			}
			if gap >= need {
				continue
			}
			message := fmt.Sprintf("Copper of %s is %s from %s; the rule is %s. Move one of them", item.name, mmText(gap), hole.label(), mmText(need))
			if gap <= 0 {
				message = fmt.Sprintf("%s is drilled through copper of %s. Move one of them, at least %s apart", capitalized(hole.label()), item.name, mmText(need))
			}
			checks = append(checks, drcError("COPPER_HOLE_CLEARANCE", message, item.id, hole.id))
		}
	}
	// Two drills need a wall between them or the second one breaks out into
	// the first. There is no separate rule; the wall must be at least as wide
	// as the smallest drill, the usual fab limit.
	wall := float64(m.def.Rules.MinDrillNM)
	sweepBoxes(len(m.holes), func(i int) *copperShape { return &m.holes[i].shape }, wall, func(i, j int) {
		a, b := &m.holes[i], &m.holes[j]
		gap := a.shape.distance(&b.shape)
		if gap >= wall {
			return
		}
		if a.pin != "" && a.pin == b.pin && a.shape.radius == b.shape.radius && a.shape.core[0] == b.shape.core[0] {
			return // one hole listed twice by the footprint
		}
		message := fmt.Sprintf("%s and %s are only %s apart; %s of material is needed between drilled holes. Move them apart", capitalized(a.label()), b.label(), mmText(gap), mmText(wall))
		if gap <= 0 {
			message = fmt.Sprintf("%s and %s overlap. Move them apart or remove one", capitalized(a.label()), b.label())
		}
		checks = append(checks, drcError("HOLE_TO_HOLE", message, a.id, b.id))
	})
	for h := range m.holes {
		hole := &m.holes[h]
		if gap, edge := m.edgeDistance(&hole.shape); gap <= 0 {
			checks = append(checks, drcError("HOLE_OUTSIDE_BOARD", fmt.Sprintf("%s breaks through %s. Move it inside the board", capitalized(hole.label()), edge), hole.id))
		}
	}
	return checks
}

func (h *boardHole) label() string {
	if h.kind == "pad" {
		return "the hole of " + h.name
	}
	return h.name
}

func capitalized(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (m *copperModel) viaChecks() []Check {
	checks := []Check{}
	rules := m.def.Rules
	for _, via := range m.def.Vias {
		if via.DrillNM > 0 && via.DrillNM < rules.MinDrillNM {
			checks = append(checks, drcError("VIA_DRILL_TOO_SMALL", fmt.Sprintf("Via %s has a %s drill; the smallest allowed is %s. Use a larger drill", via.ID, mmText(float64(via.DrillNM)), mmText(float64(rules.MinDrillNM))), via.ID))
		}
		if via.DrillNM > 0 && (via.DiameterNM-via.DrillNM)/2 < rules.MinAnnularRingNM {
			checks = append(checks, drcError("VIA_ANNULAR_RING", fmt.Sprintf("Via %s leaves a %s copper ring around its drill; %s is needed. Use a larger diameter or a smaller drill", via.ID, mmText(float64(via.DiameterNM-via.DrillNM)/2), mmText(float64(rules.MinAnnularRingNM))), via.ID))
		}
		if len(m.layers) < 2 || m.layerBit[via.FromLayer] == 0 || m.layerBit[via.ToLayer] == 0 {
			continue
		}
		top, bottom := m.layers[0].ID, m.layers[len(m.layers)-1].ID
		if !(via.FromLayer == top && via.ToLayer == bottom || via.FromLayer == bottom && via.ToLayer == top) {
			checks = append(checks, drcError("VIA_SPAN_UNSUPPORTED", fmt.Sprintf("Via %s goes from %s to %s only. The drill program makes through holes, so a blind or buried via would be drilled through every layer. Set it to %s and %s", via.ID, via.FromLayer, via.ToLayer, top, bottom), via.ID))
		}
	}
	return checks
}

func (m *copperModel) zoneChecks() []Check {
	checks := []Check{}
	nets := map[string]bool{}
	for _, net := range m.def.Nets {
		nets[net.ID] = true
	}
	fills := m.zoneFills()
	for i, zone := range m.def.Zones {
		if !idValid(zone.ID) {
			checks = append(checks, drcError("ZONE_ID_INVALID", "Copper zone has an invalid stable ID", zone.ID))
		}
		if !nets[zone.NetID] {
			checks = append(checks, drcError("ZONE_NET_MISSING", "Copper zone references a missing net", zone.ID, zone.NetID))
		}
		if m.layerBit[zone.Layer] == 0 {
			checks = append(checks, drcError("ZONE_LAYER_INVALID", "Copper zone layer is missing or not copper", zone.ID, zone.Layer))
			continue
		}
		if len(zone.Polygon) < 3 {
			checks = append(checks, drcError("ZONE_GEOMETRY", "Copper zone needs at least three polygon points", zone.ID))
			continue
		}
		if len(fills[i].Islands) == 0 {
			message := fmt.Sprintf("Pour %s makes no copper: other copper, holes or the board edge take all its area. Enlarge or move it", zone.ID)
			if fills[i].Dropped > 0 {
				message = fmt.Sprintf("Pour %s makes no copper: no pad, via or trace of %s reaches it on %s. Add a via or pad of that net inside it", zone.ID, m.netLabel(zone.NetID), zone.Layer)
			}
			checks = append(checks, Check{Code: "ZONE_NO_COPPER", Severity: "warning", Message: message, ObjectIDs: []string{zone.ID}})
		}
		for _, other := range m.def.Zones[i+1:] {
			if zone.Layer == other.Layer && zone.NetID != other.NetID && polygonsIntersect(zone.Polygon, other.Polygon) {
				checks = append(checks, drcError("ZONE_CLEARANCE", fmt.Sprintf("Pours %s (%s) and %s (%s) overlap on %s. Change one outline so they do not overlap", zone.ID, m.netLabel(zone.NetID), other.ID, m.netLabel(other.NetID), zone.Layer), zone.ID, other.ID))
			}
		}
	}
	return checks
}

// netChecks reports every net whose pads are not joined by finished copper,
// naming the separate groups.
func (m *copperModel) netChecks() []Check {
	checks := []Check{}
	padsByNode := map[string][]int{}
	hasPads := map[string]bool{}
	for i, pad := range m.pads {
		key := pad.ComponentID + ":" + pad.PinID
		padsByNode[key] = append(padsByNode[key], i)
		hasPads[pad.ComponentID] = true
	}
	for _, net := range m.def.Nets {
		groups := m.netGroups(net.ID)
		groupOf := map[*copperItem]int{}
		for g := range groups {
			for _, item := range groups[g].items {
				groupOf[item] = g
			}
		}
		nodes := 0
		routed := false
		members := map[int][]string{}
		order := []int{}
		for _, g := range groups {
			routed = routed || g.wired
		}
		for _, node := range net.Nodes {
			pads := padsByNode[node.ComponentID+":"+node.PinID]
			if len(pads) == 0 {
				if hasPads[node.ComponentID] {
					checks = append(checks, drcError("NET_PAD_MAPPING_MISSING", "Net pin has no matching native footprint pad", net.ID, node.ComponentID, node.PinID))
				}
				continue
			}
			nodes++
			conductors := 0
			for _, i := range pads {
				item := m.padItem[i]
				if item == nil || !item.conductor {
					continue
				}
				conductors++
				g := groupOf[item]
				if len(members[g]) == 0 {
					order = append(order, g)
				}
				members[g] = append(members[g], strings.TrimPrefix(item.name, "pad "))
				if !groups[g].wired {
					checks = append(checks, drcError("PAD_UNROUTED", fmt.Sprintf("Pad %s is not touched by a trace or pour of %s. Route it", strings.TrimPrefix(item.name, "pad "), m.netLabel(net.ID)), net.ID, node.ComponentID, m.pads[i].Pad.ID))
				}
			}
			if conductors == 0 {
				checks = append(checks, drcError("NET_PAD_NON_PLATED", fmt.Sprintf("Pin %s of %s only has a non-plated hole, which cannot carry %s. Use a plated pad or remove the pin from the net", node.PinID, node.ComponentID, m.netLabel(net.ID)), net.ID, node.ComponentID, node.PinID))
			}
		}
		if nodes < 2 || len(order) < 2 {
			if nodes >= 2 && !routed {
				// All pads in one group without a trace: they touch directly.
				continue
			}
			continue
		}
		if !routed {
			checks = append(checks, drcError("NET_UNROUTED", fmt.Sprintf("%s has pads but no trace or pour. Route it", capitalized(m.netLabel(net.ID))), net.ID))
			continue
		}
		parts := make([]string, 0, len(order))
		for _, g := range order {
			names := members[g]
			if len(names) > 6 {
				names = append(append([]string(nil), names[:6]...), fmt.Sprintf("%d more", len(names)-6))
			}
			parts = append(parts, strings.Join(names, ", "))
		}
		if len(parts) > 6 {
			parts = append(parts[:6:6], fmt.Sprintf("%d more pieces", len(order)-6))
		}
		message := fmt.Sprintf("%s is in %d separate pieces: %s. Join them with a trace or via", capitalized(m.netLabel(net.ID)), len(order), strings.Join(parts, " | "))
		for zi := range m.fills {
			if fill := &m.fills[zi]; fill.NetID == net.ID && len(fill.Islands) > 1 {
				message += fmt.Sprintf(". Pour %s on %s is cut into %d pieces by the copper and holes it must clear", fill.ZoneID, fill.Layer, len(fill.Islands))
			}
		}
		checks = append(checks, drcError("NET_COPPER_DISCONNECTED", message, net.ID))
	}
	return checks
}

// maskChecks looks for solder-mask webs too thin to survive.
func (m *copperModel) maskChecks() []Check {
	checks := []Check{}
	type opening struct {
		shape copperShape
		pad   *placedPad
		sides int
	}
	openings := []opening{}
	sides := outerSides(m.def)
	for i, pad := range m.pads {
		// A bare hole without copper (a locating peg) is no solder joint: if
		// its opening merges with the pad beside it, nothing can bridge. Its
		// distance to copper is checked by COPPER_HOLE_CLEARANCE.
		if m.padItem[i] == nil {
			continue
		}
		o := opening{shape: m.padItem[i].shapes[0], pad: pad}
		for s, side := range sides {
			if containsString(pad.Pad.Layers, side.CopperID) {
				o.sides |= 1 << s
			}
		}
		grow := float64(padMaskExpansion(m.def, pad.Pad))
		o.shape.radius += grow
		o.shape.minX, o.shape.minY, o.shape.maxX, o.shape.maxY = o.shape.minX-grow, o.shape.minY-grow, o.shape.maxX+grow, o.shape.maxY+grow
		openings = append(openings, o)
	}
	web := float64(m.def.Rules.MinSolderMaskSliverNM)
	sweepBoxes(len(openings), func(i int) *copperShape { return &openings[i].shape }, web, func(i, j int) {
		a, b := &openings[i], &openings[j]
		if a.sides&b.sides == 0 || coincidentLands(a.pad, b.pad) {
			return
		}
		if gap := a.shape.distance(&b.shape); gap < web {
			ida, idb := a.pad.ComponentID+":"+a.pad.Pad.ID, b.pad.ComponentID+":"+b.pad.Pad.ID
			checks = append(checks, drcError("SOLDER_MASK_SLIVER", fmt.Sprintf("The solder mask between pads %s and %s is %s wide; at least %s is needed or it flakes off and solder bridges. Move the parts apart or reduce the mask expansion", ida, idb, mmText(gap), mmText(web)), ida, idb))
		}
	})
	return checks
}

// coincidentLands reports whether two pads are one and the same land of a
// part listed twice, as USB-C receptacles do for A1/B12: same place, same
// size. There is one mask opening, so no web between them.
func coincidentLands(a, b *placedPad) bool {
	return a.ComponentID == b.ComponentID && pointDistance(a.Center, b.Center) < 1_000 && a.Pad.WidthNM == b.Pad.WidthNM && a.Pad.HeightNM == b.Pad.HeightNM && padShapeName(a.Pad) == padShapeName(b.Pad)
}
