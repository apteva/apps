package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	"go.mozilla.org/pkcs7"
	"howett.net/plist"
)

const (
	testAppID    = "com.example.ios"
	testWidgetID = "com.example.ios.widgets"
	testWatchID  = "com.example.ios.watchkitapp"
	testGroup    = "group.com.example.ios"
)

const testMultiTargetProject = `
name: Example
settings:
  base:
    MARKETING_VERSION: 1.0.0
targets:
  Example:
    type: application
    platform: iOS
    dependencies:
      - package: Rules
      - target: Widgets
      - target: Watch
      - target: Core
    entitlements:
      path: App/App.entitlements
      properties:
        com.apple.security.application-groups: [group.com.example.ios]
        com.apple.developer.ubiquity-kvstore-identifier: $(TeamIdentifierPrefix)$(CFBundleIdentifier)
    settings:
      base:
        PRODUCT_BUNDLE_IDENTIFIER: com.example.ios
  Widgets:
    type: app-extension
    platform: iOS
    settings:
      base:
        CODE_SIGN_ENTITLEMENTS: Widgets/Widgets.entitlements
        PRODUCT_BUNDLE_IDENTIFIER: com.example.ios.widgets
  Watch:
    type: application
    platform: watchOS
    settings:
      PRODUCT_BUNDLE_IDENTIFIER: com.example.ios.watchkitapp
  Core:
    type: framework
    platform: iOS
    settings: {PRODUCT_BUNDLE_IDENTIFIER: com.example.ios.core}
  Tests:
    type: bundle.unit-test
    platform: iOS
    dependencies: [{target: Example}]
    settings: {PRODUCT_BUNDLE_IDENTIFIER: com.example.ios.tests}
  Unused:
    type: app-extension
    platform: iOS
    settings: {PRODUCT_BUNDLE_IDENTIFIER: com.example.ios.unused, CODE_SIGN_ENTITLEMENTS: Unused.entitlements}
`

func entitlementsFile(body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>` + body + `</dict></plist>`
}

func groupEntitlement(group string) string {
	return `<key>com.apple.security.application-groups</key><array><string>` + group + `</string></array>`
}

func writeTestFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// applePortal behaves like Apple's API for bundle IDs, capabilities and
// profiles. Groups are attached by hand, so tests set them directly.
type applePortal struct {
	*mobileSigningPlatform
	resources map[string]string          // Bundle ID to resource ID.
	enabled   map[string]map[string]bool // Resource ID to capability types.
	iCloudOld bool
	groups    map[string][]string // Bundle ID to attached App Groups.
	profiles  map[string]bool
	failOn    string // Bundle ID whose profile cannot be created.
	key       *rsa.PrivateKey
	cert      *x509.Certificate
}

func newApplePortal(t *testing.T) *applePortal {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Profile signer"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &applePortal{mobileSigningPlatform: &mobileSigningPlatform{appExists: true},
		resources: map[string]string{}, enabled: map[string]map[string]bool{}, groups: map[string][]string{},
		profiles: map[string]bool{}, key: key, cert: cert}
}

func (p *applePortal) profile(t *testing.T, uuid string, entitlements map[string]any) string {
	body, err := plist.Marshal(map[string]any{"UUID": uuid, "Entitlements": entitlements}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := pkcs7.NewSignedData(body)
	if err == nil {
		err = signed.AddSigner(p.cert, p.key, pkcs7.SignerInfoConfig{})
	}
	if err != nil {
		t.Fatal(err)
	}
	der, err := signed.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

type portalClient struct {
	*applePortal
	t *testing.T
}

func (p portalClient) ExecuteIntegrationTool(id int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	ok := func(value any) (*sdk.ExecuteResult, error) {
		p.calls = append(p.calls, integrationCall{Tool: tool, Input: input})
		body, _ := json.Marshal(value)
		return &sdk.ExecuteResult{Success: true, Status: http.StatusOK, Data: body}, nil
	}
	text := func(key string) string { value, _ := input[key].(string); return value }
	switch tool {
	case "list_bundle_ids":
		items := []any{}
		for bundleID, resource := range p.resources {
			if strings.HasPrefix(bundleID, text("identifier")) { // Apple also matches extensions.
				items = append(items, map[string]any{"id": resource, "attributes": map[string]any{"identifier": bundleID}})
			}
		}
		return ok(map[string]any{"data": items})
	case "register_bundle_id":
		resource := "resource:" + text("identifier")
		p.resources[text("identifier")] = resource
		p.enabled[resource] = map[string]bool{}
		return ok(map[string]any{"data": map[string]any{"id": resource}})
	case "list_bundle_id_capabilities":
		items := []any{}
		for kind := range p.enabled[text("bundle_id")] {
			attributes := map[string]any{"capabilityType": kind}
			if kind == "ICLOUD" {
				key := "XCODE_6"
				if p.iCloudOld {
					key = "XCODE_5"
				}
				attributes["settings"] = []any{map[string]any{"key": "ICLOUD_VERSION", "options": []any{map[string]any{"key": key, "enabled": true}}}}
			}
			items = append(items, map[string]any{"id": text("bundle_id") + ":" + kind, "attributes": attributes})
		}
		return ok(map[string]any{"data": items})
	case "enable_bundle_id_capability":
		p.enabled[text("bundle_id")][text("capabilityType")] = true
		return ok(map[string]any{"data": map[string]any{"id": "capability"}})
	case "update_bundle_id_capability":
		p.iCloudOld = false
		return ok(map[string]any{})
	case "create_profile":
		bundleID := strings.TrimPrefix(text("bundle_id"), "resource:")
		if bundleID == p.failOn {
			p.calls = append(p.calls, integrationCall{Tool: tool, Input: input})
			return &sdk.ExecuteResult{Status: http.StatusConflict, Data: json.RawMessage(`{"error":"synthetic failure"}`)}, nil
		}
		p.profileSeq++
		profileID := fmt.Sprintf("profile-%d", p.profileSeq)
		p.profiles[profileID] = true
		entitlements := map[string]any{"application-identifier": "TEAM123." + bundleID, "keychain-access-groups": []string{"TEAM123.*"}}
		if p.enabled[text("bundle_id")]["APP_GROUPS"] {
			entitlements[entitlementAppGroups] = append([]string{}, p.groups[bundleID]...)
		}
		if p.enabled[text("bundle_id")]["ICLOUD"] {
			entitlements[entitlementKeyValueStore] = "TEAM123.*"
		}
		if p.enabled[text("bundle_id")]["PUSH_NOTIFICATIONS"] {
			entitlements[entitlementAPNS] = "production"
		}
		return ok(map[string]any{"data": map[string]any{"id": profileID, "attributes": map[string]any{
			"profileContent": p.profile(p.t, fmt.Sprintf("00000000-0000-0000-0000-%012d", p.profileSeq), entitlements)}}})
	case "delete_profile":
		delete(p.profiles, text("profile_id"))
		return ok(map[string]any{})
	}
	return p.mobileSigningPlatform.ExecuteIntegrationTool(id, tool, input)
}

func (p *applePortal) attachGroup() {
	p.groups[testAppID], p.groups[testWidgetID] = []string{testGroup}, []string{testGroup}
}

func newMultiTargetDeployment(t *testing.T, portal *applePortal) (*App, *Deployment) {
	t.Helper()
	_, d := newIOSSigningDeployment(t, portalClient{portal, t})
	d.BuildBackend = buildBackendLocal
	d.BuildBackendJSON = "{}"
	writeTestFiles(t, d.SourceRef, map[string]string{
		"project.yml":                  testMultiTargetProject,
		"Widgets/Widgets.entitlements": entitlementsFile(groupEntitlement(testGroup)),
		"Stray.entitlements":           entitlementsFile(`<key>aps-environment</key><string>production</string>`),
	})
	return &App{}, d
}

func mustSetup(t *testing.T, app *App, d *Deployment, rotate bool) *mobileSigningSetupResult {
	t.Helper()
	result, err := app.setupMobileSigning(t.Context(), d, "", rotate)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func embeddedCredentials(t *testing.T, app *App, d *Deployment) map[string]string {
	t.Helper()
	fields, err := app.iosSigningCredentials(d)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	if raw := fields[embeddedProfilesField]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestMultiTargetSigningStopsForAppGroupsThenFinishes(t *testing.T) {
	portal := newApplePortal(t)
	app, d := newMultiTargetDeployment(t, portal)

	first := mustSetup(t, app, d, false)
	if first.Ready || first.Setup.Status != mobileSigningStatusActionRequired {
		t.Fatalf("setup=%+v", first.Setup)
	}
	steps := strings.Join(first.ManualActions, "\n")
	for _, want := range []string{"create " + testGroup, "App ID " + testAppID + ",", "App ID " + testWidgetID + ","} {
		if !strings.Contains(steps, want) {
			t.Errorf("manual steps miss %q:\n%s", want, steps)
		}
	}
	if strings.Contains(steps, testWatchID) || strings.Contains(steps, "ubiquity") {
		t.Errorf("unexpected steps:\n%s", steps)
	}
	if len(portal.profiles) != 0 {
		t.Errorf("incomplete profiles left at Apple: %v", portal.profiles)
	}
	if _, err := app.iosSigningCredentials(d); err == nil {
		t.Error("an unfinished setup must not provide signing credentials")
	}
	if len(portal.resources) != 3 || !portal.enabled["resource:"+testAppID]["ICLOUD"] ||
		!portal.enabled["resource:"+testWidgetID]["APP_GROUPS"] || portal.enabled["resource:"+testWidgetID]["ICLOUD"] ||
		len(portal.enabled["resource:"+testWatchID]) != 0 || portal.enabled["resource:"+testAppID]["PUSH_NOTIFICATIONS"] {
		t.Fatalf("resources=%v capabilities=%v", portal.resources, portal.enabled)
	}

	// Attaching the group changes neither the source nor the capabilities.
	portal.attachGroup()
	second := mustSetup(t, app, d, false)
	if !second.Ready || second.Setup.AppleProfileID == "" {
		t.Fatalf("setup=%+v actions=%v", second.Setup, second.ManualActions)
	}
	if count := signingCallCount(portal.calls, "create_certificate"); count != 1 {
		t.Errorf("created %d certificates, want 1", count)
	}
	if count := signingCallCount(portal.calls, "revoke_certificate"); count != 0 {
		t.Errorf("revoked %d certificates", count)
	}
	embedded := embeddedCredentials(t, app, d)
	if len(embedded) != 2 || embedded[testWidgetID] == "" || embedded[testWatchID] == "" {
		t.Fatalf("embedded profiles=%v", embedded)
	}
	states := appleTargetStates(second.Setup.PlatformStateJSON)
	if len(states) != 3 || states[0].BundleID != testAppID || states[1].ProfileID == "" || states[2].ProfileID == "" {
		t.Fatalf("targets=%+v", states)
	}

	// Nothing changed, so a third run touches no certificate or profile.
	before := portal.profileSeq
	third := mustSetup(t, app, d, false)
	if !third.Ready || portal.profileSeq != before || third.Identity.Revision != second.Identity.Revision ||
		!reflect.DeepEqual(appleTargetStates(third.Setup.PlatformStateJSON), states) {
		t.Fatalf("idempotent setup changed something: profiles %d -> %d", before, portal.profileSeq)
	}
	if err := validateMultiTargetBuild(t, d, buildBackendRunner, third.Setup); err != nil {
		t.Errorf("ready source rejected: %v", err)
	}

	// Rotation replaces all three profiles and leaves none behind.
	rotated := mustSetup(t, app, d, true)
	if !rotated.Ready || len(portal.profiles) != 3 || !portal.profiles[rotated.Setup.AppleProfileID] {
		t.Fatalf("profiles after rotation=%v", portal.profiles)
	}
}

func validateMultiTargetBuild(t *testing.T, d *Deployment, backend string, setup *MobileSigningSetup) error {
	t.Helper()
	copied := *d
	copied.BuildBackend = backend
	requirements, err := detectMobileRequirements(d.SourceRef, &copied)
	if err != nil {
		return err
	}
	if requirements.Hash != setup.RequirementsHash ||
		!mobileFeaturesContainAll(mobileFeaturesFromJSON(setup.ProvisionedFeaturesJSON), requirements.Features) {
		return fmt.Errorf("setup does not satisfy %+v", requirements)
	}
	return nil
}

func TestMultiTargetSigningListsAllManualStepsWithMissingAppRecord(t *testing.T) {
	portal := newApplePortal(t)
	portal.appExists = false
	app, d := newMultiTargetDeployment(t, portal)
	result := mustSetup(t, app, d, false)
	steps := strings.Join(result.ManualActions, "\n")
	if result.Ready || !strings.Contains(steps, "app record") || !strings.Contains(steps, testGroup) ||
		strings.Count(steps, "Run mobile signing setup again.") != 1 {
		t.Fatalf("steps:\n%s", steps)
	}
	if len(portal.resources) != 3 || signingCallCount(portal.calls, "create_certificate") != 0 {
		t.Fatalf("resources=%v", portal.resources)
	}
}

func TestMultiTargetSigningCleansUpAfterPartialFailure(t *testing.T) {
	portal := newApplePortal(t)
	portal.attachGroup()
	portal.failOn = testWidgetID
	app, d := newMultiTargetDeployment(t, portal)
	if _, err := app.setupMobileSigning(t.Context(), d, "", false); err == nil {
		t.Fatal("setup must fail")
	}
	if len(portal.profiles) != 0 || signingCallCount(portal.calls, "revoke_certificate") != 1 {
		t.Fatalf("left at Apple: profiles=%v", portal.profiles)
	}
}

func TestReadyAppThatGainsAWidgetKeepsWorkingSetup(t *testing.T) {
	portal := newApplePortal(t)
	app, d := newMultiTargetDeployment(t, portal)
	multi, _ := os.ReadFile(filepath.Join(d.SourceRef, "project.yml"))
	single := strings.NewReplacer("- target: Widgets", "- package: Other", "- target: Watch", "- package: More",
		"com.apple.security.application-groups: [group.com.example.ios]", "").Replace(string(multi))
	writeTestFiles(t, d.SourceRef, map[string]string{"project.yml": single})
	ready := mustSetup(t, app, d, false)
	if !ready.Ready {
		t.Fatalf("setup=%+v", ready.Setup)
	}
	before, err := app.iosSigningCredentials(d)
	if err != nil {
		t.Fatal(err)
	}

	writeTestFiles(t, d.SourceRef, map[string]string{"project.yml": string(multi)})
	stopped := mustSetup(t, app, d, false)
	if stopped.Ready || len(stopped.ManualActions) == 0 || stopped.Setup.Status != mobileSigningStatusReady ||
		stopped.Setup.AppleProfileID != ready.Setup.AppleProfileID || !strings.Contains(stopped.Setup.LastError, testGroup) {
		t.Fatalf("setup=%+v", stopped.Setup)
	}
	after, err := app.iosSigningCredentials(d)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("working credentials changed: %v", err)
	}
	if validateMultiTargetBuild(t, d, buildBackendRunner, stopped.Setup) == nil {
		t.Error("the new source must not build with the old profile")
	}

	portal.attachGroup()
	if upgraded := mustSetup(t, app, d, false); !upgraded.Ready || len(portal.profiles) != 3 {
		t.Fatalf("setup=%+v profiles=%v", upgraded.Setup, portal.profiles)
	}

	// Removing the parts again removes their profiles.
	writeTestFiles(t, d.SourceRef, map[string]string{"project.yml": single})
	if back := mustSetup(t, app, d, false); !back.Ready || len(portal.profiles) != 1 || len(embeddedCredentials(t, app, d)) != 0 {
		t.Fatalf("profiles=%v", portal.profiles)
	}
}

func TestMultiTargetSigningUpdatesOldICloudSetting(t *testing.T) {
	portal := newApplePortal(t)
	portal.attachGroup()
	portal.iCloudOld = true
	portal.resources[testAppID] = "resource:" + testAppID
	portal.enabled["resource:"+testAppID] = map[string]bool{"ICLOUD": true}
	app, d := newMultiTargetDeployment(t, portal)
	if result := mustSetup(t, app, d, false); !result.Ready {
		t.Fatalf("setup=%+v", result.Setup)
	}
	call := firstSigningCall(portal.calls, "update_bundle_id_capability")
	if call == nil || !strings.Contains(mustJSON(call.Input["settings"]), "XCODE_6") {
		t.Fatalf("update=%+v", call)
	}
}

func TestMultiTargetSigningNeedsAMacHost(t *testing.T) {
	portal := newApplePortal(t)
	app, d := newMultiTargetDeployment(t, portal)
	d.BuildBackend = buildBackendCodemagic
	d.BuildBackendJSON = `{"app_id":"runner-app","workflow_id":"ios","branch":"main","source_mode":"bundle"}`
	if _, err := app.setupMobileSigning(t.Context(), d, "", false); err == nil || !strings.Contains(err.Error(), "Mac host") {
		t.Fatalf("err=%v", err)
	}
	if signingCallCount(portal.calls, "register_bundle_id") != 0 {
		t.Error("rejected setup changed the Apple account")
	}
}

func TestDetectAppleSignedTargets(t *testing.T) {
	names := func(targets []appleSignedTarget) (out []string) {
		for _, target := range targets {
			out = append(out, target.BundleID)
		}
		return out
	}
	want := []string{testAppID, testWatchID, testWidgetID}
	cfg := mobileTargetConfig{BundleID: testAppID}
	t.Run("xcodegen", func(t *testing.T) {
		root := t.TempDir()
		writeTestFiles(t, root, map[string]string{"project.yml": testMultiTargetProject,
			"Widgets/Widgets.entitlements": entitlementsFile(groupEntitlement(testGroup))})
		targets, err := detectAppleSignedTargets(root, cfg)
		if err != nil || !reflect.DeepEqual(names(targets), want) {
			t.Fatalf("targets=%v err=%v", names(targets), err)
		}
		if got := entitlementStrings(targets[2].Entitlements[entitlementAppGroups]); !reflect.DeepEqual(got, []string{testGroup}) {
			t.Fatalf("widget groups=%v", got)
		}
		if targets[1].Entitlements != nil {
			t.Fatalf("watch entitlements=%v", targets[1].Entitlements)
		}
	})
	pbx := `// !$*UTF8*$!
{ objects = {
 P = {isa = PBXProject; buildConfigurationList = PL; };
 PL = {isa = XCConfigurationList; buildConfigurations = (PD, PR, ); };
 PD = {isa = XCBuildConfiguration; name = Debug; buildSettings = { BASE = com.example.debug; }; };
 PR = {isa = XCBuildConfiguration; name = Release; buildSettings = { BASE = com.example.ios; }; };
 A = {isa = PBXNativeTarget; name = Example; productType = "com.apple.product-type.application"; buildConfigurationList = AL; dependencies = (AD1, AD2, AD3, ); };
 AL = {isa = XCConfigurationList; buildConfigurations = (AR, ); };
 AR = {isa = XCBuildConfiguration; name = Release; buildSettings = { PRODUCT_BUNDLE_IDENTIFIER = "$(BASE)"; CODE_SIGN_ENTITLEMENTS = "$(SRCROOT)/App.entitlements"; }; };
 AD1 = {isa = PBXTargetDependency; target = W; }; AD2 = {isa = PBXTargetDependency; target = K; }; AD3 = {isa = PBXTargetDependency; target = F; };
 W = {isa = PBXNativeTarget; name = Widgets; productType = "com.apple.product-type.app-extension"; buildConfigurationList = WL; dependencies = (); };
 WL = {isa = XCConfigurationList; buildConfigurations = (WR, ); };
 WR = {isa = XCBuildConfiguration; name = Release; buildSettings = { PRODUCT_BUNDLE_IDENTIFIER = "WIDGETID"; }; };
 K = {isa = PBXNativeTarget; name = Watch; productType = "com.apple.product-type.application"; buildConfigurationList = KL; dependencies = (); };
 KL = {isa = XCConfigurationList; buildConfigurations = (KR, ); };
 KR = {isa = XCBuildConfiguration; name = Release; buildSettings = { SDKROOT = watchos; PRODUCT_BUNDLE_IDENTIFIER = "${BASE}.watchkitapp"; }; };
 F = {isa = PBXNativeTarget; name = Core; productType = "com.apple.product-type.framework"; buildConfigurationList = KL; dependencies = (); };
}; rootObject = P; }`
	project := func(t *testing.T, widgetID string) string {
		root := t.TempDir()
		writeTestFiles(t, root, map[string]string{
			"Example.xcodeproj/project.pbxproj": strings.Replace(pbx, "WIDGETID", widgetID, 1),
			"App.entitlements":                  entitlementsFile(groupEntitlement(testGroup)),
		})
		return root
	}
	t.Run("xcode project", func(t *testing.T) {
		targets, err := detectAppleSignedTargets(project(t, "$(BASE).widgets"), cfg)
		if err != nil || !reflect.DeepEqual(names(targets), want) || len(targets[0].Entitlements) != 1 {
			t.Fatalf("targets=%+v err=%v", targets, err)
		}
	})
	t.Run("unreadable bundle ID", func(t *testing.T) {
		root := project(t, "$(FROM_XCCONFIG)")
		if _, err := detectAppleSignedTargets(root, cfg); err == nil || !strings.Contains(err.Error(), "signed_targets") {
			t.Fatalf("err=%v", err)
		}
		override := cfg
		override.SignedTargets = []signedTargetConfig{{Name: "Example", BundleID: testAppID, Entitlements: "App.entitlements"}, {Name: "Widgets", BundleID: testWidgetID}}
		targets, err := detectAppleSignedTargets(root, override)
		if err != nil || !reflect.DeepEqual(names(targets), []string{testAppID, testWidgetID}) || len(targets[0].Entitlements) != 1 {
			t.Fatalf("targets=%+v err=%v", targets, err)
		}
	})
	t.Run("wrong prefix", func(t *testing.T) {
		if _, err := detectAppleSignedTargets(project(t, "com.other.widgets"), cfg); err == nil || !strings.Contains(err.Error(), "start with") {
			t.Fatalf("err=%v", err)
		}
	})
}

// A changed hash would force every existing app to get a new profile.
func TestSingleTargetRequirementsHashIsStable(t *testing.T) {
	root := t.TempDir()
	writeTestFiles(t, root, map[string]string{
		"project.yml":      "targets:\n  App:\n    type: application\n    platform: iOS\n    settings: {PRODUCT_BUNDLE_IDENTIFIER: com.example.ios, CODE_SIGN_ENTITLEMENTS: App.entitlements}\n",
		"App.entitlements": entitlementsFile(groupEntitlement(testGroup) + `<key>aps-environment</key><string>production</string>`),
	})
	d := &Deployment{TargetKind: "ios", BuildBackend: buildBackendRunner, TargetConfigJSON: `{"bundle_id":"com.example.ios"}`}
	got, err := detectMobileRequirements(root, d)
	if err != nil {
		t.Fatal(err)
	}
	if want := "c8961aca04e5c209f3f5de8d45f733912dc1486732b2b29886b2788229d2f9f3"; got.Hash != want || !reflect.DeepEqual(got.Features, []string{mobileFeatureIOSPushNotifications}) {
		t.Fatalf("hash=%s features=%v", got.Hash, got.Features)
	}
	if features := got.mainFeatures(); !reflect.DeepEqual(features, []string{mobileFeatureIOSAppGroups, mobileFeatureIOSPushNotifications}) {
		t.Fatalf("main features=%v", features)
	}
}

func TestMissingAppleEntitlements(t *testing.T) {
	granted := map[string]any{
		"application-identifier": "TEAM123.com.example.ios", entitlementAppGroups: []any{"group.a"},
		entitlementKeyValueStore: "TEAM123.*", entitlementKeychain: []any{"TEAM123.*"},
	}
	required := map[string]any{
		entitlementAppGroups:                []any{"group.a", "group.b"},
		entitlementKeyValueStore:            "$(TeamIdentifierPrefix)$(CFBundleIdentifier)",
		entitlementKeychain:                 []any{"$(AppIdentifierPrefix)shared"},
		entitlementContainers:               []any{},
		"com.apple.developer.healthkit":     true,
		"com.apple.developer.siri":          false,
		"com.apple.security.app-sandbox":    true,
		"com.example.my-own-key":            "x",
		"com.apple.developer.unset-feature": "",
	}
	got := missingAppleEntitlements(granted, required, testAppID)
	want := []missingEntitlement{{Key: "com.apple.developer.healthkit"}, {Key: entitlementAppGroups, Values: []string{"group.b"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("missing=%v", got)
	}
}

func TestAppleProfileBuildSettings(t *testing.T) {
	single, err := appleProfileBuildSettings([]installedAppleProfile{{testAppID, "u1"}})
	if err != nil || !reflect.DeepEqual(single, []string{"PROVISIONING_PROFILE=u1"}) {
		t.Fatalf("single=%v err=%v", single, err)
	}
	multi, err := appleProfileBuildSettings([]installedAppleProfile{{testAppID, "u1"}, {testWidgetID, "u2"}})
	if err != nil || len(multi) != 3 || multi[1] != "APTEVA_PROFILE_com_example_ios_widgets=u2" {
		t.Fatalf("multi=%v err=%v", multi, err)
	}
	if _, err := appleProfileBuildSettings([]installedAppleProfile{{"com.a.b-c", "u1"}, {"com.a.b.c", "u2"}}); err == nil {
		t.Fatal("ambiguous bundle IDs accepted")
	}
	var options struct {
		Profiles map[string]string `plist:"provisioningProfiles"`
	}
	body := exportOptionsForProfiles("TEAM123", []installedAppleProfile{{testAppID, "u1"}, {testWidgetID, "u2"}})
	if _, err := plist.Unmarshal([]byte(body), &options); err != nil || len(options.Profiles) != 2 || options.Profiles[testWidgetID] != "u2" {
		t.Fatalf("options=%+v err=%v", options, err)
	}
}

func TestMultiTargetJobNeedsACurrentRunner(t *testing.T) {
	for _, supported := range []bool{false, true} {
		cfg := cloudBuildConfig{}
		server := newRunnerHealthServer(t, supported)
		cfg.RunnerURL = server
		cfg.instanceToken = strings.Repeat("t", 32)
		cfg.InstanceID = 1
		err := requireRunnerFeature(t.Context(), cfg, runnerFeatureEmbeddedProfiles)
		if supported != (err == nil) {
			t.Fatalf("supported=%v err=%v", supported, err)
		}
	}
}

// Set APTEVA_TEST_SIGNED_IPA to a signed IPA to check it with the real tools.
func TestVerifyRealSignedIPA(t *testing.T) {
	ipa := os.Getenv("APTEVA_TEST_SIGNED_IPA")
	if ipa == "" {
		t.Skip("no signed IPA")
	}
	if _, err := exec.LookPath("codesign"); err != nil {
		t.Skip("codesign unavailable")
	}
	var profiles []installedAppleProfile
	var targets []appleSignedTarget
	for _, pair := range strings.Split(os.Getenv("APTEVA_TEST_SIGNED_PROFILES"), ",") {
		id, uuid, _ := strings.Cut(pair, "=")
		profiles = append(profiles, installedAppleProfile{id, uuid})
		targets = append(targets, appleSignedTarget{Name: id, BundleID: id})
	}
	bundles, err := verifySignedIPA(t.Context(), ipa, t.TempDir(), profiles, targets, os.Stderr)
	if err != nil || len(bundles) != len(profiles) {
		t.Fatalf("bundles=%+v err=%v", bundles, err)
	}
	last := len(targets) - 1
	if _, err := verifySignedIPA(t.Context(), ipa, t.TempDir(), profiles[:last], targets[:last], os.Stderr); err == nil {
		t.Fatal("accepted a part without a managed profile")
	}
	missing := append(append([]appleSignedTarget{}, targets...), appleSignedTarget{Name: "Gone", BundleID: "com.example.gone"})
	if _, err := verifySignedIPA(t.Context(), ipa, t.TempDir(), profiles, missing, os.Stderr); err == nil || !strings.Contains(err.Error(), "not inside") {
		t.Fatalf("missing part: %v", err)
	}
	targets[last].Entitlements = map[string]any{entitlementAppGroups: []any{"group.lost"}}
	if _, err := verifySignedIPA(t.Context(), ipa, t.TempDir(), profiles, targets, os.Stderr); err == nil || !strings.Contains(err.Error(), "lost entitlement") {
		t.Fatalf("lost entitlement: %v", err)
	}
}

func newRunnerHealthServer(t *testing.T, supported bool) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body := map[string]any{"ok": true, "version": "0.35.2"}
		if supported {
			body["features"] = []string{runnerFeatureEmbeddedProfiles}
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}
