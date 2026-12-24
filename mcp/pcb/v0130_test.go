package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tk "github.com/apteva/app-sdk/testkit"
)

func v013App(t *testing.T) *App {
	t.Helper()
	a := &App{}
	a.ctx = tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("project-a"))
	a.store = testStore(t)
	a.artifactRoot = t.TempDir()
	return a
}

func TestDefinitionApplyIsStateless(t *testing.T) {
	a := v013App(t)
	def, _ := json.Marshal(emptyDefinition("board"))
	body := `{"definition":` + string(def) + `,"operations":[{"type":"component.add_from_library","library_part_id":"r-0603","component":{"id":"r1"},"position":{"x_nm":10000000,"y_nm":10000000,"side":"front"}},{"type":"net.add","net":{"id":"a","name":"A","nodes":[{"component_id":"r1","pin_id":"1"}]}}]}`
	w := httptest.NewRecorder()
	a.handleDefinitionApply(w, httptest.NewRequest(http.MethodPost, "/api/definitions/apply", strings.NewReader(body)))
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var out struct{ Definition Definition }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Definition.Components) != 1 || out.Definition.Components[0].Designator != "R1" || len(out.Definition.Nets) != 1 {
		t.Fatalf("operations not applied: %+v", out.Definition)
	}
	s, _ := a.service(a.ctx)
	if designs, _ := s.store.ListDesigns(s.project, "", "all", 0); len(designs) != 0 {
		t.Fatalf("apply stored %d designs, want 0", len(designs))
	}
	for name, bad := range map[string]string{"no definition": `{"operations":[]}`, "unknown part": `{"definition":` + string(def) + `,"operations":[{"type":"component.add_from_library","library_part_id":"nope","position":{"side":"front"}}]}`} {
		w := httptest.NewRecorder()
		a.handleDefinitionApply(w, httptest.NewRequest(http.MethodPost, "/api/definitions/apply", strings.NewReader(bad)))
		if w.Code < 400 || w.Code >= 500 {
			t.Errorf("%s: status %d, want 4xx", name, w.Code)
		}
	}
}

func TestRenameDesignStaysInProject(t *testing.T) {
	a := v013App(t)
	s, _ := a.service(a.ctx)
	raw, _, hash, err := normalizeDefinition(nil, "old")
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.store.CreateDesign(s.project, "old", raw, nil, hash, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.RenameDesign("other", d.ID, "stolen"); err == nil {
		t.Fatal("renamed a design from another project")
	}
	if _, err := s.store.RenameDesign(s.project, d.ID, "  "); err == nil {
		t.Fatal("accepted an empty name")
	}
	if d, err = s.store.RenameDesign(s.project, d.ID, " new "); err != nil || d.Name != "new" {
		t.Fatalf("rename: %v %+v", err, d)
	}
}

func TestGeneratedSchematicFillsItsSheet(t *testing.T) {
	def := dht22SensorNodeExample()
	spec := generateSchematic(&def)
	if spec.Sheets[0].Size != "A4" {
		t.Fatalf("sheet %s, want A4 for a 21-part board", spec.Sheets[0].Size)
	}
	for _, sym := range spec.Symbols {
		if sym.XNM <= 0 || sym.YNM <= 0 || sym.XNM >= spec.Sheets[0].WidthNM || sym.YNM >= spec.Sheets[0].HeightNM {
			t.Errorf("symbol %s is off the sheet", sym.ComponentID)
		}
	}
}

func TestDefinitionPoursMatchTheFabricatedCopper(t *testing.T) {
	a := v013App(t)
	def := dht22SensorNodeExample()
	raw, _ := json.Marshal(def)
	w := httptest.NewRecorder()
	a.handleDefinitionPours(w, httptest.NewRequest(http.MethodPost, "/api/definitions/pours", strings.NewReader(`{"definition":`+string(raw)+`}`)))
	var out struct{ Pours map[string]string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 {
		t.Fatalf("status %d: %v", w.Code, err)
	}
	if len(def.Zones) == 0 || len(out.Pours) != len(def.Zones) {
		t.Fatalf("got %d pours for %d zones", len(out.Pours), len(def.Zones))
	}
	svg := string(renderSVG(&def))
	for id, path := range out.Pours {
		if path == "" || !strings.Contains(svg, path[:strings.Index(path, "Z")]) {
			t.Errorf("pour %s differs from the preview", id)
		}
	}
}
