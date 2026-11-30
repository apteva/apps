package main

import (
	"strings"
	"testing"

	tk "github.com/apteva/app-sdk/testkit"
)

func shopVendorTemplate() FlowTemplate {
	src := func(app, topic string) FlowSource {
		return FlowSource{App: app, Topic: topic, AmountField: "amount_cents", CurrencyField: "currency", IDField: "entry_id", DateField: "paid_on"}
	}
	return FlowTemplate{Name: "cash_flow", Label: "Cash flow", Currency: "EUR", Timezone: "Europe/Paris",
		In:  []FlowSource{src("shop", "sale.settled"), src("shop", "sale.refunded")},
		Out: []FlowSource{src("vendor", "invoice.paid")}}
}

func TestFlowTemplateSetsUpEverythingOnceForAnyApps(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	withCaptureConfig(t, captureConfig{}, map[string]captureConfig{})

	dry := shopVendorTemplate()
	dry.DryRun = true
	plan, err := applyFlowTemplate(db, "p1", dry)
	if err != nil {
		t.Fatal(err)
	}
	changes := plan["capture"].(map[string]any)["changes"].([]string)
	if strings.Join(changes, "; ") != "switch capture on for the listed topics only; record invoice.paid; record sale.refunded; record sale.settled" {
		t.Fatalf("dry-run changes=%v", changes)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM dashboards`) + scalarInt(t, db, `SELECT COUNT(*) FROM metric_definitions`) + scalarInt(t, db, `SELECT COUNT(*) FROM capture_projects`); n != 0 {
		t.Fatalf("dry run wrote %d rows", n)
	}

	for run := 0; run < 2; run++ {
		if _, err := applyFlowTemplate(db, "p1", shopVendorTemplate()); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM dashboards WHERE project_id='p1'`); n != 1 {
		t.Fatalf("dashboards=%d after two runs", n)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM dashboard_widgets`); n != 4 {
		t.Fatalf("widgets=%d", n)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM metric_definitions WHERE project_id='p1' AND key LIKE 'cash_flow_%'`); n != 3 {
		t.Fatalf("metrics=%d", n)
	}
	cfg := projectCaptureConfig("p1")
	if !cfg.Enabled || cfg.Mode != "allowlist" || len(cfg.Topics) != 3 || cfg.SampleRate != 1 {
		t.Fatalf("capture=%+v", cfg)
	}
	if shouldCapture("order.placed", cfg) {
		t.Fatal("capture switched on for other topics")
	}
	spec, err := getEventSpec(db, "p1", "vendor", "invoice.paid")
	if err != nil || spec.IngestMode != "upsert" || spec.UpsertPolicy.Dimensions[0] != "props.entry_id" || spec.UpsertPolicy.TimestampProperty != "props.paid_on" {
		t.Fatalf("spec=%+v err=%v", spec, err)
	}

	// The result works end to end: the same payment twice, dated by paid_on.
	for _, props := range []string{
		`{"entry_id":"s1","amount_cents":10000,"currency":"EUR","paid_on":"2026-01-10"}`,
		`{"entry_id":"s1","amount_cents":10000,"currency":"EUR","paid_on":"2026-01-10"}`,
	} {
		if _, err := insertEvent(db, EventInsert{App: "shop", Topic: "sale.settled", ProjectID: "p1", Source: "bus", Props: props}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := insertEvent(db, EventInsert{App: "vendor", Topic: "invoice.paid", ProjectID: "p1", Source: "bus", Props: `{"entry_id":"v1","amount_cents":2500,"currency":"EUR","paid_on":"2026-01-20"}`}); err != nil {
		t.Fatal(err)
	}
	d, err := getDashboard(db, scalarInt(t, db, `SELECT id FROM dashboards WHERE project_id='p1'`))
	if err != nil {
		t.Fatal(err)
	}
	chart := d.Widgets[3]
	if chart.Config["window"] != "$filters.period|12mo" || chart.Config["interval"] != "auto" || len(d.Config["filters"].([]any)) != 1 {
		t.Fatalf("chart=%v filters=%v", chart.Config, d.Config["filters"])
	}
	chart.Config["interval"] = "month"
	result, err := evaluateWidget(db, "p1", chart, map[string]any{"period": "all"})
	if err != nil {
		t.Fatal(err)
	}
	multi := result["multi"].([]map[string]any)
	in, out, net := multi[0]["series"].([]map[string]any), multi[1]["series"].([]map[string]any), multi[2]["series"].([]map[string]any)
	if in[0]["label"] != "2026-01" || in[0]["value"] != 100.0 || out[0]["value"] != 25.0 || net[0]["value"] != 75.0 {
		t.Fatalf("in=%v out=%v net=%v", in[0], out[0], net[0])
	}
}

func TestFlowTemplateRefusals(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	withCaptureConfig(t, captureConfig{}, map[string]captureConfig{
		"sampled": {Enabled: true, Mode: "all", SampleRate: 0.5},
		"denied":  {Enabled: true, Mode: "denylist", Topics: []string{"invoice.*"}, SampleRate: 1},
	})
	if _, err := applyFlowTemplate(db, "sampled", shopVendorTemplate()); err == nil || !strings.Contains(err.Error(), "sample rate") {
		t.Fatalf("sampled: %v", err)
	}
	if _, err := applyFlowTemplate(db, "denied", shopVendorTemplate()); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Fatalf("denied: %v", err)
	}
	if _, err := applyFlowTemplate(db, globalMetricProject, shopVendorTemplate()); err == nil {
		t.Fatal("applied outside a project")
	}
	bad := shopVendorTemplate()
	bad.In[0].IDField = ""
	if _, err := applyFlowTemplate(db, "p1", bad); err == nil || !strings.Contains(err.Error(), "id_field") {
		t.Fatalf("missing id: %v", err)
	}
	bad = shopVendorTemplate()
	bad.Out = append(bad.Out, bad.In[0])
	if _, err := applyFlowTemplate(db, "p1", bad); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("duplicate: %v", err)
	}
	bad = shopVendorTemplate()
	bad.Name = "Cash Flow"
	if _, err := applyFlowTemplate(db, "p1", bad); err == nil {
		t.Fatal("bad name accepted")
	}
	// Capture already on for everything: the template adds nothing to it.
	withCaptureConfig(t, captureConfig{}, map[string]captureConfig{"all": {Enabled: true, Mode: "all", SampleRate: 1}})
	plan, err := applyFlowTemplate(db, "all", shopVendorTemplate())
	if err != nil {
		t.Fatal(err)
	}
	if changes, _ := plan["capture"].(map[string]any)["changes"].([]string); len(changes) != 0 {
		t.Fatalf("changes=%v", changes)
	}
}

// An existing spec keeps its properties and validation; only how rows are
// keyed and dated changes.
func TestFlowTemplatePatchesExistingSpec(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	withCaptureConfig(t, captureConfig{}, map[string]captureConfig{})
	if _, err := upsertEventSpec(db, EventSpec{ProjectID: "p1", App: "vendor", Topic: "invoice.paid", Description: "kept", ValidationMode: "warn",
		Properties: []EventPropertySpec{{Key: "props.vendor_name", Type: "string"}}}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := applyFlowTemplate(db, "p1", shopVendorTemplate()); err != nil {
		t.Fatal(err)
	}
	spec, err := getEventSpec(db, "p1", "vendor", "invoice.paid")
	if err != nil {
		t.Fatal(err)
	}
	if spec.IngestMode != "upsert" || spec.Description != "kept" || spec.ValidationMode != "warn" || len(spec.Properties) != 1 {
		t.Fatalf("patched spec=%+v", spec)
	}
}
