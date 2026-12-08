package main

import (
	"strings"
	"testing"
)

// One brand changes; the others and their profiles stay exactly as stored.
func TestBrandUpdateTouchesOneBrand(t *testing.T) {
	a, ctx := testApp(t, nil)
	settingsFor(t, a, ctx, map[string]any{"brands": []any{
		map[string]any{"id": "nova", "name": "Nova", "social_account_ids": []any{7},
			"operating_profile": map[string]any{"voice": "calm", "production_profiles": map[string]any{
				"host": map[string]any{"asset_type": "avatar", "required_provider": "heygen"}}}},
		map[string]any{"id": "meow", "name": "Meow Wonderland", "operating_profile": map[string]any{"voice": "playful"}},
	}})

	out, e := a.dispatch(ctx, "brand_update", map[string]any{"brand_id": "meow",
		"social_account_ids": []any{33},
		"profile_patch": map[string]any{"production_profiles": map[string]any{
			"cat_mischief_short": map[string]any{"asset_type": "video", "duration_seconds": 30}}}})
	if e != nil {
		t.Fatal(e)
	}
	if got := out.(Settings); len(got.Brands) != 1 || got.Brands[0].ID != "meow" {
		t.Fatalf("returns the edited brand only: %+v", got.Brands)
	}
	s, _ := getSettings(ctx.AppDB(), "alpha")
	nova, meow := findBrand(s, "nova"), findBrand(s, "meow")
	if nova.OperatingProfile["voice"] != "calm" || len(nova.SocialAccountIDs) != 1 || nova.SocialAccountIDs[0] != 7 {
		t.Fatalf("other brand changed: %+v", nova)
	}
	if meow.OperatingProfile["voice"] != "playful" || meow.Name != "Meow Wonderland" || meow.SocialAccountIDs[0] != 33 {
		t.Fatalf("edited brand lost fields: %+v", meow)
	}
	if _, ok := meow.OperatingProfile["production_profiles"].(map[string]any)["cat_mischief_short"]; !ok {
		t.Fatalf("patch not merged: %+v", meow.OperatingProfile)
	}

	// null deletes one key; a second profile merges beside the first.
	if _, e := a.dispatch(ctx, "brand_update", map[string]any{"brand_id": "meow",
		"profile_patch": map[string]any{"voice": nil, "production_profiles": map[string]any{"still": map[string]any{"asset_type": "image"}}}}); e != nil {
		t.Fatal(e)
	}
	s, _ = getSettings(ctx.AppDB(), "alpha")
	meow = findBrand(s, "meow")
	pp := meow.OperatingProfile["production_profiles"].(map[string]any)
	if _, ok := meow.OperatingProfile["voice"]; ok || len(pp) != 2 {
		t.Fatalf("second patch: %+v", meow.OperatingProfile)
	}

	// Validation names the path; nothing is saved.
	_, e = a.dispatch(ctx, "brand_update", map[string]any{"brand_id": "meow",
		"profile_patch": map[string]any{"production_profiles": map[string]any{"bad": map[string]any{"duration_seconds": 5}}}})
	if e == nil || !strings.Contains(e.Error(), "brands[meow].operating_profile.production_profiles.bad.asset_type is missing") {
		t.Fatalf("bad profile: %v", e)
	}

	// New brand needs a name; with one it is added.
	if _, e = a.dispatch(ctx, "brand_update", map[string]any{"brand_id": "atelier"}); e == nil || !strings.Contains(e.Error(), "pass name") {
		t.Fatalf("new brand without name: %v", e)
	}
	if _, e = a.dispatch(ctx, "brand_update", map[string]any{"brand_id": "atelier", "name": "Atelier Cadran"}); e != nil {
		t.Fatal(e)
	}
	s, _ = getSettings(ctx.AppDB(), "alpha")
	if len(s.Brands) != 3 {
		t.Fatalf("brands %d", len(s.Brands))
	}

	// Stale revision and replace+patch together are refused.
	if _, e = a.dispatch(ctx, "brand_update", map[string]any{"brand_id": "meow", "revision": 1, "color": "#112233"}); e == nil {
		t.Fatal("stale revision accepted")
	}
	if _, e = a.dispatch(ctx, "brand_update", map[string]any{"brand_id": "meow", "operating_profile": map[string]any{}, "profile_patch": map[string]any{}}); e == nil {
		t.Fatal("both profile modes accepted")
	}
}
