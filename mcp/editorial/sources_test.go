package main

import (
	"strings"
	"testing"
)

// Agents put plain-text notes in sources. The schema says links only and the
// refusal names the field, the bad value and where notes belong.
func TestSourcesTakeLinksOnly(t *testing.T) {
	a, ctx := testApp(t, nil)
	_, e := a.dispatch(ctx, "items_create", map[string]any{"title": "Concept",
		"sources": []any{"https://example.com/brief", "Operator request, 2026-12-08"}})
	if e == nil || !strings.Contains(e.Error(), `sources takes web links only`) ||
		!strings.Contains(e.Error(), `"Operator request, 2026-12-08"`) || !strings.Contains(e.Error(), "body") {
		t.Fatalf("plain-text source: %v", e)
	}
	_, e = a.dispatch(ctx, "items_create", map[string]any{"title": "Concept", "attachments": []any{"notes.pdf"}})
	if e == nil || !strings.Contains(e.Error(), "attachments takes web links only") {
		t.Fatalf("plain-text attachment: %v", e)
	}
	create(t, a, ctx, map[string]any{"title": "Concept", "sources": []string{"https://example.com/brief"}})

	for _, tool := range a.MCPTools() {
		if !strings.HasSuffix(tool.Name, "items_create") && !strings.HasSuffix(tool.Name, "items_update") {
			continue
		}
		props := tool.InputSchema["properties"].(map[string]any)
		if patch, ok := props["patch"].(map[string]any); ok {
			props = patch["properties"].(map[string]any)
		}
		d, _ := props["sources"].(map[string]any)["description"].(string)
		if !strings.Contains(d, "Web links only") {
			t.Fatalf("%s sources description %q", tool.Name, d)
		}
	}
}
