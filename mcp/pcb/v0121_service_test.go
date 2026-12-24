package main

import (
	"context"
	"errors"
	"math"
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

var _ = sdk.Caller{}
