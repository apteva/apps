package main

import (
	"math"
	"strconv"
	"strings"
)

// Reference designators on the silkscreen, drawn with a simple stroke font.

const (
	silkLineNM = int64(150_000)
	// silkPadGapNM keeps ink off the solder: fabs ask for 0.15 mm.
	silkPadGapNM = int64(150_000)
)

// silkTextHeights are tried in this order; below 0.8 mm text is not readable.
var silkTextHeights = []int64{1_000_000, 800_000}

// silkGlyphs are strokes on a grid 4 wide and 6 high, "x y" digit pairs.
var silkGlyphs = map[rune]string{
	'A': "00 04 26 44 40|02 42", 'B': "00 06 36 45 44 33 03|33 42 41 30 00", 'C': "41 30 10 01 05 16 36 45",
	'D': "00 06 26 44 42 20 00", 'E': "40 00 06 46|03 33", 'F': "00 06 46|03 33", 'G': "45 36 16 05 01 10 30 41 43 23",
	'H': "00 06|40 46|03 43", 'I': "10 30|20 26|16 36", 'J': "01 10 20 31 36|16 46", 'K': "00 06|02 46|13 40",
	'L': "06 00 40", 'M': "00 06 23 46 40", 'N': "00 06 40 46", 'O': "10 01 05 16 36 45 41 30 10",
	'P': "00 06 36 45 44 33 03", 'Q': "10 01 05 16 36 45 41 30 10|22 40", 'R': "00 06 36 45 44 33 03|23 40",
	'S': "01 10 30 41 42 33 13 04 05 16 36 45", 'T': "20 26|06 46", 'U': "06 01 10 30 41 46", 'V': "06 20 46",
	'W': "06 10 23 30 46", 'X': "00 46|06 40", 'Y': "06 23 46|23 20", 'Z': "06 46 00 40",
	'0': "10 01 05 16 36 45 41 30 10|01 45", '1': "14 26 20|10 30", '2': "05 16 36 45 44 00 40", '3': "05 16 36 45 44 33 42 41 30 10 01|13 33",
	'4': "30 36 02 42", '5': "46 06 03 33 42 41 30 00", '6': "36 16 04 01 10 30 41 42 33 03", '7': "06 46 10",
	'8': "13 04 05 16 36 45 44 33 13 02 01 10 30 41 42 33", '9': "10 30 42 45 36 16 05 04 13 43",
	'-': "13 33", '_': "00 40", '+': "13 33|22 24", '.': "20 21", '/': "00 46", ' ': "", '?': "05 16 36 45 44 23 22|20 21",
}

// silkTextStrokes draws text centred on the origin, reading along +X.
func silkTextStrokes(text string, height int64) (strokes [][]Point, width int64) {
	unit := float64(height) / 6
	letters := []rune(strings.ToUpper(text))
	width = int64(math.Round(float64(len(letters)*6-2) * unit))
	for i, letter := range letters {
		glyph, ok := silkGlyphs[letter]
		if !ok {
			glyph = silkGlyphs['?']
		}
		for _, line := range strings.Split(glyph, "|") {
			stroke := []Point{}
			for _, spot := range strings.Fields(line) {
				value, _ := strconv.Atoi(spot)
				x, y := float64(value/10+i*6)*unit-float64(width)/2, float64(value%10)*unit-float64(height)/2
				stroke = append(stroke, Point{XNM: int64(math.Round(x)), YNM: int64(math.Round(y))})
			}
			if len(stroke) > 1 {
				strokes = append(strokes, stroke)
			}
		}
	}
	return strokes, width
}

type silkText struct {
	component int
	strokes   [][]Point
}

// silkDesignators places the designator of every part on one side, next to
// its body: off the pads, holes and other texts, and inside the board. Where
// there is no room around the part it goes on the body, where it is covered
// after assembly. omitted lists parts for which neither fits.
func silkDesignators(def *Definition, back bool) (texts []silkText, omitted []int) {
	type obstacle struct {
		placeRect
		owner int
	}
	pads, holes, bodies, placed := []obstacle{}, []obstacle{}, []obstacle{}, []obstacle{}
	side := "F.Cu"
	if back {
		side = "B.Cu"
	}
	around := func(x, y, r int64) placeRect { return placeRect{x - r, y - r, x + r, y + r} }
	for i, c := range def.Components {
		for _, pad := range c.Pads {
			width, height := padDrillSize(pad)
			if !containsString(pad.Layers, side) && width <= 0 {
				continue
			}
			spot := placePad(c, pad)
			box := pointsRect(spot.Polygon).inflate(max64(0, padMaskExpansion(def, pad)))
			if width > 0 { // the hole of a peg can be larger than its pad
				hole := around(spot.Center.XNM, spot.Center.YNM, max64(width, height)/2)
				box = placeRect{min64(box.MinX, hole.MinX), min64(box.MinY, hole.MinY), max64(box.MaxX, hole.MaxX), max64(box.MaxY, hole.MaxY)}
			}
			pads = append(pads, obstacle{box, i})
		}
		if (c.Position.Side == "back") == back {
			bodies = append(bodies, obstacle{pointsRect(bodyPolygon(c, componentBody(c))).inflate(silkLineNM / 2), i})
		}
	}
	if def.Mechanical != nil {
		for _, hole := range def.Mechanical.MountingHoles {
			pads = append(pads, obstacle{around(hole.XNM, hole.YNM, hole.DiameterNM/2+boardMaskExpansion(def)), -1})
		}
	}
	for _, cutout := range def.Board.Cutouts {
		pads = append(pads, obstacle{pointsRect(boardCutoutContour(cutout)), -1})
	}
	for _, via := range def.Vias {
		if at := (obstacle{around(via.XNM, via.YNM, via.DiameterNM/2+boardMaskExpansion(def)), -1}); def.Rules.UntentedVias {
			pads = append(pads, at)
		} else {
			holes = append(holes, at)
		}
	}
	board := boardPolygon(def.Board)
	hits := func(r placeRect, list []obstacle, gap int64) bool {
		for i := range list {
			if rectsCloser(r, list[i].placeRect, gap) {
				return true
			}
		}
		return false
	}
	for i, c := range def.Components {
		name := strings.TrimSpace(c.Designator)
		if (c.Position.Side == "back") != back || name == "" || strings.HasPrefix(c.Footprint, "Fiducial") {
			continue
		}
		body := pointsRect(bodyPolygon(c, componentBody(c)))
		for _, pad := range pads {
			// Next to the part means next to its pads too.
			if pad.owner == i {
				body = placeRect{min64(body.MinX, pad.MinX), min64(body.MinY, pad.MinY), max64(body.MaxX, pad.MaxX), max64(body.MaxY, pad.MaxY)}
			}
		}
		try := func(height int64, tier int) bool {
			strokes, width := silkTextStrokes(name, height)
			middle := body.center()
			halfW, halfH := width/2+silkLineNM/2, height/2+silkLineNM/2
			gap := silkPadGapNM + silkLineNM/2
			type spot struct {
				x, y   int64
				turned bool
			}
			spots := []spot{
				{middle.XNM, body.MaxY + gap + halfH, false}, {middle.XNM, body.MinY - gap - halfH, false},
				{body.MinX - gap - halfW, middle.YNM, false}, {body.MaxX + gap + halfW, middle.YNM, false},
				{body.MinX - gap - halfH, middle.YNM, true}, {body.MaxX + gap + halfH, middle.YNM, true},
				{body.MinX + halfW, body.MaxY + gap + halfH, false}, {body.MaxX - halfW, body.MaxY + gap + halfH, false},
				{body.MinX + halfW, body.MinY - gap - halfH, false}, {body.MaxX - halfW, body.MinY - gap - halfH, false},
			}
			if tier == 2 {
				spots = []spot{{middle.XNM, middle.YNM, false}, {middle.XNM, middle.YNM, true}}
			}
			for _, s := range spots {
				w, h := halfW, halfH
				if s.turned {
					w, h = h, w
				}
				area := placeRect{s.x - w, s.y - h, s.x + w, s.y + h}
				if hits(area, pads, silkPadGapNM) || hits(area, placed, silkLineNM) || !rectInsidePolygon(area.inflate(max64(silkPadGapNM, def.Rules.MinEdgeClearanceNM)), board) {
					continue
				}
				if tier == 0 && hits(area, holes, 0) || tier < 2 && hits(area, bodies, silkLineNM/2) {
					continue
				}
				if tier == 2 {
					other := false
					for _, b := range bodies {
						other = other || b.owner != i && rectsCloser(area, b.placeRect, 0)
					}
					if other {
						continue
					}
				}
				text := silkText{component: i}
				for _, stroke := range strokes {
					line := make([]Point, len(stroke))
					for k, p := range stroke {
						if back {
							p.XNM = -p.XNM // read from the back
						}
						if s.turned {
							p = Point{XNM: -p.YNM, YNM: p.XNM}
						}
						line[k] = Point{XNM: s.x + p.XNM, YNM: s.y + p.YNM}
					}
					text.strokes = append(text.strokes, line)
				}
				texts = append(texts, text)
				placed = append(placed, obstacle{area, i})
				return true
			}
			return false
		}
		done := false
		for tier := 0; tier < 3 && !done; tier++ {
			for _, height := range silkTextHeights {
				if done = try(height, tier); done {
					break
				}
			}
		}
		if !done {
			omitted = append(omitted, i)
		}
	}
	return texts, omitted
}

// silkChecks names the parts whose designator found no room.
func silkChecks(def *Definition) []Check {
	names, ids := []string{}, []string{}
	for _, back := range []bool{false, true} {
		layer := "F.SilkS"
		if back {
			layer = "B.SilkS"
		}
		drawn := false
		for _, l := range def.Board.Layers {
			drawn = drawn || l.ID == layer && l.Kind == "silkscreen"
		}
		if !drawn {
			continue
		}
		_, omitted := silkDesignators(def, back)
		for _, i := range omitted {
			names, ids = append(names, def.Components[i].Designator), append(ids, def.Components[i].ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return []Check{{Code: "SILKSCREEN_NO_ROOM", Severity: "info", Message: "No free place on the silkscreen for the names of " + strings.Join(names, ", ") + ". Leave about 1.5 mm next to the part to have it printed", ObjectIDs: ids}}
}
