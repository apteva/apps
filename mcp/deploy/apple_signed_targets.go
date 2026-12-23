package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
	"howett.net/plist"
)

// signedTargetConfig is one entry of target_config_json.signed_targets. It
// replaces detection when a project computes its bundle IDs in ways Deploy
// cannot read from the source.
type signedTargetConfig struct {
	Name         string `json:"name,omitempty"`
	BundleID     string `json:"bundle_id"`
	Entitlements string `json:"entitlements,omitempty"`
}

// appleSignedTarget is a part of an iOS app that needs its own profile: the
// app itself, an extension, a Watch app or an App Clip.
type appleSignedTarget struct {
	Name         string
	BundleID     string
	Entitlements map[string]any
}

type xcodeTarget struct {
	name         string
	productType  string
	platform     string
	settings     []map[string]string // Target settings first, then the project's.
	dependencies []string
	entitlements map[string]any // Declared inline by XcodeGen.
	baseDir      string
}

const signedTargetsHint = "list every signed part in target_config_json.signed_targets as {name, bundle_id, entitlements}"

// detectAppleSignedTargets returns the main app first, then every embedded part
// by bundle ID. It returns nothing when the main app cannot be identified, and
// an error only when the app has embedded parts that cannot be described.
func detectAppleSignedTargets(root string, cfg mobileTargetConfig) ([]appleSignedTarget, error) {
	mainID := strings.TrimSpace(cfg.BundleID)
	if mainID == "" {
		return nil, nil
	}
	if len(cfg.SignedTargets) > 0 {
		return configuredAppleSignedTargets(root, cfg)
	}
	targets := readXcodeTargets(root, cfg)
	main := mainXcodeTarget(targets, mainID, cfg.Scheme)
	if main == nil {
		return nil, nil
	}
	var keys []string
	seen := map[*xcodeTarget]bool{main: true}
	var visit func(*xcodeTarget)
	visit = func(target *xcodeTarget) {
		for _, key := range target.dependencies {
			child := targets[key]
			if child == nil || seen[child] || !isEmbeddedAppleProduct(child) {
				continue
			}
			seen[child] = true
			keys = append(keys, key)
			visit(child)
		}
	}
	visit(main)

	entitlements, err := main.readEntitlements(root)
	if len(keys) == 0 {
		// One signed target: problems here surface in Xcode, as they always have.
		return []appleSignedTarget{{Name: main.name, BundleID: mainID, Entitlements: entitlements}}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []appleSignedTarget{{Name: main.name, BundleID: mainID, Entitlements: entitlements}}
	for _, key := range keys {
		target := targets[key]
		id, ok := target.setting("PRODUCT_BUNDLE_IDENTIFIER")
		if !ok {
			return nil, fmt.Errorf("cannot read the bundle ID of signed target %q; %s", target.name, signedTargetsHint)
		}
		entitlements, err := target.readEntitlements(root)
		if err != nil {
			return nil, err
		}
		out = append(out, appleSignedTarget{Name: target.name, BundleID: id, Entitlements: entitlements})
	}
	return orderAppleSignedTargets(out)
}

func configuredAppleSignedTargets(root string, cfg mobileTargetConfig) ([]appleSignedTarget, error) {
	mainID := strings.TrimSpace(cfg.BundleID)
	var main *appleSignedTarget
	var rest []appleSignedTarget
	for _, item := range cfg.SignedTargets {
		target := appleSignedTarget{Name: strings.TrimSpace(item.Name), BundleID: strings.TrimSpace(item.BundleID)}
		if target.BundleID == "" {
			return nil, errors.New("target_config_json.signed_targets entries require bundle_id")
		}
		if target.Name == "" {
			target.Name = target.BundleID
		}
		if path := strings.TrimSpace(item.Entitlements); path != "" {
			document, err := readEntitlementsFile(root, iosPlistReference{baseDir: root, value: path})
			if err != nil {
				return nil, fmt.Errorf("signed target %q: %w", target.Name, err)
			}
			target.Entitlements = document
		}
		if target.BundleID == mainID && main == nil {
			main = &target
			continue
		}
		rest = append(rest, target)
	}
	if main == nil {
		return nil, fmt.Errorf("target_config_json.signed_targets must include the main app %s", mainID)
	}
	return orderAppleSignedTargets(append([]appleSignedTarget{*main}, rest...))
}

func orderAppleSignedTargets(targets []appleSignedTarget) ([]appleSignedTarget, error) {
	mainID := targets[0].BundleID
	seen := map[string]bool{mainID: true}
	for _, target := range targets[1:] {
		if seen[target.BundleID] {
			return nil, fmt.Errorf("two signed targets use bundle ID %s", target.BundleID)
		}
		if !strings.HasPrefix(target.BundleID, mainID+".") {
			return nil, fmt.Errorf("signed target %q uses bundle ID %s, but Apple requires it to start with %s.", target.Name, target.BundleID, mainID)
		}
		seen[target.BundleID] = true
	}
	rest := targets[1:]
	sort.Slice(rest, func(i, j int) bool { return rest[i].BundleID < rest[j].BundleID })
	return targets, nil
}

// readXcodeTargets reads what the Mac builder will build: an Xcode project from
// the source, or project.yml when XcodeGen has to generate one.
func readXcodeTargets(root string, cfg mobileTargetConfig) map[string]*xcodeTarget {
	configuration := defaultStr(strings.TrimSpace(cfg.Configuration), "Release")
	if exists(filepath.Join(root, "project.yml")) && !hasXcodeContainer(root) {
		return readXcodeGenTargets(root, configuration)
	}
	var projects []string
	if path := strings.TrimSpace(cfg.ProjectPath); path != "" && !filepath.IsAbs(path) {
		projects = append(projects, filepath.Join(root, path, "project.pbxproj"))
	} else {
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if info.IsDir() && path != root && shouldSkipIOSGeneratedDir(info.Name()) {
				return filepath.SkipDir
			}
			if info.Name() == "project.pbxproj" && info.Mode().IsRegular() {
				projects = append(projects, path)
			}
			return nil
		})
	}
	targets := map[string]*xcodeTarget{}
	for _, path := range projects {
		readPBXTargets(root, path, configuration, targets)
	}
	return targets
}

func readPBXTargets(root, path, configuration string, out map[string]*xcodeTarget) {
	rootReal, rootErr := filepath.EvalSymlinks(root)
	real, err := filepath.EvalSymlinks(path)
	if rootErr != nil || err != nil || !pathWithinRoot(rootReal, real) {
		return
	}
	body, err := os.ReadFile(real)
	if err != nil {
		return
	}
	var raw struct {
		RootObject string                    `plist:"rootObject"`
		Objects    map[string]map[string]any `plist:"objects"`
	}
	if _, err := plist.Unmarshal(body, &raw); err != nil {
		return
	}
	str := func(object map[string]any, key string) string {
		value, _ := object[key].(string)
		return value
	}
	list := func(object map[string]any, key string) []string {
		items, _ := object[key].([]any)
		var values []string
		for _, item := range items {
			if value, ok := item.(string); ok {
				values = append(values, value)
			}
		}
		return values
	}
	settings := func(listID string) map[string]string {
		for _, id := range list(raw.Objects[listID], "buildConfigurations") {
			object := raw.Objects[id]
			if str(object, "name") != configuration {
				continue
			}
			values, _ := object["buildSettings"].(map[string]any)
			return stringSettings(values)
		}
		return nil
	}
	project := settings(str(raw.Objects[raw.RootObject], "buildConfigurationList"))
	for id, object := range raw.Objects {
		if str(object, "isa") != "PBXNativeTarget" {
			continue
		}
		target := &xcodeTarget{
			name:        str(object, "name"),
			productType: strings.TrimPrefix(str(object, "productType"), "com.apple.product-type."),
			settings:    []map[string]string{settings(str(object, "buildConfigurationList")), project},
			baseDir:     filepath.Dir(filepath.Dir(path)),
		}
		for _, dependency := range list(object, "dependencies") {
			if key := str(raw.Objects[dependency], "target"); key != "" {
				target.dependencies = append(target.dependencies, path+"\n"+key)
			}
		}
		if sdk, _ := target.setting("SDKROOT"); strings.HasPrefix(sdk, "watch") {
			target.platform = "watchos"
		}
		out[path+"\n"+id] = target
	}
}

func stringSettings(values map[string]any) map[string]string {
	out := make(map[string]string, len(values))
	for key, value := range values {
		switch typed := value.(type) {
		case nil:
		case []any:
			parts := make([]string, 0, len(typed))
			for _, part := range typed {
				parts = append(parts, fmt.Sprint(part))
			}
			out[key] = strings.Join(parts, " ")
		default:
			out[key] = fmt.Sprint(typed)
		}
	}
	return out
}

func readXcodeGenTargets(root, configuration string) map[string]*xcodeTarget {
	body, err := os.ReadFile(filepath.Join(root, "project.yml"))
	if err != nil {
		return nil
	}
	var document struct {
		Options struct {
			BundleIDPrefix string `yaml:"bundleIdPrefix"`
		} `yaml:"options"`
		Settings      map[string]any            `yaml:"settings"`
		SettingGroups map[string]map[string]any `yaml:"settingGroups"`
		Targets       map[string]struct {
			Type         string           `yaml:"type"`
			Platform     any              `yaml:"platform"`
			Settings     map[string]any   `yaml:"settings"`
			Dependencies []map[string]any `yaml:"dependencies"`
			Entitlements struct {
				Path       string         `yaml:"path"`
				Properties map[string]any `yaml:"properties"`
			} `yaml:"entitlements"`
		} `yaml:"targets"`
	}
	if yaml.Unmarshal(body, &document) != nil {
		return nil
	}
	var flatten func(map[string]any, map[string]string, int)
	flatten = func(settings map[string]any, out map[string]string, depth int) {
		if depth > 8 {
			return
		}
		grouped := false
		if groups, ok := settings["groups"].([]any); ok {
			grouped = true
			for _, name := range groups {
				flatten(document.SettingGroups[fmt.Sprint(name)], out, depth+1)
			}
		}
		if base, ok := settings["base"].(map[string]any); ok {
			grouped = true
			for key, value := range stringSettings(base) {
				out[key] = value
			}
		}
		if configs, ok := settings["configs"].(map[string]any); ok {
			grouped = true
			for name, values := range configs {
				if typed, ok := values.(map[string]any); ok && strings.EqualFold(name, configuration) {
					flatten(typed, out, depth+1)
				}
			}
		}
		if !grouped {
			for key, value := range stringSettings(settings) {
				out[key] = value
			}
		}
	}
	project := map[string]string{}
	flatten(document.Settings, project, 0)
	targets := map[string]*xcodeTarget{}
	for name, item := range document.Targets {
		settings := map[string]string{}
		if prefix := strings.TrimSpace(document.Options.BundleIDPrefix); prefix != "" {
			settings["PRODUCT_BUNDLE_IDENTIFIER"] = prefix + "." + appleIdentifierPart(name)
		}
		flatten(item.Settings, settings, 0)
		if item.Entitlements.Path != "" {
			settings["CODE_SIGN_ENTITLEMENTS"] = item.Entitlements.Path
		}
		target := &xcodeTarget{
			name: name, productType: strings.TrimPrefix(item.Type, "com.apple.product-type."),
			platform: strings.ToLower(fmt.Sprint(item.Platform)),
			settings: []map[string]string{settings, project}, baseDir: root,
			entitlements: item.Entitlements.Properties,
		}
		for _, dependency := range item.Dependencies {
			if embed, ok := dependency["embed"].(bool); ok && !embed {
				continue
			}
			if key, ok := dependency["target"].(string); ok {
				target.dependencies = append(target.dependencies, key)
			}
		}
		targets[name] = target
	}
	return targets
}

func isEmbeddedAppleProduct(target *xcodeTarget) bool {
	kind := target.productType
	switch {
	case strings.HasPrefix(kind, "app-extension"), strings.HasPrefix(kind, "extensionkit-extension"),
		strings.HasPrefix(kind, "watchkit"), strings.HasPrefix(kind, "application.watchapp"),
		kind == "application.on-demand-install-capable":
		return true
	default:
		return kind == "application" && target.platform == "watchos"
	}
}

func mainXcodeTarget(targets map[string]*xcodeTarget, bundleID, scheme string) *xcodeTarget {
	var matches, unresolved []*xcodeTarget
	for _, target := range targets {
		if !strings.HasPrefix(target.productType, "application") || isEmbeddedAppleProduct(target) {
			continue
		}
		id, ok := target.setting("PRODUCT_BUNDLE_IDENTIFIER")
		switch {
		case !ok:
			unresolved = append(unresolved, target)
		case id == bundleID:
			matches = append(matches, target)
		}
	}
	if len(matches) == 0 {
		// An xcconfig or template can hold the app's ID. One candidate is enough.
		if len(unresolved) == 1 {
			return unresolved[0]
		}
		return nil
	}
	sort.Slice(matches, func(i, j int) bool {
		if left, right := matches[i].name == scheme, matches[j].name == scheme; left != right {
			return left
		}
		return matches[i].name < matches[j].name
	})
	return matches[0]
}

var xcodeVariablePattern = regexp.MustCompile(`\$[({]([A-Za-z0-9_]+)(?::([A-Za-z0-9_]+))?[)}]`)

func (t *xcodeTarget) setting(key string) (string, bool) {
	return t.lookupSetting(key, 0)
}

func (t *xcodeTarget) lookupSetting(key string, depth int) (string, bool) {
	if depth > 16 {
		return "", false
	}
	for _, values := range t.settings {
		value, ok := values[key+"[sdk=iphoneos*]"]
		if !ok {
			value, ok = values[key]
		}
		if !ok || strings.TrimSpace(value) == "$(inherited)" {
			continue
		}
		return t.expand(strings.Trim(strings.TrimSpace(value), `"`), depth+1)
	}
	switch key {
	case "TARGET_NAME":
		return t.name, true
	case "PRODUCT_NAME":
		return t.lookupSetting("TARGET_NAME", depth+1)
	case "SRCROOT", "SOURCE_ROOT", "PROJECT_DIR":
		return t.baseDir, true
	}
	return "", false
}

func (t *xcodeTarget) expand(value string, depth int) (string, bool) {
	resolved := true
	value = xcodeVariablePattern.ReplaceAllStringFunc(value, func(match string) string {
		parts := xcodeVariablePattern.FindStringSubmatch(match)
		found, ok := t.lookupSetting(parts[1], depth+1)
		if !ok {
			resolved = false
			return match
		}
		switch parts[2] {
		case "":
		case "rfc1034identifier":
			found = appleIdentifierPart(found)
		case "c99extidentifier":
			found = c99Identifier(found)
		case "lower":
			found = strings.ToLower(found)
		default:
			resolved = false
		}
		return found
	})
	return value, resolved && value != "" && !strings.Contains(value, "$(") && !strings.Contains(value, "${")
}

func replaceOutside(value string, keep func(rune) bool, with rune) string {
	return strings.Map(func(r rune) rune {
		if keep(r) {
			return r
		}
		return with
	}, value)
}

func isASCIIAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func appleIdentifierPart(value string) string {
	return replaceOutside(value, func(r rune) bool { return isASCIIAlnum(r) || r == '.' || r == '-' }, '-')
}

// c99Identifier matches Xcode's :c99extidentifier operator for bundle IDs.
func c99Identifier(value string) string {
	return replaceOutside(value, func(r rune) bool { return isASCIIAlnum(r) || r == '_' }, '_')
}

func (t *xcodeTarget) readEntitlements(root string) (map[string]any, error) {
	if len(t.entitlements) > 0 {
		return t.entitlements, nil // XcodeGen writes these over the file.
	}
	declared := false
	for _, values := range t.settings {
		for _, key := range []string{"CODE_SIGN_ENTITLEMENTS", "CODE_SIGN_ENTITLEMENTS[sdk=iphoneos*]"} {
			declared = declared || strings.TrimSpace(values[key]) != ""
		}
	}
	if !declared {
		return nil, nil
	}
	path, ok := t.setting("CODE_SIGN_ENTITLEMENTS")
	if !ok {
		return nil, fmt.Errorf("cannot read the entitlements path of signed target %q; %s", t.name, signedTargetsHint)
	}
	document, err := readEntitlementsFile(root, iosPlistReference{baseDir: t.baseDir, value: path})
	if err != nil {
		return nil, fmt.Errorf("signed target %q: %w", t.name, err)
	}
	return document, nil
}

func readEntitlementsFile(root string, reference iosPlistReference) (map[string]any, error) {
	paths, err := resolveIOSProjectFiles(root, []iosPlistReference{reference}, "CODE_SIGN_ENTITLEMENTS")
	if err != nil {
		return nil, err
	}
	if len(paths) != 1 {
		return nil, fmt.Errorf("entitlements file %s is not in the source", reference.value)
	}
	body, err := os.ReadFile(paths[0])
	if err != nil {
		return nil, err
	}
	var document map[string]any
	if _, err := plist.Unmarshal(body, &document); err != nil {
		return nil, fmt.Errorf("parse entitlements %s: %w", reference.value, err)
	}
	return document, nil
}
