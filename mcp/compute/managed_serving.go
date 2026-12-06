package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

type managedServing struct {
	Port       int    `json:"port"`
	HealthPort int    `json:"health_port"`
	HealthPath string `json:"health_path"`
	Operation  string `json:"operation"`
}

type managedArtifact struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

var (
	directOperationName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	workerConfigKey     = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	artifactDigest      = regexp.MustCompile(`^[a-f0-9]{64}$`)
	healthPath          = regexp.MustCompile(`^/[A-Za-z0-9._/-]{0,255}$`)
)

func normalizeManagedMode(spec *managedSpec, policy managedPolicy) error {
	if spec.MinWorkers != 0 {
		return errors.New("managed targets require min_workers=0")
	}
	// Both flags describe mandatory behavior. Keep the v0.6 queue hash.
	spec.ZeroIdleCost = false
	switch spec.Mode {
	case "", "queue":
		spec.Mode = ""
		if spec.Serving != nil || len(spec.Config) > 0 || len(spec.Artifacts) > 0 || spec.FlashBoot {
			return errors.New("serving, artifacts, config and flashboot require direct mode")
		}
		return nil
	case "direct":
	default:
		return errors.New("managed RunPod mode must be queue or direct")
	}
	serving := spec.Serving
	if serving == nil || !directOperationName.MatchString(serving.Operation) || !slices.Contains(policy.DirectOperations, serving.Operation) {
		return errors.New("managed direct targets require an approved integration operation")
	}
	if serving.HealthPort == 0 {
		serving.HealthPort = serving.Port
	}
	if serving.HealthPath == "" {
		serving.HealthPath = "/ping"
	}
	if serving.Port < 1 || serving.Port > 65535 || serving.HealthPort < 1 || serving.HealthPort > 65535 ||
		!healthPath.MatchString(serving.HealthPath) || path.Clean(serving.HealthPath) != serving.HealthPath {
		return errors.New("managed direct targets require valid serving and health ports and a canonical health path")
	}
	if len(spec.Config) > 16 || len(spec.Artifacts) > 8 {
		return errors.New("too many worker settings or artifacts")
	}
	for name, value := range spec.Config {
		if !workerConfigKey.MatchString(name) || !slices.Contains(policy.ConfigKeys, name) ||
			name == "PORT" || name == "PORT_HEALTH" || name == "HEALTH_CHECK_PATH" ||
			strings.HasPrefix(name, "APTEVA_") || strings.HasPrefix(name, "RUNPOD_") ||
			len(value) > 1024 || strings.ContainsAny(value, "\x00\r\n") {
			return errors.New("worker config requires approved non-secret keys and single-line values")
		}
	}
	for name, artifact := range spec.Artifacts {
		if !targetNamePattern.MatchString(name) || !artifactDigest.MatchString(artifact.SHA256) ||
			!approvedArtifactURL(artifact.URL, policy.ArtifactPrefixes) {
			return errors.New("artifacts require an approved HTTPS URL and pinned SHA-256 digest")
		}
	}
	return nil
}

func approvedArtifactURL(raw string, prefixes []string) bool {
	uri, err := url.Parse(raw)
	if err != nil || uri.Scheme != "https" || uri.Hostname() == "" || uri.User != nil ||
		uri.RawPath != "" || uri.RawQuery != "" || uri.ForceQuery || uri.Fragment != "" ||
		strings.ContainsAny(raw, "%?#\\ \r\n\t") || path.Clean(uri.Path) != uri.Path {
		return false
	}
	for _, prefix := range prefixes {
		if strings.HasSuffix(prefix, "/") && strings.HasPrefix(raw, prefix) {
			return true
		}
	}
	return false
}

func (spec managedSpec) providerType() string {
	if spec.Mode == "direct" {
		return "LOAD_BALANCER"
	}
	return "QUEUE"
}

func (spec managedSpec) scaler() string {
	if spec.Mode == "direct" {
		return "REQUEST_COUNT"
	}
	return "QUEUE_DELAY"
}

func (spec managedSpec) servingEnvironment() map[string]string {
	env := make(map[string]string, len(spec.Config)+4)
	for key, value := range spec.Config {
		env[key] = value
	}
	env["PORT"] = strconv.Itoa(spec.Serving.Port)
	env["PORT_HEALTH"] = strconv.Itoa(spec.Serving.HealthPort)
	env["HEALTH_CHECK_PATH"] = spec.Serving.HealthPath
	if len(spec.Artifacts) > 0 {
		// Artifact metadata consists entirely of validated strings.
		encoded, _ := json.Marshal(spec.Artifacts)
		env["APTEVA_ARTIFACTS"] = string(encoded)
	}
	return env
}

func (spec managedSpec) servingPorts() []string {
	ports := []string{strconv.Itoa(spec.Serving.Port) + "/http"}
	if spec.Serving.HealthPort != spec.Serving.Port {
		ports = append(ports, strconv.Itoa(spec.Serving.HealthPort)+"/http")
	}
	slices.Sort(ports)
	return ports
}

func (spec managedSpec) flashBootMode() string {
	if spec.FlashBoot {
		return "FLASHBOOT"
	}
	return "OFF"
}

func verifyManagedCatalog(app *sdk.AppCtx, spec managedSpec) error {
	if err := verifyRunPodManagement(app, spec.Mode == "direct"); err != nil {
		return err
	}
	if spec.Mode == "direct" {
		return verifyRunPodDirectOperation(app, spec.Serving.Operation)
	}
	return nil
}
