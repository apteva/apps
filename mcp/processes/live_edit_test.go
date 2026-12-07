package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const blockedInstructions = `Work only on the assigned brand.

[hgv_calendar]
HGV: three reels a week.

[ashley_archive]
Ashley: archive images only.
Keep Sell this post off.`

// scheduledActive returns an active process whose assignment follows the
// latest version and has a next scheduled time.
func scheduledActive(t *testing.T) (*App, *Process, *Assignment) {
	t.Helper()
	a, _, p := directSetup(t)
	p = status(t, a, p.ID, "paused")
	d := p.Definition
	d.Instructions = blockedInstructions
	p, err := a.save(p.ProjectID, p.ID, "operator", p.Version, d)
	if err != nil {
		t.Fatal(err)
	}
	x := p.Assignments[0]
	c := x.AssignmentConfig
	c.Schedule = &Schedule{Kind: "interval", Every: "1h"}
	if _, err = a.saveAssignment(p.ProjectID, p.ID, x.ID, x.Revision, c); err != nil {
		t.Fatal(err)
	}
	p = status(t, a, p.ID, "active")
	got, err := a.assignment(p.ProjectID, p.ID, x.ID)
	if err != nil || !got.FollowLatest || got.NextRunAt == "" {
		t.Fatalf("setup assignment: %+v %v", got, err)
	}
	return a, p, &got
}

// The Content Calendar case: one rule added to an active procedure, without
// pausing it, resending the rest, or moving its schedule.
func TestLivePatchAddsOneBlockWithoutPausing(t *testing.T) {
	a, p, x := scheduledActive(t)
	before, err := a.start(p.ProjectID, p.ID, "before-edit", "")
	if err != nil {
		t.Fatal(err)
	}
	oldRun := before.(map[string]any)["run"].(Run)

	receipt := mcpOK(t, a, p.ProjectID, "main", "patch", patchArgs(p, `{"instruction_blocks":{"add":[{"key":"ai_video","after":"hgv_calendar","text":"ai_video items are not planned here."}]}}`))
	if receipt["status"] != "active" || receipt["live"] != true || receipt["version"] != p.Version+1 {
		t.Fatal("live patch receipt", receipt)
	}
	q, _ := a.get(p.ProjectID, p.ID)
	if q.Status != "active" || q.SyncPending {
		t.Fatalf("process left active state: %s sync=%v", q.Status, q.SyncPending)
	}
	want := strings.Replace(blockedInstructions, "\n\n[ashley_archive]", "\n\n[ai_video]\nai_video items are not planned here.\n\n[ashley_archive]", 1)
	if q.Instructions != want {
		t.Fatalf("instructions:\n%s", q.Instructions)
	}
	y, _ := a.assignment(p.ProjectID, p.ID, x.ID)
	if y.ProcedureVersion != q.Version || y.NextRunAt != x.NextRunAt || y.ScheduledVersion != q.Version || y.Status != "active" {
		t.Fatalf("assignment after live edit: version=%d next=%q (was %q) scheduled_version=%d", y.ProcedureVersion, y.NextRunAt, x.NextRunAt, y.ScheduledVersion)
	}
	// The run already started keeps its version; the next one uses the new one.
	if r, _ := a.getRun(p.ProjectID, p.ID, oldRun.ID); r.Version != p.Version {
		t.Fatal("started run moved version", r.Version)
	}
	after, err := a.start(p.ProjectID, p.ID, "after-edit", "")
	if err != nil {
		t.Fatal(err)
	}
	if r := after.(map[string]any)["run"].(Run); r.Version != q.Version {
		t.Fatal("new run on old version", r.Version)
	}
	// The scheduler still fires at the kept time, on the new version.
	if err = a.tickDirect(context.Background(), time.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	runs, _ := a.dispatches(p.ID)
	scheduled := 0
	for _, r := range runs {
		if r.ScheduledFor != "" {
			scheduled++
			if r.Version != q.Version {
				t.Fatal("scheduled run on old version", r.Version)
			}
		}
	}
	if scheduled != 1 {
		t.Fatal("scheduled runs after live edit", scheduled)
	}
}

func TestLivePatchRefusedWhenActiveAssignmentCannotRunIt(t *testing.T) {
	a, p, _ := scheduledActive(t)
	_, err := mcpAs(t, a, p.ProjectID, 7, "main", "patch", patchArgs(p, `{"parameters":{"add":[{"key":"brand","type":"string","required":true}]}}`))
	if err == nil || !strings.Contains(err.Error(), "could not run this version") {
		t.Fatal("unrunnable live edit accepted", err)
	}
	q, _ := a.get(p.ProjectID, p.ID)
	if q.Version != p.Version || q.Status != "active" {
		t.Fatal("refused edit changed the process", q.Version, q.Status)
	}
	// Staging it as a draft is still possible.
	receipt := mcpOK(t, a, p.ProjectID, "main", "patch", map[string]any{"process_id": p.ID, "expected_version": float64(p.Version), "save_as_draft": true,
		"changes": map[string]any{"parameters": map[string]any{"add": []any{map[string]any{"key": "brand", "type": "string", "required": true}}}}})
	if receipt["status"] != "draft" || receipt["live"] != false {
		t.Fatal("save_as_draft receipt", receipt)
	}
}

func TestInstructionBlockEdits(t *testing.T) {
	text := blockedInstructions
	out, receipt, err := patchInstructionBlocks(text, json.RawMessage(`{"update":[{"key":"hgv_calendar","text":"HGV: two reels a week."}],"remove":["ashley_archive"],"add":[{"key":"ai_video","text":"New lane."}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if out != "Work only on the assigned brand.\n\n[hgv_calendar]\nHGV: two reels a week.\n\n[ai_video]\nNew lane." {
		t.Fatalf("result:\n%s", out)
	}
	if len(receipt.Added) != 1 || len(receipt.Updated) != 1 || len(receipt.Removed) != 1 {
		t.Fatal("receipt", receipt)
	}
	// Untouched blocks are byte-identical.
	out, _, err = patchInstructionBlocks(text, json.RawMessage(`{"update":[{"key":"preamble","text":"Work on the assigned brand only."}]}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := instructionBlock(out, "ashley_archive")
	if b.Text != "Ashley: archive images only.\nKeep Sell this post off." {
		t.Fatal("untouched block changed", b.Text)
	}
	for name, ops := range map[string]string{
		"unknown key":       `{"update":[{"key":"nope","text":"x"}]}`,
		"duplicate add":     `{"add":[{"key":"hgv_calendar","text":"x"}]}`,
		"hidden header":     `{"add":[{"key":"new","text":"a\n[other]\nb"}]}`,
		"bad key":           `{"add":[{"key":"has space","text":"x"}]}`,
		"preamble add":      `{"add":[{"key":"preamble","text":"x"}]}`,
		"unknown after":     `{"add":[{"key":"new","after":"nope","text":"x"}]}`,
		"key twice":         `{"update":[{"key":"hgv_calendar","text":"x"}],"remove":["hgv_calendar"]}`,
		"empty":             `{}`,
		"unknown operation": `{"replace":[]}`,
	} {
		if _, _, err := patchInstructionBlocks(text, json.RawMessage(ops)); err == nil {
			t.Fatal("accepted", name)
		}
	}
	// Plain instructions without blocks: the whole text is the preamble.
	out, _, err = patchInstructionBlocks("One rule.", json.RawMessage(`{"add":[{"key":"extra","text":"Two."}]}`))
	if err != nil || out != "One rule.\n\n[extra]\nTwo." {
		t.Fatal("plain text add", out, err)
	}
}

func TestPatchRejectsInstructionsWithBlocks(t *testing.T) {
	a, p := patchFixture(t)
	if _, err := mcpAs(t, a, p.ProjectID, 7, "main", "patch", patchArgs(p, `{"instructions":"x","instruction_blocks":{"add":[{"key":"a","text":"b"}]}}`)); err == nil {
		t.Fatal("instructions and instruction_blocks together accepted")
	}
}

// Reading one part of a long procedure costs a fraction of the full get.
func TestFocusedProcedureReads(t *testing.T) {
	a, p, _ := scheduledActive(t)
	long := strings.Repeat("Shared rule text. ", 3000)
	receipt := mcpOK(t, a, p.ProjectID, "main", "patch", patchArgs(p, `{"instruction_blocks":{"add":[{"key":"big","text":"`+long+`"}]}}`))
	p, _ = a.get(p.ProjectID, p.ID)
	if receipt["version"] != p.Version {
		t.Fatal("version", receipt)
	}
	full := responseJSON(t, mcpOK(t, a, p.ProjectID, "main", "get", map[string]any{"process_id": p.ID}))
	outline := mcpOK(t, a, p.ProjectID, "main", "get", map[string]any{"process_id": p.ID, "view": "outline"})
	text := responseJSON(t, outline)
	if len(text)*10 > len(full) || !strings.Contains(text, `"key":"hgv_calendar"`) || !strings.Contains(text, `"key":"big"`) {
		t.Fatalf("outline %d bytes vs full %d: %s", len(text), len(full), text[:min(len(text), 600)])
	}
	block := mcpOK(t, a, p.ProjectID, "main", "get", map[string]any{"process_id": p.ID, "instruction_block": "ashley_archive"})
	if b := block["instruction_block"].(InstructionBlock); b.Text != "Ashley: archive images only.\nKeep Sell this post off." {
		t.Fatal("block read", b)
	}
	if _, err := mcpAs(t, a, p.ProjectID, 7, "main", "get", map[string]any{"process_id": p.ID, "instruction_block": "missing"}); err == nil {
		t.Fatal("missing block read")
	}
	// An older version can be read the same way.
	old := mcpOK(t, a, p.ProjectID, "main", "get", map[string]any{"process_id": p.ID, "version": float64(p.Version - 1), "view": "outline"})
	if strings.Contains(responseJSON(t, old), `"key":"big"`) {
		t.Fatal("old version outline shows the new block")
	}
}
