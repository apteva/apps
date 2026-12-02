package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The mirror's text search returns HTTP 500 for some MPNs; the parametric
// lookup must still run, and the component's own MPN among the same-value
// parts is an exact match rather than a substitution.
func TestLCSCMatchFallsBackWhenTextSearchFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/capacitors/list.json":
			_, _ = w.Write([]byte(`{"capacitors":[{"lcsc":354391,"mfr":"GCJ188R71E104KA12D","in_stock":true,"stock":90000,"package":"0603"},{"lcsc":14663,"mfr":"CC0603KRX7R9BB104","in_stock":true,"stock":null,"package":"0603","is_basic":true}]}`))
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	catalog, _ := newLCSCCatalog(srv.URL)
	def := Definition{Components: []Component{
		{ID: "c1", Designator: "C1", Value: "100nF", MPN: "CC0603KRX7R9BB104", Footprint: "C_0603_1608Metric", Pads: []Pad{{ID: "1"}}},
		{ID: "u1", Designator: "U1", Value: "DHT11", MPN: "DHT11", Footprint: "DHT11", Pads: []Pad{{ID: "1"}}},
	}}
	matches := lcscMatchBOM(catalog, &def, 5, false)
	if len(matches) != 2 {
		t.Fatalf("matches %+v", matches)
	}
	c1, u1 := matches[0], matches[1]
	if c1.Status != "matched" || !c1.Exact || c1.Basis != "mpn" || c1.Match.LCSC != "C14663" || c1.ReplacesMPN != "" {
		t.Fatalf("C1 %+v", c1)
	}
	if u1.Status != "lookup_failed" || u1.Error == "" {
		t.Fatalf("U1 without a fallback should report the failed lookup: %+v", u1)
	}
}

func TestEmptyDefinitionHasSilkscreenAndOutline(t *testing.T) {
	_, def, _, err := normalizeDefinition([]byte(`{"board":{"width_nm":20000000,"height_nm":10000000}}`), "size only")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, l := range def.Board.Layers {
		kinds[l.ID] = l.Kind
	}
	if kinds["F.SilkS"] != "silkscreen" || kinds["Edge.Cuts"] != "mechanical" || kinds["F.Cu"] != "copper" || kinds["B.Cu"] != "copper" {
		t.Fatalf("default layers %+v", def.Board.Layers)
	}
	if _, ok := manufacturingFiles(def)["gerbers/F_SilkS.gbr"]; !ok {
		t.Fatal("size-only design has no silkscreen gerber")
	}
}
