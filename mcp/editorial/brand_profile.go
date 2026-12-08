package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const maxProfileBytes = 64 * 1024

// Identity is optional. Editorial owns brand policy; Persona Studio owns the
// linked identity and its provider-specific avatar/voice settings.
// productionAssetTypes are the asset_type values a production profile may use.
var productionAssetTypes = []string{"text", "image", "avatar", "video", "audio_tts", "audio_sfx", "music", "slides", "screen_recording", "recorded"}

// Errors name the full path so an agent editing one brand's profile can see
// which field of which brand was refused.
func validateBrandProfile(b Brand) error {
	at := "brands[" + b.ID + "]"
	if b.PersonaID < 0 {
		return invalid(at + ".persona_id must be zero or a positive Persona Studio ID")
	}
	if b.OperatingProfile == nil {
		return nil
	}
	raw, err := json.Marshal(b.OperatingProfile)
	if err != nil {
		return invalid(at + ".operating_profile must be a JSON object")
	}
	if len(raw) > maxProfileBytes {
		return invalid(profileTooLarge(at+".operating_profile", b.OperatingProfile, len(raw)))
	}
	for _, key := range []string{"audience", "positioning", "voice", "visual_style"} {
		if v, ok := b.OperatingProfile[key]; ok {
			if _, ok := v.(string); !ok {
				return invalid(at + ".operating_profile." + key + " must be text")
			}
		}
	}
	if rawProfiles, ok := b.OperatingProfile["production_profiles"]; ok {
		pp := at + ".operating_profile.production_profiles"
		profiles, ok := rawProfiles.(map[string]any)
		if !ok || len(profiles) > 30 {
			return invalid(pp + " must be an object of at most 30 profiles keyed by profile name")
		}
		for name, rawProfile := range profiles {
			p, ok := rawProfile.(map[string]any)
			if !ok || strings.TrimSpace(name) == "" {
				return invalid(pp + ": each profile needs a non-empty name and an object value")
			}
			field := pp + "." + name + ".asset_type"
			rawKind, present := p["asset_type"]
			kind, _ := rawKind.(string)
			switch {
			case !present || kind == "":
				return invalid(fmt.Sprintf("%s is missing; it is the only required field. Use one of: %s", field, strings.Join(productionAssetTypes, ", ")))
			case !has(productionAssetTypes, kind):
				return invalid(fmt.Sprintf("%s %q is not supported. Use one of: %s", field, rawKind, strings.Join(productionAssetTypes, ", ")))
			}
			provider, _ := p["required_provider"].(string)
			if provider == "heygen" && kind != "avatar" {
				return invalid(pp + "." + name + ": required_provider heygen needs asset_type avatar")
			}
			if _, secret := p["api_key"]; secret {
				return invalid(pp + "." + name + ".api_key is not allowed: production profiles reference connections, not API keys")
			}
		}
	}
	return nil
}

// profileTooLarge says how big the profile is, where the bytes are and which
// text is stored more than once, so the writer can trim instead of guessing.
func profileTooLarge(at string, profile map[string]any, size int) string {
	type part struct {
		name string
		n    int
	}
	var parts []part
	for k, v := range profile {
		raw, _ := json.Marshal(v)
		parts = append(parts, part{k, len(raw)})
	}
	sort.Slice(parts, func(i, j int) bool {
		return parts[i].n > parts[j].n || parts[i].n == parts[j].n && parts[i].name < parts[j].name
	})
	var top []string
	for i, p := range parts {
		if i == 3 {
			break
		}
		top = append(top, fmt.Sprintf("%s %d", p.name, p.n))
	}
	msg := fmt.Sprintf("%s is %d bytes; the limit is %d (64 KiB). Largest sections: %s.", at, size, maxProfileBytes, strings.Join(top, ", "))
	if wasted, paths := repeatedText(profile); wasted > 0 {
		msg += fmt.Sprintf(" About %d bytes are text stored more than once; the biggest repeat is at %s.", wasted, strings.Join(paths, ", "))
	}
	return msg + " Write each rule once in one section and refer to it by name elsewhere; remove copies with editorial_brand_update profile_patch (null deletes a key)."
}

// repeatedText finds long strings stored at more than one path. It returns
// the bytes the extra copies take and up to three paths of the largest one.
func repeatedText(profile map[string]any) (int, []string) {
	where := map[string][]string{}
	var walk func(v any, path string)
	walk = func(v any, path string) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				walk(c, path+"."+k)
			}
		case []any:
			for i, c := range x {
				walk(c, fmt.Sprintf("%s[%d]", path, i))
			}
		case string:
			if len(x) >= 80 {
				where[x] = append(where[x], strings.TrimPrefix(path, "."))
			}
		}
	}
	walk(profile, "")
	wasted, best, bestPaths := 0, 0, []string(nil)
	for text, paths := range where {
		if len(paths) < 2 {
			continue
		}
		extra := len(text) * (len(paths) - 1)
		wasted += extra
		if extra > best {
			best, bestPaths = extra, paths
		}
	}
	sort.Strings(bestPaths)
	if len(bestPaths) > 3 {
		bestPaths = bestPaths[:3]
	}
	return wasted, bestPaths
}
