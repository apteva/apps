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
	samples := int(merged.DurationUS/merged.StepUS) + 1
	if samples > 2_000 {
		return nil, fmt.Errorf("simulation exceeds 2000 samples; increase step_us")
	}
	netIDs := make([]string, 0, len(def.Nets))
	for _, net := range def.Nets {
		netIDs = append(netIDs, net.ID)
	}
	if len(netIDs) == 0 {
		return nil, fmt.Errorf("simulation requires at least one net")
	}
	sort.Strings(netIDs)
	ground := findGroundNet(def)
	if ground == "" {
		ground = netIDs[0]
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

	resistors, capacitors, regulators, deviceStates, modelWarnings := compileSimulationModel(def, merged.Faults)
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
	for _, source := range merged.Sources {
		if strings.EqualFold(source.Kind, "load") {
			hasLoads = true
		}
	}
	regulatorCapacitance := map[string]float64{}
	if hasLoads {
		reports, warnings := loadStepReports(regulators, capacitors, merged.Sources, ground)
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
		for _, source := range merged.Sources {
			if strings.EqualFold(source.Kind, "load") && !regulated[source.NetID] {
				result.Warnings = appendUnique(result.Warnings, "load "+source.ID+" is on net "+source.NetID+", which no regulator drives; it has no effect")
			}
		}
	}
	previous := map[string]float64{ground: 0}
	for sample := 0; sample < samples; sample++ {
		timeUS := int64(sample) * merged.StepUS
		known := map[string]float64{ground: 0}
		for _, source := range merged.Sources {
			if strings.EqualFold(source.Kind, "load") {
				continue // loads draw current; they do not fix a voltage
			}
			value := simulationSourceValue(source, timeUS)
			if existing, ok := known[source.NetID]; ok && math.Abs(existing-value) > 1e-9 {
				result.Warnings = appendUnique(result.Warnings, fmt.Sprintf("conflicting sources drive net %s", source.NetID))
			}
			known[source.NetID] = value
		}
		// Regulators are behavioral ideal sources. Iterate because a regulator
		// input may itself be produced by another regulator.
		for pass := 0; pass < len(regulators)+1; pass++ {
			changed := false
			for _, regulator := range regulators {
				input, ok := known[regulator.Input]
				if !ok {
					input = previous[regulator.Input]
					ok = input != 0
				}
				if ok && input >= regulator.Voltage+regulator.Dropout {
					output := regulator.Voltage
					if hasLoads {
						output = regulatorOutputV(regulator, merged.Sources, regulatorCapacitance[regulator.ComponentID], timeUS)
					}
					if old, exists := known[regulator.Output]; !exists || math.Abs(old-output) > 1e-12 {
						known[regulator.Output] = output
						changed = true
					}
				}
			}
			if !changed {
				break
			}
		}
		voltages, err := solveSimulationStep(netIDs, known, resistors, capacitors, merged.Faults, previous, float64(merged.StepUS)*1e-6)
		if err != nil {
			result.Status = "warning"
			result.Warnings = appendUnique(result.Warnings, err.Error())
			voltages = map[string]float64{}
			for _, id := range netIDs {
				voltages[id] = known[id]
			}
		}
		for i := range capacitors {
			capacitors[i].PreviousV = voltages[capacitors[i].A] - voltages[capacitors[i].B]
		}
		previous = voltages
		for i := range result.Waveforms {
			wave := &result.Waveforms[i]
			voltage := voltages[wave.NetID]
			point := WavePoint{TimeUS: timeUS, Value: roundFloat(voltage, 9)}
			if wave.Kind == "digital" {
				point.Digital = digitalState(voltage)
			}
			wave.Points = append(wave.Points, point)
		}
	}
	for _, netID := range netIDs {
		voltage := previous[netID]
		result.FinalVoltage[netID] = roundFloat(voltage, 9)
		result.FinalDigital[netID] = digitalState(voltage)
	}
	for i := range result.DeviceStates {
		state := result.DeviceStates[i]
		if state["kind"] == "led" {
			anode, _ := state["anode_net"].(string)
			cathode, _ := state["cathode_net"].(string)
			forward, _ := state["forward_voltage_v"].(float64)
			state["on"] = result.FinalVoltage[anode]-result.FinalVoltage[cathode] >= forward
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
			anode := netForRole(component, "anode", netByNode, "anode", "a", "1")
			cathode := netForRole(component, "cathode", netByNode, "cathode", "k", "2", "gnd")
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

func solveSimulationStep(netIDs []string, known map[string]float64, resistors []resistorBranch, capacitors []capacitorBranch, faults []SimulationFault, previous map[string]float64, dt float64) (map[string]float64, error) {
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
	for _, fault := range faults {
		if fault.Kind == "short_nets" && fault.NetA != "" && fault.NetB != "" {
			stampConductance(fault.NetA, fault.NetB, 1e6, 0)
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
	for _, pin := range component.Pins {
		candidate := strings.ToLower(pin.ID + " " + pin.Name + " " + pin.Number)
		for _, alias := range want {
			if strings.Contains(candidate, strings.ToLower(alias)) {
				if net := netByNode[component.ID+":"+pin.ID]; net != "" {
					return net
				}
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

func findGroundNet(def *Definition) string {
	for _, net := range def.Nets {
		upper := strings.ToUpper(net.ID + " " + net.Name)
		if upper == "GND GND" || strings.Contains(upper, "GROUND") || net.ID == "gnd" {
			return net.ID
		}
	}
	return ""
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
