package main

import (
	"bytes"
	"errors"
	"fmt"
	"howett.net/plist"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var signingProfileID = regexp.MustCompile("(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

func validateSigningProfile(decoded, certificate []byte, cfg *mobileTargetConfig) (string, error) {
	var p struct {
		UUID         string         `plist:"UUID"`
		Team         []string       `plist:"TeamIdentifier"`
		Certificates [][]byte       `plist:"DeveloperCertificates"`
		Entitlements map[string]any `plist:"Entitlements"`
	}
	if _, err := plist.Unmarshal(decoded, &p); err != nil || !signingProfileID.MatchString(p.UUID) {
		return "", errors.New("invalid Apple provisioning profile UUID")
	}
	matched := false
	for _, der := range p.Certificates {
		if bytes.Equal(der, certificate) {
			matched = true
			break
		}
	}
	if !matched {
		return "", errors.New("Apple profile does not include the managed signing certificate")
	}
	id, _ := p.Entitlements["application-identifier"].(string)
	if id == "" {
		id, _ = p.Entitlements["com.apple.application-identifier"].(string)
	}
	_, bundle, ok := strings.Cut(id, ".")
	if !ok || cfg.BundleID == "" || bundle != cfg.BundleID {
		return "", errors.New("Apple profile does not match the target bundle ID")
	}
	if len(p.Team) != 1 || p.Team[0] == "" || (cfg.TeamID != "" && cfg.TeamID != p.Team[0]) {
		return "", errors.New("Apple profile does not match the target team")
	}
	cfg.TeamID = p.Team[0]
	return strings.ToLower(p.UUID), nil
}

// Xcode 16+ and earlier versions search different locations. Never overwrite
// existing profiles, and remove only files created by this build.
func installSigningProfile(home, filename string, profile []byte) (func(), error) {
	var created []string
	cleanup := func() {
		for _, p := range created {
			if data, err := os.ReadFile(p); err == nil && bytes.Equal(data, profile) {
				_ = os.Remove(p)
			}
		}
	}
	for _, subdir := range []string{"Library/Developer/Xcode/UserData/Provisioning Profiles", "Library/MobileDevice/Provisioning Profiles"} {
		dir := filepath.Join(home, subdir)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return cleanup, err
		}
		p := filepath.Join(dir, filename)
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			data, readErr := os.ReadFile(p)
			if readErr != nil || !bytes.Equal(data, profile) {
				return cleanup, fmt.Errorf("different provisioning profile already installed as %s", filename)
			}
			continue
		}
		if err != nil {
			return cleanup, err
		}
		_, writeErr := f.Write(profile)
		closeErr := f.Close()
		if err = errors.Join(writeErr, closeErr); err != nil {
			_ = os.Remove(p)
			return cleanup, err
		}
		created = append(created, p)
	}
	return cleanup, nil
}
