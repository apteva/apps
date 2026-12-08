package main

import (
	"strings"
	"testing"
)

// A profile without asset_type is "missing", not "unsupported", and every
// refusal names the full path and the allowed values.
func TestProductionProfileErrorsNameThePath(t *testing.T) {
	brand := func(profile map[string]any) Brand {
		return Brand{ID: "meow-wonderland", Name: "Meow", OperatingProfile: map[string]any{
			"production_profiles": map[string]any{"cat_mischief_short": profile}}}
	}
	path := "brands[meow-wonderland].operating_profile.production_profiles.cat_mischief_short.asset_type"
	e := validateBrandProfile(brand(map[string]any{"duration_seconds": 30}))
	if e == nil || !strings.Contains(e.Error(), path+" is missing") || !strings.Contains(e.Error(), "video") {
		t.Fatalf("missing: %v", e)
	}
	e = validateBrandProfile(brand(map[string]any{"asset_type": "clip"}))
	if e == nil || !strings.Contains(e.Error(), path+` "clip" is not supported`) || !strings.Contains(e.Error(), "screen_recording") {
		t.Fatalf("unsupported: %v", e)
	}
	if e := validateBrandProfile(brand(map[string]any{"asset_type": "video"})); e != nil {
		t.Fatalf("asset_type alone must be enough: %v", e)
	}

	a, _ := testApp(t, nil)
	for _, tool := range a.MCPTools() {
		if !strings.HasSuffix(tool.Name, "settings_update") {
			continue
		}
		b, _ := tool.InputSchema["properties"].(map[string]any)["brands"].(map[string]any)
		d := b["items"].(map[string]any)["properties"].(map[string]any)["operating_profile"].(map[string]any)["description"].(string)
		if !strings.Contains(d, "asset_type (required:") || !strings.Contains(d, "Omit operating_profile to keep") {
			t.Fatalf("operating_profile description %q", d)
		}
	}
}
