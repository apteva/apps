package main

import (
	"regexp"
	"strconv"
	"strings"
)

// One reader for resistor and capacitor value text, shared by the simulation
// and the LCSC matcher so both see the same part. The case of the m prefix
// matters: "1m" is one milliohm, "1M" is one megohm.

// passiveValue is a readable value plus the ratings written after it.
type passiveValue struct {
	Value     float64 // ohms or farads
	Tolerance float64 // percent, 0 when not written
	VoltageV  float64 // rating, 0 when not written
	PowerW    float64 // rating, 0 when not written
	// Dielectric is X7R, C0G, ... (NP0 reads as C0G).
	Dielectric string
}

const zeroOhmResistance = 1e-3 // a 0R link or jumper, in ohms

var (
	siPrefixes = map[string]float64{"": 1, "p": 1e-12, "P": 1e-12, "n": 1e-9, "N": 1e-9, "u": 1e-6, "U": 1e-6, "m": 1e-3, "k": 1e3, "K": 1e3, "M": 1e6, "meg": 1e6, "G": 1e9}

	unitOhmPattern = regexp.MustCompile(`(?i)ohms?|Ω`)
	// 10, 10k, 10R, 10kR, 1meg, 1e3
	plainResistancePattern = regexp.MustCompile(`^(\d+\.?\d*|\.\d+)(e[+-]?\d+|E[+-]\d+)?([kKmMG]|(?i:meg))?[rR]?$`)
	// 4k7, 0R1, 2M2
	infixResistancePattern = regexp.MustCompile(`^(\d*)([rRkKmMG])(\d+)$`)
	// 100n, 100nF, 0.1uF, 1e-7F
	plainCapacitancePattern = regexp.MustCompile(`^(\d+\.?\d*|\.\d+)(e-?\d+|E-\d+)?([pPnNuUmM])?([fF])?$`)
	// 4n7, 2u2, 4p7F
	infixCapacitancePattern = regexp.MustCompile(`^(\d+)([pPnNuUm])(\d+)[fF]?$`)

	valueTokenPattern  = regexp.MustCompile(`^[\d.,]+`)
	valueSplitPattern  = regexp.MustCompile(`[\s/_;,()@|]+`)
	tolerancePattern   = regexp.MustCompile(`(?i)^(?:\+-|\+/-|±)?(\d+\.?\d*|\.\d+)%$`)
	voltageRatePattern = regexp.MustCompile(`(?i)^(\d+\.?\d*|\.\d+)(k?)V(?:DC|AC)?$`)
	powerRatePattern   = regexp.MustCompile(`^(\d+\.?\d*|\.\d+)(m?)[wW]$`)
	powerFracPattern   = regexp.MustCompile(`(^|[\s,;_/(])(\d+)/(\d+)\s*[wW]\b`)
	dielectricPattern  = regexp.MustCompile(`(?i)^(X[5678][RSTUV]|C0G|COG|NP0|NPO|Y5V|Z5U)$`)
	valueNoisePattern  = regexp.MustCompile(`(?i)^([RC]?\d{4}|\d+ppm|°?C|[FGJKM]|resistor|capacitor|cap|res|smd|smt|thin|thick|film|ceramic|electrolytic|tantalum|polymer|mlcc|esr|low|chip)$`)
	infixUnitPattern   = regexp.MustCompile(`^(\d[\d.,]*)\s+(?:([kKmMGpPnNuU]|(?i:meg))\s*([fF]|[rR])?|([fF]|[rR]))($|[\s/_;,()@|±+])`)
)

// parseResistanceValue reads a resistor value in ohms. 0R reads as 0.
func parseResistanceValue(text string) (passiveValue, bool) {
	return parsePassiveValue(text, 'r')
}

// parseCapacitanceValue reads a capacitor value in farads. A bare number has
// no unit and is not accepted.
func parseCapacitanceValue(text string) (passiveValue, bool) {
	return parsePassiveValue(text, 'c')
}

func parseResistance(text string) (float64, bool) {
	v, ok := parseResistanceValue(text)
	return v.Value, ok
}

func parseCapacitance(text string) (float64, bool) {
	v, ok := parseCapacitanceValue(text)
	return v.Value, ok
}

func parsePassiveValue(text string, kind byte) (passiveValue, bool) {
	out := passiveValue{}
	v := strings.TrimSpace(text)
	// The micro sign (U+00B5) and Greek mu (U+03BC) are both in use, as are
	// the ohm sign (U+2126) and Greek omega (U+03A9).
	v = strings.NewReplacer("µ", "u", "μ", "u", "\u2126", "Ω", "+/-", "±", "+-", "±").Replace(v)
	if kind == 'r' {
		v = unitOhmPattern.ReplaceAllString(v, "R")
	}
	// 1/8W is one rating, not two tokens.
	if m := powerFracPattern.FindStringSubmatchIndex(v); m != nil {
		num, _ := strconv.ParseFloat(v[m[4]:m[5]], 64)
		den, _ := strconv.ParseFloat(v[m[6]:m[7]], 64)
		if den == 0 {
			return out, false
		}
		out.PowerW = num / den
		v = v[:m[2]] + " " + v[m[1]:]
	}
	// "10 k", "100 nF", "10 kR": join the unit to its number.
	v = infixUnitPattern.ReplaceAllString(strings.TrimSpace(v), "$1$2$3$4$5")
	v = strings.ReplaceAll(v, "±", " ±")
	// A comma between digits is a decimal comma unless it groups thousands.
	if number := valueTokenPattern.FindString(v); strings.Contains(number, ",") {
		whole, frac, _ := strings.Cut(strings.TrimRight(number, ","), ",")
		if frac != "" {
			if len(frac) > 2 || strings.ContainsAny(frac, ",.") || strings.Contains(whole, ".") {
				return out, false
			}
			v = whole + "." + frac + v[len(whole)+1+len(frac):]
		}
	}
	tokens := []string{}
	for _, token := range valueSplitPattern.Split(v, -1) {
		if token != "" && token != "-" {
			tokens = append(tokens, token)
		}
	}
	if len(tokens) == 0 {
		return out, false
	}
	value, ok := 0.0, false
	if kind == 'r' {
		value, ok = resistanceToken(tokens[0])
	} else {
		value, ok = capacitanceToken(tokens[0])
	}
	if !ok {
		return out, false
	}
	out.Value = value
	// Whatever follows must be a rating we understand; anything else (an NTC,
	// a second value, an impedance frequency) means this is not a plain part.
	for _, token := range tokens[1:] {
		if m := tolerancePattern.FindStringSubmatch(token); m != nil {
			out.Tolerance, _ = strconv.ParseFloat(m[1], 64)
		} else if m := voltageRatePattern.FindStringSubmatch(token); m != nil {
			out.VoltageV, _ = strconv.ParseFloat(m[1], 64)
			if m[2] != "" {
				out.VoltageV *= 1000
			}
		} else if m := powerRatePattern.FindStringSubmatch(token); m != nil {
			out.PowerW, _ = strconv.ParseFloat(m[1], 64)
			if m[2] != "" {
				out.PowerW /= 1000
			}
		} else if dielectricPattern.MatchString(token) {
			out.Dielectric = normalizeDielectric(token)
		} else if !valueNoisePattern.MatchString(token) {
			return passiveValue{}, false
		}
	}
	return out, true
}

func normalizeDielectric(text string) string {
	text = strings.ToUpper(text)
	if text == "COG" || text == "NP0" || text == "NPO" {
		return "C0G"
	}
	return text
}

func scaledNumber(number, exponent, prefix string) (float64, bool) {
	if strings.EqualFold(prefix, "meg") {
		prefix = "meg"
	}
	v, err := strconv.ParseFloat(number+exponent, 64)
	scale, known := siPrefixes[prefix]
	if err != nil || !known {
		return 0, false
	}
	return v * scale, true
}

func resistanceToken(token string) (float64, bool) {
	if m := plainResistancePattern.FindStringSubmatch(token); m != nil {
		return scaledNumber(m[1], m[2], m[3])
	}
	if m := infixResistancePattern.FindStringSubmatch(token); m != nil {
		prefix := m[2]
		if strings.EqualFold(prefix, "r") {
			prefix = ""
		} else if m[1] == "" {
			return 0, false
		}
		return scaledNumber(firstNonEmpty(m[1], "0")+"."+m[3], "", prefix)
	}
	return 0, false
}

func capacitanceToken(token string) (float64, bool) {
	value, ok := 0.0, false
	if m := plainCapacitancePattern.FindStringSubmatch(token); m != nil {
		// 10 has no unit; 1MF is either a megafarad or an old microfarad.
		if m[3] == "M" || (m[3] == "" && m[4] == "" && m[2] == "") {
			return 0, false
		}
		value, ok = scaledNumber(m[1], m[2], m[3])
	} else if m := infixCapacitancePattern.FindStringSubmatch(token); m != nil {
		value, ok = scaledNumber(m[1]+"."+m[3], "", m[2])
	}
	return value, ok && value > 0
}

// satisfiedBy reports whether a catalog description shows ratings at least as
// good as the ones written in the value. A rating the description does not
// show counts as unmet: a substitute must not silently lose a requirement.
func (p passiveValue) satisfiedBy(description string) bool {
	if p.Tolerance == 0 && p.VoltageV == 0 && p.PowerW == 0 && p.Dielectric == "" {
		return true
	}
	tolerance, voltage, power, dielectric := 0.0, 0.0, 0.0, ""
	for _, token := range valueSplitPattern.Split(strings.ReplaceAll(description, "±", " ±"), -1) {
		if m := tolerancePattern.FindStringSubmatch(token); m != nil {
			tolerance, _ = strconv.ParseFloat(m[1], 64)
		} else if m := voltageRatePattern.FindStringSubmatch(token); m != nil {
			voltage, _ = strconv.ParseFloat(m[1], 64)
			if m[2] != "" {
				voltage *= 1000
			}
		} else if m := powerRatePattern.FindStringSubmatch(token); m != nil {
			power, _ = strconv.ParseFloat(m[1], 64)
			if m[2] != "" {
				power /= 1000
			}
		} else if dielectricPattern.MatchString(token) {
			dielectric = normalizeDielectric(token)
		}
	}
	return (p.Tolerance == 0 || (tolerance > 0 && tolerance <= p.Tolerance)) &&
		(p.VoltageV == 0 || voltage >= p.VoltageV) &&
		(p.PowerW == 0 || power >= p.PowerW) &&
		(p.Dielectric == "" || dielectric == p.Dielectric)
}
