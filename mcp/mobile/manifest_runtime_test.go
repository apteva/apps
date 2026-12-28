package main

import (
	"testing"

	sdk "github.com/apteva/app-sdk"
)

// The native deployment backend refuses manifests with storage mounts, and
// the server cannot move installs that declare them. Mobile keeps its files
// in the app data directory, so it must not declare one.
func TestManifestDeclaresNoStorageMount(t *testing.T) {
	m, err := sdk.ParseManifest(manifestBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Runtime.Storage) != 0 {
		t.Fatalf("runtime.storage must be empty, got %d entries", len(m.Runtime.Storage))
	}
	if m.Runtime.Kind != "source" || m.Runtime.Image != "" {
		t.Fatalf("runtime must be a source build without an image, got kind=%q", m.Runtime.Kind)
	}
}

func TestMobileReleaseSourceMatchesVersion(t *testing.T) {
	m, err := sdk.ParseManifest(manifestBytes)
	if err != nil {
		t.Fatal(err)
	}
	if m.Runtime.Source == nil || m.Runtime.Source.Ref != "mobile/v"+m.Version {
		t.Fatalf("Mobile %s must install from its matching release tag", m.Version)
	}
}
