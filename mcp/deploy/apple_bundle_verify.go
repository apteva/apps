package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"howett.net/plist"
)

// installedAppleProfile is a verified profile ready for one signed target.
type installedAppleProfile struct {
	BundleID string
	UUID     string
}

// signedBundle records one verified part of a finished iOS app.
type signedBundle struct {
	Path        string `json:"path"`
	BundleID    string `json:"bundle_id"`
	ProfileUUID string `json:"profile_uuid"`
}

// appleProfileBuildSettings gives every target its own profile. Xcode resolves
// the nested variable with each target's bundle ID, so targets without a
// profile, such as frameworks and Swift packages, resolve to an empty value.
func appleProfileBuildSettings(profiles []installedAppleProfile) ([]string, error) {
	if len(profiles) == 1 {
		return []string{"PROVISIONING_PROFILE=" + profiles[0].UUID}, nil
	}
	seen := map[string]string{}
	var args []string
	for _, profile := range profiles {
		name := c99Identifier(profile.BundleID)
		if other := seen[name]; other != "" {
			return nil, fmt.Errorf("bundle IDs %s and %s differ only in punctuation; rename one so that each can have its own profile", other, profile.BundleID)
		}
		seen[name] = profile.BundleID
		args = append(args, "APTEVA_PROFILE_"+name+"="+profile.UUID)
	}
	return append(args, "PROVISIONING_PROFILE_SPECIFIER=$(APTEVA_PROFILE_$(PRODUCT_BUNDLE_IDENTIFIER:c99extidentifier))"), nil
}

// requireAppleProfiles stops before a long archive when the source has a signed
// target that the signing setup does not know.
func requireAppleProfiles(targets []appleSignedTarget, profiles []installedAppleProfile) error {
	if len(targets) < 2 {
		return nil
	}
	have := map[string]bool{}
	for _, profile := range profiles {
		have[profile.BundleID] = true
	}
	for _, target := range targets {
		if !have[target.BundleID] {
			return fmt.Errorf("signed target %q (%s) has no managed profile; run mobile signing setup again", target.Name, target.BundleID)
		}
	}
	return nil
}

// verifySignedIPA checks every app and extension inside a finished IPA: its
// signature, its profile, its version and the entitlements it ended up with.
func verifySignedIPA(ctx context.Context, ipa, tmp string, profiles []installedAppleProfile, targets []appleSignedTarget, logW io.Writer) ([]signedBundle, error) {
	root := filepath.Join(tmp, "verify-ipa")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	defer os.RemoveAll(root)
	if output, err := exec.CommandContext(ctx, "/usr/bin/ditto", "-x", "-k", ipa, root).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("open IPA: %w: %s", err, strings.TrimSpace(string(output)))
	}
	var paths []string
	err := filepath.WalkDir(filepath.Join(root, "Payload"), func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ext := filepath.Ext(path); entry.IsDir() && (ext == ".app" || ext == ".appex") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read IPA: %w", err)
	}
	if len(paths) == 0 {
		return nil, errors.New("IPA contains no app")
	}
	sort.Strings(paths) // The main app is the shortest prefix, so it comes first.
	expected := map[string]string{}
	for _, profile := range profiles {
		expected[profile.BundleID] = profile.UUID
	}
	required := map[string]appleSignedTarget{}
	for _, target := range targets {
		required[target.BundleID] = target
	}
	var out []signedBundle
	var main struct{ version, build string }
	for i, path := range paths {
		name, _ := filepath.Rel(filepath.Join(root, "Payload"), path)
		fail := func(format string, args ...any) ([]signedBundle, error) {
			return nil, fmt.Errorf("signed part %s: "+format, append([]any{name}, args...)...)
		}
		body, err := os.ReadFile(filepath.Join(path, "Info.plist"))
		if err != nil {
			return fail("%w", err)
		}
		var info struct {
			ID      string `plist:"CFBundleIdentifier"`
			Version string `plist:"CFBundleShortVersionString"`
			Build   string `plist:"CFBundleVersion"`
		}
		if _, err := plist.Unmarshal(body, &info); err != nil {
			return fail("%w", err)
		}
		if i == 0 {
			main.version, main.build = info.Version, info.Build
		} else if info.Version != main.version || info.Build != main.build {
			return fail("version %s (%s) differs from the app's %s (%s); use $(MARKETING_VERSION) and $(CURRENT_PROJECT_VERSION) in its Info.plist",
				info.Version, info.Build, main.version, main.build)
		}
		uuid := expected[info.ID]
		if uuid == "" {
			return fail("bundle ID %s has no managed profile; run mobile signing setup again", info.ID)
		}
		content, err := os.ReadFile(filepath.Join(path, "embedded.mobileprovision"))
		if err != nil {
			return fail("%w", err)
		}
		profile, err := readAppleProfile(content)
		if err != nil {
			return fail("%w", err)
		}
		if !strings.EqualFold(profile.UUID, uuid) {
			return fail("contains profile %s instead of %s", profile.UUID, uuid)
		}
		if output, err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", path).CombinedOutput(); err != nil {
			return fail("invalid signature: %s", strings.TrimSpace(string(output)))
		}
		signed, err := exec.CommandContext(ctx, "/usr/bin/codesign", "-d", "--entitlements", "-", "--xml", path).Output()
		if err != nil {
			return fail("read signed entitlements: %w", err)
		}
		var entitlements map[string]any
		if _, err := plist.Unmarshal(signed, &entitlements); err != nil {
			return fail("parse signed entitlements: %w", err)
		}
		appID := strings.Join(entitlementStrings(entitlements["application-identifier"]), "")
		if _, id, ok := strings.Cut(appID, "."); !ok || id != info.ID {
			return fail("is signed as %q instead of %s", appID, info.ID)
		}
		if missing := missingAppleEntitlements(entitlements, required[info.ID].Entitlements, info.ID); len(missing) > 0 {
			return fail("lost entitlement %s while signing", missing[0])
		}
		delete(required, info.ID)
		out = append(out, signedBundle{Path: filepath.ToSlash(name), BundleID: info.ID, ProfileUUID: uuid})
		fmt.Fprintf(logW, "verified signed part %s (%s)\n", name, info.ID)
	}
	if len(targets) > 1 {
		for _, target := range targets {
			if _, left := required[target.BundleID]; left {
				return nil, fmt.Errorf("signed target %q (%s) is not inside the finished app", target.Name, target.BundleID)
			}
		}
	}
	return out, nil
}

func recordSignedBundles(artifactDir string, bundles []signedBundle) error {
	manifest, err := readArtifactManifestFile(filepath.Join(artifactDir, artifactManifestFilename))
	if err != nil {
		return err
	}
	manifest.SigningVerified = true
	manifest.SignedBundles = bundles
	return writeArtifactManifest(artifactDir, manifest)
}
