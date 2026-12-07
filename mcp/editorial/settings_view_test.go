package main

import (
	"strings"
	"testing"
)

// A summary read of every brand stays small, one brand can be read alone,
// the default stays full, and writing a summary read back keeps profiles.
func TestSettingsCompactProfiles(t *testing.T) {
	a, ctx := testApp(t, nil)
	long := strings.Repeat("x", 20000)
	settingsFor(t, a, ctx, map[string]any{"brands": []any{
		map[string]any{"id": "mcm", "name": "My Cloud Mac", "operating_profile": map[string]any{"voice": "plain", "reporting_policy": long}},
		map[string]any{"id": "tl", "name": "Thinglane"},
	}})
	s, _ := getSettings(ctx.AppDB(), "alpha")

	// The default stays full: Media Studio reads production profiles this way.
	got, e := a.dispatch(ctx, "settings_get", map[string]any{})
	if e != nil {
		t.Fatal(e)
	}
	if got.(Settings).Brands[0].OperatingProfile["voice"] != "plain" || got.(Settings).Brands[0].ProfileSummary != nil {
		t.Fatalf("default read is not full %+v", got.(Settings).Brands[0])
	}
	got, e = a.dispatch(ctx, "settings_get", map[string]any{"profiles": "summary"})
	if e != nil {
		t.Fatal(e)
	}
	all := got.(Settings)
	mcm := all.Brands[0]
	if mcm.OperatingProfile != nil || mcm.ProfileSummary == nil ||
		strings.Join(mcm.ProfileSummary.Sections, ",") != "reporting_policy,voice" || mcm.ProfileSummary.Bytes < 20000 {
		t.Fatalf("summary read %+v", mcm)
	}
	if all.Brands[1].ProfileSummary != nil {
		t.Fatalf("brand without profile got a summary %+v", all.Brands[1])
	}

	got, e = a.dispatch(ctx, "settings_get", map[string]any{"brand_id": "mcm"})
	if e != nil {
		t.Fatal(e)
	}
	one := got.(Settings)
	if len(one.Brands) != 1 || one.Brands[0].OperatingProfile["voice"] != "plain" || one.Brands[0].ProfileSummary != nil {
		t.Fatalf("one-brand read %+v", one.Brands)
	}
	got, _ = a.dispatch(ctx, "settings_get", map[string]any{"brand_id": "mcm", "profiles": "summary"})
	if b := got.(Settings).Brands; len(b) != 1 || b[0].ProfileSummary == nil {
		t.Fatalf("one-brand summary read %+v", b)
	}
	if _, e = a.dispatch(ctx, "settings_get", map[string]any{"brand_id": "nope"}); e == nil {
		t.Fatal("unknown brand_id accepted")
	}
	if _, e = a.dispatch(ctx, "settings_get", map[string]any{"profiles": "some"}); e == nil {
		t.Fatal("bad profiles value accepted")
	}

	// Write the summary read straight back, renaming a brand.
	brands := []any{}
	for _, b := range all.Brands {
		m := map[string]any{"id": b.ID, "name": b.Name}
		if b.ProfileSummary != nil {
			m["operating_profile_summary"] = map[string]any{"sections": b.ProfileSummary.Sections, "bytes": b.ProfileSummary.Bytes}
		}
		brands = append(brands, m)
	}
	brands[1].(map[string]any)["name"] = "Thinglane Labs"
	if _, e = a.dispatch(ctx, "settings_update", map[string]any{"revision": s.Revision, "brands": brands}); e != nil {
		t.Fatal(e)
	}
	stored, _ := getSettings(ctx.AppDB(), "alpha")
	if stored.Brands[0].OperatingProfile["voice"] != "plain" || stored.Brands[0].ProfileSummary != nil || stored.Brands[1].Name != "Thinglane Labs" {
		t.Fatalf("summary write-back lost data %+v", stored.Brands)
	}

	// An empty object still clears a profile on purpose.
	brands[0].(map[string]any)["operating_profile"] = map[string]any{}
	if _, e = a.dispatch(ctx, "settings_update", map[string]any{"revision": stored.Revision, "brands": brands}); e != nil {
		t.Fatal(e)
	}
	stored, _ = getSettings(ctx.AppDB(), "alpha")
	if stored.Brands[0].OperatingProfile != nil {
		t.Fatalf("empty object did not clear the profile %+v", stored.Brands[0])
	}
}
