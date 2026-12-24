package main

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	wiringSchema           = "apteva-pcb-wiring/v1"
	wiringLibrarySchema    = "apteva-pcb-wiring-library/v1"
	wiringSimulationSchema = "apteva-pcb-wiring-simulation/v1"
)

type WiringLibraryPin struct {
	ID             string  `json:"id"`
	Label          string  `json:"label"`
	X              float64 `json:"x"`
	Y              float64 `json:"y"`
	ElectricalType string  `json:"electrical_type,omitempty"`
	VoltageV       float64 `json:"voltage_v,omitempty"`
}

type WiringLibraryPart struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Kind       string             `json:"kind"`
	Width      float64            `json:"width"`
	Height     float64            `json:"height"`
	Pins       []WiringLibraryPin `json:"pins"`
	Properties map[string]any     `json:"properties,omitempty"`
}

type WiringValidation struct {
	Schema   string  `json:"schema"`
	Engine   string  `json:"engine"`
	Status   string  `json:"status"`
	Errors   int     `json:"errors"`
	Warnings int     `json:"warnings"`
	Checks   []Check `json:"checks"`
}

type WiringSimulation struct {
	Schema     string                    `json:"schema"`
	Engine     string                    `json:"engine"`
	Status     string                    `json:"status"`
	Board      string                    `json:"board"`
	Firmware   *FirmwareRunResult        `json:"firmware"`
	PartStates map[string]map[string]any `json:"part_states"`
	Warnings   []string                  `json:"warnings,omitempty"`
}

func wiringCatalog() map[string]WiringLibraryPart {
	pins := []WiringLibraryPin{
		{ID: "D13", Label: "13", X: 185, Y: 25, ElectricalType: "digital"}, {ID: "D12", Label: "12", X: 203, Y: 25, ElectricalType: "digital"}, {ID: "D11", Label: "~11", X: 221, Y: 25, ElectricalType: "digital"}, {ID: "D10", Label: "~10", X: 239, Y: 25, ElectricalType: "digital"}, {ID: "D9", Label: "~9", X: 257, Y: 25, ElectricalType: "digital"}, {ID: "D8", Label: "8", X: 275, Y: 25, ElectricalType: "digital"},
		{ID: "D7", Label: "7", X: 301, Y: 25, ElectricalType: "digital"}, {ID: "D6", Label: "~6", X: 319, Y: 25, ElectricalType: "digital"}, {ID: "D5", Label: "~5", X: 337, Y: 25, ElectricalType: "digital"}, {ID: "D4", Label: "4", X: 355, Y: 25, ElectricalType: "digital"}, {ID: "D3", Label: "~3", X: 373, Y: 25, ElectricalType: "digital"}, {ID: "D2", Label: "2", X: 391, Y: 25, ElectricalType: "digital"},
		{ID: "3V3", Label: "3.3V", X: 118, Y: 294, ElectricalType: "power", VoltageV: 3.3}, {ID: "5V", Label: "5V", X: 136, Y: 294, ElectricalType: "power", VoltageV: 5}, {ID: "GND", Label: "GND", X: 154, Y: 294, ElectricalType: "ground"}, {ID: "A0", Label: "A0", X: 293, Y: 294, ElectricalType: "analog"}, {ID: "A1", Label: "A1", X: 311, Y: 294, ElectricalType: "analog"}, {ID: "A2", Label: "A2", X: 329, Y: 294, ElectricalType: "analog"}, {ID: "A3", Label: "A3", X: 347, Y: 294, ElectricalType: "analog"}, {ID: "A4", Label: "A4", X: 365, Y: 294, ElectricalType: "analog"}, {ID: "A5", Label: "A5", X: 383, Y: 294, ElectricalType: "analog"},
	}
	return map[string]WiringLibraryPart{
		// 410:319 preserves the physical Uno R3 board ratio (68.6 mm × 53.4 mm).
		"arduino.uno.r3":  {ID: "arduino.uno.r3", Name: "Arduino Uno R3", Kind: "microcontroller", Width: 410, Height: 319, Pins: pins, Properties: map[string]any{"platform": "arduino", "logic_voltage_v": 5, "physical_width_mm": 68.6, "physical_height_mm": 53.4}},
		"breadboard.half": {ID: "breadboard.half", Name: "Half-size breadboard", Kind: "breadboard", Width: 610, Height: 390, Pins: []WiringLibraryPin{{ID: "rail+", Label: "+", X: 25, Y: 45, ElectricalType: "power"}, {ID: "rail-", Label: "−", X: 25, Y: 345, ElectricalType: "ground"}}},
		"resistor.axial":  {ID: "resistor.axial", Name: "Axial resistor", Kind: "resistor", Width: 130, Height: 32, Pins: []WiringLibraryPin{{ID: "1", Label: "1", X: 0, Y: 16, ElectricalType: "passive"}, {ID: "2", Label: "2", X: 130, Y: 16, ElectricalType: "passive"}}, Properties: map[string]any{"resistance_ohms": 220}},
		"led.5mm.red":     {ID: "led.5mm.red", Name: "5 mm red LED", Kind: "led", Width: 54, Height: 120, Pins: []WiringLibraryPin{{ID: "anode", Label: "A (+)", X: 17, Y: 120, ElectricalType: "anode"}, {ID: "cathode", Label: "K (−)", X: 37, Y: 120, ElectricalType: "cathode"}}, Properties: map[string]any{"forward_voltage_v": 2, "color": "red"}},
	}
}

func wiringLibraryResponse() map[string]any {
	catalog := wiringCatalog()
	parts := make([]WiringLibraryPart, 0, len(catalog))
	for _, p := range catalog {
		parts = append(parts, p)
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].ID < parts[j].ID })
	return map[string]any{"schema": wiringLibrarySchema, "engine": engineVersion, "parts": parts, "formats": []string{"svg", "png", "tutorial-json", "tutorial-zip"}}
}

func arduinoLEDExample() Definition {
	def := emptyDefinition("Arduino Uno LED breadboard tutorial")
	def.Wiring = &WiringSpec{Schema: wiringSchema, Canvas: WiringCanvas{Width: 1440, Height: 760, Grid: 10},
		Parts: []WiringPart{
			{ID: "arduino", LibraryID: "arduino.uno.r3", Label: "Arduino Uno R3", X: 65, Y: 230},
			{ID: "breadboard", LibraryID: "breadboard.half", Label: "Half breadboard", X: 555, Y: 190},
			{ID: "r1", LibraryID: "resistor.axial", Label: "R1 · 220 Ω", X: 725, Y: 338, Properties: map[string]any{"resistance_ohms": 220}},
			{ID: "led1", LibraryID: "led.5mm.red", Label: "LED1 · red", X: 930, Y: 316},
		},
		Wires: []WiringWire{
			{ID: "wire-d9-r1", NetID: "drive", Color: "#e9652c", From: WiringEndpoint{PartID: "arduino", PinID: "D9"}, To: WiringEndpoint{PartID: "r1", PinID: "1"}, Points: []WiringPoint{{X: 395, Y: 255}, {X: 480, Y: 310}, {X: 680, Y: 354}}},
			{ID: "wire-r1-led", NetID: "led-anode", Color: "#e1a326", From: WiringEndpoint{PartID: "r1", PinID: "2"}, To: WiringEndpoint{PartID: "led1", PinID: "anode"}, Points: []WiringPoint{{X: 880, Y: 354}, {X: 910, Y: 410}}},
			{ID: "wire-led-gnd", NetID: "ground", Color: "#25282b", From: WiringEndpoint{PartID: "led1", PinID: "cathode"}, To: WiringEndpoint{PartID: "breadboard", PinID: "rail-"}, Points: []WiringPoint{{X: 985, Y: 465}, {X: 965, Y: 535}, {X: 650, Y: 535}}},
			{ID: "wire-5v-rail", NetID: "power-5v", Color: "#d94841", From: WiringEndpoint{PartID: "arduino", PinID: "5V"}, To: WiringEndpoint{PartID: "breadboard", PinID: "rail+"}, Points: []WiringPoint{{X: 185, Y: 600}, {X: 510, Y: 600}, {X: 525, Y: 235}}},
			{ID: "wire-gnd-rail", NetID: "ground", Color: "#34373b", From: WiringEndpoint{PartID: "arduino", PinID: "GND"}, To: WiringEndpoint{PartID: "breadboard", PinID: "rail-"}, Points: []WiringPoint{{X: 255, Y: 635}, {X: 535, Y: 635}, {X: 545, Y: 535}}},
		},
		Annotations: []WiringAnnotation{{ID: "note-safety", Text: "220 Ω current limiter", X: 725, Y: 300}, {ID: "note-pin", Text: "D9 output", X: 355, Y: 197}},
		Steps: []WiringStep{
			{ID: "step-1", Title: "Place the parts", Instruction: "Place the Arduino Uno beside the breadboard. Insert the 220 Ω resistor and red LED as shown.", PartIDs: []string{"arduino", "breadboard", "r1", "led1"}},
			{ID: "step-2", Title: "Connect the rails", Instruction: "Connect Arduino 5V to the red rail and GND to the ground rail.", WireIDs: []string{"wire-5v-rail", "wire-gnd-rail"}},
			{ID: "step-3", Title: "Wire the LED", Instruction: "Connect D9 through the 220 Ω resistor to the LED anode. Connect the cathode to GND.", WireIDs: []string{"wire-d9-r1", "wire-r1-led", "wire-led-gnd"}},
			{ID: "step-4", Title: "Run the sketch", Instruction: "Upload the included Arduino sketch. Pin 9 goes HIGH and the LED turns on.", PartIDs: []string{"arduino", "led1"}},
		},
		Firmware: &WiringFirmware{Board: "arduino:avr:uno", PinMap: map[string]string{"9": "arduino:D9"}, Source: "void setup() {\n  pinMode(9, OUTPUT);\n}\n\nvoid loop() {\n  digitalWrite(9, HIGH);\n}\n"},
	}
	return def
}

// Limits that keep the PNG export's memory and time bounded.
const (
	wiringMaxCanvas     = 4_000
	wiringMaxCanvasArea = 8_000_000
	wiringMaxWireLength = 200_000
)

func wiringCanvasTooLarge(canvas WiringCanvas) bool {
	return canvas.Width > wiringMaxCanvas || canvas.Height > wiringMaxCanvas || canvas.Width*canvas.Height > wiringMaxCanvasArea
}

func wiringChecks(spec *WiringSpec) []Check {
	if spec == nil {
		return nil
	}
	checks := []Check{}
	add := func(code, severity, msg string, ids ...string) {
		checks = append(checks, Check{Code: code, Severity: severity, Message: msg, ObjectIDs: ids})
	}
	if spec.Schema != wiringSchema {
		add("WIRING_SCHEMA_UNSUPPORTED", "error", "Unsupported wiring schema")
	}
	if spec.Canvas.Width < 320 || spec.Canvas.Height < 240 {
		add("WIRING_CANVAS_INVALID", "error", "Wiring canvas must be at least 320 × 240")
	}
	if wiringCanvasTooLarge(spec.Canvas) {
		add("WIRING_CANVAS_TOO_LARGE", "error", fmt.Sprintf("Wiring canvas must be at most %d on a side and %d million square units", wiringMaxCanvas, wiringMaxCanvasArea/1_000_000))
	}
	catalog := wiringCatalog()
	parts := map[string]WiringPart{}
	pins := map[string]map[string]bool{}
	for _, p := range spec.Parts {
		if !idValid(p.ID) {
			add("WIRING_PART_ID_INVALID", "error", "Wiring part has an invalid stable ID", p.ID)
		}
		if _, ok := parts[p.ID]; ok {
			add("WIRING_PART_ID_DUPLICATE", "error", "Wiring part ID is duplicated", p.ID)
		}
		parts[p.ID] = p
		lib, ok := catalog[p.LibraryID]
		if !ok {
			add("WIRING_LIBRARY_PART_UNKNOWN", "error", "Wiring part is not in the native reference library", p.ID, p.LibraryID)
			continue
		}
		pins[p.ID] = map[string]bool{}
		for _, pin := range lib.Pins {
			pins[p.ID][pin.ID] = true
		}
		if p.X < 0 || p.Y < 0 || p.X+lib.Width > float64(spec.Canvas.Width) || p.Y+lib.Height > float64(spec.Canvas.Height) {
			add("WIRING_PART_OUTSIDE_CANVAS", "error", "Wiring part lies outside the illustration canvas", p.ID)
		}
		if lib.Kind == "resistor" {
			if value, ok := numberProperty(p, "resistance_ohms", lib); !ok || value <= 0 {
				add("WIRING_RESISTOR_VALUE_INVALID", "error", "Resistor must have a positive resistance_ohms value", p.ID)
			}
		}
	}
	wireIDs := map[string]bool{}
	endpointNets := map[string]string{}
	connected := map[string]bool{}
	wireLength := 0.0
	for _, w := range spec.Wires {
		if !idValid(w.ID) || !idValid(w.NetID) {
			add("WIRING_WIRE_ID_INVALID", "error", "Wire and net IDs must be stable IDs", w.ID)
		}
		if wireIDs[w.ID] {
			add("WIRING_WIRE_ID_DUPLICATE", "error", "Wiring wire ID is duplicated", w.ID)
		}
		wireIDs[w.ID] = true
		for _, ep := range []WiringEndpoint{w.From, w.To} {
			key := ep.PartID + ":" + ep.PinID
			if _, ok := parts[ep.PartID]; !ok {
				add("WIRING_ENDPOINT_PART_MISSING", "error", "Wire endpoint references a missing part", w.ID, ep.PartID)
			} else if !pins[ep.PartID][ep.PinID] {
				add("WIRING_ENDPOINT_PIN_MISSING", "error", "Wire endpoint references a missing library pin", w.ID, key)
			}
			if prior, ok := endpointNets[key]; ok && prior != w.NetID {
				add("WIRING_ENDPOINT_NET_CONFLICT", "error", "A physical pin cannot belong to two nets", w.ID, key)
			}
			endpointNets[key] = w.NetID
			connected[key] = true
		}
		for i, point := range w.Points {
			if point.X < -wiringMaxCanvas || point.Y < -wiringMaxCanvas || point.X > 2*wiringMaxCanvas || point.Y > 2*wiringMaxCanvas {
				add("WIRING_WIRE_OUTSIDE_CANVAS", "error", "Wire bends far outside the illustration canvas", w.ID)
				break
			}
			if i > 0 {
				wireLength += math.Abs(point.X-w.Points[i-1].X) + math.Abs(point.Y-w.Points[i-1].Y)
			}
			wireLength++
		}
	}
	if wireLength > wiringMaxWireLength {
		add("WIRING_WIRES_TOO_LONG", "error", "The wires are too long in total to draw")
	}
	for _, p := range spec.Parts {
		if catalog[p.LibraryID].Kind == "led" {
			if !connected[p.ID+":anode"] || !connected[p.ID+":cathode"] {
				add("WIRING_LED_INCOMPLETE", "error", "LED anode and cathode must both be connected", p.ID)
			}
			if !ledHasSeriesResistor(spec, p.ID, catalog) {
				add("WIRING_LED_RESISTOR_MISSING", "error", "LED requires a series resistor on its anode path", p.ID)
			}
		}
	}
	for _, step := range spec.Steps {
		for _, id := range step.PartIDs {
			if _, ok := parts[id]; !ok {
				add("WIRING_STEP_PART_MISSING", "error", "Tutorial step references a missing part", step.ID, id)
			}
		}
		for _, id := range step.WireIDs {
			if !wireIDs[id] {
				add("WIRING_STEP_WIRE_MISSING", "error", "Tutorial step references a missing wire", step.ID, id)
			}
		}
	}
	if spec.Firmware != nil {
		if strings.TrimSpace(spec.Firmware.Source) == "" {
			add("WIRING_FIRMWARE_EMPTY", "error", "Saved firmware source is empty")
		}
		for _, target := range spec.Firmware.PinMap {
			bits := strings.SplitN(target, ":", 2)
			if len(bits) != 2 || !pins[bits[0]][bits[1]] {
				add("WIRING_FIRMWARE_PIN_MISSING", "error", "Firmware pin map references a missing physical pin", target)
			}
		}
	}
	if len(checks) == 0 {
		add("WIRING_READY", "info", "Wiring is pin-connected, electrically compatible, and tutorial-ready")
	}
	return checks
}

func numberProperty(p WiringPart, key string, lib WiringLibraryPart) (float64, bool) {
	v, ok := p.Properties[key]
	if !ok {
		v, ok = lib.Properties[key]
	}
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case json.Number:
		f, _ := n.Float64()
		return f, true
	}
	return 0, false
}

func ledHasSeriesResistor(spec *WiringSpec, ledID string, catalog map[string]WiringLibraryPart) bool {
	for _, w := range spec.Wires {
		var other string
		if w.From.PartID == ledID && w.From.PinID == "anode" {
			other = w.To.PartID
		} else if w.To.PartID == ledID && w.To.PinID == "anode" {
			other = w.From.PartID
		}
		if other != "" {
			for _, p := range spec.Parts {
				if p.ID == other && catalog[p.LibraryID].Kind == "resistor" {
					return true
				}
			}
		}
	}
	return false
}

func validateWiring(spec *WiringSpec) WiringValidation {
	out := WiringValidation{Schema: "apteva-pcb-wiring-validation/v1", Engine: engineVersion, Status: "passed", Checks: wiringChecks(spec)}
	for _, c := range out.Checks {
		if c.Severity == "error" {
			out.Errors++
		} else if c.Severity == "warning" {
			out.Warnings++
		}
	}
	if out.Errors > 0 {
		out.Status = "failed"
	} else if out.Warnings > 0 {
		out.Status = "warning"
	}
	return out
}

func simulateWiring(def *Definition, source string, iterations int) (*WiringSimulation, error) {
	if def.Wiring == nil {
		return nil, fmt.Errorf("revision has no wiring workspace")
	}
	validation := validateWiring(def.Wiring)
	if validation.Status == "failed" {
		return nil, fmt.Errorf("wiring failed validation with %d errors", validation.Errors)
	}
	if strings.TrimSpace(source) == "" && def.Wiring.Firmware != nil {
		source = def.Wiring.Firmware.Source
	}
	board := "arduino:avr:uno"
	if def.Wiring.Firmware != nil && def.Wiring.Firmware.Board != "" {
		board = def.Wiring.Firmware.Board
	}
	firmware, err := runFirmwareLab(def, FirmwareOptions{Source: source, Language: "arduino", Board: board, Iterations: iterations})
	if err != nil {
		return nil, err
	}
	out := &WiringSimulation{Schema: wiringSimulationSchema, Engine: engineVersion, Status: firmware.Status, Board: board, Firmware: firmware, PartStates: map[string]map[string]any{}, Warnings: []string{}}
	catalog := wiringCatalog()
	drives := wiringDrives(def.Wiring, firmware, catalog)
	for _, part := range def.Wiring.Parts {
		state := map[string]any{"active": false}
		for _, pin := range catalog[part.LibraryID].Pins {
			if drive, ok := drives[part.ID+":"+pin.ID]; ok && pin.ElectricalType != "power" && pin.ElectricalType != "ground" {
				state["pin_"+pin.ID] = drive.state
			}
		}
		out.PartStates[part.ID] = state
	}
	for _, part := range def.Wiring.Parts {
		if catalog[part.LibraryID].Kind != "led" {
			continue
		}
		level, known := ledLevel(def.Wiring, part.ID, drives, catalog)
		if !known {
			out.Warnings = append(out.Warnings, "the state of LED "+part.ID+" cannot be determined: its wiring joins pins that are driven differently")
		} else if level > 0 {
			color, _ := part.Properties["color"].(string)
			out.PartStates[part.ID] = map[string]any{"active": true, "brightness": roundFloat(level, 3), "color": firstNonEmpty(color, fmt.Sprint(catalog[part.LibraryID].Properties["color"]))}
		}
	}
	if out.Status == "passed" && (len(out.Warnings) > 0 || validation.Status == "warning") {
		out.Status = "warning"
	}
	return out, nil
}

// wiringDrive is what a pin puts on its wire: 0 to 1 of the supply.
type wiringDrive struct {
	level float64
	state string
}

// wiringDrives lists every pin that drives a wire: supplies, grounds and the
// microcontroller outputs the sketch set.
func wiringDrives(spec *WiringSpec, firmware *FirmwareRunResult, catalog map[string]WiringLibraryPart) map[string]wiringDrive {
	drives := map[string]wiringDrive{}
	pinMap := map[string]string{}
	for _, part := range spec.Parts {
		library := catalog[part.LibraryID]
		if library.Kind != "microcontroller" {
			continue
		}
		for _, pin := range library.Pins {
			key := part.ID + ":" + pin.ID
			switch pin.ElectricalType {
			case "power":
				drives[key] = wiringDrive{1, "high"}
			case "ground":
				drives[key] = wiringDrive{0, "low"}
			case "digital":
				pinMap[strings.TrimPrefix(pin.ID, "D")] = key
			case "analog":
				pinMap[pin.ID] = key
				if index, ok := analogPinIndex(pin.ID); ok {
					pinMap[fmt.Sprint(14+index)] = key
				}
			}
		}
	}
	if spec.Firmware != nil {
		for pin, target := range spec.Firmware.PinMap {
			pinMap[pin] = target
		}
	}
	for pin, state := range firmware.PinStates {
		target, ok := pinMap[pin]
		if !ok || firmware.PinModes[pin] != "OUTPUT" && !strings.HasPrefix(state, "pwm:") {
			continue // digitalWrite on an input only sets its weak pull-up
		}
		drive := wiringDrive{0, state}
		if state == "high" {
			drive.level = 1
		} else if duty, isPWM := strings.CutPrefix(state, "pwm:"); isPWM {
			value, _ := strconv.ParseFloat(duty, 64)
			drive.level = max(0, min(1, value/255))
		}
		drives[target] = drive
	}
	return drives
}

// ledLevel follows an LED's own wires, through resistors, to the pins that
// drive its two sides. It lights when the anode is above the cathode. known
// is false when one side reaches pins with different levels.
func ledLevel(spec *WiringSpec, ledID string, drives map[string]wiringDrive, catalog map[string]WiringLibraryPart) (level float64, known bool) {
	next := map[string][]string{}
	link := func(a, b string) { next[a], next[b] = append(next[a], b), append(next[b], a) }
	for _, wire := range spec.Wires {
		link(wire.From.PartID+":"+wire.From.PinID, wire.To.PartID+":"+wire.To.PinID)
	}
	for _, part := range spec.Parts {
		if catalog[part.LibraryID].Kind == "resistor" {
			link(part.ID+":1", part.ID+":2")
		}
	}
	side := func(pin string) (float64, bool, bool) {
		value, found, agree := 0.0, false, true
		seen, queue := map[string]bool{pin: true}, []string{pin}
		for len(queue) > 0 {
			node := queue[0]
			queue = queue[1:]
			if drive, ok := drives[node]; ok {
				agree = agree && (!found || drive.level == value)
				value, found = drive.level, true
				continue // a driven pin decides its node
			}
			for _, other := range next[node] {
				if !seen[other] {
					seen[other] = true
					queue = append(queue, other)
				}
			}
		}
		return value, found, agree
	}
	anode, anodeDriven, ok1 := side(ledID + ":anode")
	cathode, cathodeDriven, ok2 := side(ledID + ":cathode")
	if !anodeDriven || !cathodeDriven {
		return 0, true // no path for current
	}
	if !ok1 || !ok2 {
		return 0, false
	}
	return max(0, anode-cathode), true
}
