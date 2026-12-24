package main

import (
	"math"
	"strings"
	"testing"
)

// Regression tests for the 0.12.1 service fixes, one per finding.

func svcTwoPin(id, designator, value string) Component {
	return Component{ID: id, Designator: designator, Value: value, Pins: []Pin{{ID: "1", Number: "1"}, {ID: "2", Number: "2"}}}
}

func svcNet(id, name string, nodes ...string) Net {
	net := Net{ID: id, Name: name}
	for _, node := range nodes {
		component, pin, _ := strings.Cut(node, ":")
		net.Nodes = append(net.Nodes, Node{ComponentID: component, PinID: pin})
	}
	return net
}

func svcDef(components []Component, nets ...Net) *Definition {
	def := emptyDefinition("svc")
	def.Components, def.Nets = components, nets
	return &def
}

func svcDivider(top, bottom string) *Definition {
	return svcDef([]Component{svcTwoPin("r1", "R1", top), svcTwoPin("r2", "R2", bottom)},
		svcNet("vin", "VIN", "r1:1"), svcNet("mid", "MID", "r1:2", "r2:1"), svcNet("gnd", "GND", "r2:2"))
}

var svcFiveVolts = []SimulationSource{{ID: "s", NetID: "vin", Kind: "dc", Value: 5}}

func svcSim(t *testing.T, def *Definition, options SimulationOptions) *SimulationResult {
	t.Helper()
	result, err := simulateDefinition(def, options)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func svcWarned(warnings []string, parts ...string) bool {
	for _, warning := range warnings {
		all := true
		for _, part := range parts {
			all = all && strings.Contains(warning, part)
		}
		if all {
			return true
		}
	}
	return false
}

// Item 1: one case-aware value reader for the simulation and LCSC matching.
func TestV0121PassiveValues(t *testing.T) {
	for text, want := range map[string]float64{"1M": 1e6, "1m": 1e-3, "1Meg": 1e6, "10mΩ": 0.01, "10 mohm": 0.01, "4k7": 4700, "0R1": 0.1, "R010": 0.01, "0R": 0, "0": 0, "10kΩ": 1e4, "10k\u2126": 1e4, "10 kOhm": 1e4, "10K 1%": 1e4, "10k±1%": 1e4, "10k 0402 1/16W": 1e4, "4,7k": 4700, "2M2": 2.2e6, "100Ohms": 100, "1e3": 1000} {
		if got, ok := parseResistance(text); !ok || math.Abs(got-want) > want*1e-9 {
			t.Errorf("resistance %q = %v %v, want %v", text, got, ok, want)
		}
	}
	for text, want := range map[string]float64{"100nF": 1e-7, "100NF": 1e-7, "10uF 25V X5R": 1e-5, "10\u00b5F": 1e-5, "10\u03bcF": 1e-5, "4n7": 4.7e-9, "100 nF": 1e-7, "100n/50V": 1e-7, "1mF": 1e-3, "22pF C0G": 22e-12} {
		if got, ok := parseCapacitance(text); !ok || math.Abs(got-want) > want*1e-9 {
			t.Errorf("capacitance %q = %v %v, want %v", text, got, ok, want)
		}
	}
	for _, text := range []string{"", "DNP", "100R@100MHz", "10k NTC", "1,000", "10V", "k"} {
		if got, ok := parseResistance(text); ok {
			t.Errorf("resistance %q accepted as %v", text, got)
		}
	}
	for _, text := range []string{"", "10", "104", "1MF", "0uF", "DNP"} {
		if got, ok := parseCapacitance(text); ok {
			t.Errorf("capacitance %q accepted as %v", text, got)
		}
	}
	for _, c := range []struct {
		top, bottom string
		want        float64
	}{{"1M", "1M", 2.5}, {"1Meg", "1M", 2.5}, {"4k7", "4.7k", 2.5}, {"10kΩ", "10k 1%", 2.5}, {"0R", "10k", 5}, {"100k", "0R", 0}} {
		r := svcSim(t, svcDivider(c.top, c.bottom), SimulationOptions{Sources: svcFiveVolts})
		if math.Abs(r.FinalVoltage["mid"]-c.want) > 1e-3 || r.Status != "passed" {
			t.Errorf("divider %s/%s: mid %v status %s %v", c.top, c.bottom, r.FinalVoltage["mid"], r.Status, r.Warnings)
		}
	}
	r := svcSim(t, svcDivider("10k", "see note"), SimulationOptions{Sources: svcFiveVolts})
	if r.Status != "warning" || !svcWarned(r.Warnings, "R2", "see note") {
		t.Errorf("unreadable value: status %s warnings %v", r.Status, r.Warnings)
	}
	// A substitute may not lose a rating written in the value.
	want, _ := parseResistanceValue("10k 0.1%")
	if want.satisfiedBy("62.5mW Thick Film ±1% 10kΩ 0402") || !want.satisfiedBy("62.5mW Thin Film ±0.1% 10kΩ 0402") {
		t.Error("tolerance requirement not applied")
	}
	if want, _ = parseCapacitanceValue("10uF 25V X5R"); want.satisfiedBy("6.3V 10uF X5R ±20% 0402") || !want.satisfiedBy("25V 10uF X5R ±20% 0805") {
		t.Error("voltage requirement not applied")
	}
}
