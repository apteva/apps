package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

const (
	runpodExecutor = "runpod"
	// Older Compute releases must skip direct jobs during a rollback.
	runpodDirectExecutor = "runpod_direct"
	httpExecutor         = "http"
	instancesExecutor    = "instances"
)

var targetNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type invokeTarget struct {
	ProjectID          string   `json:"project_id"`
	Name               string   `json:"name"`
	Executor           string   `json:"executor"`
	Mode               string   `json:"mode"`
	AllowedApps        []string `json:"allowed_apps"`
	InFlightLimit      int      `json:"max_in_flight"`
	QueueTimeout       int      `json:"queue_timeout_s"`
	ConnectionID       int64    `json:"connection_id"`
	EndpointID         string   `json:"endpoint_id"`
	Origin             string   `json:"url"`
	Path               string   `json:"path"`
	CredentialRef      string   `json:"credential_ref"`
	InstancesInstallID int64    `json:"instances_install_id"`
	InstanceID         int64    `json:"instance_id"`
	TargetPort         int      `json:"target_port"`
	Operation          string   `json:"-"`
	ManagedID          int64    `json:"-"`
	ManagedRevision    string   `json:"-"`
	ManagedTimeout     int      `json:"-"`
}

func configuredInvokeTarget(app *sdk.AppCtx, project, name string) (*invokeTarget, error) {
	var targets []invokeTarget
	raw := strings.TrimSpace(app.Config()["targets"])
	if raw == "" {
		return nil, nil
	}
	if len(raw) > 65536 {
		return nil, errors.New("Compute target configuration exceeds 64 KiB")
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&targets); err != nil || !json.Valid([]byte(raw)) || len(targets) > 128 {
		return nil, errors.New("Compute targets must be a JSON array with at most 128 entries")
	}
	var selected *invokeTarget
	for _, target := range targets {
		if target.ProjectID == "" {
			target.ProjectID = app.CurrentProject()
		}
		if target.Name != name || target.ProjectID != project {
			continue
		}
		if selected != nil {
			return nil, errors.New("duplicate target in project configuration")
		}
		selected = &target
	}
	return selected, nil
}

func resolveInvokeTarget(app *sdk.AppCtx, caller *sdk.Caller, name string) (invokeTarget, error) {
	selected, err := configuredInvokeTarget(app, caller.ProjectID, name)
	if err != nil {
		return invokeTarget{}, err
	}
	if selected == nil {
		return resolveManagedInvocation(app.AppDB(), caller, name)
	}
	if !slices.Contains(selected.AllowedApps, caller.AppName) {
		return invokeTarget{}, errors.New("target is unavailable to this app in the current project")
	}
	if selected.InFlightLimit == 0 {
		selected.InFlightLimit = 1
	}
	if selected.QueueTimeout == 0 {
		selected.QueueTimeout = 600
	}
	if selected.InFlightLimit < 1 || selected.InFlightLimit > 64 || selected.QueueTimeout < 10 || selected.QueueTimeout > 86400 {
		return invokeTarget{}, errors.New("target max_in_flight must be 1–64 and queue_timeout_s must be 10–86400")
	}
	if err := validateTargetRoute(selected); err != nil {
		return invokeTarget{}, err
	}
	return *selected, nil
}

func validateTargetRoute(target *invokeTarget) error {
	switch target.Executor {
	case runpodExecutor:
		if target.ConnectionID <= 0 || !targetNamePattern.MatchString(target.EndpointID) || target.Origin != "" || target.Path != "" ||
			target.CredentialRef != "" || target.InstancesInstallID != 0 || target.InstanceID != 0 || target.TargetPort != 0 {
			return errors.New("RunPod targets require a connection ID and endpoint ID as their destination")
		}
		switch target.Mode {
		case "", "queue":
		case "direct":
			target.Executor = runpodDirectExecutor
		default:
			return errors.New("RunPod mode must be queue or direct")
		}
		return nil
	case httpExecutor, instancesExecutor:
		if target.Mode != "" {
			return errors.New("mode is available only on RunPod targets")
		}
		if target.ConnectionID != 0 || target.EndpointID != "" {
			return errors.New("HTTP and Instances targets use worker routing fields")
		}
		if target.Path == "" {
			target.Path = "/invoke"
		}
		if !strings.HasPrefix(target.Path, "/") || (path.Clean(target.Path) != target.Path && path.Clean(target.Path)+"/" != target.Path) || strings.HasPrefix(target.Path, "//") || strings.ContainsAny(target.Path, "?#%\\\r\n\t ") {
			return errors.New("worker path must be a canonical absolute path")
		}
		if target.CredentialRef != "" && !targetNamePattern.MatchString(target.CredentialRef) {
			return errors.New("invalid worker credential reference")
		}
	default:
		return errors.New("this target executor is unavailable")
	}
	if target.Executor == instancesExecutor {
		if target.Origin != "" || target.InstancesInstallID < 0 || target.InstanceID <= 0 || target.TargetPort < 1 || target.TargetPort > 65535 {
			return errors.New("Instances targets require an instance ID and target port between 1 and 65535")
		}
		return nil
	}
	if target.InstancesInstallID != 0 || target.InstanceID != 0 || target.TargetPort != 0 {
		return errors.New("HTTP targets use a worker URL and path")
	}
	origin, err := url.Parse(target.Origin)
	if err != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.Hostname() == "" || origin.User != nil ||
		(origin.Path != "" && origin.Path != "/") || origin.RawPath != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || strings.Contains(target.Origin, "#") {
		return errors.New("worker URL must be an HTTP(S) origin with no path, query, credentials, or fragment")
	}
	if target.CredentialRef != "" && origin.Scheme != "https" && !loopbackHost(origin.Hostname()) {
		return errors.New("worker credentials require HTTPS for non-loopback HTTP destinations")
	}
	target.Origin = origin.Scheme + "://" + origin.Host
	return nil
}

func loopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
}

func prepareInvokeTarget(app *sdk.AppCtx, project string, target *invokeTarget) error {
	switch target.Executor {
	case runpodExecutor, runpodDirectExecutor:
		if err := verifyRunPodBinding(app, project, target.ConnectionID); err != nil {
			return err
		}
		if target.Executor == runpodDirectExecutor {
			return verifyRunPodDirectOperation(app, target.Operation)
		}
		return nil
	case instancesExecutor:
		var chosen *sdk.BoundIntegration
		for _, item := range app.IntegrationsFor("instances") {
			if item.InstallID <= 0 {
				continue
			}
			if target.InstancesInstallID > 0 {
				if item.InstallID == target.InstancesInstallID {
					chosen = item
					break
				}
				continue
			}
			if chosen == nil || item.IsDefault {
				chosen = item
			}
		}
		if chosen == nil {
			return errors.New("target requires a bound Instances installation")
		}
		target.InstancesInstallID = chosen.InstallID
	}
	_, err := resolveWorkerCredential(app, project, target.CredentialRef)
	return err
}

func resolveWorkerCredential(app *sdk.AppCtx, project, reference string) (string, error) {
	if reference == "" {
		return "", nil
	}
	var projects map[string]map[string]string
	if err := json.Unmarshal([]byte(app.Config()["worker_credentials"]), &projects); err != nil {
		return "", errors.New("worker credential references must be configured as a project-scoped JSON object")
	}
	token := projects[project][reference]
	if token == "" || strings.ContainsAny(token, "\r\n\x00") {
		return "", errors.New("worker credential reference is unavailable in this project")
	}
	return token, nil
}
