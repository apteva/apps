package main

import (
	"bytes"
	"context"
	"database/sql"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

const captureMarker = "MARKER-7f3a91"

// The handler echoes the marker in its response, its console output and, when
// asked to fail, its error message.
const captureHandler = `export default async (e,c)=>{c.log("log "+e.m); if(e.fail) throw new Error("bad "+e.m); return {echo:e.m}}`

func captureInvoke(t *testing.T, ctx *sdk.AppCtx, fn *Function, fail bool) *Invocation {
	t.Helper()
	res, err := invokeFunction(ctx, context.Background(), fn, map[string]any{"m": captureMarker, "fail": fail}, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Response+res.Error, captureMarker) {
		t.Fatalf("caller result lost the payload: %+v", res)
	}
	inv, err := dbGetInvocation(ctx.AppDB(), testProj, res.InvocationID)
	if err != nil || inv == nil {
		t.Fatal(err)
	}
	return inv
}

func has(s string) bool { return strings.Contains(s, captureMarker) }

func TestCaptureModes(t *testing.T) {
	requireBin(t, "node")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProj))
	app := mountApp(t, ctx)

	full := createFn(t, app, ctx, map[string]any{"name": "capture-default", "source": captureHandler, "store_responses": storeResponsesAlways})
	if full.Capture != captureFull {
		t.Fatalf("default capture = %q", full.Capture)
	}
	inv := captureInvoke(t, ctx, full, false)
	if !has(inv.EventJSON) || !has(inv.ResponseBody) || !has(inv.Stderr) || inv.Capture != captureFull || inv.PayloadNote != "" {
		t.Fatalf("full: %+v", inv)
	}

	meta := createFn(t, app, ctx, map[string]any{"name": "capture-metadata", "source": captureHandler, "store_responses": storeResponsesAlways, "capture": captureMetadata})
	inv = captureInvoke(t, ctx, meta, false)
	if has(inv.EventJSON) || inv.EventJSON != "" || inv.ResponseBody != "" || inv.ResponseOmitted != "capture_metadata" || inv.ResponseBytes == 0 || !has(inv.Stderr) || inv.PayloadNote == "" {
		t.Fatalf("metadata ok call: %+v", inv)
	}
	inv = captureInvoke(t, ctx, meta, true)
	if inv.EventJSON != "" || !has(inv.Error) || !has(inv.Stderr) {
		t.Fatalf("metadata failed call: %+v", inv)
	}

	none := createFn(t, app, ctx, map[string]any{"name": "capture-none", "source": captureHandler, "store_responses": storeResponsesAlways, "capture": captureNone})
	inv = captureInvoke(t, ctx, none, false)
	if inv.EventJSON != "" || inv.ResponseBody != "" || inv.Stderr != "" || inv.Error != "" || inv.ResponseOmitted != "capture_none" || inv.Status != "ok" || string(inv.Identity) != "null" || inv.PayloadNote == "" {
		t.Fatalf("none ok call: %+v", inv)
	}
	inv = captureInvoke(t, ctx, none, true)
	if inv.EventJSON != "" || inv.Stderr != "" || has(inv.Error) || inv.Error == "" || inv.Status == "ok" {
		t.Fatalf("none failed call kept more than the error type: %+v", inv)
	}

	for _, bad := range []map[string]any{
		{"name": "capture-bad", "source": captureHandler, "capture": "partial"},
	} {
		if _, err := app.toolCreate(ctx, bad); err == nil {
			t.Fatal("invalid capture accepted on create")
		}
	}
	if _, err := app.toolUpdate(ctx, map[string]any{"id": full.ID, "capture": "everything"}); err == nil {
		t.Fatal("invalid capture accepted on update")
	}
}

// After a capture=none call, the marker from its event appears nowhere in the
// app database: not in any column of any table.
func TestCaptureNoneLeavesNoTrace(t *testing.T) {
	requireBin(t, "node")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProj))
	app := mountApp(t, ctx)
	fn := createFn(t, app, ctx, map[string]any{"name": "capture-trace", "source": captureHandler, "store_responses": storeResponsesAlways, "capture": captureNone})
	captureInvoke(t, ctx, fn, false)
	captureInvoke(t, ctx, fn, true)
	if where := findInDB(t, ctx.AppDB(), captureMarker); where != "" {
		t.Fatalf("marker stored in %s", where)
	}
}

func TestCaptureSwitchKeepsHistoryAndPurgeClearsIt(t *testing.T) {
	requireBin(t, "node")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProj))
	app := mountApp(t, ctx)
	fn := createFn(t, app, ctx, map[string]any{"name": "capture-switch", "source": captureHandler, "store_responses": storeResponsesAlways})
	other := createFn(t, app, ctx, map[string]any{"name": "capture-other", "source": captureHandler, "store_responses": storeResponsesAlways})
	old := captureInvoke(t, ctx, fn, false)
	otherInv := captureInvoke(t, ctx, other, false)

	if _, err := app.toolUpdate(ctx, map[string]any{"id": fn.ID, "capture": captureNone}); err != nil {
		t.Fatal(err)
	}
	updated, err := dbGetFunction(ctx.AppDB(), testProj, fn.ID, "")
	if err != nil || updated.Capture != captureNone {
		t.Fatalf("capture not saved: %v %+v", err, updated)
	}
	fresh := captureInvoke(t, ctx, updated, false)
	if fresh.EventJSON != "" || fresh.ResponseBody != "" || fresh.Stderr != "" {
		t.Fatalf("new call kept payload: %+v", fresh)
	}
	before, _ := dbGetInvocation(ctx.AppDB(), testProj, old.ID)
	if !has(before.EventJSON) || !has(before.ResponseBody) {
		t.Fatalf("switching capture changed an earlier call: %+v", before)
	}

	// A cutoff before the calls purges nothing.
	out, err := app.toolInvocationsPurge(ctx, map[string]any{"id": fn.ID, "before": "2020-01-01"})
	if err != nil || out.(map[string]any)["purged"].(int64) != 0 {
		t.Fatalf("old cutoff purged: %v %v", out, err)
	}
	out, err = app.toolInvocationsPurge(ctx, map[string]any{"id": fn.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Both finished calls of this function: the old one with its payload and
	// the capture=none one (its resource record is cleared too).
	if n := out.(map[string]any)["purged"].(int64); n != 2 {
		t.Fatalf("purged %d rows, want 2", n)
	}
	after, _ := dbGetInvocation(ctx.AppDB(), testProj, old.ID)
	if after == nil || !after.DetailsExpired || after.EventJSON != "" || after.ResponseBody != "" || after.Stderr != "" || after.Status != "ok" || after.ResponseBytes == 0 {
		t.Fatalf("purged call: %+v", after)
	}
	if string(after.Resources) != "null" || string(after.Identity) != "null" {
		t.Fatalf("purge kept resources/identity: %s %s", after.Resources, after.Identity)
	}
	untouched, _ := dbGetInvocation(ctx.AppDB(), testProj, otherInv.ID)
	if !has(untouched.EventJSON) || untouched.DetailsExpired {
		t.Fatalf("purge touched another function: %+v", untouched)
	}
	if _, err = app.toolInvocationsPurge(ctx, map[string]any{"id": fn.ID, "before": "yesterday"}); err == nil {
		t.Fatal("invalid before accepted")
	}
}

// findInDB returns "table.column" of the first value containing needle.
func findInDB(t *testing.T, db *sql.DB, needle string) string {
	t.Helper()
	tables, err := db.Query("SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tables.Next() {
		var n string
		_ = tables.Scan(&n)
		names = append(names, n)
	}
	tables.Close()
	for _, table := range names {
		rows, err := db.Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, v := range vals {
				var b []byte
				switch x := v.(type) {
				case string:
					b = []byte(x)
				case []byte:
					b = x
				}
				if bytes.Contains(b, []byte(needle)) {
					rows.Close()
					return table + "." + cols[i]
				}
			}
		}
		rows.Close()
	}
	return ""
}
