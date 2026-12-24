package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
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

// svcStorage is a Storage binding that can be switched off, and counts uploads.
type svcStorage struct {
	pcbBindingPlatform
	mu      sync.Mutex
	down    bool
	uploads int
}

func (p *svcStorage) CallAppResult(app, tool string, args map[string]any, out any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.uploads++
	if p.down {
		return errors.New("storage 503")
	}
	return p.pcbBindingPlatform.CallAppResult(app, tool, args, out)
}

// svcApp returns an app and service in project-a. extra options may add
// config or an event recorder.
func svcApp(t *testing.T, extra ...tk.Option) (*App, *Service, *svcStorage) {
	t.Helper()
	platform := &svcStorage{pcbBindingPlatform: pcbBindingPlatform{bindings: map[string]any{"storage": float64(41)}}}
	ctx := tk.NewAppCtx(t, "apteva.yaml", append([]tk.Option{tk.WithProjectID("project-a"), tk.WithPlatform(platform)}, extra...)...)
	app := &App{ctx: ctx, store: testStore(t), artifactRoot: t.TempDir()}
	service, err := app.service(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return app, service, platform
}

// Item 4: different results of one kind keep their own file.
func TestV0121ArtifactsNeverShareAFile(t *testing.T) {
	_, s, _ := svcApp(t)
	d := createDesignFrom(t, s, dhtExample(t), "node")
	_, first, err := s.OrderPrepare(d.ID, 0, OrderOptions{Fabricator: "jlcpcb", Quantity: 5, Assembly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.OrderPrepare(d.ID, 0, OrderOptions{Fabricator: "pcbway", Quantity: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := readArtifactBody(first); err != nil {
		t.Fatalf("first package was overwritten: %v", err)
	}
	// A copy overwritten by an older version is refused, not served as real.
	if err := os.WriteFile(first.LocalPath, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readArtifactBody(first); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replaced content accepted: %v", err)
	}
}

// Artifact de-duplication, and "newest" after a reuse.
func TestV0121IdenticalArtifactsReuseTheRow(t *testing.T) {
	_, s, storage := svcApp(t)
	d := createDesignFrom(t, s, sensorNodeExample(), "node")
	options := SimulationOptions{DurationUS: 200, StepUS: 100}
	a, err := s.Simulate(d.ID, 0, options)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Simulate(d.ID, 0, SimulationOptions{DurationUS: 300, StepUS: 100})
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Simulate(d.ID, 0, options)
	if err != nil {
		t.Fatal(err)
	}
	items, err := s.store.ListArtifacts("project-a", d.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if again.Artifact.ID != a.Artifact.ID || len(items) != 2 || storage.uploads != 2 {
		t.Fatalf("first %d again %d rows %d uploads %d", a.Artifact.ID, again.Artifact.ID, len(items), storage.uploads)
	}
	if items[0].ID != a.Artifact.ID || items[1].ID != b.Artifact.ID {
		t.Fatalf("newest first is %d, want the rerun %d", items[0].ID, a.Artifact.ID)
	}
}

// Item 5: concurrent order updates merge.
func TestV0121OrderUpdatesMerge(t *testing.T) {
	_, s, _ := svcApp(t)
	d := createDesignFrom(t, s, dhtExample(t), "node")
	order, _, err := s.OrderPrepare(d.ID, 0, OrderOptions{Fabricator: "jlcpcb", Quantity: 5})
	if err != nil {
		t.Fatal(err)
	}
	quote := 42.5
	updates := []OrderUpdate{{ExternalOrderID: "JLC-1"}, {QuoteAmount: &quote, QuoteCurrency: "usd"}, {Tracking: "TRK"}, {Note: "a"}, {Note: "b"}, {Note: "c"}}
	var wg sync.WaitGroup
	for _, update := range updates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.OrderUpdate(order.ID, update, ""); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, err := s.store.GetOrder("project-a", order.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExternalOrderID != "JLC-1" || got.QuoteAmount == nil || *got.QuoteAmount != quote || got.Tracking != "TRK" || strings.Count(string(got.History), `"at"`) != len(updates)+1 {
		t.Fatalf("updates lost: %+v history %s", got, got.History)
	}
	// The status rule applies to the stored order, not to an earlier read.
	if _, err = s.OrderUpdate(order.ID, OrderUpdate{Status: "cancelled"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.UpdateOrder("project-a", order.ID, OrderUpdate{Status: "placed"}, ""); err == nil {
		t.Fatal("a cancelled order moved to placed")
	}
}

// Item 6: a failed Storage upload keeps the order, says so, and retries on the
// same order.
func TestV0121OrderSurvivesStorageFailure(t *testing.T) {
	app, s, storage := svcApp(t)
	d := createDesignFrom(t, s, dhtExample(t), "node")
	prepare := func() (*Order, *Artifact, map[string]any) {
		t.Helper()
		result, err := app.toolOrderPrepare(context.Background(), app.ctx, map[string]any{"design_id": float64(d.ID), "fabricator": "jlcpcb", "quantity": float64(5)})
		if err != nil {
			t.Fatal(err)
		}
		out := result.(map[string]any)
		return out["order"].(*Order), out["artifact"].(*Artifact), out
	}
	storage.down = true
	order, artifact, out := prepare()
	if order.ID == 0 || out["storage_status"] != "failed" || !strings.Contains(artifact.StorageError, "503") {
		t.Fatalf("failed upload: order %+v result %v", order, out)
	}
	storage.down = false
	retried, artifact, out := prepare()
	orders, _ := s.store.ListOrders("project-a", d.ID)
	if retried.ID != order.ID || len(orders) != 1 || out["storage_status"] != "uploaded" || artifact.StorageFileID != "91" || artifact.StorageError != "" {
		t.Fatalf("retry: order %d (first %d), %d orders, artifact %+v", retried.ID, order.ID, len(orders), artifact)
	}
	// Once the order moved on, preparing again is a new order.
	if _, err := s.OrderUpdate(order.ID, OrderUpdate{Status: "placed"}, ""); err != nil {
		t.Fatal(err)
	}
	if next, _, _ := prepare(); next.ID == order.ID {
		t.Fatal("a placed order was reused")
	}
}

func svcRequest(handler http.HandlerFunc, method, path, body string) (code int, text string) {
	w := httptest.NewRecorder()
	handler(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w.Code, w.Body.String()
}

// svcRevision adds a revision with this definition on top of the current one.
func svcRevision(t *testing.T, s *Service, designID int64, def Definition) *Revision {
	t.Helper()
	design, err := s.store.GetDesign(s.project, designID)
	if err != nil {
		t.Fatal(err)
	}
	canonical, _, hash, err := normalizeDefinition(mustJSON(def), design.Name)
	if err != nil {
		t.Fatal(err)
	}
	revision, err := s.store.CreateRevision(s.project, designID, design.CurrentRevisionID, canonical, nil, hash, "a note", "me")
	if err != nil {
		t.Fatal(err)
	}
	return revision
}

// Item 12: a revision id that cannot be read is refused.
func TestV0121UnreadableRevisionIsRefused(t *testing.T) {
	app, s, _ := svcApp(t)
	d := createDesignFrom(t, s, sensorNodeExample(), "node")
	first := d.CurrentRevisionID
	svcRevision(t, s, d.ID, sensorNodeExample())
	base := fmt.Sprintf("/api/designs/%d/", d.ID)
	for _, c := range [][3]string{
		{"POST", "validate", fmt.Sprintf(`{"revision_id":"%d"}`, first)}, {"POST", "validate", `{bad`}, {"POST", "render", `{"revision_id":1.5}`},
		{"POST", "assembly", fmt.Sprintf(`{"revision_id":"%d"}`, first)}, {"GET", "mechanical?revision_id=x", ""}, {"GET", "artifacts?revision_id=x", ""}, {"GET", "release-overview?revision_id=x", ""},
	} {
		if code, body := svcRequest(app.handleDesign, c[0], base+c[1], c[2]); code != 400 {
			t.Errorf("%s %s %q -> %d %.80s", c[0], c[1], c[2], code, body)
		}
	}
	if code, body := svcRequest(app.handleDesign, "POST", base+"validate", ""); code != 200 {
		t.Errorf("empty body -> %d %s", code, body)
	}
	for _, tool := range app.MCPTools() {
		if tool.Name == "pcb_validate" {
			if _, err := tool.HandlerCtx(context.Background(), app.ctx, map[string]any{"design_id": float64(d.ID), "revision_id": fmt.Sprint(first)}); err == nil {
				t.Error("tool validated the current revision for revision_id sent as text")
			}
		}
	}
}

// Item 13: an empty or null body is an error message, not a crash.
func TestV0121EmptyBodies(t *testing.T) {
	app, s, _ := svcApp(t)
	d := createDesignFrom(t, s, sensorNodeExample(), "node")
	for _, action := range []string{"revisions", "operations", "schematic-generate", "schematic-render", "kicad-schematic-import", "library-place", "copy", "orders"} {
		for _, body := range []string{"", "null"} {
			if code, _ := svcRequest(app.handleDesign, "POST", fmt.Sprintf("/api/designs/%d/%s", d.ID, action), body); code < 200 || code >= 500 {
				t.Errorf("%s %q -> %d", action, body, code)
			}
		}
	}
	for path, handler := range map[string]http.HandlerFunc{"/api/designs": app.handleDesigns, "/api/examples/wiring": app.handleWiringExample, "/api/examples/mechanical": app.handleMechanicalExample, "/api/examples/dht22": app.handleDHT22Example} {
		if code, _ := svcRequest(handler, "POST", path, "null"); code < 200 || code >= 500 {
			t.Errorf("%s -> %d", path, code)
		}
	}
}

// Item 14: validating an old revision or an archived design keeps the status.
func TestV0121ValidationStatusFollowsCurrentRevision(t *testing.T) {
	_, s, _ := svcApp(t)
	bad := sensorNodeExample()
	bad.Traces = nil
	d := createDesignFrom(t, s, bad, "node")
	first := d.CurrentRevisionID
	svcRevision(t, s, d.ID, sensorNodeExample())
	status := func(revisionID int64) string {
		t.Helper()
		if _, err := s.Validate(d.ID, revisionID); err != nil {
			t.Fatal(err)
		}
		design, err := s.store.GetDesign("project-a", d.ID)
		if err != nil {
			t.Fatal(err)
		}
		return design.Status
	}
	want := status(0)
	if old, err := s.Validate(d.ID, first); err != nil || old.Status != "failed" || want != "validated" {
		t.Fatalf("fixture: old %v current %s err %v", old, want, err)
	}
	if got := status(first); got != want {
		t.Fatalf("old revision changed the status to %s", got)
	}
	if _, err := s.store.ArchiveDesign("project-a", d.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := status(0); got != "archived" {
		t.Fatalf("archived design became %s", got)
	}
}

// The revision list is history metadata, without the definitions.
func TestV0121RevisionListIsMetadata(t *testing.T) {
	app, s, _ := svcApp(t)
	d := createDesignFrom(t, s, sensorNodeExample(), "node")
	first := d.CurrentRevisionID
	second := svcRevision(t, s, d.ID, sensorNodeExample())
	if _, err := s.Validate(d.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	code, body := svcRequest(app.handleDesign, "GET", fmt.Sprintf("/api/designs/%d/revisions", d.ID), "")
	var out struct {
		Revisions []map[string]any `json:"revisions"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || code != 200 || len(out.Revisions) != 2 {
		t.Fatalf("%d %.200s %v", code, body, err)
	}
	latest := out.Revisions[0]
	if latest["id"] != float64(second.ID) || latest["parent_id"] != float64(first) || latest["number"] != float64(2) || latest["note"] != "a note" || latest["author"] != "me" || latest["created_at"] == "" || latest["validation_status"] == "" || latest["definition"] != nil {
		t.Fatalf("revision row %v", latest)
	}
	if out.Revisions[1]["validation_status"] != "" {
		t.Fatalf("never-validated revision row %v", out.Revisions[1])
	}
}

// Item 2: faults must name real parts and nets, and a rail short shows.
func TestV0121SimulationFaults(t *testing.T) {
	def := svcDivider("10k", "10k")
	def.Nets = append(def.Nets, svcNet("f1", "F1"), svcNet("f2", "F2"))
	run := func(faults ...SimulationFault) (*SimulationResult, error) {
		return simulateDefinition(def, SimulationOptions{Sources: svcFiveVolts, Faults: faults})
	}
	for _, bad := range []SimulationFault{{Kind: "short_nets", NetA: "mid", NetB: "vinn"}, {Kind: "short_nets", NetA: "mid", NetB: "mid"}, {Kind: "open_component", ComponentID: "r99"}, {Kind: "short", NetA: "mid", NetB: "gnd"}} {
		if _, err := run(bad); err == nil {
			t.Errorf("fault %+v accepted", bad)
		}
	}
	r, err := run(SimulationFault{Kind: "short_nets", NetA: "vin", NetB: "gnd"})
	if err != nil || r.FinalVoltage["vin"] != 0 || r.Status != "warning" {
		t.Errorf("supply shorted to ground: %v %s %v", r.FinalVoltage, r.Status, err)
	}
	if r, err = run(SimulationFault{Kind: "short_nets", NetA: "vin", NetB: "mid"}); err != nil || r.FinalVoltage["mid"] != 5 || r.Status != "passed" {
		t.Errorf("mid shorted to vin: %v %s %v", r.FinalVoltage, r.Status, err)
	}
	if r, err = run(SimulationFault{Kind: "short_nets", NetA: "f1", NetB: "f2"}); err != nil || math.Abs(r.FinalVoltage["mid"]-2.5) > 1e-6 || r.Status != "passed" {
		t.Errorf("floating nets shorted: %v %s %v", r.FinalVoltage, r.Status, err)
	}
	node := sensorNodeExample()
	r = svcSim(t, &node, SimulationOptions{Faults: []SimulationFault{{Kind: "short_nets", NetA: "v3v3", NetB: "gnd"}}})
	if r.FinalVoltage["v3v3"] != 0 || r.Status != "warning" {
		t.Errorf("regulator output shorted: %v %s", r.FinalVoltage["v3v3"], r.Status)
	}
}

// Item 17: ground by name, dropout, LED pins and huge durations.
func TestV0121SimulationModels(t *testing.T) {
	def := svcDivider("10k", "10k")
	def.Nets[1].ID, def.Nets[2].ID = "a_mid", "net3"
	if r := svcSim(t, def, SimulationOptions{Sources: svcFiveVolts}); math.Abs(r.FinalVoltage["a_mid"]-2.5) > 1e-6 || r.FinalVoltage["net3"] != 0 {
		t.Errorf("ground named GND on net3: %v", r.FinalVoltage)
	}
	regulator := Component{ID: "u1", Designator: "U1", Pins: []Pin{{ID: "p1", Name: "VIN"}, {ID: "p2", Name: "VOUT"}, {ID: "p3", Name: "GND"}}, Model: &ElectricalModel{Kind: "regulator", VoltageV: 3.3, DropoutVoltageV: .25}}
	ldo := svcDef([]Component{regulator}, svcNet("vin", "VBAT", "u1:p1"), svcNet("out", "OUT", "u1:p2"), svcNet("gnd", "GND", "u1:p3"))
	r := svcSim(t, ldo, SimulationOptions{Sources: []SimulationSource{{ID: "b", NetID: "vin", Kind: "dc", Value: 3.5}}})
	if math.Abs(r.FinalVoltage["out"]-3.25) > 1e-9 || !svcWarned(r.Warnings, "u1", "dropout") || r.Status != "warning" {
		t.Errorf("LDO in dropout: %v %s %v", r.FinalVoltage["out"], r.Status, r.Warnings)
	}
	r = svcSim(t, ldo, SimulationOptions{StepUS: 5, DurationUS: 1000, Sources: append([]SimulationSource{{ID: "l", NetID: "out", Kind: "load", Value: 1, StartUS: 100}}, svcFiveVolts...)})
	for _, wave := range r.Waveforms {
		for _, point := range wave.Points {
			if point.Value < 0 {
				t.Fatalf("net %s goes to %v V under load", wave.NetID, point.Value)
			}
		}
	}
	if r.LoadSteps[0].MinV < 0 {
		t.Errorf("load report minimum %v", r.LoadSteps[0].MinV)
	}
	led := Component{ID: "d1", Designator: "D1", Name: "red LED", Pins: []Pin{{ID: "1", Number: "1", Name: "K"}, {ID: "2", Number: "2", Name: "A"}}}
	circuit := func(led Component) *Definition {
		return svcDef([]Component{led, svcTwoPin("r1", "R1", "1k")}, svcNet("vin", "VIN", "d1:2"), svcNet("k", "LED_K", "d1:1", "r1:1"), svcNet("gnd", "GND", "r1:2"))
	}
	r = svcSim(t, circuit(led), SimulationOptions{Sources: svcFiveVolts})
	if state := r.DeviceStates[0]; state["anode_net"] != "vin" || state["cathode_net"] != "k" || state["on"] != true {
		t.Errorf("LED with 1=K 2=A: %v", state)
	}
	open := circuit(led)
	open.Nets[1].Nodes = open.Nets[1].Nodes[1:]
	r = svcSim(t, open, SimulationOptions{Sources: svcFiveVolts})
	if state := r.DeviceStates[0]; state["on"] != false {
		t.Errorf("LED with an open cathode: %v", state)
	}
	if _, err := simulateDefinition(def, SimulationOptions{Sources: svcFiveVolts, DurationUS: math.MaxInt64, StepUS: 1}); err == nil {
		t.Error("huge duration accepted")
	}
}

// Bring-up rails come from supply names only.
func TestV0121RailNames(t *testing.T) {
	for name, want := range map[string]float64{"+3V3": 3.3, "USB_5V": 5, "USB5V": 5, "VBUS": 5, "VDD_1V8": 1.8, "-5V": -5, "V3V3": 3.3, "3.3V": 3.3, "12V_IN": 12, "EN_5V": 0, "UART_3V3_TX": 0, "VBUS_DET": 0, "5V_PG": 0, "SDA": 0, "GND": 0} {
		if got, ok := voltageFromName(name); ok != (want != 0) || (ok && math.Abs(got-want) > 1e-9) {
			t.Errorf("%s = %v %v, want %v", name, got, ok, want)
		}
	}
	for _, check := range bringUpPlan(svcDef(nil, svcNet("gnd", "GND"), svcNet("neg", "-5V"))) {
		if check.ID == "rail-neg" && (*check.ExpectedMin != -5.25 || *check.ExpectedMax != -4.75) {
			t.Errorf("-5V expects %v to %v", *check.ExpectedMin, *check.ExpectedMax)
		}
	}
}

var _ = sdk.Caller{}
