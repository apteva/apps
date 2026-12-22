package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// appleTargetState is one signed part as recorded in a setup's platform state.
type appleTargetState struct {
	Name             string   `json:"name"`
	BundleID         string   `json:"bundle_id"`
	BundleResourceID string   `json:"bundle_resource_id,omitempty"`
	ProfileID        string   `json:"profile_id,omitempty"`
	Features         []string `json:"features,omitempty"`
}

func appleTargetStates(platformStateJSON string) []appleTargetState {
	var state struct {
		Targets []appleTargetState `json:"targets"`
	}
	_ = json.Unmarshal([]byte(defaultStr(platformStateJSON, "{}")), &state)
	return state.Targets
}

func withAppleTargetStates(platformStateJSON string, targets []appleTargetState) string {
	state := map[string]any{}
	_ = json.Unmarshal([]byte(defaultStr(platformStateJSON, "{}")), &state)
	delete(state, "targets")
	if len(targets) > 1 {
		state["targets"] = targets
	}
	body, _ := json.Marshal(state)
	return string(body)
}

// embeddedAppleTargets registers every signed part besides the main app and
// turns on its capabilities.
func embeddedAppleTargets(bound *sdk.BoundIntegration, d *Deployment, platform appPlatform, targets []appleTargetRequirement) ([]appleTargetState, bool, error) {
	var out []appleTargetState
	changed := false
	for _, target := range targets {
		resourceID, err := findAppleBundleResource(bound, target.BundleID, platform.ApplePlatform)
		if err == nil && resourceID == "" {
			resourceID, err = registerAppleBundleResource(bound, target.BundleID, appleResourceName(d)+" "+appleDisplayName(target.Name), platform.ApplePlatform)
		}
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", target.BundleID, err)
		}
		capabilities, err := reconcileAppleCapabilities(bound, resourceID, target.Features)
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", target.BundleID, err)
		}
		changed = changed || capabilities.Changed
		out = append(out, appleTargetState{
			Name: target.Name, BundleID: target.BundleID, BundleResourceID: resourceID, Features: target.Features,
		})
	}
	return out, changed, nil
}

// Apple accepts only letters, digits and spaces in an App ID's name.
func appleDisplayName(name string) string {
	return strings.Join(strings.Fields(replaceOutside(name, isASCIIAlnum, ' ')), " ")
}

func findAppleBundleResource(bound *sdk.BoundIntegration, bundleID, platform string) (string, error) {
	listed, err := executeIntegration(bound, "list_bundle_ids", map[string]any{
		"identifier": bundleID, "platform": platform, "limit": 200,
	})
	if err != nil {
		return "", err
	}
	return matchingAppleBundleResource(listed, bundleID)
}

func registerAppleBundleResource(bound *sdk.BoundIntegration, bundleID, name, platform string) (string, error) {
	created, err := executeIntegration(bound, "register_bundle_id", map[string]any{
		"identifier": bundleID, "name": name, "platform": platform,
	})
	if err != nil {
		return "", err
	}
	id := jsonStringAt(created, "data", "id")
	if id == "" {
		return "", errors.New("Apple register_bundle_id returned no resource id")
	}
	return id, nil
}

// appleProfileSet holds the profiles created by one setup run.
type appleProfileSet struct {
	bound    *sdk.BoundIntegration
	created  []string
	ids      map[string]string // By bundle ID.
	contents map[string]string
}

func (s *appleProfileSet) discard() {
	if s == nil {
		return
	}
	for _, id := range s.created {
		_, _ = executeIntegration(s.bound, "delete_profile", map[string]any{"profile_id": id})
	}
	s.created = nil
}

func createAppleProfiles(
	bound *sdk.BoundIntegration, d *Deployment, platform appPlatform,
	targets []appleTargetState, certificateID, fingerprint, requirementsHash string,
) (*appleProfileSet, error) {
	set := &appleProfileSet{bound: bound, ids: map[string]string{}, contents: map[string]string{}}
	for i, target := range targets {
		name := appleReplacementProfileName(d, fingerprint, requirementsHash)
		if i > 0 {
			name += " " + appleDisplayName(target.Name)
		}
		// Watch apps have no profile type of their own; Apple uses the iOS one.
		profile, err := executeIntegration(bound, "create_profile", map[string]any{
			"name":            name,
			"profileType":     platform.Profile,
			"bundle_id":       target.BundleResourceID,
			"certificate_ids": []string{certificateID},
		})
		if err != nil {
			set.discard()
			return nil, err
		}
		id := jsonStringAt(profile, "data", "id")
		if id == "" {
			set.discard()
			return nil, errors.New("Apple create_profile returned no resource id")
		}
		set.created = append(set.created, id)
		content, err := appleProvisioningProfileContent(bound, id, profile)
		if err != nil {
			set.discard()
			return nil, err
		}
		set.ids[target.BundleID], set.contents[target.BundleID] = id, content
	}
	return set, nil
}

type appleProfileGap struct {
	Target  appleTargetRequirement
	Missing []missingEntitlement
}

// appleProfileGaps lists what each target needs that its profile does not
// grant. A single-target profile that cannot be read is left to Xcode, as before.
func appleProfileGaps(targets []appleTargetRequirement, contents map[string]string) ([]appleProfileGap, error) {
	var gaps []appleProfileGap
	for _, target := range targets {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(contents[target.BundleID]))
		var info appleProfileInfo
		if err == nil {
			info, err = readAppleProfile(raw)
		}
		if err != nil {
			if len(targets) == 1 {
				return nil, nil
			}
			return nil, fmt.Errorf("profile for %s: %w", target.BundleID, err)
		}
		if missing := missingAppleEntitlements(info.Entitlements, target.Entitlements, target.BundleID); len(missing) > 0 {
			gaps = append(gaps, appleProfileGap{Target: target, Missing: missing})
		}
	}
	return gaps, nil
}

func storedAppleProfilesCover(payload *mobileSigningSecretPayload, targets []appleTargetRequirement) bool {
	if len(targets) == 0 {
		return true
	}
	if payload == nil {
		return len(targets) == 1
	}
	contents := map[string]string{}
	for i, target := range targets {
		if i == 0 {
			contents[target.BundleID] = payload.ProvisioningProfileBase64
			continue
		}
		contents[target.BundleID] = payload.EmbeddedProfiles[target.BundleID]
	}
	gaps, err := appleProfileGaps(targets, contents)
	return err == nil && len(gaps) == 0
}

const appleIdentifiersPage = "Apple Developer > Certificates, Identifiers & Profiles > Identifiers"

// appleGapActions turns missing entitlements into steps for Apple's portal.
func appleGapActions(gaps []appleProfileGap) []string {
	var groups, actions []string
	for _, gap := range gaps {
		for _, missing := range gap.Missing {
			switch missing.Key {
			case entitlementAppGroups:
				groups = append(groups, missing.Values...)
				actions = append(actions, fmt.Sprintf("Open App ID %s, choose Edit next to App Groups, select %s and save.",
					gap.Target.BundleID, strings.Join(missing.Values, ", ")))
			case entitlementContainers, entitlementUbiquity:
				actions = append(actions, fmt.Sprintf("Open App ID %s, choose Edit next to iCloud, select container %s (create it first if needed) and save.",
					gap.Target.BundleID, strings.Join(missing.Values, ", ")))
			default:
				actions = append(actions, fmt.Sprintf("Open App ID %s and turn on the capability for entitlement %s. Remove the entitlement if the app does not use it.",
					gap.Target.BundleID, missing))
			}
		}
	}
	var out []string
	if groups = uniqueStrings(groups); len(groups) > 0 {
		out = append(out, fmt.Sprintf("In %s > App Groups, create %s if it does not exist yet.", appleIdentifiersPage, strings.Join(groups, ", ")))
	}
	return append(append(out, actions...), "Run mobile signing setup again.")
}

// appleGroupPreparation adds the App Group steps to an earlier stop, so that one
// visit to Apple's portal covers everything.
func appleGroupPreparation(targets []appleTargetRequirement) []string {
	var gaps []appleProfileGap
	for _, target := range targets {
		if values := entitlementStrings(target.Entitlements[entitlementAppGroups]); len(values) > 0 {
			gaps = append(gaps, appleProfileGap{Target: target, Missing: []missingEntitlement{{Key: entitlementAppGroups, Values: values}}})
		}
	}
	if len(gaps) == 0 {
		return nil
	}
	actions := appleGapActions(gaps)
	return actions[:len(actions)-1]
}

// profilesUsedElsewhere maps bundle ID to profile ID for embedded parts that
// other environments using the same signing identity still rely on.
func profilesUsedElsewhere(setup *MobileSigningSetup) (map[string]string, error) {
	rows, err := globalCtx.AppDB().Query(`SELECT platform_state_json FROM mobile_signing_setups
		WHERE identity_id = ? AND NOT (deployment_id = ? AND environment_id = ? AND provider = ?)`,
		setup.IdentityID, setup.DeploymentID, setup.EnvironmentID, normalizeBuildBackend(setup.Provider))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	used := map[string]string{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		for i, target := range appleTargetStates(body) {
			if i > 0 && target.ProfileID != "" {
				used[target.BundleID] = target.ProfileID
			}
		}
	}
	return used, rows.Err()
}

// embeddedProfilePayload returns the encrypted payload's profiles for embedded
// parts: this run's profiles, plus those another environment still needs.
func embeddedProfilePayload(current map[string]string, targets []appleTargetState, contents, elsewhere map[string]string) map[string]string {
	out := map[string]string{}
	for bundleID, content := range current {
		if elsewhere[bundleID] != "" {
			out[bundleID] = content
		}
	}
	for i, target := range targets {
		if i > 0 && contents[target.BundleID] != "" {
			out[target.BundleID] = contents[target.BundleID]
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// deleteReplacedEmbeddedProfiles removes a previous setup's profiles for
// embedded parts once nothing refers to them.
func deleteReplacedEmbeddedProfiles(bound *sdk.BoundIntegration, previous, current *MobileSigningSetup) {
	if previous == nil {
		return
	}
	old := appleTargetStates(previous.PlatformStateJSON)
	if len(old) < 2 {
		return
	}
	used, err := profilesUsedElsewhere(current)
	if err != nil {
		return
	}
	keep := map[string]bool{"": true}
	for _, id := range used {
		keep[id] = true
	}
	for _, target := range appleTargetStates(current.PlatformStateJSON) {
		keep[target.ProfileID] = true
	}
	for _, target := range old[1:] {
		if !keep[target.ProfileID] {
			_, _ = executeIntegration(bound, "delete_profile", map[string]any{"profile_id": target.ProfileID})
		}
	}
}
