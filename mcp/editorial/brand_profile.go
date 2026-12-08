package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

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
	if err != nil || len(raw) > 64*1024 {
		return invalid(at + ".operating_profile must be a JSON object of at most 64 KiB")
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
