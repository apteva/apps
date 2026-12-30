package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func mockMusic(data string) *sdk.ExecuteResult {
	return &sdk.ExecuteResult{Status: 200, Success: true, Data: json.RawMessage(data)}
}

func musicTestCtx(t *testing.T) (*sdk.AppCtx, *recordingPlatform) {
	t.Helper()
	pf := newRecordingPlatform()
	pf.identity.Bindings = map[string]any{"music_provider": map[string]any{"ids": []any{float64(42), float64(43), float64(44), float64(45)}, "default_id": float64(43)}}
	pf.connectionSlugs = map[int64]string{42: "gemini", 43: "elevenlabs", 44: "mureka", 45: "suno"}
	pf.perExecuteResults = map[string]*sdk.ExecuteResult{
		"generate_music":          mockMusic(`{"_binary":true,"base64":"AQI=","mimeType":"audio/mpeg"}`),
		"create_composition_plan": mockMusic(`{"chunks":[{}]}`),
		"generate_song":           mockMusic(`{"id":1234567890123456789,"status":"queued"}`),
		"generate_instrumental":   mockMusic(`{"id":"instrumental","status":"queued"}`),
		"get_song_task":           mockMusic(`{"status":"succeeded","choices":[{"audio_base64":"AQI="}]}`),
		"get_instrumental_task":   mockMusic(`{"status":"failed"}`),
		"music_list_tools":        mockMusic(`{"tools":[{"name":"create_song","inputSchema":{"properties":{"model":{"enum":["test-model"]},"prompt":{},"instrumental":{}},"required":["prompt"]}},{"name":"get_song","inputSchema":{"properties":{"song_id":{"type":"string"}}}}]}`),
		"create_song":             mockMusic(`{"structuredContent":{"id":"s1","status":"queued"}}`),
		"get_song":                mockMusic(`{"content":[{"type":"audio","data":"AQI=","mimeType":"audio/mpeg"}]}`),
	}
	return newMediaStudioCtx(t, pf), pf
}

func musicSubmit(t *testing.T, ctx *sdk.AppCtx, model string, opts map[string]any) map[string]any {
	t.Helper()
	args := map[string]any{"kind": "music", "model": model, "prompt": "test", "options": opts}
	res, err := (&App{}).toolMediaGenerate(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	meta, ok := res.(map[string]any)["_meta"].(map[string]any)
	if !ok {
		t.Fatalf("no metadata: %#v", res)
	}
	return meta
}

func TestMusicCatalogAndSelection(t *testing.T) {
	ctx, pf := musicTestCtx(t)
	m, _ := modelCatalogForKind(ctx, KindMusic, "")
	models := m["models"].([]modelEntry)
	if len(models) != 5 || models[0].ID != "elevenlabs:music_v2_5" || models[4].ID != "suno:test-model" {
		t.Fatal(models)
	}
	pf.perExecuteResults["music_list_tools"] = nil
	if got := musicCatalog(ctx)["models"].([]modelEntry); len(got) != 4 {
		t.Fatal("unavailable Suno must not hide other providers")
	}
	for _, args := range []map[string]any{{"model": "suno:auto", "provider": "mureka"}, {"model": "other"}, {"model": "gemini:music_v1"}} {
		if _, err := selectMusicProvider(ctx, args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestMusicPlans(t *testing.T) {
	ctx, pf := musicTestCtx(t)
	musicSubmit(t, ctx, "", nil)
	if pf.executeCalls[0].ConnID != 43 || pf.executeCalls[0].Input["model_id"] != elevenMusic {
		t.Fatal(pf.executeCalls)
	}
	plan := musicSubmit(t, ctx, "elevenlabs:music_v2_5", map[string]any{"create_plan": true})
	if pf.executeCalls[1].Tool != "create_composition_plan" {
		t.Fatal(pf.executeCalls)
	}
	musicSubmit(t, ctx, "", map[string]any{"composition_plan": plan["composition_plan"], "seed": 0})
	musicSubmit(t, ctx, "", map[string]any{"composition_plan": map[string]any{"sections": []any{"legacy"}}})
	if pf.executeCalls[2].Input["seed"] != 0 || pf.executeCalls[2].Input["prompt"] != nil || pf.executeCalls[3].Input["model_id"] != "music_v1" {
		t.Fatal(pf.executeCalls)
	}
}

func TestMusicLyriaEdit(t *testing.T) {
	ctx, pf := musicTestCtx(t)
	pf.perExecuteResults["generate_music"] = mockMusic(`{"candidates":[{"content":{"role":"model","parts":[{"text":"test"},{"thoughtSignature":"opaque","inlineData":{"mimeType":"audio/mpeg","data":"AQI="}}]}}]}`)
	first := musicSubmit(t, ctx, "gemini:lyria-4", nil)
	id := first["generation_id"]
	musicSubmit(t, ctx, "lyria-4", map[string]any{"edit_generation_id": id})
	turns := pf.executeCalls[1].Input["contents"].([]json.RawMessage)
	if len(turns) != 3 || !strings.Contains(string(turns[1]), "opaque") || pf.executeCalls[1].ConnID != 42 {
		t.Fatal("lost signed context")
	}
	var request string
	if err := ctx.AppDB().QueryRow("SELECT request_json FROM generations ORDER BY id DESC LIMIT 1").Scan(&request); err != nil || strings.Contains(request, "opaque") {
		t.Fatal("private edit data in public history", err)
	}
	args := map[string]any{"options": map[string]any{"edit_generation_id": id}}
	if prepareLyria(ctx.WithProject("elsewhere"), &sdk.BoundIntegration{ConnectionID: 42}, args, nil) == nil || prepareLyria(ctx, &sdk.BoundIntegration{ConnectionID: 99}, args, nil) == nil {
		t.Fatal("cross-scope edit allowed")
	}
	if _, err := ctx.AppDB().Exec("DELETE FROM generations WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := ctx.AppDB().QueryRow("SELECT count(*) FROM music_turns WHERE generation_id=?", id).Scan(&count); err != nil || count != 0 {
		t.Fatal("orphaned turns", err)
	}
}

func TestMusicAsyncJobs(t *testing.T) {
	for _, test := range []struct {
		model, create, read, id, status string
		opts                            map[string]any
	}{
		{"mureka:mureka-9.6", "generate_song", "get_song_task", "1234567890123456789", "complete", map[string]any{"lyrics": "test"}},
		{"mureka:mureka-9.6", "generate_instrumental", "get_instrumental_task", "instrumental", "failed", map[string]any{"instrumental": true}},
		{"suno:test-model", "create_song", "get_song", "s1", "complete", nil},
	} {
		t.Run(test.create, func(t *testing.T) {
			ctx, pf := musicTestCtx(t)
			meta := musicSubmit(t, ctx, test.model, test.opts)
			if meta["queue_id"] != test.id || meta["status"] != "queued" {
				t.Fatal(meta)
			}
			app := &App{}
			if err := app.videoPollWorker(context.Background(), ctx); err != nil {
				t.Fatal(err)
			}
			res, err := app.toolMediaJobGet(ctx, map[string]any{"job_id": meta["job_id"]})
			if err != nil || res.(map[string]any)["status"] != test.status {
				t.Fatal(err, res)
			}
			if test.status == "complete" {
				var kind, extras string
				err := ctx.AppDB().QueryRow("SELECT kind,extra_json FROM generations WHERE id=?", res.(map[string]any)["generation_id"]).Scan(&kind, &extras)
				if err != nil || kind != "music" || !strings.Contains(extras, "music.generate") || !strings.Contains(extras, "/music/") {
					t.Fatal(err, kind, extras)
				}
			}
			if err := app.videoPollWorker(context.Background(), ctx); err != nil {
				t.Fatal(err)
			}
			var submits, reads int
			for _, c := range pf.executeCalls {
				if c.Tool == test.create {
					submits++
				}
				if c.Tool == test.read {
					reads++
				}
			}
			if submits != 1 || reads != 1 {
				t.Fatal(pf.executeCalls)
			}
		})
	}
}

func TestMusicInvalidBeforeSpend(t *testing.T) {
	ctx, pf := musicTestCtx(t)
	for _, args := range []map[string]any{
		{"model": "mureka:mureka-9.6", "duration": 30}, {"model": "mureka:mureka-9.6", "options": map[string]any{"instrumental": false}},
		{"model": "elevenlabs:music_v2_5", "options": map[string]any{"composition_plan": map[string]any{"sections": []any{}}}},
		{"model": "gemini:lyria-4", "options": map[string]any{"edit_generation_id": 99}},
	} {
		args["kind"] = "music"
		args["prompt"] = "test"
		res, err := (&App{}).toolMediaGenerate(ctx, args)
		if err == nil && res.(map[string]any)["isError"] != true {
			t.Fatal(res)
		}
	}
	if len(pf.executeCalls) != 0 {
		t.Fatal(pf.executeCalls)
	}
}

func TestMusicCacheAndStatus(t *testing.T) {
	ctx, pf := musicTestCtx(t)
	a := &App{}
	args := map[string]any{"kind": "music", "model": "mureka:mureka-9.6", "duration": 120, "prompt": "test", "cache_key": "same"}
	if _, err := a.toolMediaGenerate(ctx, args); err != nil {
		t.Fatal(err)
	}
	if _, err := a.toolMediaGenerate(ctx, args); err != nil {
		t.Fatal(err)
	}
	if len(pf.executeCalls) != 1 || pf.executeCalls[0].Input["n"] != 1 {
		t.Fatal(pf.executeCalls)
	}
	pf.perExecuteResults["get_instrumental_task"] = mockMusic(`{"status":"streaming","choices":[{"url":"https://example.invalid/temp"}]}`)
	if err := a.videoPollWorker(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := ctx.AppDB().QueryRow("SELECT status FROM video_jobs").Scan(&status); err != nil || status != "polling" {
		t.Fatal(status, err)
	}
	if _, err := downloadMusic("https://mureka.ai.example.invalid/track.mp3"); err == nil {
		t.Fatal("untrusted media URL")
	}
}

func TestMusicLyriaStorageReference(t *testing.T) {
	pf := newRecordingPlatform()
	pf.identity.Bindings["music_provider"] = float64(42)
	pf.connectionSlugs = map[int64]string{42: "gemini"}
	pf.perAppCallResults = map[string]json.RawMessage{"storage:files_get_content": json.RawMessage(`{"content_base64":"AQI=","content_type":"audio/mpeg"}`)}
	ctx := newMediaStudioCtx(t, pf)
	args := map[string]any{"prompt": "test", "options": map[string]any{"source_audio": "storage:11"}}
	out, err := buildMusicArgs(args, "gemini", "music.generate")
	if err != nil {
		t.Fatal(err)
	}
	if err = prepareLyria(ctx, ctx.IntegrationFor("music_provider"), args, out); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(out)
	if !strings.Contains(string(data), "AQI=") || strings.Contains(generationRequestJSON(args), "AQI=") {
		t.Fatal("reference resolution")
	}
}
