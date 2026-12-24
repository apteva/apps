package main

import (
	"fmt"
	"math"
)

// bodyOverlapNM2 is the smallest overlap that counts: 0.001 mm2. Parts that
// only touch along an edge are fine.
const bodyOverlapNM2 = 1e9

type partOutline struct {
	points []Point
	box    copperShape
	// real outlines come from the library or were declared. The others are
	// guessed from the pads, which is not enough for an error.
	real bool
}

func newPartOutline(points []Point, real bool) *partOutline {
	if len(points) < 3 {
		return nil
	}
	return &partOutline{points: points, box: newCopperShape(0, points...), real: real}
}

func outlineOverlap(a, b *partOutline) bool {
	if a == nil || b == nil || a.box.boxGap(&b.box) > 0 {
		return false
	}
	builder := &regionBuilder{}
	builder.addSolid(0, a.points)
	builder.addSolid(1, b.points)
	area := 0.0
	for _, loops := range builder.run(func(w *[regionWindGroups]int32) bool { return w[0] > 0 && w[1] > 0 }) {
		for _, loop := range loops {
			area += signedArea(loop)
		}
	}
	return area > bodyOverlapNM2
}

// bodyChecks finds parts that cannot be mounted next to each other. A part
// may reach over the board edge: connectors do so by design.
func bodyChecks(def *Definition) []Check {
	checks := []Check{}
	add := func(code, severity, message string, ids ...string) {
		checks = append(checks, Check{Code: code, Severity: severity, Message: message, ObjectIDs: ids})
	}
	bodies := make([]*partOutline, len(def.Components))
	yards := make([]*partOutline, len(def.Components))
	reach := make([]copperShape, len(def.Components))
	for i := range def.Components {
		c := def.Components[i]
		declared := c.Body != nil && c.Body.WidthNM > 0 && c.Body.HeightNM > 0
		bodies[i] = newPartOutline(bodyPolygon(c, componentBody(c)), declared)
		points := append([]Point(nil), bodies[i].points...)
		if libraryContractFrozen(&c) {
			yard := []Point{}
			for _, p := range c.FootprintSpec.Courtyard {
				yard = append(yard, placementTransform(c.Position, p))
			}
			yards[i] = newPartOutline(yard, true)
			points = append(points, yard...)
		}
		reach[i] = newCopperShape(0, points...)
	}
	const fix = "Move one of them, or put one on the other side"
	gap := math.Max(0, float64(def.Rules.MinCourtyardClearanceNM))
	sweepBoxes(len(def.Components), func(i int) *copperShape { return &reach[i] }, gap, func(i, j int) {
		if i > j {
			i, j = j, i
		}
		a, b := &def.Components[i], &def.Components[j]
		if (a.Position.Side == "back") != (b.Position.Side == "back") {
			return
		}
		severity := "warning"
		if bodies[i].real && bodies[j].real {
			severity = "error"
		}
		if outlineOverlap(bodies[i], bodies[j]) {
			add("COMPONENT_BODY_OVERLAP", severity, fmt.Sprintf("The bodies of %s and %s overlap, so they cannot both be mounted. %s", a.Designator, b.Designator, fix), a.ID, b.ID)
			return
		}
		// A courtyard also keeps the other part's body out.
		first, second := yards[i], yards[j]
		if first == nil {
			first = bodies[i]
		}
		if second == nil {
			second = bodies[j]
		}
		if (yards[i] != nil || yards[j] != nil) && first.real && second.real && outlineOverlap(first, second) {
			add("COURTYARD_OVERLAP", "error", fmt.Sprintf("The courtyards of %s and %s overlap: there is no room to place and solder them. %s", a.Designator, b.Designator, fix), a.ID, b.ID)
			return
		}
		if bodies[i].real && bodies[j].real && polygonDistance(bodies[i].points, bodies[j].points) < gap {
			add("COMPONENT_SPACING", "warning", fmt.Sprintf("The bodies of %s and %s are closer than the courtyard rule of %s", a.Designator, b.Designator, mmText(gap)), a.ID, b.ID)
		}
	})
	if def.Mechanical != nil {
		for _, hole := range def.Mechanical.MountingHoles {
			circle := newPartOutline(circlePolygon(Point{XNM: hole.XNM, YNM: hole.YNM}, max64(hole.DiameterNM, hole.HeadClearanceNM)/2, 32), true)
			for i := range bodies {
				if c := &def.Components[i]; bodies[i].real && outlineOverlap(bodies[i], circle) {
					add("COMPONENT_OVER_MOUNTING_HOLE", "warning", fmt.Sprintf("The body of %s is in the way of the screw in mounting hole %s. Move the part or the hole", c.Designator, hole.ID), c.ID, hole.ID)
				}
			}
		}
	}
	return checks
}
