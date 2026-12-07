package main

import (
	"encoding/json"
	"testing"
)

// Models that fill only declared properties dropped brand_id from
// content_catalog_sessions_create when it was named only in the description.
// Every tool must declare a properties object that covers its required keys.
func TestCatalogToolsDeclareEveryRequiredArgument(t *testing.T) {
	for _, tool := range (&App{}).MCPTools() {
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("%s: marshal schema: %v", tool.Name, err)
		}
		var s struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("%s: decode schema: %v", tool.Name, err)
		}
		if s.Properties == nil {
			t.Errorf("%s: schema declares no properties", tool.Name)
			continue
		}
		for _, key := range s.Required {
			if _, ok := s.Properties[key]; !ok {
				t.Errorf("%s: required %q is not a declared property", tool.Name, key)
			}
		}
	}
}

// Optional arguments the handlers read must be declared too, not only the
// required ones, or a property-only model can never send them.
func TestCatalogWriteToolsDeclareOptionalArguments(t *testing.T) {
	want := map[string][]string{
		"content_catalog_brands_create":          {"slug", "name", "storage_root", "host_provider", "host_connection_id", "host_library_id", "host_collection_id"},
		"content_catalog_brands_update":          {"id", "name", "storage_root", "host_provider", "host_connection_id", "host_library_id", "host_collection_id"},
		"content_catalog_sessions_create":        {"brand_id", "title", "session_date", "notes", "host_collection_id"},
		"content_catalog_sessions_update":        {"id", "title", "session_date", "notes", "host_collection_id"},
		"content_catalog_sessions_link_gig":      {"session_id", "gig_id", "role"},
		"content_catalog_assets_attach":          {"session_id", "storage_file_id", "kind"},
		"content_catalog_assets_attach_uploaded": {"session_id", "storage_file_id", "kind"},
		"content_catalog_assets_review":          {"asset_id", "review_status"},
		"content_catalog_hosting_link_existing":  {"asset_id", "remote_id", "connection_id"},
		"content_catalog_lifecycle_history":      {"entity_type", "id"},
	}
	for _, tool := range (&App{}).MCPTools() {
		keys, ok := want[tool.Name]
		if !ok {
			continue
		}
		delete(want, tool.Name)
		props, _ := tool.InputSchema["properties"].(map[string]any)
		for _, key := range keys {
			if _, ok := props[key]; !ok {
				t.Errorf("%s: %q is not declared", tool.Name, key)
			}
		}
	}
	for name := range want {
		t.Errorf("tool %s not found", name)
	}
}
