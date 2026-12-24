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
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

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

func svcFirmware(t *testing.T, source string, options FirmwareOptions) *FirmwareRunResult {
	t.Helper()
	options.Source = source
	if options.Board == "" {
		options.Board = "esp32c3"
	}
	result, err := runFirmwareLab(&Definition{}, options)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// svcPrints runs the body of setup() and compares the serial output.
func svcPrints(t *testing.T, board, body string, want ...string) {
	t.Helper()
	result := svcFirmware(t, "void setup() {\n"+body+"\n}", FirmwareOptions{Board: board})
	if got := strings.Join(result.SerialOutput, "|"); got != strings.Join(want, "|") || result.Status != "passed" {
		t.Errorf("%s on %s printed %q, want %q (status %s, warnings %v)", body, board, got, strings.Join(want, "|"), result.Status, result.Warnings)
	}
}

func TestV0121FirmwareScopes(t *testing.T) {
	t.Parallel()
	result := svcFirmware(t, `
int total = 0;
int twice(int n) { int i = n * 2; total += 1; return i; }
void bump() { static int calls = 10; calls++; Serial.println(calls); }
void setup() {
  int i = 5;
  Serial.println(twice(i));
  Serial.println(i);
  for (int i = 0; i < 3; i++) { bump(); }
  Serial.println(i);
  { int total = 99; }
  Serial.println(total);
}`, FirmwareOptions{})
	if got := strings.Join(result.SerialOutput, " "); got != "10 5 11 12 13 5 1" || result.Status != "passed" {
		t.Fatalf("serial %q, status %s, warnings %v", got, result.Status, result.Warnings)
	}
	result = svcFirmware(t, "void f() { Serial.println(hidden); }\nvoid setup() { int hidden = 3; f(); }", FirmwareOptions{})
	if result.Unsupported == 0 || result.Status != "warning" {
		t.Fatalf("a callee read its caller's local: %s", result.Status)
	}
}

func TestV0121FirmwareTypes(t *testing.T) {
	t.Parallel()
	const uno, esp = "arduino:avr:uno", "esp32c3"
	for _, board := range []string{uno, esp} {
		svcPrints(t, board, `Serial.println(7 / 2); Serial.println(7 / 2.0); Serial.println(-7 % 3);`, "3", "3.50", "-1")
		svcPrints(t, board, `int x = 3.9; byte b = 300; bool f = 5; Serial.println(x); Serial.println(b); Serial.println(f);`, "3", "44", "1")
		svcPrints(t, board, `char c = 'A'; Serial.print(c); Serial.println('B'); c++; Serial.println((int)c); Serial.println(c);`, "AB", "66", "B")
		svcPrints(t, board, `String s = "T="; s += 21.5; s = s + ", n=" + 3; Serial.println(s); Serial.println(s.length());`, "T=21.50, n=3", "12")
		svcPrints(t, board, `Serial.println(F("ok")); Serial.println(255, HEX); Serial.println(5, BIN); Serial.println(3.14159, 3);`, "ok", "FF", "101", "3.142")
		svcPrints(t, board, `unsigned long t = 0; t = t - 1; Serial.println(t);`, "4294967295")
		svcPrints(t, board, `int n = 0; if (n != 0 && 10 / n > 1) { n = 9; } Serial.println(n); int m = n ? 1 / n : 7; Serial.println(m);`, "0", "7")
		svcPrints(t, board, `int a = 1, b = 2; int c = a++ + ++b; Serial.println(c); Serial.println(a);`, "4", "2")
		svcPrints(t, board, `for (int i = 0; i < 4; i++) { switch (i) { case 0: continue; case 1: case 2: Serial.print(i); break; default: Serial.println("d"); } }`, "12d")
		svcPrints(t, board, `int i = 9; do { i++; } while (i < 5); Serial.println(i);`, "10")
	}
	svcPrints(t, uno, `int x = 32767; x++; Serial.println(x);`, "-32768")
	svcPrints(t, esp, `int x = 32767; x++; Serial.println(x);`, "32768")

	for _, body := range []string{
		`int a[3]; a[0] = 1;`,
		`Serial.println(missing);`,
		`int x = Widget(3);`,
		`int x = 1 / 0;`,
		`int x; Serial.println(x);`,
		`attachInterrupt(2, handler, RISING);`,
		`if (sensor.begin()) { }`,
	} {
		result := svcFirmware(t, "void setup() {"+body+"}", FirmwareOptions{})
		if result.Unsupported == 0 || result.Status != "warning" || len(result.Warnings) == 0 {
			t.Errorf("%s: status %s, unsupported %d, warnings %v", body, result.Status, result.Unsupported, result.Warnings)
		}
	}
}

func TestV0121FirmwareSourceLayout(t *testing.T) {
	t.Parallel()
	result := svcFirmware(t, `#define BAUD 9600
#ifdef ESP32
#define WHERE "esp" // which core
#else
#define WHERE "avr"
#endif
int add(int a, int b) { return a + b; } void setup() { Serial.begin(BAUD); Serial.println("http://x.y/*z*/"); /* { */ Serial.println(add(1, 2)); } void loop() { Serial.println(WHERE); }`, FirmwareOptions{})
	if got := strings.Join(result.SerialOutput, " "); got != "http://x.y/*z*/ 3 esp" || result.SerialBaud != 9600 || result.Status != "passed" {
		t.Fatalf("serial %q, baud %d, status %s, warnings %v", got, result.SerialBaud, result.Status, result.Warnings)
	}
}

func TestV0121FirmwarePinNames(t *testing.T) {
	t.Parallel()
	pin := func(id, number, name string) Pin { return Pin{ID: id, Number: number, Name: name} }
	mcu := Component{ID: "u1", Designator: "U1", Name: "ESP32-C3", Pins: []Pin{pin("5", "5", "EN"), pin("p6", "6", "GPIO4/SDA"), pin("p7", "7", "IO5"), pin("p8", "8", "PA6")}}
	def := &Definition{Components: []Component{mcu}, Nets: []Net{svcNet("reset", "RESET", "u1:5"), svcNet("sda", "SDA", "u1:p6"), svcNet("led", "LED", "u1:p7"), svcNet("cs", "CS", "u1:p8")}}
	if pins := firmwareBoardPins(def); len(pins) != 2 || pins["PIN_SDA"] != 4 || pins["PIN_LED"] != 5 {
		t.Fatalf("pins %v", pins)
	}
	header := string(renderFirmwareHeader(def))
	if strings.Contains(header, "#define PIN_RESET") || !strings.Contains(header, "PIN_RESET: U1 pin 5") {
		t.Fatal(header)
	}
}

func TestV0121FirmwareInputsReachTheRun(t *testing.T) {
	app, s, _ := svcApp(t)
	design := createDesignFrom(t, s, *svcDivider("10k", "10k"), "firmware")
	source := `void setup() { Wire.begin(); Wire.requestFrom(0x44, 1); Serial.println(digitalRead(4)); Serial.println(analogRead(A0)); Serial.println(Wire.read()); Serial.println(WiFi.status() == WL_CONNECTED); }`
	out, err := app.toolFirmwareRun(context.Background(), app.ctx, map[string]any{"design_id": float64(design.ID), "source": source, "digital_inputs": map[string]any{"4": 1}, "analog_inputs": map[string]any{"A0": 321}, "i2c_read_data": map[string]any{"0x44": []any{77}}, "wifi": "unavailable"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(out.(*FirmwareRun).Result.SerialOutput, " "); got != "1 321 77 0" {
		t.Fatalf("serial %q", got)
	}
}

func TestV0121SimulationDevicesAreRefused(t *testing.T) {
	t.Parallel()
	devices := []SimulationDevice{{ID: "d", ComponentID: "r1", Kind: "i2c_sensor"}}
	def := svcDivider("10k", "10k")
	set := []Operation{{Type: "simulation.set", Simulation: &SimulationSpec{DurationUS: 100, StepUS: 10, Devices: devices}}}
	if _, _, _, err := applyOperations(def, set); err == nil || !strings.Contains(err.Error(), "electrical_model") {
		t.Fatalf("devices that nothing reads were accepted: %v", err)
	}
	// A design saved with devices still loads and can be edited.
	def.Simulation = &SimulationSpec{DurationUS: 100, StepUS: 10, Devices: devices}
	if _, _, _, err := applyOperations(def, set); err != nil {
		t.Fatal(err)
	}
}

func TestV0121FirmwareLimits(t *testing.T) {
	t.Parallel()
	started := time.Now()
	long := "x" + strings.Repeat("+x", 1000)
	if result := svcFirmware(t, "int x = 0;\nvoid loop() { while ("+long+" < 1) { } }", FirmwareOptions{}); result.Status != "failed" {
		t.Errorf("long condition: %s", result.Status)
	}
	nested := strings.Repeat("(", 120_000) + "1" + strings.Repeat(")", 120_000)
	if result := svcFirmware(t, "void setup() { int x = "+nested+"; }", FirmwareOptions{}); result.Status != "warning" {
		t.Errorf("nested parentheses: %s", result.Status)
	}
	if _, err := runFirmwareLab(&Definition{}, FirmwareOptions{Source: "void setup() " + strings.Repeat("{", 100_000) + strings.Repeat("}", 100_000)}); err == nil {
		t.Error("deeply nested blocks were accepted")
	}
	result := svcFirmware(t, `String s = "0123456789";
void loop() { while (true) { s += s; Serial.println(s); } }`, FirmwareOptions{})
	size := 0
	for _, line := range result.SerialOutput {
		size += len(line)
	}
	if result.Status != "failed" || size > firmwareMaxSerialBytes {
		t.Errorf("serial output: %s, %d bytes", result.Status, size)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("limits took %s", took)
	}
}

func TestV0121FirmwareResultAlwaysEncodes(t *testing.T) {
	t.Parallel()
	result := svcFirmware(t, `float bad = 0; float big = 1; int good = 4;
void setup() { bad = sqrt(-1); big = 1.0 / 0.0; }`, FirmwareOptions{})
	if body, err := firmwareResultJSON(result); err != nil || !strings.Contains(string(body), `"good": 4`) {
		t.Fatalf("result cannot be stored: %v", err)
	}
	if !svcWarned(result.Warnings, "bad", "nan") || !svcWarned(result.Warnings, "big", "inf") {
		t.Fatalf("warnings %v", result.Warnings)
	}
}

func TestV0121WiringLEDsFollowTheirPins(t *testing.T) {
	t.Parallel()
	def := arduinoLEDExample()
	w := def.Wiring
	end := func(part, pin string) WiringEndpoint { return WiringEndpoint{PartID: part, PinID: pin} }
	w.Parts = append(w.Parts, WiringPart{ID: "r2", LibraryID: "resistor.axial", X: 725, Y: 420}, WiringPart{ID: "led2", LibraryID: "led.5mm.red", X: 1030, Y: 316})
	w.Wires = append(w.Wires,
		WiringWire{ID: "w1", NetID: "drive2", From: end("arduino", "D10"), To: end("r2", "1")},
		WiringWire{ID: "w2", NetID: "anode2", From: end("r2", "2"), To: end("led2", "anode")},
		WiringWire{ID: "w3", NetID: "ground", From: end("led2", "cathode"), To: end("breadboard", "rail-")})
	run := func(body string) *WiringSimulation {
		result, err := simulateWiring(&def, "void setup() { pinMode(9, OUTPUT); pinMode(10, OUTPUT); "+body+" }", 1)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	result := run("digitalWrite(9, HIGH); digitalWrite(10, LOW);")
	if result.PartStates["led1"]["active"] != true || result.PartStates["led2"]["active"] != false || result.Status != "passed" {
		t.Fatalf("%s %v", result.Status, result.PartStates)
	}
	result = run("digitalWrite(9, LOW); analogWrite(10, 51); mystery();")
	if result.PartStates["led1"]["active"] != false || result.PartStates["led2"]["brightness"] != 0.2 || result.Status != "warning" {
		t.Fatalf("%s %v", result.Status, result.PartStates)
	}
}

func TestV0121WiringDrawingLimits(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*WiringSpec){
		"WIRING_CANVAS_TOO_LARGE":    func(w *WiringSpec) { w.Canvas.Width, w.Canvas.Height = 8000, 8000 },
		"WIRING_WIRE_OUTSIDE_CANVAS": func(w *WiringSpec) { w.Wires[0].Points[0].X = 1e7 },
		"WIRING_WIRES_TOO_LONG": func(w *WiringSpec) {
			for i := 0; i < 200; i++ {
				w.Wires[0].Points = append(w.Wires[0].Points, WiringPoint{X: float64(i % 2 * 1400), Y: 10})
			}
		},
	} {
		def := arduinoLEDExample()
		change(def.Wiring)
		found := false
		for _, check := range validateWiring(def.Wiring).Checks {
			found = found || check.Code == name && check.Severity == "error"
		}
		if !found {
			t.Errorf("%s missing", name)
		}
	}
}

func TestV0121TemplatesKeepTargetClasses(t *testing.T) {
	_, s, _ := svcApp(t)
	template := dht22SensorNodeExample()
	template.Template = true
	source := createDesignFrom(t, s, template, "template")
	target := svcDivider("10k", "10k")
	target.NetClasses = []NetClass{{ID: "mine", NetIDs: []string{"mid", "gnd"}, TraceWidthNM: 300_000, ClearanceNM: 200_000, ViaDiameterNM: 650_000, ViaDrillNM: 300_000}}
	block := createDesignFrom(t, s, *target, "block")
	_, report, err := s.TemplateApply(block.ID, block.CurrentRevisionID, source.ID, 0, []string{"board"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range report.Checks {
		if check.Code == "NET_CLASS_NET_MISSING" {
			t.Fatalf("the template brought a class for a net the block lacks: %s", check.Message)
		}
	}
	_, _, def, _ := s.revision(block.ID, 0)
	members, kept := map[string]string{}, false
	for _, class := range def.NetClasses {
		kept = kept || class.ID == "mine" && class.TraceWidthNM == 300_000
		for _, id := range class.NetIDs {
			if members[id] != "" {
				t.Errorf("net %s is in two classes", id)
			}
			members[id] = class.ID
		}
	}
	if !kept || members["mid"] != "mine" || members["gnd"] == "" {
		t.Fatalf("the block's own class was dropped: %v", members)
	}

	// Every design counts, not only the 200 changed last.
	if _, err := s.store.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<205)
INSERT INTO pcb_designs(project_id,name,status,updated_at) SELECT 'project-a','filler '||i,'draft','2999-01-01' FROM n`); err != nil {
		t.Fatal(err)
	}
	templates, err := s.Templates()
	synced, syncErr := s.TemplateSync(source.ID, true, "")
	if err != nil || syncErr != nil || len(templates) != 1 || len(synced) != 1 {
		t.Fatalf("templates %d, derived designs %d, %v %v", len(templates), len(synced), err, syncErr)
	}
}

func TestV0121SourcingCountsOnlyUsableOffers(t *testing.T) {
	t.Parallel()
	part := svcTwoPin("u1", "U1", "")
	part.MPN = "ABC1"
	def := svcDef([]Component{part})
	price := func(node string) SourcingPart {
		var raw any
		if err := json.Unmarshal([]byte(node), &raw); err != nil {
			t.Fatal(err)
		}
		return summarizeSourcing("p", raw, def, 10, "USD").Parts[0]
	}
	offers := price(`{"mpn":"ABC1","sellers":[{"offers":[
{"inventoryLevel":0,"prices":[{"quantity":1,"price":0.01,"currency":"USD"}]},
{"inventoryLevel":9000,"moq":3000,"prices":[{"quantity":1,"price":0.02,"currency":"USD"}]},
{"inventoryLevel":50,"moq":1,"prices":[{"quantity":1,"price":2,"currency":"USD"},{"quantity":10,"price":1.5,"currency":"USD"},{"quantity":100,"price":1,"currency":"USD"}]}]}]}`)
	if offers.UnitPrice != 1.5 || offers.Status != "in_stock" {
		t.Errorf("price %v, status %s", offers.UnitPrice, offers.Status)
	}
	if flat := price(`{"mpn":"ABC1","stock":100,"unit_price":3,"currency":"EUR"}`); flat.UnitPrice != 0 {
		t.Errorf("a euro price was reported as %v %s", flat.UnitPrice, flat.Currency)
	}
	if flat := price(`{"mpn":"ABC1","stock":100,"unit_price":3,"currency":"USD"}`); flat.UnitPrice != 3 || flat.Currency != "USD" {
		t.Errorf("flat price %v %s", flat.UnitPrice, flat.Currency)
	}
}

// svcLCSC serves a catalog of MPN -> row and counts the searches.
func svcLCSC(t *testing.T, delay time.Duration, rows map[string]string) (*lcscCatalog, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		_, _ = fmt.Fprintf(w, `{"components":[%s]}`, rows[r.URL.Query().Get("search")])
	}))
	t.Cleanup(srv.Close)
	catalog, err := newLCSCCatalog(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return catalog, srv.URL
}

func svcPlaced(id, designator, mpn, lcsc string) Component {
	c := svcTwoPin(id, designator, "")
	c.MPN, c.LCSC, c.Footprint = mpn, lcsc, "SOT-23"
	c.Pads = []Pad{{ID: "p1", PinID: "1", WidthNM: 500_000, HeightNM: 500_000}}
	return c
}

func TestV0121LCSCMatchesEachPart(t *testing.T) {
	catalog, url := svcLCSC(t, 0, map[string]string{
		"ABC1":  `{"lcsc":11,"mfr":"ABC1","package":"SOT-23","stock":900,"price":"1-9:1,10-:0.5"}`,
		"GUESS": `{"lcsc":22,"mfr":"OTHER","package":"SOT-23","stock":900,"price":"1-:7"}`,
	})
	def := svcDef([]Component{svcPlaced("u1", "U1", "ABC1", "C11"), svcPlaced("u2", "U2", "ABC1", ""), svcPlaced("u3", "U3", "GUESS", ""), svcPlaced("u4", "U4", "SET", "C99")})
	status := map[string]LCSCMatch{}
	for _, m := range lcscMatchBOM(catalog, def, 5, false) {
		for _, designator := range m.Designators {
			status[designator] = m
		}
	}
	if status["U1"].Status != "already_set" || status["U2"].Status != "matched" || status["U2"].Match.LCSC != "C11" {
		t.Fatalf("U1 %s, U2 %s: a part without a number hides behind one that has it", status["U1"].Status, status["U2"].Status)
	}
	// Ten of C11 are bought in all, so both lines get the ten-piece price.
	if status["U1"].UnitUSD != 0.5 || status["U2"].UnitUSD != 0.5 {
		t.Errorf("unit prices %v %v", status["U1"].UnitUSD, status["U2"].UnitUSD)
	}
	_, s, _ := svcApp(t, tk.WithConfig(map[string]string{"lcsc_catalog_url": url}))
	d := createDesignFrom(t, s, *def, "bom")
	out, err := s.LCSCMatch(s.ctx, d.ID, 0, 0, 5, false, false, false, "")
	if err != nil {
		t.Fatal(err)
	}
	// The keyword guess (U3) and the unpriced assigned part (U4) are not costs.
	if out["parts_total_usd"].(float64) != 5 || out["unpriced_lines"].(int) != 2 {
		t.Fatalf("total %v, unpriced %v", out["parts_total_usd"], out["unpriced_lines"])
	}
}

func TestV0121LCSCLookupsAreBounded(t *testing.T) {
	t.Parallel()
	catalog, _ := svcLCSC(t, 100*time.Millisecond, nil)
	components := []Component{}
	for i := range 40 {
		components = append(components, svcPlaced(fmt.Sprintf("u%d", i), fmt.Sprintf("U%d", i), fmt.Sprintf("MPN%d", i), ""))
	}
	catalog.budget = 250 * time.Millisecond
	started := time.Now()
	matches := lcscMatchBOM(catalog, svcDef(components), 1, false)
	if took := time.Since(started); took > time.Second {
		t.Fatalf("took %s", took)
	}
	count := map[string]int{}
	for _, m := range matches {
		count[m.Status]++
	}
	if len(matches) != 40 || count["no_match"] < 2 || count["lookup_failed"] == 0 {
		t.Fatalf("%v", count)
	}
}

func TestV0121I2CSameBlockTwice(t *testing.T) {
	_, s, _ := svcApp(t)
	d := createDesignFrom(t, s, sensorNodeExample(), "node")
	report, err := s.I2CBusCheck([]int64{d.ID, d.ID})
	if err != nil || report.Status != "failed" || len(report.SharedBus) != 1 {
		t.Fatalf("two identical boards on one bus: %+v %v", report, err)
	}
	if report, err = s.I2CBusCheck([]int64{d.ID}); err != nil || report.Status != "passed" {
		t.Fatalf("one board: %+v %v", report, err)
	}
}

func TestV0121KiCadImportsKeepSeparateParts(t *testing.T) {
	_, s, _ := svcApp(t)
	load := func(mpn, description string) string {
		result, err := s.ImportKiCadFootprint([]byte(syntheticKiCadFootprint), LibraryImportOptions{MPN: mpn, Description: description}, "me")
		if err != nil {
			t.Fatal(err)
		}
		return result.Part.ID
	}
	first, second := load("BC847", "NPN"), load("BSS138", "NMOS")
	if first == second || load("BC847", "NPN, updated") != first || load("BSS138", "NMOS") != second {
		t.Fatalf("ids %s %s", first, second)
	}
	part, err := s.store.GetLibraryPart("project-a", first)
	if err != nil || part.MPN != "BC847" || part.Description != "NPN, updated" {
		t.Fatalf("%+v %v", part, err)
	}
}

func TestV0121GrantsCoverIndirectDesigns(t *testing.T) {
	app, s, _ := svcApp(t)
	open := createDesignFrom(t, s, sensorNodeExample(), "open")
	secretDef := sensorNodeExample()
	secretDef.Template = true
	secret := createDesignFrom(t, s, secretDef, "secret")
	derived, _, err := s.CopyDesign(open.ID, 0, "derived", nil, false, "", "")
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.Simulate(secret.ID, 0, SimulationOptions{})
	if err != nil {
		t.Fatal(err)
	}
	order, _, err := s.store.CreateOrder("project-a", secret.ID, secret.CurrentRevisionID, OrderOptions{Fabricator: "jlcpcb", Quantity: 5}, []byte("{}"), run.Artifact.ID)
	if err != nil {
		t.Fatal(err)
	}
	deny := func(ids ...int64) context.Context {
		grants := []sdk.Grant{}
		for _, id := range ids {
			for _, permission := range []string{"pcb.read", "pcb.write", "pcb.simulate"} {
				grants = append(grants, sdk.Grant{Permission: permission, Resource: fmt.Sprintf("pcb_design/%d", id), Effect: "deny"})
			}
		}
		manifest := app.Manifest()
		return sdk.WithCaller(context.Background(), &sdk.Caller{AgentID: 7, DefaultEffect: "allow", Grants: grants, Resources: manifest.Provides.Resources})
	}
	call := func(ctx context.Context, name string, args map[string]any) (any, error) {
		for _, tool := range app.MCPTools() {
			if tool.Name == name {
				return tool.HandlerCtx(ctx, app.ctx, args)
			}
		}
		t.Fatalf("no tool %s", name)
		return nil, nil
	}
	id := func(v int64) float64 { return float64(v) }
	for name, args := range map[string]map[string]any{
		"pcb_revisions_get":          {"id": id(secret.CurrentRevisionID)},
		"pcb_revisions_diff":         {"from_revision_id": id(secret.CurrentRevisionID), "to_revision_id": id(secret.CurrentRevisionID)},
		"pcb_simulation_results_get": {"artifact_id": id(run.Artifact.ID)},
		"pcb_simulation_compare":     {"from_artifact_id": id(run.Artifact.ID), "to_artifact_id": id(run.Artifact.ID)},
		"pcb_fab_profiles":           {"design_id": id(secret.ID)},
		"pcb_order_update":           {"order_id": id(order.ID), "note": "x"},
		"pcb_designs_copy":           {"source_design_id": id(secret.ID), "name": "copy"},
		"pcb_template_apply":         {"design_id": id(open.ID), "expected_parent_id": id(open.CurrentRevisionID), "template_design_id": id(secret.ID)},
		"pcb_template_sync":          {"template_design_id": id(secret.ID), "dry_run": true},
		"pcb_i2c_bus_check":          {"design_ids": []any{id(open.ID), id(secret.ID)}},
	} {
		var forbidden *sdk.ErrForbidden
		if _, err := call(deny(secret.ID), name, args); !errors.As(err, &forbidden) {
			t.Errorf("%s reached a denied design: %v", name, err)
		}
		if _, err := call(deny(), name, args); errors.As(err, &forbidden) {
			t.Errorf("%s refused an allowed design: %v", name, err)
		}
	}
	out, err := call(deny(secret.ID), "pcb_designs_list", map[string]any{})
	if err != nil || strings.Contains(string(mustJSON(out)), "secret") {
		t.Errorf("list shows a denied design: %v", err)
	}
	if out, err = call(deny(secret.ID), "pcb_templates_list", map[string]any{}); err != nil || strings.Contains(string(mustJSON(out)), "secret") {
		t.Errorf("template list shows a denied design: %v", err)
	}
	// Sync never writes a derived design the caller may not write.
	_, parent, def, _ := s.revision(open.ID, 0)
	yes := true
	if _, _, err := s.commitOperations(open.ID, parent, def, []Operation{{Type: "template.set", Template: &yes}}, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err = call(deny(derived.ID), "pcb_template_sync", map[string]any{"template_design_id": id(open.ID)}); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.store.GetDesign("project-a", derived.ID); after.CurrentRevisionID != derived.CurrentRevisionID {
		t.Error("sync wrote a design the caller may not write")
	}
}

func TestV0121EveryEventIsDeclared(t *testing.T) {
	t.Parallel()
	manifest, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(".")
	pattern := regexp.MustCompile(`Emit\("(pcb\.[a-z_.]+)"`)
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".go") {
			continue
		}
		source, _ := os.ReadFile(file.Name())
		for _, match := range pattern.FindAllStringSubmatch(string(source), -1) {
			if !strings.Contains(string(manifest), "name: "+match[1]+",") {
				t.Errorf("%s emits %s, which the manifest does not declare", file.Name(), match[1])
			}
		}
	}
}
