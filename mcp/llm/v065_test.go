package main

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
)

func publicModelEntry(t *testing.T, f *gatewayFixture, name string) map[string]any {
	t.Helper()
	rec := f.do(http.MethodGet, "/v1/models", "")
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("/v1/models: %v %s", err, rec.Body.String())
	}
	for _, m := range list.Data {
		if m["id"] == name {
			return m
		}
	}
	t.Fatalf("%s missing from /v1/models: %s", name, rec.Body.String())
	return nil
}

func TestPublicModelsShowContextWindowAndInputTypes(t *testing.T) {
	f := customerFixture(t)
	db := f.ctx.AppDB()

	// Nothing known: nothing guessed.
	m := publicModelEntry(t, f, "text-fast")
	if _, ok := m["context_window"]; ok {
		t.Fatalf("unknown context window was shown: %v", m)
	}
	if _, ok := m["input_modalities"]; ok {
		t.Fatalf("unknown input types were shown: %v", m)
	}

	// From the route's catalog entry.
	if err := dbProviderModelsReplace(db, "proj-test", "openai", []ProviderModel{{ModelID: "fast-b", ContextWindow: 128000, InputModalities: json.RawMessage(`["text","image"]`)}}); err != nil {
		t.Fatal(err)
	}
	m = publicModelEntry(t, f, "text-fast")
	if m["context_window"] != float64(128000) || !reflect.DeepEqual(m["input_modalities"], []any{"text", "image"}) {
		t.Fatalf("from catalog: %v", m)
	}

	// Two routes: the smallest window and the input types both accept.
	if err := dbProviderModelsReplace(db, "proj-test", "anthropic", []ProviderModel{{ModelID: "slow-c", ContextWindow: 64000, InputModalities: json.RawMessage(`["text"]`)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := dbPublicModelUpsert(db, "proj-test", map[string]any{"name": "text-fast", "routes": []any{map[string]any{"model": "openai/fast-b"}, map[string]any{"model": "anthropic/slow-c"}}}); err != nil {
		t.Fatal(err)
	}
	m = publicModelEntry(t, f, "text-fast")
	if m["context_window"] != float64(64000) || !reflect.DeepEqual(m["input_modalities"], []any{"text"}) {
		t.Fatalf("two routes: %v", m)
	}

	// Set on the public model: wins, and survives an upsert that omits it.
	if _, err := dbPublicModelUpsert(db, "proj-test", map[string]any{"name": "text-fast", "routes": []any{map[string]any{"model": "openai/fast-b"}}, "context_window": 1000000, "input_modalities": []any{"text", "image"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := dbPublicModelUpsert(db, "proj-test", map[string]any{"name": "text-fast", "description": "renamed", "routes": []any{map[string]any{"model": "openai/fast-b"}}}); err != nil {
		t.Fatal(err)
	}
	m = publicModelEntry(t, f, "text-fast")
	if m["context_window"] != float64(1000000) || !reflect.DeepEqual(m["input_modalities"], []any{"text", "image"}) || m["description"] != "renamed" {
		t.Fatalf("declared: %v", m)
	}

	// Cleared again.
	if _, err := dbPublicModelUpsert(db, "proj-test", map[string]any{"name": "text-fast", "routes": []any{map[string]any{"model": "anthropic/slow-c"}}, "context_window": 0, "input_modalities": nil}); err != nil {
		t.Fatal(err)
	}
	m = publicModelEntry(t, f, "text-fast")
	if m["context_window"] != float64(64000) || !reflect.DeepEqual(m["input_modalities"], []any{"text"}) {
		t.Fatalf("cleared: %v", m)
	}
}

func TestPublicModelInputTypesAreChecked(t *testing.T) {
	f := customerFixture(t)
	for _, args := range []map[string]any{
		{"input_modalities": []any{"pictures"}},
		{"input_modalities": "text"},
		{"context_window": -1},
	} {
		args["name"] = "text-fast"
		args["routes"] = []any{map[string]any{"model": "openai/fast-b"}}
		if _, err := dbPublicModelUpsert(f.ctx.AppDB(), "proj-test", args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
