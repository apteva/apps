package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"howett.net/plist"
)

func TestAppleRunnerManagedProfile(t *testing.T) {
	const id = "A3C52A30-1234-4CC5-A224-891BB65CC158"
	cert := []byte("test certificate")
	p := map[string]any{
		"TeamIdentifier":        []string{"TEAM"},
		"UUID":                  id,
		"DeveloperCertificates": [][]byte{cert},
		"Entitlements":          map[string]string{"application-identifier": "PREFIX.com.example.app"},
	}
	encode := func() []byte {
		b, err := plist.Marshal(p, plist.XMLFormat)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cfg := mobileTargetConfig{BundleID: "com.example.app"}
	uuid, err := validateSigningProfile(encode(), cert, &cfg)
	if err != nil || uuid != strings.ToLower(id) || cfg.TeamID != "TEAM" {
		t.Fatalf("profile %q: %v", uuid, err)
	}
	var options struct {
		Style    string            `plist:"signingStyle"`
		Profiles map[string]string `plist:"provisioningProfiles"`
	}
	if _, err = plist.Unmarshal([]byte(exportOptionsPlist(cfg.TeamID, cfg.BundleID, uuid)), &options); err != nil || options.Style != "manual" || options.Profiles[cfg.BundleID] != uuid {
		t.Fatalf("export options %+v: %v", options, err)
	}
	if !strings.Contains(exportOptionsPlist("", "", ""), "<string>automatic</string>") {
		t.Fatal("unmanaged export lost automatic signing")
	}
	if _, err = validateSigningProfile(encode(), []byte("another cert"), &cfg); err == nil {
		t.Fatal("wrong certificate accepted")
	}
	for _, bad := range []mobileTargetConfig{{BundleID: "com.example.other"}, {BundleID: cfg.BundleID, TeamID: "OTHER"}} {
		if _, err = validateSigningProfile(encode(), cert, &bad); err == nil {
			t.Fatal("accepted mismatched profile")
		}
	}
	p["UUID"] = "../profile"
	if _, err = validateSigningProfile(encode(), cert, &cfg); err == nil {
		t.Fatal("accepted invalid profile UUID")
	}
}
func TestAppleRunnerProfileCleanup(t *testing.T) {
	root := t.TempDir()
	name := "test.mobileprovision"
	profile := []byte("profile")
	old := filepath.Join(root, "Library/MobileDevice/Provisioning Profiles", name)
	modern := filepath.Join(root, "Library/Developer/Xcode/UserData/Provisioning Profiles", name)
	if err := os.MkdirAll(filepath.Dir(old), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, profile, 0600); err != nil {
		t.Fatal(err)
	}
	clean, err := installSigningProfile(root, name, profile)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(modern); err != nil || string(b) != "profile" {
		t.Fatal("Xcode profile unavailable", err)
	}
	clean()
	if _, err := os.Stat(modern); !os.IsNotExist(err) {
		t.Fatal("temporary profile leaked")
	}
	clean, err = installSigningProfile(root, name, []byte("other"))
	clean()
	if err == nil {
		t.Fatal("replaced existing profile")
	}
	if b, err := os.ReadFile(old); err != nil || string(b) != "profile" {
		t.Fatal("existing profile changed")
	}
	if _, err := os.Stat(modern); !os.IsNotExist(err) {
		t.Fatal("partial installation left behind")
	}
	chains := parseSecurityKeychainList([]byte("    \"/Users/Test User/keychain\"\n    \"/tmp/second\"\n"))
	if len(chains) != 2 || chains[0] != "/Users/Test User/keychain" {
		t.Fatalf("keychain paths %v", chains)
	}
}
func TestAppleRunnerDeliveryReceipt(t *testing.T) {
	for _, s := range []string{`{"delivery-id":"abc"}`, "notice\n{\n \"result\":{\"deliveryId\":\"abc\"}\n}\nextra"} {
		if got := appleDeliveryID([]byte(s)); got != "abc" {
			t.Errorf("receipt %q", got)
		}
	}
	if appleDeliveryID([]byte(`{"status":"success"}`)) != "" {
		t.Fatal("missing receipt accepted")
	}
}
