package main

import (
	"strings"
	"testing"
)

// An over-limit profile says its size, its largest sections and where text
// is stored twice, so an agent can trim copies instead of guessing.
func TestProfileTooLargeExplainsWhere(t *testing.T) {
	rule := strings.Repeat("Use only cleared product photos or diagrams. ", 6)
	big := strings.Repeat("spec ", 9000)
	profile := map[string]any{
		"production_policy":   map[string]any{"reference_example": map[string]any{"scope": rule}, "notes": big},
		"production_profiles": map[string]any{"product_review": map[string]any{"asset_type": "video", "reference_example": map[string]any{"scope": rule}, "notes": big}},
		"voice":               "calm",
	}
	e := validateBrandProfile(Brand{ID: "circuit-slate", Name: "Circuit Slate", OperatingProfile: profile})
	if e == nil {
		t.Fatal("over-limit profile accepted")
	}
	msg := e.Error()
	for _, want := range []string{
		"brands[circuit-slate].operating_profile is ", "the limit is 65536",
		"Largest sections: production_profiles ", "production_policy ",
		"text stored more than once", "production_policy.notes", "production_profiles.product_review.notes",
		"profile_patch (null deletes a key)",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in %s", want, msg)
		}
	}

	a, _ := testApp(t, nil)
	for _, tool := range a.MCPTools() {
		if strings.HasSuffix(tool.Name, "brand_update") {
			d := tool.InputSchema["properties"].(map[string]any)["operating_profile"].(map[string]any)["description"].(string)
			if !strings.Contains(d, "write each rule once") {
				t.Fatalf("operating_profile description %q", d)
			}
		}
	}
}
