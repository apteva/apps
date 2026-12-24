package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

const simulationSchema = "apteva-pcb-simulation/v1"

type SimulationFault struct {
	Kind        string `json:"kind"` // open_component | short_nets
	ComponentID string `json:"component_id,omitempty"`
	NetA        string `json:"net_a,omitempty"`
	NetB        string `json:"net_b,omitempty"`
}

type SimulationOptions struct {
	DurationUS int64              `json:"duration_us,omitempty"`
	StepUS     int64              `json:"step_us,omitempty"`
	Sources    []SimulationSource `json:"sources,omitempty"`
	Probes     []SimulationProbe  `json:"probes,omitempty"`
	Faults     []SimulationFault  `json:"faults,omitempty"`
}

type WavePoint struct {
	TimeUS  int64   `json:"time_us"`
	Value   float64 `json:"value"`
	Digital string  `json:"digital,omitempty"`
}

type SimulationWaveform struct {
	ProbeID string      `json:"probe_id"`
	NetID   string      `json:"net_id"`
	Kind    string      `json:"kind"`
	Unit    string      `json:"unit"`
	Points  []WavePoint `json:"points"`
}

type SimulationResult struct {
	Schema       string               `json:"schema"`
	Engine       string               `json:"engine"`
	Status       string               `json:"status"`
	DurationUS   int64                `json:"duration_us"`
	StepUS       int64                `json:"step_us"`
	Samples      int                  `json:"samples"`
	Sources      []SimulationSource   `json:"sources"`
	Faults       []SimulationFault    `json:"faults,omitempty"`
	FinalVoltage map[string]float64   `json:"final_voltage_v"`
	FinalDigital map[string]string    `json:"final_digital"`
	Waveforms    []SimulationWaveform `json:"waveforms"`
	DeviceStates []map[string]any     `json:"device_states,omitempty"`
	LoadSteps    []LoadStepReport     `json:"load_steps,omitempty"`
	Warnings     []string             `json:"warnings,omitempty"`
}

type resistorBranch struct {
	ComponentID string
	A, B        string
	Ohms        float64
}

type capacitorBranch struct {
	ComponentID string
	A, B        string
	Farads      float64
	PreviousV   float64
}

type regulatorBranch struct {
	ComponentID string
	Input       string
	Output      string
	Ground      string
	Voltage     float64
	Dropout     float64
	// Load-step dynamics; see load_step.go.
	OutputResistance float64
	ResponseTimeUS   float64
	MaxCurrentA      float64
}

func simulateDefinition(def *Definition, options SimulationOptions) (*SimulationResult, error) {
	if def == nil {
		return nil, fmt.Errorf("definition required")
	}
	merged := mergeSimulationOptions(def.Simulation, options)
	if merged.DurationUS <= 0 {
		merged.DurationUS = 10_000
	}
	if merged.StepUS <= 0 {
		merged.StepUS = 100
	}
	if merged.StepUS > merged.DurationUS {
		merged.StepUS = merged.DurationUS
	}
	// Compare before adding one: a huge duration must not wrap around.
	if merged.DurationUS/merged.StepUS >= 2_000 {
		return nil, fmt.Errorf("simulation exceeds 2000 samples; increase step_us")
	}
	samples := int(merged.DurationUS/merged.StepUS) + 1
	netIDs := make([]string, 0, len(def.Nets))
	for _, net := range def.Nets {
		netIDs = append(netIDs, net.ID)
	}
	if len(netIDs) == 0 {
		return nil, fmt.Errorf("simulation requires at least one net")
	}
	sort.Strings(netIDs)
	ground := findGroundNet(def)
	groundWarning := ""
	if ground == "" {
		ground = netIDs[0]
		groundWarning = "no ground net found; voltages are relative to net " + ground
	}
	if len(merged.Sources) == 0 {
		for _, net := range def.Nets {
			upper := strings.ToUpper(net.ID + " " + net.Name)
			if strings.Contains(upper, "USB5V") || strings.Contains(upper, "VBUS") || strings.Contains(upper, "+5V") {
				merged.Sources = append(merged.Sources, SimulationSource{ID: "auto-usb-5v", NetID: net.ID, Kind: "dc", Value: 5})
				break
			}
		}
	}
	if len(merged.Probes) == 0 {
		for _, netID := range netIDs {
			merged.Probes = append(merged.Probes, SimulationProbe{ID: "probe-" + safeNativeID(netID), NetID: netID, Kind: "voltage"})
			if len(merged.Probes) >= 32 {
				break
			}
		}
	}
	knownNets := map[string]bool{}
	for _, id := range netIDs {
		knownNets[id] = true
	}
	for _, source := range merged.Sources {
		if !knownNets[source.NetID] {
			return nil, fmt.Errorf("source %q references unknown net %q", source.ID, source.NetID)
		}
	}
	for _, probe := range merged.Probes {
		if !knownNets[probe.NetID] {
			return nil, fmt.Errorf("probe %q references unknown net %q", probe.ID, probe.NetID)
		}
	}

	if err := checkSimulationFaults(def, merged.Faults, knownNets); err != nil {
		return nil, err
	}

	resistors, capacitors, regulators, deviceStates, modelWarnings := compileSimulationModel(def, merged.Faults)
	if groundWarning != "" {
		modelWarnings = append(modelWarnings, groundWarning)
	}
	// Shorted nets become one node. Everything below works on that node; the
	// results are copied back to each original net.
	nodeOf := shortedNodes(netIDs, ground, merged.Faults)
	nodeIDs := []string{}
	for _, id := range netIDs {
		if nodeOf[id] == id {
			nodeIDs = append(nodeIDs, id)
		}
	}
	for i := range resistors {
		resistors[i].A, resistors[i].B = nodeOf[resistors[i].A], nodeOf[resistors[i].B]
	}
	for i := range capacitors {
		capacitors[i].A, capacitors[i].B = nodeOf[capacitors[i].A], nodeOf[capacitors[i].B]
	}
	for i := range regulators {
		regulators[i].Input, regulators[i].Output = nodeOf[regulators[i].Input], nodeOf[regulators[i].Output]
		if regulators[i].Ground != "" {
			regulators[i].Ground = nodeOf[regulators[i].Ground]
		}
		if regulators[i].Output == ground {
			modelWarnings = appendUnique(modelWarnings, "the output of regulator "+regulators[i].ComponentID+" is shorted to ground")
		}
	}
	sources := append([]SimulationSource(nil), merged.Sources...)
	for i := range sources {
		sources[i].NetID = nodeOf[sources[i].NetID]
		if sources[i].NetID == ground && !strings.EqualFold(sources[i].Kind, "load") && sources[i].Value != 0 {
			modelWarnings = appendUnique(modelWarnings, "source "+sources[i].ID+" drives net "+merged.Sources[i].NetID+", which is ground or shorted to ground")
		}
	}
	result := &SimulationResult{Schema: simulationSchema, Engine: engineVersion, Status: "passed", DurationUS: merged.DurationUS, StepUS: merged.StepUS, Samples: samples, Sources: merged.Sources, Faults: merged.Faults, FinalVoltage: map[string]float64{}, FinalDigital: map[string]string{}, DeviceStates: deviceStates, Warnings: modelWarnings}
	for _, probe := range merged.Probes {
		kind := probe.Kind
		if kind == "" {
			kind = "voltage"
		}
		unit := "V"
		if kind == "digital" {
			unit = "logic"
		}
		result.Waveforms = append(result.Waveforms, SimulationWaveform{ProbeID: probe.ID, NetID: probe.NetID, Kind: kind, Unit: unit, Points: []WavePoint{}})
	}
	hasLoads := false
	for _, source := range sources {
		if strings.EqualFold(source.Kind, "load") {
			hasLoads = true
		}
	}
	regulatorCapacitance := map[string]float64{}
	if hasLoads {
		reports, warnings := loadStepReports(regulators, capacitors, sources, ground)
		result.LoadSteps = reports
		for _, warning := range warnings {
			result.Warnings = appendUnique(result.Warnings, warning)
		}
		for _, regulator := range regulators {
			c := outputCapacitance(capacitors, regulator.Output, firstNonEmpty(regulator.Ground, ground))
			if c <= 0 {
				c = defaultOutputCapacitanceF
			}
			regulatorCapacitance[regulator.ComponentID] = c
		}
		regulated := map[string]bool{}
		for _, regulator := range regulators {
			regulated[regulator.Output] = true
		}
		for _, source := range sources {
			if strings.EqualFold(source.Kind, "load") && !regulated[source.NetID] {
				result.Warnings = appendUnique(result.Warnings, "load "+source.ID+" is on net "+source.NetID+", which no regulator drives; it has no effect")
			}
		}
	}
	previous := map[string]float64{ground: 0}
	dropout := map[string]bool{}
	for sample := 0; sample < samples; sample++ {
		timeUS := int64(sample) * merged.StepUS
		known := map[string]float64{ground: 0}
		driven := map[string]bool{ground: true}
		for _, source := range sources {
			if strings.EqualFold(source.Kind, "load") || source.NetID == ground {
				continue // loads draw current; ground stays at 0 V
			}
			value := simulationSourceValue(source, timeUS)
			if existing, ok := known[source.NetID]; ok && math.Abs(existing-value) > 1e-9 {
				result.Warnings = appendUnique(result.Warnings, fmt.Sprintf("conflicting sources drive net %s", source.NetID))
			}
			known[source.NetID] = value
			driven[source.NetID] = true
		}
		// Regulators are behavioral ideal sources. Iterate because a regulator
		// input may itself be produced by another regulator.
		for pass := 0; pass < len(regulators)+1; pass++ {
			changed := false
			for _, regulator := range regulators {
				input, ok := known[regulator.Input]
				if !ok {
					input = previous[regulator.Input]
				}
				// Below its dropout the output follows the input.
				headroom := input - regulator.Dropout
				if headroom <= 0 || regulator.Output == ground {
					continue
				}
				output := regulator.Voltage
				if hasLoads {
					output = regulatorOutputV(regulator, sources, regulatorCapacitance[regulator.ComponentID], timeUS)
				}
				output = math.Min(output, headroom)
				dropout[regulator.ComponentID] = headroom < regulator.Voltage-1e-9 && sample == samples-1
				if driven[regulator.Output] {
					if math.Abs(known[regulator.Output]-output) > 1e-6 {
						result.Warnings = appendUnique(result.Warnings, fmt.Sprintf("regulator %s and another source drive net %s at different voltages", regulator.ComponentID, regulator.Output))
					}
					continue
				}
				if old, exists := known[regulator.Output]; !exists || math.Abs(old-output) > 1e-12 {
					known[regulator.Output] = output
					changed = true
				}
			}
			if !changed {
				break
			}
		}
		voltages, err := solveSimulationStep(nodeIDs, known, resistors, capacitors, previous, float64(merged.StepUS)*1e-6)
		if err != nil {
			result.Status = "warning"
			result.Warnings = appendUnique(result.Warnings, err.Error())
			voltages = map[string]float64{}
			for _, id := range nodeIDs {
				voltages[id] = known[id]
			}
		}
		for i := range capacitors {
			capacitors[i].PreviousV = voltages[capacitors[i].A] - voltages[capacitors[i].B]
		}
		previous = voltages
		for i := range result.Waveforms {
			wave := &result.Waveforms[i]
			voltage := voltages[nodeOf[wave.NetID]]
			point := WavePoint{TimeUS: timeUS, Value: roundFloat(voltage, 9)}
			if wave.Kind == "digital" {
				point.Digital = digitalState(voltage)
			}
			wave.Points = append(wave.Points, point)
		}
	}
	// Only the settled state counts; a rail that charges up passes through it.
	for _, regulator := range regulators {
		if dropout[regulator.ComponentID] {
			result.Warnings = appendUnique(result.Warnings, fmt.Sprintf("regulator %s is in dropout: its input is too low for %s V", regulator.ComponentID, trimFloat(regulator.Voltage)))
		}
	}
	for _, netID := range netIDs {
		voltage := previous[nodeOf[netID]]
		result.FinalVoltage[netID] = roundFloat(voltage, 9)
		result.FinalDigital[netID] = digitalState(voltage)
	}
	for i := range result.DeviceStates {
		state := result.DeviceStates[i]
		if state["kind"] == "led" {
			anode, _ := state["anode_net"].(string)
			cathode, _ := state["cathode_net"].(string)
			forward, _ := state["forward_voltage_v"].(float64)
			// An open pin carries no current, whatever the other side is at.
			state["on"] = anode != "" && cathode != "" && result.FinalVoltage[anode]-result.FinalVoltage[cathode] >= forward
		}
		if state["kind"] == "i2c_sensor" {
			state["powered"] = sensorPowered(state, result.FinalVoltage)
		}
	}
	// Anything worth a warning means the run is not a clean pass.
	if len(result.Warnings) > 0 {
		result.Status = "warning"
	}
	return result, nil
}

func mergeSimulationOptions(spec *SimulationSpec, options SimulationOptions) SimulationOptions {
	if spec == nil {
		return options
	}
	if options.DurationUS == 0 {
		options.DurationUS = spec.DurationUS
	}
	if options.StepUS == 0 {
		options.StepUS = spec.StepUS
	}
	if len(options.Sources) == 0 {
		options.Sources = append([]SimulationSource(nil), spec.Sources...)
	}
	if len(options.Probes) == 0 {
		options.Probes = append([]SimulationProbe(nil), spec.Probes...)
	}
	return options
}

func compileSimulationModel(def *Definition, faults []SimulationFault) ([]resistorBranch, []capacitorBranch, []regulatorBranch, []map[string]any, []string) {
	netByNode := map[string]string{}
	for _, net := range def.Nets {
		for _, node := range net.Nodes {
			netByNode[node.ComponentID+":"+node.PinID] = net.ID
		}
	}
	open := map[string]bool{}
	for _, fault := range faults {
		if fault.Kind == "open_component" {
			open[fault.ComponentID] = true
		}
	}
	resistors := []resistorBranch{}
	capacitors := []capacitorBranch{}
	regulators := []regulatorBranch{}
	devices := []map[string]any{}
	warnings := []string{}
	for _, component := range def.Components {
		if open[component.ID] {
			continue
		}
		kind := componentModelKind(component)
		nets := componentNets(component, netByNode)
		switch kind {
		case "resistor":
			if len(nets) >= 2 {
				ohms, ok := modelResistance(component)
				if !ok {
					warnings = appendUnique(warnings, unreadValueWarning(component, "resistance"))
				} else {
					resistors = append(resistors, resistorBranch{ComponentID: component.ID, A: nets[0], B: nets[1], Ohms: ohms})
				}
			}
		case "capacitor":
			if len(nets) >= 2 {
				farads, ok := modelCapacitance(component)
				if !ok {
					warnings = appendUnique(warnings, unreadValueWarning(component, "capacitance"))
				} else {
					capacitors = append(capacitors, capacitorBranch{ComponentID: component.ID, A: nets[0], B: nets[1], Farads: farads})
				}
			}
		case "regulator":
			input := netForRole(component, "in", netByNode, "vin", "input")
			output := netForRole(component, "out", netByNode, "vout", "output")
			ground := netForRole(component, "ground", netByNode, "gnd", "ground")
			if input != "" && output != "" {
				voltage, dropout := 3.3, 0.25
				if component.Model != nil {
					if component.Model.VoltageV > 0 {
						voltage = component.Model.VoltageV
					}
					if component.Model.DropoutVoltageV > 0 {
						dropout = component.Model.DropoutVoltageV
					}
				}
				branch := regulatorBranch{ComponentID: component.ID, Input: input, Output: output, Ground: ground, Voltage: voltage, Dropout: dropout, ResponseTimeUS: defaultRegulatorResponseUS}
				if component.Model != nil {
					branch.OutputResistance = component.Model.OutputResistanceOhms
					branch.MaxCurrentA = component.Model.MaxCurrentA
					if component.Model.ResponseTimeUS > 0 {
						branch.ResponseTimeUS = component.Model.ResponseTimeUS
					}
				}
				regulators = append(regulators, branch)
			}
		case "led":
			anode := netForRole(component, "anode", netByNode, "a", "+", "2")
			cathode := netForRole(component, "cathode", netByNode, "k", "c", "-", "gnd", "1")
			forward := 2.0
			if component.Model != nil && component.Model.ForwardVoltageV > 0 {
				forward = component.Model.ForwardVoltageV
			}
			devices = append(devices, map[string]any{"component_id": component.ID, "kind": "led", "anode_net": anode, "cathode_net": cathode, "forward_voltage_v": forward})
		case "sensor":
			state := map[string]any{"component_id": component.ID, "kind": "i2c_sensor", "address": 0x70, "values": map[string]float64{"temperature_c": 23.5, "humidity_percent": 45}}
			if component.Model != nil && component.Model.I2CAddress > 0 {
				state["address"] = component.Model.I2CAddress
			}
			state["vdd_net"] = netForRole(component, "vdd", netByNode, "vdd", "vcc", "3v3")
			state["ground_net"] = netForRole(component, "ground", netByNode, "gnd")
			state["sda_net"] = netForRole(component, "sda", netByNode, "sda")
			state["scl_net"] = netForRole(component, "scl", netByNode, "scl")
			devices = append(devices, state)
		}
	}
	return resistors, capacitors, regulators, devices, warnings
}

func solveSimulationStep(netIDs []string, known map[string]float64, resistors []resistorBranch, capacitors []capacitorBranch, previous map[string]float64, dt float64) (map[string]float64, error) {
	unknown := []string{}
	index := map[string]int{}
	for _, id := range netIDs {
		if _, ok := known[id]; !ok {
			index[id] = len(unknown)
			unknown = append(unknown, id)
		}
	}
	result := map[string]float64{}
	for id, value := range known {
		result[id] = value
	}
	if len(unknown) == 0 {
		return result, nil
	}
	matrix := make([][]float64, len(unknown))
	rhs := make([]float64, len(unknown))
	for i := range matrix {
		matrix[i] = make([]float64, len(unknown))
		matrix[i][i] = 1e-12
	}
	stampConductance := func(a, b string, conductance, history float64) {
		ia, aUnknown := index[a]
		ib, bUnknown := index[b]
		if aUnknown {
			matrix[ia][ia] += conductance
			if bUnknown {
				matrix[ia][ib] -= conductance
			} else {
				rhs[ia] += conductance * known[b]
			}
			rhs[ia] += history
		}
		if bUnknown {
			matrix[ib][ib] += conductance
			if aUnknown {
				matrix[ib][ia] -= conductance
			} else {
				rhs[ib] += conductance * known[a]
			}
			rhs[ib] -= history
		}
	}
	for _, branch := range resistors {
		stampConductance(branch.A, branch.B, 1/branch.Ohms, 0)
	}
	if dt > 0 {
		for _, branch := range capacitors {
			g := branch.Farads / dt
			stampConductance(branch.A, branch.B, g, g*branch.PreviousV)
		}
	}
	solution, err := gaussianSolve(matrix, rhs)
	if err != nil {
		return nil, fmt.Errorf("electrical solve: %w", err)
	}
	for id, i := range index {
		result[id] = solution[i]
	}
	for _, id := range netIDs {
		if _, ok := result[id]; !ok {
			result[id] = previous[id]
		}
	}
	return result, nil
}

func gaussianSolve(matrix [][]float64, rhs []float64) ([]float64, error) {
	n := len(rhs)
	for column := 0; column < n; column++ {
		pivot := column
		for row := column + 1; row < n; row++ {
			if math.Abs(matrix[row][column]) > math.Abs(matrix[pivot][column]) {
				pivot = row
			}
		}
		if math.Abs(matrix[pivot][column]) < 1e-18 {
			return nil, fmt.Errorf("singular matrix at column %d", column)
		}
		matrix[column], matrix[pivot] = matrix[pivot], matrix[column]
		rhs[column], rhs[pivot] = rhs[pivot], rhs[column]
		scale := matrix[column][column]
		for j := column; j < n; j++ {
			matrix[column][j] /= scale
		}
		rhs[column] /= scale
		for row := 0; row < n; row++ {
			if row == column {
				continue
			}
			factor := matrix[row][column]
			if factor == 0 {
				continue
			}
			for j := column; j < n; j++ {
				matrix[row][j] -= factor * matrix[column][j]
			}
			rhs[row] -= factor * rhs[column]
		}
	}
	return rhs, nil
}

func componentModelKind(component Component) string {
	if component.Model != nil && component.Model.Kind != "" {
		return strings.ToLower(component.Model.Kind)
	}
	designator := strings.ToUpper(component.Designator)
	name := strings.ToLower(component.Name + " " + component.Value)
	switch {
	case isPassiveDesignator(designator, "R", component.Value):
		return "resistor"
	case isPassiveDesignator(designator, "C", component.Value):
		return "capacitor"
	case strings.Contains(name, "regulator") || strings.Contains(name, "ldo"):
		return "regulator"
	case strings.Contains(name, "led"):
		return "led"
	case strings.Contains(name, "temperature") || strings.Contains(name, "humidity") || strings.Contains(name, "sensor"):
		return "sensor"
	case strings.Contains(name, "microcontroller") || strings.Contains(name, "esp32") || strings.Contains(name, "arduino"):
		return "mcu"
	default:
		return "passive"
	}
}

// isPassiveDesignator accepts R1 or C12, and longer prefixes (RSENSE1, CIN1)
// only when the value reads as that kind of part, so CN1 is not a capacitor.
func isPassiveDesignator(designator, prefix, value string) bool {
	if !strings.HasPrefix(designator, prefix) {
		return false
	}
	rest := designator[len(prefix):]
	if rest == "" || rest[0] < 'A' || rest[0] > 'Z' {
		return true
	}
	if prefix == "R" {
		_, ok := parseResistance(value)
		return ok
	}
	_, ok := parseCapacitance(value)
	return ok
}

func componentNets(component Component, netByNode map[string]string) []string {
	out, seen := []string{}, map[string]bool{}
	for _, pin := range component.Pins {
		if net := netByNode[component.ID+":"+pin.ID]; net != "" && !seen[net] {
			out = append(out, net)
			seen[net] = true
		}
	}
	return out
}

func netForRole(component Component, role string, netByNode map[string]string, aliases ...string) string {
	if component.Model != nil && component.Model.PinRoles != nil {
		if pinID := component.Model.PinRoles[role]; pinID != "" {
			return netByNode[component.ID+":"+pinID]
		}
	}
	want := append([]string{role}, aliases...)
	found := false
	// Exact names win over partial ones: "a" must not pick the cathode, and
	// "in" must not pick "pin1". Names win over numbers.
	exact := func(field func(Pin) string) func(Pin, string) bool {
		return func(pin Pin, alias string) bool { return strings.EqualFold(strings.TrimSpace(field(pin)), alias) }
	}
	word := func(pin Pin, alias string) bool {
		for _, part := range strings.FieldsFunc(strings.ToLower(pin.Name+" "+pin.ID), func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }) {
			if part == alias || (len(alias) > 1 && strings.TrimRight(part, "0123456789") == alias) {
				return true
			}
		}
		return false
	}
	partial := func(pin Pin, alias string) bool {
		return len(alias) >= 3 && strings.Contains(strings.ToLower(pin.Name+" "+pin.ID), alias)
	}
	for _, match := range []func(Pin, string) bool{exact(func(p Pin) string { return p.Name }), exact(func(p Pin) string { return p.ID }), exact(func(p Pin) string { return p.Number }), word, partial} {
		for _, alias := range want {
			for _, pin := range component.Pins {
				if match(pin, alias) {
					found = true
					if net := netByNode[component.ID+":"+pin.ID]; net != "" {
						return net
					}
				}
			}
			if found {
				return "" // the pin exists and is not connected
			}
		}
	}
	return ""
}

// modelResistance returns the resistance in ohms. A 0R link is a small
// resistance, not an open circuit. Not ok means the value could not be read.
func modelResistance(component Component) (float64, bool) {
	if component.Model != nil && component.Model.ResistanceOhms > 0 {
		return component.Model.ResistanceOhms, true
	}
	ohms, ok := parseResistance(component.Value)
	return math.Max(ohms, zeroOhmResistance), ok
}

func modelCapacitance(component Component) (float64, bool) {
	if component.Model != nil && component.Model.CapacitanceF > 0 {
		return component.Model.CapacitanceF, true
	}
	return parseCapacitance(component.Value)
}

func unreadValueWarning(component Component, quantity string) string {
	name := firstNonEmpty(component.Designator, component.ID)
	if strings.TrimSpace(component.Value) == "" {
		return fmt.Sprintf("%s has no %s value; the simulation leaves it out", name, quantity)
	}
	return fmt.Sprintf("%s value %q could not be read as a %s; the simulation leaves it out", name, component.Value, quantity)
}

func simulationSourceValue(source SimulationSource, timeUS int64) float64 {
	if timeUS < source.StartUS {
		return 0
	}
	switch strings.ToLower(source.Kind) {
	case "clock":
		period := source.PeriodUS
		if period <= 0 {
			period = 1_000
		}
		duty := source.DutyCycle
		if duty <= 0 || duty >= 1 {
			duty = 0.5
		}
		if float64((timeUS-source.StartUS)%period) < float64(period)*duty {
			if source.Value == 0 {
				return 3.3
			}
			return source.Value
		}
		return 0
	case "digital":
		if source.Value == 0 {
			return 3.3
		}
		return source.Value
	default:
		return source.Value
	}
}

// findGroundNet matches the net id or the net name, best match first.
func findGroundNet(def *Definition) string {
	for _, match := range []func(string) bool{
		func(v string) bool { return v == "GND" },
		func(v string) bool { return containsString([]string{"GROUND", "VSS", "0V", "DGND", "PGND", "AGND"}, v) },
		func(v string) bool { return strings.Contains(v, "GROUND") },
	} {
		for _, net := range def.Nets {
			if match(strings.ToUpper(strings.TrimSpace(net.Name))) || match(strings.ToUpper(strings.TrimSpace(net.ID))) {
				return net.ID
			}
		}
	}
	return ""
}

// checkSimulationFaults refuses a fault that would silently do nothing.
func checkSimulationFaults(def *Definition, faults []SimulationFault, knownNets map[string]bool) error {
	for i, fault := range faults {
		switch fault.Kind {
		case "open_component":
			if findComponent(def.Components, fault.ComponentID) < 0 {
				return fmt.Errorf("fault %d opens unknown component %q", i+1, fault.ComponentID)
			}
		case "short_nets":
			for _, id := range []string{fault.NetA, fault.NetB} {
				if !knownNets[id] {
					return fmt.Errorf("fault %d shorts unknown net %q", i+1, id)
				}
			}
			if fault.NetA == fault.NetB {
				return fmt.Errorf("fault %d shorts net %q to itself", i+1, fault.NetA)
			}
		default:
			return fmt.Errorf("fault %d has unknown kind %q; use open_component or short_nets", i+1, fault.Kind)
		}
	}
	return nil
}

// shortedNodes maps every net to the net that stands for its shorted group.
// Ground stands for any group it is in.
func shortedNodes(netIDs []string, ground string, faults []SimulationFault) map[string]string {
	node := map[string]string{}
	for _, id := range netIDs {
		node[id] = id
	}
	for _, fault := range faults {
		if fault.Kind != "short_nets" {
			continue
		}
		keep, drop := node[fault.NetA], node[fault.NetB]
		if drop == ground {
			keep, drop = drop, keep
		}
		for id, current := range node {
			if current == drop {
				node[id] = keep
			}
		}
	}
	return node
}

func digitalState(voltage float64) string {
	switch {
	case voltage <= 0.8:
		return "low"
	case voltage >= 2.0:
		return "high"
	default:
		return "floating"
	}
}
func roundFloat(value float64, digits int) float64 {
	scale := math.Pow10(digits)
	return math.Round(value*scale) / scale
}
func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}
func sensorPowered(state map[string]any, voltages map[string]float64) bool {
	vdd, _ := state["vdd_net"].(string)
	ground, _ := state["ground_net"].(string)
	return vdd != "" && voltages[vdd]-voltages[ground] >= 1.8
}
