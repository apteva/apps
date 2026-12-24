package main

import (
	"bytes"
	"testing"
)

func TestKiCadExchangeIsDeterministicAndReconciled(t *testing.T) {
	def := dht22SensorNodeExample()
	one, two := renderKiCadPCB(&def), renderKiCadPCB(&def)
	if !bytes.Equal(one, two) {
		t.Fatal("KiCad exchange is not deterministic")
	}
	report := verifyKiCadPCB(&def, one)
	if report.Status != "passed" || report.Errors != 0 {
		t.Fatalf("KiCad verification=%#v", report)
	}
	// Mounting holes are footprints in KiCad, and cutouts are on Edge.Cuts too.
	if report.Counts["footprints"] != len(def.Components)+len(def.Mechanical.MountingHoles) || report.Counts["edge_lines"] < len(def.Board.Outline) {
		t.Fatalf("KiCad counts=%#v", report.Counts)
	}
	imported, err := importKiCadPCB("Round trip", one)
	if err != nil {
		t.Fatal(err)
	}
	if len(imported.Components) != len(def.Components) || len(imported.Nets) != len(def.Nets) || len(imported.Vias) != len(def.Vias) {
		t.Fatalf("round trip components=%d/%d nets=%d/%d vias=%d/%d", len(imported.Components), len(def.Components), len(imported.Nets), len(def.Nets), len(imported.Vias), len(def.Vias))
	}
	if len(imported.Board.Outline) != len(def.Board.Outline) || len(imported.Board.Cutouts) != len(def.Board.Cutouts) || len(imported.Mechanical.MountingHoles) != len(def.Mechanical.MountingHoles) || len(imported.Zones) != len(def.Zones) {
		t.Fatalf("round trip outline=%d cutouts=%d zones=%d mechanical=%+v", len(imported.Board.Outline), len(imported.Board.Cutouts), len(imported.Zones), imported.Mechanical)
	}
}

func TestKiCadParserRejectsMalformedInput(t *testing.T) {
	if _, err := importKiCadPCB("Broken", []byte(`(kicad_pcb (version 20240108)`)); err == nil {
		t.Fatal("malformed KiCad source was accepted")
	}
}
