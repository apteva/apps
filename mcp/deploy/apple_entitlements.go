package main

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"go.mozilla.org/pkcs7"
	"howett.net/plist"
)

const (
	entitlementAPNS          = "aps-environment"
	entitlementAppGroups     = "com.apple.security.application-groups"
	entitlementKeychain      = "keychain-access-groups"
	entitlementKeyValueStore = "com.apple.developer.ubiquity-kvstore-identifier"
	entitlementContainers    = "com.apple.developer.icloud-container-identifiers"
	entitlementUbiquity      = "com.apple.developer.ubiquity-container-identifiers"
	entitlementICloudService = "com.apple.developer.icloud-services"
)

// Values that Apple grants one by one. For other entitlements the profile only
// has to carry the key.
var appleEntitlementValuesChecked = map[string]bool{
	entitlementAppGroups: true, entitlementKeychain: true, entitlementKeyValueStore: true,
	entitlementContainers: true, entitlementUbiquity: true,
}

type missingEntitlement struct {
	Key    string
	Values []string
}

func (m missingEntitlement) String() string {
	if len(m.Values) == 0 {
		return m.Key
	}
	return m.Key + " (" + strings.Join(m.Values, ", ") + ")"
}

// profileEntitlement reports whether iOS only honors a key that the profile grants.
func profileEntitlement(key string) bool {
	switch key {
	case entitlementAPNS, entitlementAppGroups, entitlementKeychain,
		"com.apple.external-accessory.wireless-configuration", "inter-app-audio":
		return true
	default:
		return strings.HasPrefix(key, "com.apple.developer.")
	}
}

func entitlementStrings(value any) []string {
	switch typed := value.(type) {
	case string:
		if typed = strings.TrimSpace(typed); typed != "" {
			return []string{typed}
		}
	case []string:
		return typed
	case []any:
		var out []string
		for _, item := range typed {
			out = append(out, entitlementStrings(item)...)
		}
		return out
	}
	return nil
}

func entitlementRequested(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string, []string, []any:
		return len(entitlementStrings(typed)) > 0
	default:
		return true
	}
}

// missingAppleEntitlements compares what a target asks for with what a profile
// or a finished signature grants.
func missingAppleEntitlements(granted, required map[string]any, bundleID string) []missingEntitlement {
	appID := strings.Join(entitlementStrings(granted["application-identifier"]), "")
	prefix, _, _ := strings.Cut(appID, ".")
	if prefix != "" {
		prefix += "."
	}
	expand := strings.NewReplacer(
		"$(TeamIdentifierPrefix)", prefix, "${TeamIdentifierPrefix}", prefix,
		"$(AppIdentifierPrefix)", prefix, "${AppIdentifierPrefix}", prefix,
		"$(CFBundleIdentifier)", bundleID, "${CFBundleIdentifier}", bundleID,
		"$(PRODUCT_BUNDLE_IDENTIFIER)", bundleID, "${PRODUCT_BUNDLE_IDENTIFIER}", bundleID,
	)
	var missing []missingEntitlement
	for key, value := range required {
		if !profileEntitlement(key) || !entitlementRequested(value) {
			continue
		}
		grant, ok := granted[key]
		if !appleEntitlementValuesChecked[key] {
			if !ok {
				missing = append(missing, missingEntitlement{Key: key})
			}
			continue
		}
		allowed := entitlementStrings(grant)
		var absent []string
		for _, wanted := range entitlementStrings(value) {
			wanted = expand.Replace(wanted)
			if strings.Contains(wanted, "$(") || strings.Contains(wanted, "${") {
				if !ok {
					absent = append(absent, wanted)
				}
				continue
			}
			if !entitlementAllows(allowed, wanted) {
				absent = append(absent, wanted)
			}
		}
		if len(absent) > 0 {
			missing = append(missing, missingEntitlement{Key: key, Values: absent})
		}
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i].Key < missing[j].Key })
	return missing
}

func entitlementAllows(allowed []string, wanted string) bool {
	for _, value := range allowed {
		if value == wanted || (strings.HasSuffix(value, "*") && strings.HasPrefix(wanted, strings.TrimSuffix(value, "*"))) {
			return true
		}
	}
	return false
}

type appleProfileInfo struct {
	UUID         string         `plist:"UUID"`
	Entitlements map[string]any `plist:"Entitlements"`
}

// readAppleProfile reads the plist inside a profile's CMS envelope without
// checking who signed it, so it is only for profiles that came from Apple's API
// or a finished build. The Mac builder verifies them again before signing.
func readAppleProfile(content []byte) (appleProfileInfo, error) {
	var info appleProfileInfo
	envelope, err := pkcs7.Parse(content)
	if err != nil {
		return info, errors.New("provisioning profile is not readable")
	}
	if _, err := plist.Unmarshal(envelope.Content, &info); err != nil {
		return info, fmt.Errorf("parse provisioning profile: %w", err)
	}
	if info.UUID == "" || len(info.Entitlements) == 0 {
		return info, errors.New("provisioning profile has no UUID or entitlements")
	}
	return info, nil
}

// iosFeaturesForEntitlements lists the capabilities Deploy can turn on itself.
func iosFeaturesForEntitlements(entitlements map[string]any) []string {
	var features []string
	if entitlementRequested(entitlements[entitlementAPNS]) {
		features = append(features, mobileFeatureIOSPushNotifications)
	}
	if entitlementRequested(entitlements[entitlementAppGroups]) {
		features = append(features, mobileFeatureIOSAppGroups)
	}
	for _, key := range []string{entitlementKeyValueStore, entitlementContainers, entitlementUbiquity, entitlementICloudService} {
		if entitlementRequested(entitlements[key]) {
			features = append(features, mobileFeatureIOSICloud)
			break
		}
	}
	return features
}
