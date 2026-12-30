package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	sdk "github.com/apteva/app-sdk"
)

const elevenMusic = "music_v2_5"
const lyriaModel = "lyria-4"
const murekaModel = "mureka-9.6"

func musicModels(slug string) []modelEntry {
	switch slug {
	case "elevenlabs":
		return []modelEntry{{ID: elevenMusic, Label: "Eleven Music v2.5", PromptCharLimit: 4100}, {ID: "music_v1", Label: "Eleven Music v1 · Legacy", PromptCharLimit: 4100}}
	case "gemini":
		return []modelEntry{{ID: lyriaModel, Label: "Lyria 4", PriceUSD: 0.10}}
	case "mureka":
		return []modelEntry{{ID: murekaModel, Label: "Mureka V9.6", PromptCharLimit: 1024}}
	case "suno":
		return []modelEntry{{ID: "auto", Label: "Suno · Auto"}}
	}
	return nil
}

func musicCatalog(ctx *sdk.AppCtx) map[string]any {
	models := []modelEntry{}
	providers, unavailable := []string{}, []string{}
	seen := map[string]bool{}
	for _, b := range boundIntegrationsFor(ctx, "music_provider") {
		if b == nil || seen[b.AppSlug] {
			continue
		}
		seen[b.AppSlug] = true
		entries := musicModels(b.AppSlug)
		if b.AppSlug == "suno" {
			tools, err := discoverSuno(ctx, b.ConnectionID)
			if err != nil {
				unavailable = append(unavailable, "suno")
				continue
			}
			entries = tools.models()
		}
		if len(entries) == 0 {
			continue
		}
		providers = append(providers, b.AppSlug)
		models = append(models, providerScopedModels(b.AppSlug, entries, true)...)
	}
	return map[string]any{"kind": KindMusic, "models": models, "provider": strings.Join(providers, ","), "providers": providers, "bound": len(providers) > 0, "unavailable": unavailable}
}

func musicOptions(args map[string]any) map[string]any {
	opts, _ := args["options"].(map[string]any)
	return opts
}

func musicInstrumental(opts map[string]any) bool {
	return boolArg(opts, "instrumental", boolArg(opts, "force_instrumental", strings.TrimSpace(strArg(opts, "lyrics", "")) == ""))
}

// Resolve an explicit model before considering the default connection. Never
// silently move a paid request to another provider.
func selectMusicProvider(ctx *sdk.AppCtx, args map[string]any) (*sdk.BoundIntegration, error) {
	opts := musicOptions(args)
	provider := strArg(args, "provider", "")
	model := strArg(args, "model", "")
	if prefix, id, ok := strings.Cut(model, ":"); ok {
		if provider != "" && provider != prefix || prefix == "" || id == "" {
			return nil, fmt.Errorf("music model and provider mismatch")
		}
		provider, model = prefix, id
	}
	if legacy := strArg(opts, "model_id", ""); legacy != "" {
		if model != "" && legacy != model {
			return nil, fmt.Errorf("conflicting music models")
		}
		model = legacy
	}
	if provider == "" {
		switch model {
		case elevenMusic, "music_v1", "music_v2":
			provider = "elevenlabs"
		case lyriaModel:
			provider = "gemini"
		case murekaModel:
			provider = "mureka"
		case "auto":
			provider = "suno"
		case "":
			if opts["composition_plan"] != nil || opts["create_plan"] != nil || opts["source_composition_plan"] != nil {
				provider = "elevenlabs"
			}
			if opts["edit_generation_id"] != nil || opts["source_audio"] != nil {
				provider = "gemini"
			}
		default:
			return nil, fmt.Errorf("unknown music model; use media_models")
		}
	}
	for _, b := range boundIntegrationsFor(ctx, "music_provider") {
		if b == nil || (provider != "" && provider != b.AppSlug) {
			continue
		}
		entries := musicModels(b.AppSlug)
		if len(entries) == 0 {
			continue
		}
		if model == "" {
			model = entries[0].ID
			if b.AppSlug == "elevenlabs" {
				model = elevenModel(args)
			}
		}
		valid := b.AppSlug == "suno" || (b.AppSlug == "elevenlabs" && model == "music_v2")
		for _, e := range entries {
			valid = valid || e.ID == model
		}
		if !valid {
			return nil, fmt.Errorf("unsupported music model for %s", b.AppSlug)
		}
		args["model"], args["provider"] = model, b.AppSlug
		return b, nil
	}
	if provider != "" {
		return nil, fmt.Errorf("music provider %s is not bound", provider)
	}
	return nil, nil
}

func elevenModel(args map[string]any) string {
	opts := musicOptions(args)
	if m := strArg(args, "model", strArg(opts, "model_id", "")); m != "" {
		return m
	}
	for _, k := range []string{"composition_plan", "source_composition_plan"} {
		if plan, ok := opts[k].(map[string]any); ok && plan["sections"] != nil {
			return "music_v1"
		}
	}
	return elevenMusic
}

func buildMusicArgs(args map[string]any, slug, capability string) (map[string]any, error) {
	opts := musicOptions(args)
	prompt := strings.TrimSpace(strArg(args, "prompt", ""))
	lyrics := strings.TrimSpace(strArg(opts, "lyrics", ""))
	duration := intArg(args, "duration", 0)
	if duration < 0 || intArg(args, "n", 1) != 1 || intArg(opts, "n", 1) != 1 {
		return nil, fmt.Errorf("use a non-negative duration and one track per music request")
	}
	if lyrics != "" && musicInstrumental(opts) {
		return nil, fmt.Errorf("choose vocals to use lyrics")
	}
	if (opts["edit_generation_id"] != nil || opts["source_audio"] != nil) && slug != "gemini" {
		return nil, fmt.Errorf("track edits require Lyria 4")
	}
	if slug != "elevenlabs" && (opts["composition_plan"] != nil || opts["source_composition_plan"] != nil || boolArg(opts, "create_plan", false)) {
		return nil, fmt.Errorf("composition plans require Eleven Music")
	}
	style := strings.TrimSpace(strArg(opts, "style", ""))
	if style != "" {
		prompt += "\nStyle: " + style
	}
	switch slug {
	case "elevenlabs":
		m := elevenModel(args)
		if m != elevenMusic && m != "music_v1" && m != "music_v2" {
			return nil, fmt.Errorf("unsupported Eleven Music model")
		}
		out := map[string]any{"model_id": m}
		for _, k := range []string{"composition_plan", "source_composition_plan"} {
			if opts[k] == nil {
				continue
			}
			p, ok := opts[k].(map[string]any)
			if !ok || (m == "music_v1" && p["sections"] == nil) || (m != "music_v1" && p["chunks"] == nil) {
				return nil, fmt.Errorf("plan must match the music model (v1 sections or v2 chunks)")
			}
		}
		if opts["composition_plan"] != nil {
			if lyrics != "" || style != "" || opts["source_composition_plan"] != nil || boolArg(opts, "create_plan", false) {
				return nil, fmt.Errorf("supply a finished plan or a new prompt with options")
			}
			out["composition_plan"] = opts["composition_plan"]
			if opts["seed"] != nil {
				seed := int64Arg(opts, "seed", -1)
				if seed < 0 || seed > 2147483647 || fmt.Sprint(seed) != fmt.Sprint(opts["seed"]) {
					return nil, fmt.Errorf("seed must be an integer between 0 and 2147483647")
				}
				out["seed"] = opts["seed"]
			}
		} else {
			if opts["seed"] != nil {
				return nil, fmt.Errorf("seed requires a composition plan")
			}
			if lyrics != "" {
				prompt += "\nLyrics:\n" + lyrics
			}
			if (boolArg(opts, "create_plan", false) || opts["source_composition_plan"] != nil) && musicInstrumental(opts) && (opts["instrumental"] != nil || opts["force_instrumental"] != nil) {
				prompt += "\nInstrumental only."
			}
			if prompt == "" || utf8.RuneCountInString(prompt) > 4100 {
				return nil, fmt.Errorf("Eleven Music requires a prompt of 1–4100 characters")
			}
			out["prompt"] = prompt
			if ms := intArg(opts, "music_length_ms", duration*1000); ms != 0 {
				if ms < 3000 || ms > 600000 {
					return nil, fmt.Errorf("Eleven Music duration must be 3–600 seconds")
				}
				out["music_length_ms"] = ms
			}
			if boolArg(opts, "create_plan", false) || opts["source_composition_plan"] != nil {
				if opts["source_composition_plan"] != nil {
					out["source_composition_plan"] = opts["source_composition_plan"]
				}
				return out, nil
			}
			if opts["instrumental"] != nil || opts["force_instrumental"] != nil {
				out["force_instrumental"] = musicInstrumental(opts)
			}
		}
		if opts["output_format"] != nil {
			out["output_format"] = opts["output_format"]
		}
		return out, nil
	case "mureka":
		if duration != 0 && (duration < 120 || duration > 300) {
			return nil, fmt.Errorf("Mureka duration must be 120–300 seconds or omitted")
		}
		if utf8.RuneCountInString(prompt) > 1024 {
			return nil, fmt.Errorf("Mureka style and prompt exceed 1024 characters")
		}
		out := map[string]any{"prompt": prompt, "n": 1}
		if duration > 0 {
			out["duration"] = duration
		}
		if !musicInstrumental(opts) {
			if lyrics == "" || utf8.RuneCountInString(lyrics) > 5000 {
				return nil, fmt.Errorf("Mureka vocals require 1–5000 characters of lyrics")
			}
			out["lyrics"] = lyrics
			if gender := strArg(opts, "gender", ""); gender != "" {
				if gender != "male" && gender != "female" {
					return nil, fmt.Errorf("unsupported Mureka gender")
				}
				out["gender"] = gender
			}
		}
		return out, nil
	case "gemini":
		if duration > 300 {
			return nil, fmt.Errorf("Lyria duration exceeds 300 seconds")
		}
		if duration > 0 {
			prompt += fmt.Sprintf("\nTarget duration: %d seconds.", duration)
		}
		if lyrics != "" {
			prompt += "\nLyrics:\n" + lyrics
		}
		if opts["instrumental"] != nil || opts["force_instrumental"] != nil {
			if musicInstrumental(opts) {
				prompt += "\nInstrumental only."
			} else {
				prompt += "\nInclude vocals."
			}
		}
		out := map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": prompt}}}}}
		if strArg(opts, "output_format", "") == "wav" {
			out["generationConfig"] = map[string]any{"responseFormat": map[string]any{"audio": map[string]any{"mimeType": "AUDIO_WAV"}}}
		}
		return out, nil
	case "suno":
		return map[string]any{"prompt": prompt, "lyrics": lyrics, "duration": duration, "instrumental": musicInstrumental(opts)}, nil
	}
	return nil, fmt.Errorf("unsupported music provider %q", slug)
}

func musicTool(slug string, args map[string]any) string {
	opts := musicOptions(args)
	switch slug {
	case "mureka":
		if musicInstrumental(opts) {
			return "generate_instrumental"
		}
		return "generate_song"
	case "elevenlabs":
		if boolArg(opts, "create_plan", false) || opts["source_composition_plan"] != nil {
			return "create_composition_plan"
		}
	}
	return "generate_music"
}

func normalizeMusicResponse(slug, capability string, raw json.RawMessage) ([]generatedMedia, string, string, error) {
	switch slug {
	case "elevenlabs":
		return normalizeBinaryAudioResponse(raw)
	case "gemini":
		_, audio, err := lyriaContent(raw)
		if err != nil {
			return nil, "", "", err
		}
		return []generatedMedia{audio}, "", lyriaModel, nil
	case "mureka":
		var r struct {
			ID     json.RawMessage
			Status string
		}
		if json.Unmarshal(raw, &r) != nil || terminalMusicFailure(r.Status) {
			return nil, "", "", fmt.Errorf("Mureka rejected the task")
		}
		var id string
		if json.Unmarshal(r.ID, &id) != nil {
			var num json.Number
			if json.Unmarshal(r.ID, &num) == nil {
				id = num.String()
			}
		}
		if id == "" || strings.ContainsAny(id, "/:?#") {
			return nil, "", "", fmt.Errorf("missing Mureka task ID")
		}
		return []generatedMedia{{UpstreamURL: id}}, "", murekaModel, nil
	case "suno":
		return normalizeSuno(raw)
	}
	return nil, "", "", fmt.Errorf("unsupported music provider %q", slug)
}

func lyriaContent(raw json.RawMessage) (json.RawMessage, generatedMedia, error) {
	var r struct {
		Candidates []struct{ Content json.RawMessage }
	}
	var c struct {
		Parts []struct {
			InlineData struct{ MimeType, Data string }
		}
	}
	if json.Unmarshal(raw, &r) == nil && len(r.Candidates) > 0 && json.Unmarshal(r.Candidates[0].Content, &c) == nil {
		for _, p := range c.Parts {
			m := p.InlineData
			if len(m.Data) > 0 && strings.HasPrefix(m.MimeType, "audio/") {
				if _, err := base64.StdEncoding.DecodeString(m.Data); err != nil {
					break
				}
				return r.Candidates[0].Content, generatedMedia{B64: m.Data, MimeType: m.MimeType, Ext: audioExtFromMime(m.MimeType)}, nil
			}
		}
	}
	return nil, generatedMedia{}, fmt.Errorf("Lyria returned no valid audio")
}

// Keep signed model parts out of public history, chat metadata and logs.
func prepareLyria(ctx *sdk.AppCtx, b *sdk.BoundIntegration, args, out map[string]any) error {
	opts := musicOptions(args)
	if ref := strArg(opts, "source_audio", ""); ref != "" {
		if !strings.HasPrefix(ref, "storage:") || opts["edit_generation_id"] != nil || ctx.IntegrationFor("storage") == nil {
			return fmt.Errorf("use a bound Storage audio reference for a new Lyria generation")
		}
		sample, _, err := resolveVoiceAudioSample(ctx, ref)
		prefix, data, ok := strings.Cut(sample, ";base64,")
		mime := strings.TrimPrefix(prefix, "data:")
		if err != nil || !ok || !strings.HasPrefix(mime, "audio/") || len(data) > base64.StdEncoding.EncodedLen(25<<20) {
			return fmt.Errorf("invalid Storage audio reference or larger than 25 MiB")
		}
		user := out["contents"].([]any)[0].(map[string]any)
		user["parts"] = append(user["parts"].([]any), map[string]any{"inlineData": map[string]string{"mimeType": mime, "data": data}})
	}
	if opts["edit_generation_id"] == nil {
		return nil
	}
	var saved string
	id := int64Arg(opts, "edit_generation_id", 0)
	if id <= 0 || ctx.AppDB().QueryRow("SELECT turns FROM music_turns WHERE project_id=? AND connection_id=? AND generation_id=?", projectScope(ctx), b.ConnectionID, id).Scan(&saved) != nil {
		return fmt.Errorf("Lyria edit source unavailable for this project and connection")
	}
	if len(saved) > 180<<20 {
		return fmt.Errorf("edit history exceeds the supported size; start a new track")
	}
	var turns []json.RawMessage
	if json.Unmarshal([]byte(saved), &turns) != nil || len(turns) < 2 {
		return fmt.Errorf("invalid stored Lyria turns")
	}
	next, _ := json.Marshal(out["contents"].([]any)[0])
	out["contents"] = append(turns, next)
	return nil
}

func rememberLyria(ctx *sdk.AppCtx, b *sdk.BoundIntegration, id int64, out map[string]any, raw json.RawMessage) error {
	content, _, err := lyriaContent(raw)
	if err != nil {
		return err
	}
	var turns []json.RawMessage
	encoded, _ := json.Marshal(out["contents"])
	if err = json.Unmarshal(encoded, &turns); err != nil {
		return err
	}
	turns = append(turns, content)
	data, _ := json.Marshal(turns)
	_, err = ctx.AppDB().Exec("INSERT INTO music_turns(project_id,connection_id,generation_id,turns) VALUES(?,?,?,?)", projectScope(ctx), b.ConnectionID, id, string(data))
	return err
}
