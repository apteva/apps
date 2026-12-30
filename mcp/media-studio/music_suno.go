package main

import (
	"encoding/json"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

type sunoTool struct {
	Name        string
	InputSchema struct {
		Properties map[string]struct {
			Enum []any
			Type any
		}
		Required []string
	}
}
type sunoTools struct{ create, read sunoTool }

func discoverSuno(ctx *sdk.AppCtx, id int64) (sunoTools, error) {
	var tools sunoTools
	res, err := ctx.PlatformAPI().ExecuteIntegrationTool(id, "music_list_tools", map[string]any{})
	var listing struct{ Tools []sunoTool }
	if err != nil || res == nil || !res.Success || json.Unmarshal(res.Data, &listing) != nil {
		return tools, fmt.Errorf("Suno discovery unavailable; check OAuth and server support")
	}
	for _, tool := range listing.Tools {
		switch tool.Name {
		case "generate_music", "generate_song", "generate_songs", "create_music", "create_song", "create_songs", "make_music", "make_song", "generate", "generate_clips":
			if tools.create.Name == "" && tool.field("prompt", "description", "gpt_description_prompt", "song_description", "style", "tags") != "" {
				tools.create = tool
			}
		case "get_song", "get_songs", "get_clip", "get_clips", "get_song_status", "get_generation", "get_generation_status", "get_task", "get_task_status", "check_status", "get_status", "get_music", "get_job", "get_job_status":
			if tools.read.Name == "" && tool.idField() != "" {
				tools.read = tool
			}
		}
	}
	if tools.create.Name == "" {
		return tools, fmt.Errorf("Suno did not advertise a supported music generation tool")
	}
	return tools, nil
}

func (t sunoTool) field(names ...string) string {
	for _, n := range names {
		if _, ok := t.InputSchema.Properties[n]; ok {
			return n
		}
	}
	return ""
}

func (t sunoTool) idField() string {
	return t.field("task_id", "job_id", "song_id", "clip_id", "generation_id", "id", "ids", "clip_ids", "song_ids")
}

func (t sunoTool) check(args map[string]any) error {
	for _, key := range t.InputSchema.Required {
		if args[key] == nil {
			return fmt.Errorf("Suno requires %s; unsupported or missing option", key)
		}
	}
	return nil
}

func (t sunoTools) models() []modelEntry {
	models := musicModels("suno")
	field := t.create.field("model", "model_version", "version", "mv")
	values := t.create.InputSchema.Properties[field].Enum
	if len(values) > 0 {
		models = nil
		for _, value := range values {
			v, ok := value.(string)
			if !ok || v == "" {
				continue
			}
			models = append(models, modelEntry{ID: v, Label: "Suno · " + v})
		}
	}
	return models
}

func (t sunoTools) generate(args, body map[string]any) (string, map[string]any, error) {
	d := t.create
	out := map[string]any{}
	model := strArg(args, "model", "auto")
	field := d.field("model", "model_version", "version", "mv")
	if model != "auto" {
		found := false
		for _, m := range t.models() {
			if m.ID == model {
				found = true
			}
		}
		if !found || field == "" {
			return "", nil, fmt.Errorf("select a model advertised by Suno")
		}
		out[field] = model
	}
	opts := musicOptions(args)
	text := strArg(body, "prompt", "")
	if duration := intArg(body, "duration", 0); duration > 0 {
		if k := d.field("duration", "duration_seconds"); k != "" {
			out[k] = duration
		} else {
			text += fmt.Sprintf("\nTarget duration: %d seconds.", duration)
		}
	}
	lyrics := strArg(body, "lyrics", "")
	if lyrics != "" {
		if k := d.field("lyrics", "custom_lyrics"); k != "" {
			out[k] = lyrics
		} else if d.field("prompt") != "" && d.field("tags", "style") != "" {
			out["prompt"] = lyrics
		} else {
			text += "\nLyrics:\n" + lyrics
		}
	}
	if k := d.field("instrumental", "make_instrumental", "is_instrumental"); k != "" {
		out[k] = body["instrumental"]
	} else if boolArg(body, "instrumental", false) {
		text += "\nInstrumental only."
	}
	key := d.field("prompt", "description", "gpt_description_prompt", "song_description", "style", "tags")
	if out[key] != nil {
		key = d.field("tags", "style")
	}
	out[key] = text
	if k := d.field("title"); k != "" && strArg(opts, "title", "") != "" {
		out[k] = opts["title"]
	}
	if k := d.field("n", "count", "num_songs"); k != "" {
		out[k] = 1
	}
	if err := d.check(out); err != nil {
		return "", nil, err
	}
	return d.Name, out, nil
}

// Hosted MCP may return structuredContent, a JSON text block, or inline audio.
func sunoPayload(raw json.RawMessage) (map[string]any, error) {
	var x map[string]any
	if json.Unmarshal(raw, &x) != nil || boolArg(x, "isError", false) {
		return nil, fmt.Errorf("invalid Suno response")
	}
	if data, ok := x["structuredContent"].(map[string]any); ok {
		return data, nil
	}
	if content, ok := x["content"].([]any); ok {
		for _, v := range content {
			part, _ := v.(map[string]any)
			if part["type"] == "audio" {
				return map[string]any{"audio_base64": part["data"], "mimeType": part["mimeType"]}, nil
			}
			var data map[string]any
			if json.Unmarshal([]byte(strArg(part, "text", "")), &data) == nil && data != nil {
				return data, nil
			}
		}
	}
	return x, nil
}

func normalizeSuno(raw json.RawMessage) ([]generatedMedia, string, string, error) {
	x, err := sunoPayload(raw)
	if err != nil {
		return nil, "", "", err
	}
	item, status, id := musicResult(x)
	if terminalMusicFailure(status) {
		return nil, "", "", fmt.Errorf("Suno generation failed")
	}
	if item.B64 != "" {
		return []generatedMedia{item}, "", "", nil
	}
	if item.UpstreamURL != "" && !musicPending(status) {
		audio, e := downloadMusic(item.UpstreamURL)
		if e != nil {
			return nil, "", "", e
		}
		return []generatedMedia{audio}, "", "", nil
	}
	if id != "" && !strings.Contains(id, "://") {
		return []generatedMedia{{UpstreamURL: id}}, "", "", nil
	}
	return nil, "", "", fmt.Errorf("Suno returned no audio or job ID; check your Suno library before resubmitting")
}
