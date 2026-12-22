package main

import (
	"archive/zip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	cloudBuildProtocolVersion            = "apteva.build/v1"
	mobileSigningArtifactContractVersion = "apteva.mobile-signing/v1"
	buildBackendLocal                    = "local"
	buildBackendRunner                   = "runner"
	buildBackendCodemagic                = "codemagic"
	buildBackendGitHubActions            = "github_actions"
	buildBackendBitrise                  = "bitrise"
	buildBackendAppcircle                = "appcircle"
	defaultCloudArtifactName             = "apteva-build"
	maxCloudArtifactBytes                = int64(2 << 30)
	cloudBuildPollLease                  = 2 * time.Minute
	cloudBuildPropagationWait            = 90 * time.Second
	cloudBuildMaxPollDelay               = time.Minute
)

type externalJobUnavailableError struct {
	Provider string
	JobID    string
	Reason   string
	NotFound bool
}

func (e *externalJobUnavailableError) Error() string {
	return fmt.Sprintf("%s job %s is unavailable: %s", e.Provider, e.JobID, e.Reason)
}

type cloudBuildConfig struct {
	ConnectionID        int64             `json:"connection_id,omitempty"`
	ProfileID           string            `json:"profile_id,omitempty"`
	ConfigurationID     string            `json:"configuration_id,omitempty"`
	CommitID            string            `json:"commit_id,omitempty"`
	BranchID            string            `json:"branch_id,omitempty"`
	Stack               string            `json:"stack,omitempty"`
	Owner               string            `json:"owner,omitempty"`
	Repo                string            `json:"repo,omitempty"`
	WorkflowID          string            `json:"workflow_id"`
	Ref                 string            `json:"ref,omitempty"`
	AppID               string            `json:"app_id,omitempty"`
	Branch              string            `json:"branch,omitempty"`
	Tag                 string            `json:"tag,omitempty"`
	InstanceType        string            `json:"instance_type,omitempty"`
	MachineClass        string            `json:"machine_class,omitempty"`
	XcodeVersion        string            `json:"xcode_version,omitempty"`
	SoftwareVersions    map[string]string `json:"software_versions,omitempty"`
	ArtifactName        string            `json:"artifact_name,omitempty"`
	ArtifactMode        string            `json:"artifact_mode,omitempty"`
	ArtifactFile        string            `json:"artifact_file,omitempty"`
	StoreChannel        string            `json:"store_channel,omitempty"`
	Preflight           string            `json:"preflight,omitempty"`
	ContractInput       string            `json:"contract_input,omitempty"`
	ContractInputs      bool              `json:"contract_inputs,omitempty"`
	Inputs              map[string]any    `json:"inputs,omitempty"`
	Variables           map[string]string `json:"variables,omitempty"`
	Groups              []string          `json:"groups,omitempty"`
	SourceMode          string            `json:"source_mode,omitempty"`
	SourceBaseURL       string            `json:"source_base_url,omitempty"`
	SourceURLTTLSeconds int               `json:"source_url_ttl_seconds,omitempty"`
	AdapterRepository   string            `json:"adapter_repository,omitempty"`
	InstanceID          int64             `json:"instance_id,omitempty"`
	instanceToken       string
	RunnerURL           string `json:"runner_url,omitempty"`
	RunnerTokenEnv      string `json:"runner_token_env,omitempty"`
}

type externalBuildJob struct {
	ID        string
	Status    string
	MetaJSON  string
	SourceSHA string
}

type externalBuildStatus struct {
	Status      string
	ProviderRaw json.RawMessage
	SourceSHA   string
	Error       string
}

type cloudArtifact struct {
	ArchiveEntry    string
	Name            string
	URL             string
	NeedsGitHubAuth bool
	Headers         map[string]string
	Archive         bool
	FileName        string
}

type cloudBuildBackend interface {
	Name() string
	Submit(context.Context, *sdk.BoundIntegration, cloudBuildConfig, *Deployment, *Build, *sourceCapsule) (*externalBuildJob, error)
	Inspect(context.Context, *sdk.BoundIntegration, cloudBuildConfig, *Build) (*externalBuildStatus, error)
	Cancel(context.Context, *sdk.BoundIntegration, cloudBuildConfig, *Build) error
	Artifact(context.Context, *sdk.BoundIntegration, cloudBuildConfig, *Build, *externalBuildStatus) (*cloudArtifact, error)
}

func normalizeBuildBackend(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", buildBackendLocal:
		return buildBackendLocal
	case "http_runner", "capsule_runner", buildBackendRunner:
		return buildBackendRunner
	case "github", "github-actions", buildBackendGitHubActions:
		return buildBackendGitHubActions
	case buildBackendCodemagic:
		return buildBackendCodemagic
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

func resolvedCodemagicInstanceType(cfg cloudBuildConfig) string {
	if value := strings.TrimSpace(cfg.InstanceType); value != "" {
		return value
	}
	if cfg.MachineClass == "performance" {
		return "mac_mini_m4"
	}
	return "mac_mini_m2"
}

func resolvedMachineClass(cfg cloudBuildConfig) string {
	if cfg.MachineClass != "" {
		return cfg.MachineClass
	}
	if strings.Contains(strings.ToLower(cfg.InstanceType), "m4") {
		return "performance"
	}
	return "standard"
}

func parseCloudBuildConfig(backend, raw string) (cloudBuildConfig, error) {
	var cfg cloudBuildConfig
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "{}"
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, fmt.Errorf("build_backend_config_json: %w", err)
	}
	if cfg.InstanceID < 0 || (cfg.InstanceID > 0 && normalizeBuildBackend(backend) != buildBackendRunner) {
		return cfg, errors.New("instance_id requires the runner backend and a positive host ID")
	}
	if cfg.ConnectionID < 0 {
		return cfg, errors.New("connection_id must be positive")
	}
	for name := range cfg.Variables {
		if managedSigningVariable(name) {
			return cfg, fmt.Errorf("%s is managed signing material; use deploy_mobile_signing_setup instead of variables", name)
		}
	}
	cfg.WorkflowID = strings.TrimSpace(cfg.WorkflowID)
	cfg.ArtifactName = strings.TrimSpace(cfg.ArtifactName)
	cfg.ArtifactMode = strings.ToLower(strings.TrimSpace(cfg.ArtifactMode))
	cfg.SourceMode = strings.ToLower(strings.TrimSpace(cfg.SourceMode))
	cfg.StoreChannel = strings.ToLower(strings.TrimSpace(cfg.StoreChannel))
	cfg.Preflight = strings.ToLower(strings.TrimSpace(cfg.Preflight))
	cfg.MachineClass = strings.ToLower(strings.TrimSpace(cfg.MachineClass))
	cfg.XcodeVersion = strings.TrimSpace(cfg.XcodeVersion)
	if cfg.MachineClass != "" && cfg.MachineClass != "standard" && cfg.MachineClass != "performance" {
		return cfg, errors.New("machine_class must be standard or performance")
	}
	if cfg.XcodeVersion != "" {
		if cfg.SoftwareVersions == nil {
			cfg.SoftwareVersions = map[string]string{}
		}
		if strings.TrimSpace(cfg.SoftwareVersions["xcode"]) == "" {
			cfg.SoftwareVersions["xcode"] = cfg.XcodeVersion
		}
	}
	if cfg.SourceMode == "" && normalizeBuildBackend(backend) == buildBackendRunner {
		cfg.SourceMode = "bundle"
	} else if cfg.SourceMode == "" {
		cfg.SourceMode = "repository"
	}
	if cfg.ArtifactName == "" {
		cfg.ArtifactName = defaultCloudArtifactName
	}
	if strings.ContainsAny(cfg.ArtifactName, "/\\\r\n") || cfg.ArtifactName == "." || cfg.ArtifactName == ".." {
		return cfg, errors.New("artifact_name must be a filename without directory components")
	}
	if cfg.SourceMode != "repository" && cfg.SourceMode != "bundle" {
		return cfg, errors.New("source_mode must be repository or bundle")
	}
	if cfg.Preflight != "" && cfg.Preflight != "strict" && cfg.Preflight != "off" {
		return cfg, errors.New("preflight must be strict or off")
	}
	switch cfg.ArtifactMode {
	case "", "bundle", "file", "store_upload", "none":
	default:
		return cfg, errors.New("artifact_mode must be bundle, file, store_upload, or none")
	}
	maxTTLSeconds := int(maxSourceCapsuleTTL / time.Second)
	if cfg.SourceURLTTLSeconds < 0 || cfg.SourceURLTTLSeconds > maxTTLSeconds {
		return cfg, fmt.Errorf("source_url_ttl_seconds must be 0 (default) or between 1 and %d", maxTTLSeconds)
	}
	switch normalizeBuildBackend(backend) {
	case buildBackendBitrise:
		if cfg.AppID == "" || cfg.WorkflowID == "" || (cfg.Branch == "" && cfg.Tag == "") {
			return cfg, errors.New("bitrise backend requires app_id (app slug), workflow_id, and branch or tag")
		}
		if cfg.Branch != "" && cfg.Tag != "" {
			return cfg, errors.New("bitrise backend accepts branch or tag, not both")
		}
	case buildBackendAppcircle:
		if cfg.ProfileID == "" || cfg.ConfigurationID == "" || cfg.WorkflowID == "" || (cfg.CommitID == "" && cfg.BranchID == "") {
			return cfg, errors.New("appcircle backend requires profile_id, configuration_id, workflow_id, and commit_id or branch_id")
		}
	case buildBackendRunner:
		if cfg.SourceMode != "bundle" {
			return cfg, errors.New("runner backend requires source_mode=bundle")
		}
		if cfg.InstanceID > 0 {
			if cfg.RunnerURL != "" || cfg.RunnerTokenEnv != "" || cfg.ConnectionID != 0 {
				return cfg, errors.New("instance_id cannot be combined with runner_url, runner_token_env or connection_id")
			}
			break
		}
		if err := validateRunnerBaseURL(cfg.RunnerURL); err != nil {
			return cfg, err
		}
		cfg.RunnerURL = strings.TrimRight(strings.TrimSpace(cfg.RunnerURL), "/")
		cfg.RunnerTokenEnv = strings.TrimSpace(cfg.RunnerTokenEnv)
		if cfg.RunnerTokenEnv == "" {
			cfg.RunnerTokenEnv = defaultRunnerTokenEnv
		}
	case buildBackendCodemagic:
		if strings.TrimSpace(cfg.AppID) == "" || cfg.WorkflowID == "" {
			return cfg, errors.New("codemagic backend requires app_id and workflow_id")
		}
		if strings.TrimSpace(cfg.Branch) == "" && strings.TrimSpace(cfg.Tag) == "" {
			return cfg, errors.New("codemagic backend requires branch or tag")
		}
		if cfg.Branch != "" && cfg.Tag != "" {
			return cfg, errors.New("codemagic backend accepts branch or tag, not both")
		}
	case buildBackendGitHubActions:
		if cfg.SourceMode == "bundle" && !cfg.ContractInputs && cfg.ContractInput == "" {
			return cfg, errors.New("github_actions source_mode=bundle requires contract_input or contract_inputs=true and matching workflow_dispatch inputs")
		}
		if strings.TrimSpace(cfg.Owner) == "" || strings.TrimSpace(cfg.Repo) == "" || cfg.WorkflowID == "" || strings.TrimSpace(cfg.Ref) == "" {
			return cfg, errors.New("github_actions backend requires owner, repo, workflow_id, and ref")
		}
	default:
		return cfg, fmt.Errorf("unsupported build_backend %q", backend)
	}
	return cfg, nil
}

func validateBuildBackendSelection(backend, raw string) error {
	backend = normalizeBuildBackend(backend)
	if backend == buildBackendLocal {
		if strings.TrimSpace(raw) == "" {
			return nil
		}
		var value map[string]any
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			return fmt.Errorf("build_backend_config_json: %w", err)
		}
		return nil
	}
	_, err := parseCloudBuildConfig(backend, raw)
	return err
}

func cloudBackendFor(name string) (cloudBuildBackend, error) {
	switch normalizeBuildBackend(name) {
	case buildBackendRunner:
		return runnerBuildBackend{}, nil
	case buildBackendCodemagic:
		return codemagicBuildBackend{}, nil
	case buildBackendGitHubActions:
		return githubActionsBuildBackend{}, nil
	case buildBackendBitrise:
		return bitriseBuildBackend{}, nil
	case buildBackendAppcircle:
		return appcircleBuildBackend{}, nil
	default:
		return nil, fmt.Errorf("unsupported build_backend %q", name)
	}
}

func cloudIntegrationFor(backend string) (*sdk.BoundIntegration, error) {
	return cloudIntegrationForConfig(backend, cloudBuildConfig{})
}

func cloudIntegrationForConfig(backend string, cfg cloudBuildConfig) (*sdk.BoundIntegration, error) {
	if normalizeBuildBackend(backend) == buildBackendRunner {
		return nil, nil
	}
	if globalCtx == nil {
		return nil, errors.New("platform unavailable")
	}
	wantSlug := map[string]string{
		buildBackendCodemagic:     "codemagic",
		buildBackendGitHubActions: "github",
		buildBackendBitrise:       "bitrise",
		buildBackendAppcircle:     "appcircle",
	}[normalizeBuildBackend(backend)]
	var selected *sdk.BoundIntegration
	for _, bound := range globalCtx.IntegrationsFor("cloud_build") {
		if bound != nil && bound.Kind == "integration" && bound.ConnectionID > 0 && bound.AppSlug == wantSlug {
			if cfg.ConnectionID > 0 {
				if bound.ConnectionID == cfg.ConnectionID {
					return bound, nil
				}
				continue
			}
			if selected != nil {
				return nil, fmt.Errorf("multiple %s connections are bound; select connection_id in build_backend_config_json", wantSlug)
			}
			selected = bound
		}
	}
	if selected != nil {
		return selected, nil
	}
	if cfg.ConnectionID > 0 {
		return nil, fmt.Errorf("connection_id %d is not a bound %s cloud_build connection", cfg.ConnectionID, wantSlug)
	}
	return nil, fmt.Errorf("no %s connection is bound to Deploy's cloud_build role", wantSlug)
}

func (a *App) submitCloudBuild(ctx context.Context, d *Deployment) (*Build, error) {
	return a.submitCloudBuildWithOptions(ctx, d, nil)
}

func (a *App) submitCloudBuildWithOptions(ctx context.Context, d *Deployment, releaseOpts *releaseOptions) (*Build, error) {
	frozen, freezeErr := freezeTargetConnections(d.TargetConfigJSON)
	if freezeErr != nil {
		return nil, freezeErr
	}
	copyD := *d
	copyD.TargetConfigJSON = frozen
	d = &copyD
	backendName := normalizeBuildBackend(d.BuildBackend)
	cfg, err := parseCloudBuildConfig(backendName, d.BuildBackendJSON)
	if err != nil {
		return nil, err
	}
	buildBackendJSON := d.BuildBackendJSON
	if releaseOpts != nil && isAppPlatform(d.TargetKind) {
		channel, channelErr := normalizeMobileChannel(d.TargetKind, releaseOpts.Channel)
		if channelErr != nil {
			return nil, channelErr
		}
		cfg.StoreChannel = channel
		body, marshalErr := json.Marshal(cfg)
		if marshalErr != nil {
			return nil, marshalErr
		}
		buildBackendJSON = string(body)
	}
	backend, err := cloudBackendFor(backendName)
	if err != nil {
		return nil, err
	}
	bound, err := cloudIntegrationForConfig(backendName, cfg)
	if err != nil {
		return nil, err
	}
	// Freeze the chosen connection so later binding changes cannot redirect a running job.
	if bound != nil {
		cfg.ConnectionID = bound.ConnectionID
		buildBackendJSON = mustJSON(cfg)
	}
	build, err := dbCreateBuildForEnvBackend(
		globalCtx.AppDB(), d.ID, d.EnvironmentID, d.Framework, d.BuildCmd,
		backendName, buildBackendJSON,
	)
	if err != nil {
		return nil, err
	}
	if releaseOpts != nil {
		if err := dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{"release_requested": true, "release_options_json": mustJSON(releaseOpts)}); err != nil {
			return nil, err
		}
	}
	if err = dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{"target_config_json": d.TargetConfigJSON}); err != nil {
		return nil, err
	}
	build.TargetConfigJSON = d.TargetConfigJSON
	d, err = a.prepareMobileBuildTarget(d, build)
	if err != nil {
		return a.failBuild(build, "prepare mobile version: "+err.Error()), nil
	}
	if err := validateMobileCloudContract(d, cfg); err != nil {
		return a.failBuild(build, "mobile build contract: "+err.Error()), nil
	}
	buildDir := filepath.Join(a.dataDir, "builds", strconv.FormatInt(build.ID, 10))
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		return a.failBuild(build, "mkdir: "+err.Error()), nil
	}
	logPath := filepath.Join(buildDir, "build.log")
	if err := appendCloudBuildLog(logPath, "preparing "+backendName+" build"); err != nil {
		return a.failBuild(build, "open log: "+err.Error()), nil
	}
	startedAt := nowUTC()
	_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{
		"status": "running", "started_at": startedAt, "log_path": logPath,
		"external_status": "not_submitted",
	})
	emit("deploy.build.started", map[string]any{
		"deployment_id": d.ID, "environment": d.EnvironmentName,
		"build_id": build.ID, "backend": backendName,
	})
	var capsule *sourceCapsule
	if cfg.SourceMode == "bundle" {
		_ = appendCloudBuildLog(logPath, "preparing signed source capsule")
		capsule, err = a.prepareSourceCapsule(ctx, d, build, cfg)
		if err != nil {
			return a.failBuild(build, "prepare source capsule: "+err.Error()), nil
		}
		_ = appendCloudBuildLog(logPath, fmt.Sprintf(
			"source capsule ready sha256=%s size=%d expires=%d",
			capsule.SHA256, capsule.Size, capsule.Expires,
		))
	}
	if err := dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{"status": "running", "external_status": "submitting"}); err != nil {
		return dbGetBuild(globalCtx.AppDB(), build.ID)
	}
	_ = appendCloudBuildLog(logPath, "submitting "+backendName+" build")
	if cfg.InstanceID > 0 {
		if err = a.connectInstanceRunner(ctx, &cfg, d.ProjectID, d.TargetKind); err != nil {
			return a.failBuild(build, fmt.Sprintf("connect runner instance %d: %v", cfg.InstanceID, err)), nil
		}
		_ = appendCloudBuildLog(logPath, fmt.Sprintf("connected to Instances host %d through private tunnel", cfg.InstanceID))
	}
	job, err := backend.Submit(ctx, bound, cfg, d, build, capsule)
	if err != nil {
		_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{"status": "running", "external_status": "submission_failed"})
		return a.failBuild(build, "submit "+backendName+": "+err.Error()), nil
	}
	fields := map[string]any{
		"external_job_id":           job.ID,
		"external_status":           defaultStr(job.Status, "queued"),
		"external_meta_json":        defaultStr(job.MetaJSON, "{}"),
		"external_submitted_at":     nowUTC(),
		"external_poll_attempts":    0,
		"external_next_poll_at":     startedAt,
		"external_poll_lease_until": "",
		"external_last_poll_error":  "",
	}
	if job.SourceSHA != "" && cfg.SourceMode != "bundle" {
		fields["source_sha"] = job.SourceSHA
	}
	fields["status"] = "running"
	if err := dbUpdateBuild(globalCtx.AppDB(), build.ID, fields); err != nil {
		// Submission may finish after cancellation. Keep the returned identity so
		// the durable cancellation worker can stop that exact remote job.
		fields["status"] = "cancelled"
		fields["external_status"] = "cancel_pending"
		_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, fields)
	}
	_ = appendCloudBuildLog(logPath, fmt.Sprintf("submitted job %s status=%s", job.ID, defaultStr(job.Status, "queued")))
	return dbGetBuild(globalCtx.AppDB(), build.ID)
}

func (a *App) syncPendingCloudBuilds(ctx context.Context) error {
	a.cloudBuildMu.Lock()
	defer a.cloudBuildMu.Unlock()
	defer func() {
		if time.Since(a.capsuleCleanupAt) < 10*time.Minute {
			return
		}
		a.capsuleCleanupAt = time.Now()
		if builds, err := dbListAllBuilds(globalCtx.AppDB()); err == nil {
			a.cleanupSourceCapsules(builds, time.Now())
		}
	}()
	builds, err := dbListPendingCloudBuilds(globalCtx.AppDB(), 100)
	if err != nil {
		return err
	}
	var firstErr error
	a.resumeBuildActions(ctx)
	for i := range builds {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now := time.Now().UTC()
		acquired, acquireErr := dbTryAcquireCloudBuildPoll(
			globalCtx.AppDB(), builds[i].ID, now.Format(time.RFC3339), now.Add(cloudBuildPollLease).Format(time.RFC3339),
		)
		if acquireErr != nil {
			if firstErr == nil {
				firstErr = acquireErr
			}
			continue
		}
		if !acquired {
			continue
		}
		if err := a.syncCloudBuild(ctx, &builds[i]); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (a *App) syncCloudBuild(ctx context.Context, build *Build) error {
	cfg, err := parseCloudBuildConfig(build.BuildBackend, build.BuildBackendJSON)
	if err != nil {
		a.failBuild(build, err.Error())
		return nil
	}
	backend, err := cloudBackendFor(build.BuildBackend)
	if err != nil {
		a.failBuild(build, err.Error())
		return nil
	}
	bound, err := cloudIntegrationForConfig(build.BuildBackend, cfg)
	if err != nil {
		a.scheduleCloudBuildPoll(build, err)
		return nil
	}
	if err = a.reconnectInstanceRunner(ctx, &cfg, build); err != nil {
		a.scheduleCloudBuildPoll(build, err)
		return nil
	}
	status, err := backend.Inspect(ctx, bound, cfg, build)
	if err != nil {
		_ = appendCloudBuildLog(build.LogPath, "status check failed: "+err.Error())
		var unavailable *externalJobUnavailableError
		if errors.As(err, &unavailable) {
			return a.handleUnavailableCloudJob(build, unavailable)
		}
		a.scheduleCloudBuildPoll(build, err)
		return nil
	}
	if status == nil {
		a.scheduleCloudBuildPoll(build, errors.New("cloud backend returned no status"))
		return nil
	}
	freshBuild, readErr := dbGetBuild(globalCtx.AppDB(), build.ID)
	if readErr != nil {
		return readErr
	}
	if freshBuild.Status != "running" && freshBuild.Status != "pending" {
		return nil
	}
	now := nowUTC()
	fields := map[string]any{
		"status":                    freshBuild.Status,
		"external_status":           status.Status,
		"external_poll_attempts":    build.ExternalPollAttempts + 1,
		"external_poll_lease_until": "",
		"external_last_poll_error":  "",
	}
	if build.ExternalVerifiedAt == "" {
		fields["external_verified_at"] = now
	}
	if len(status.ProviderRaw) > 0 {
		fields["external_meta_json"] = string(status.ProviderRaw)
	}
	if status.SourceSHA != "" && cfg.SourceMode != "bundle" {
		fields["source_sha"] = status.SourceSHA
	}
	if status.Status != build.ExternalStatus {
		_ = appendCloudBuildLog(build.LogPath, "status="+status.Status)
	}
	if status.Status == "succeeded" || status.Status == "failed" || status.Status == "cancelled" {
		saveInstanceLog(ctx, cfg, build)
	}
	switch status.Status {
	case "queued", "pending", "requested", "waiting", "initializing", "preparing", "fetching", "testing", "in_progress", "building", "publishing", "finishing", "running":
		fields["external_next_poll_at"] = nextCloudBuildPoll(build.ExternalPollAttempts + 1)
		_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, fields)
		return nil
	case "cancelled", "canceled":
		fields["status"] = "cancelled"
		fields["finished_at"] = nowUTC()
		fields["error"] = defaultStr(status.Error, "cloud build cancelled")
		fields["external_next_poll_at"] = ""
		_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, fields)
		dbSetMobileVersionStatus(globalCtx.AppDB(), build.ID, "failed")
		a.removeSourceCapsule(build.ID)
		emit("deploy.build.cancelled", map[string]any{
			"deployment_id": build.DeploymentID, "environment_id": build.EnvironmentID,
			"build_id": build.ID, "backend": build.BuildBackend,
		})
		return nil
	case "failed", "failure", "timed_out", "timeout", "action_required", "stale", "skipped", "neutral":
		fields["status"] = "failed"
		fields["finished_at"] = nowUTC()
		fields["error"] = defaultStr(status.Error, "cloud build "+status.Status)
		fields["external_next_poll_at"] = ""
		_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, fields)
		dbSetMobileVersionStatus(globalCtx.AppDB(), build.ID, "failed")
		a.removeSourceCapsule(build.ID)
		emit("deploy.build.failed", map[string]any{
			"deployment_id": build.DeploymentID, "environment_id": build.EnvironmentID,
			"build_id": build.ID, "backend": build.BuildBackend, "error": fields["error"],
		})
		return nil
	case "succeeded", "success", "finished", "completed":
		return a.finalizeCloudBuild(ctx, backend, bound, cfg, build, status)
	default:
		return a.handleUnavailableCloudJob(build, &externalJobUnavailableError{
			Provider: build.BuildBackend, JobID: build.ExternalJobID,
			Reason: fmt.Sprintf("provider returned unknown status %q", status.Status),
		})
	}
}

func (a *App) scheduleCloudBuildPoll(build *Build, pollErr error) {
	attempt := build.ExternalPollAttempts + 1
	fields := map[string]any{
		"external_poll_attempts":    attempt,
		"external_next_poll_at":     nextCloudBuildPoll(attempt),
		"external_poll_lease_until": "",
	}
	if pollErr != nil {
		fields["external_last_poll_error"] = pollErr.Error()
	}
	_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, fields)
}

func nextCloudBuildPoll(attempt int) string {
	return nextCloudBuildPollTime(attempt).Format(time.RFC3339)
}

func nextCloudBuildPollTime(attempt int) time.Time {
	if attempt < 1 {
		attempt = 1
	}
	delay := 5 * time.Second
	for i := 1; i < attempt && delay < cloudBuildMaxPollDelay; i++ {
		delay *= 2
	}
	if delay > cloudBuildMaxPollDelay {
		delay = cloudBuildMaxPollDelay
	}
	return time.Now().UTC().Add(delay)
}

func (a *App) handleUnavailableCloudJob(build *Build, unavailable *externalJobUnavailableError) error {
	submittedAt, ok := cloudBuildSubmissionTime(build)
	if ok && time.Since(submittedAt) < cloudBuildPropagationWait {
		attempt := build.ExternalPollAttempts + 1
		nextPoll := nextCloudBuildPollTime(attempt)
		deadline := submittedAt.Add(cloudBuildPropagationWait)
		if nextPoll.After(deadline) {
			nextPoll = deadline
		}
		_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{
			"status":                    "running",
			"external_status":           "propagating",
			"external_poll_attempts":    attempt,
			"external_next_poll_at":     nextPoll.UTC().Format(time.RFC3339),
			"external_poll_lease_until": "",
			"external_last_poll_error":  unavailable.Error(),
		})
		return nil
	}
	reason := fmt.Sprintf("%s returned build ID %s, but the job could not be retrieved: %s",
		providerDisplayName(unavailable.Provider), unavailable.JobID, unavailable.Reason)
	_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{
		"status": "failed", "finished_at": nowUTC(), "error": reason,
		"external_status":        "provider_job_unavailable",
		"external_poll_attempts": build.ExternalPollAttempts + 1,
		"external_next_poll_at":  "", "external_poll_lease_until": "",
		"external_last_poll_error": unavailable.Error(),
	})
	dbSetMobileVersionStatus(globalCtx.AppDB(), build.ID, "failed")
	a.removeSourceCapsule(build.ID)
	emit("deploy.build.failed", map[string]any{
		"deployment_id": build.DeploymentID, "environment_id": build.EnvironmentID,
		"build_id": build.ID, "backend": build.BuildBackend, "error": reason,
	})
	return nil
}

func cloudBuildSubmissionTime(build *Build) (time.Time, bool) {
	for _, value := range []string{build.ExternalSubmittedAt, build.StartedAt, build.CreatedAt} {
		value = strings.TrimSpace(value)
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
			if parsed, err := time.Parse(layout, value); err == nil {
				return parsed.UTC(), true
			}
		}
	}
	return time.Time{}, false
}

func providerDisplayName(provider string) string {
	switch normalizeBuildBackend(provider) {
	case buildBackendCodemagic:
		return "Codemagic"
	case buildBackendGitHubActions:
		return "GitHub Actions"
	case buildBackendBitrise:
		return "Bitrise"
	case buildBackendAppcircle:
		return "Appcircle"
	default:
		return provider
	}
}

func (a *App) finalizeCloudBuild(ctx context.Context, backend cloudBuildBackend, bound *sdk.BoundIntegration, cfg cloudBuildConfig, build *Build, status *externalBuildStatus) error {
	fresh, err := dbGetBuild(globalCtx.AppDB(), build.ID)
	if err != nil {
		return err
	}
	if fresh.Status != "running" && fresh.Status != "pending" {
		return nil
	}
	d, err := a.deploymentForBuild(build)
	if err != nil {
		return err
	}
	distDir := filepath.Join(a.dataDir, "builds", strconv.FormatInt(build.ID, 10), "dist")
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		a.failBuild(build, "create artifact directory: "+err.Error())
		return nil
	}
	mode := resolvedCloudArtifactMode(cfg, d)
	var manifestJSON string
	switch mode {
	case "store_upload":
		pipeline, err := pipelineConfig(build.TargetConfigJSON)
		if err != nil {
			a.failBuild(build, err.Error())
			return nil
		}
		manifest, err := externalStoreArtifactManifest(d, build)
		if err != nil {
			a.failBuild(build, err.Error())
			return nil
		}
		if cfg.InstanceID > 0 {
			var receipt runnerJobResponse
			if json.Unmarshal(status.ProviderRaw, &receipt) != nil || receipt.ID != build.ExternalJobID || receipt.DeliveryID == "" {
				a.failBuild(build, "runner did not return an Apple upload receipt")
				return nil
			}
			manifest.ExternalID = receipt.DeliveryID
		}
		if pipeline != nil {
			artifact, err := backend.Artifact(ctx, bound, cfg, build, status)
			if err != nil {
				a.failBuild(build, "collect uploaded artifact evidence: "+err.Error())
				return nil
			}
			if err = a.downloadAndStageCloudArtifact(bound, d, build, artifact, "file", distDir); err != nil {
				a.failBuild(build, err.Error())
				return nil
			}
			if err = a.verifyStagedCloudMobileArtifact(d, build, distDir); err != nil {
				a.failBuild(build, err.Error())
				return nil
			}
			returned, err := readArtifactManifestFile(filepath.Join(distDir, artifactManifestFilename))
			if err != nil {
				a.failBuild(build, err.Error())
				return nil
			}
			returned.Channel, returned.ExternalProvider, returned.ExternalID, returned.ExternalStatus = manifest.Channel, manifest.ExternalProvider, manifest.ExternalID, manifest.ExternalStatus
			manifest = returned
		}
		if err := writeArtifactManifest(distDir, manifest); err != nil {
			a.failBuild(build, err.Error())
			return nil
		}
		body, _ := json.Marshal(manifest)
		manifestJSON = string(body)
	case "bundle", "file":
		artifact, err := backend.Artifact(ctx, bound, cfg, build, status)
		if err != nil {
			a.failBuild(build, "collect cloud artifact: "+err.Error())
			return nil
		}
		if err := a.downloadAndStageCloudArtifact(bound, d, build, artifact, mode, distDir); err != nil {
			a.failBuild(build, "stage cloud artifact: "+err.Error())
			return nil
		}
		if err := a.verifyStagedCloudMobileArtifact(d, build, distDir); err != nil {
			a.failBuild(build, "verify cloud artifact: "+err.Error())
			return nil
		}
		if body, err := os.ReadFile(filepath.Join(distDir, artifactManifestFilename)); err == nil && json.Valid(body) {
			manifestJSON = string(body)
		}
	case "none":
		// A successful workflow may intentionally have no deployable output.
	default:
		a.failBuild(build, "unsupported cloud artifact_mode "+mode)
		return nil
	}
	size, _ := dirSize(distDir)
	finished := nowUTC()
	duration := elapsedBuildMs(build.StartedAt, finished)
	fields := map[string]any{
		"status": "succeeded", "finished_at": finished, "duration_ms": duration,
		"artifact_path": distDir, "artifact_size": size,
		"external_status":        "succeeded",
		"external_poll_attempts": build.ExternalPollAttempts + 1,
		"external_next_poll_at":  "", "external_poll_lease_until": "", "external_last_poll_error": "",
	}
	if build.ExternalVerifiedAt == "" {
		fields["external_verified_at"] = finished
	}
	if manifestJSON != "" {
		fields["artifact_manifest_json"] = manifestJSON
	}
	if status.SourceSHA != "" && cfg.SourceMode != "bundle" {
		fields["source_sha"] = status.SourceSHA
	}
	candidate := *build
	candidate.ArtifactPath = distDir
	candidate.ArtifactManifestJSON = manifestJSON
	startCmd := ""
	if d, err := a.deploymentForBuild(build); err == nil {
		startCmd = d.StartCmd
	}
	if sealErr := sealBuildArtifactProtected(&candidate, startCmd); sealErr != nil {
		a.failBuild(build, sealErr.Error())
		return nil
	}
	if err := dbUpdateBuild(globalCtx.AppDB(), build.ID, fields); err != nil {
		_ = removeArtifactTree(distDir)
		return nil
	}
	dbSetMobileVersionStatus(globalCtx.AppDB(), build.ID, "built")
	a.removeSourceCapsule(build.ID)
	_ = appendCloudBuildLog(build.LogPath, fmt.Sprintf("build succeeded artifact=%s size=%d", distDir, size))
	fresh, _ = dbGetBuild(globalCtx.AppDB(), build.ID)

	emit("deploy.build.succeeded", map[string]any{
		"deployment_id": build.DeploymentID, "environment_id": build.EnvironmentID,
		"build_id": build.ID, "backend": build.BuildBackend, "duration_ms": duration, "size": size,
	})
	a.pruneBuildArtifactsAsync("cloud_build_succeeded")
	if fresh != nil && fresh.Status == "succeeded" && fresh.ReleaseRequested {
		return a.runRequestedCloudRelease(d, fresh)
	}
	return nil
}

func (a *App) runRequestedCloudRelease(d *Deployment, build *Build) error {
	unlock := a.lockEnvironment(-build.ID, -1)
	defer unlock()
	snapshot := *d
	snapshot.AutomaticRelease = true
	d = &snapshot
	var opts releaseOptions
	if raw := strings.TrimSpace(build.ReleaseOptionsJSON); raw != "" && raw != "{}" {
		if err := json.Unmarshal([]byte(raw), &opts); err != nil {
			return err
		}
	}
	var dispatchedID int64
	_ = globalCtx.AppDB().QueryRow(`SELECT COALESCE(automatic_release_id,0) FROM builds WHERE id=?`, build.ID).Scan(&dispatchedID)
	if dispatchedID > 0 {
		existing, err := dbGetRelease(globalCtx.AppDB(), dispatchedID)
		if err != nil {
			return err
		}
		if existing == nil || existing.Status != "starting" || existing.Provider != "pending_mobile" {
			_, _ = globalCtx.AppDB().Exec(`UPDATE builds SET release_requested=0 WHERE id=?`, build.ID)
			return nil
		}
	}
	rel, err := a.runReleaseWithOptions(d, build, opts)
	if err != nil {
		_ = appendCloudBuildLog(build.LogPath, "automatic release failed: "+err.Error())
		emit("deploy.release.failed", map[string]any{
			"deployment_id": build.DeploymentID, "build_id": build.ID, "error": err.Error(),
		})
		return err
	}
	_, _ = globalCtx.AppDB().Exec(`UPDATE builds SET release_requested=0,automatic_release_id=? WHERE id=?`, rel.ID, build.ID)
	_ = appendCloudBuildLog(build.LogPath, fmt.Sprintf("automatic release created release=%d", rel.ID))
	return nil
}

func (a *App) cancelCloudBuild(ctx context.Context, build *Build) (*Build, error) {
	if build == nil {
		return nil, errors.New("build required")
	}
	if normalizeBuildBackend(build.BuildBackend) == buildBackendLocal {
		return a.cancelLocalBuild(build)
	}
	if err := dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{"status": "cancelled", "external_status": "cancel_pending", "release_requested": false, "finished_at": nowUTC(), "error": "cancelled by operator"}); err != nil {
		return dbGetBuild(globalCtx.AppDB(), build.ID)
	}
	fresh, _ := dbGetBuild(globalCtx.AppDB(), build.ID)
	if err := a.finishCloudCancellation(ctx, fresh); err != nil {
		_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{"external_last_poll_error": err.Error()})
		return fresh, err
	}
	return dbGetBuild(globalCtx.AppDB(), build.ID)
}
func (a *App) finishCloudCancellation(ctx context.Context, build *Build) error {
	if build == nil || build.ExternalJobID == "" {
		return nil
	}
	cfg, err := parseCloudBuildConfig(build.BuildBackend, build.BuildBackendJSON)
	if err != nil {
		return err
	}
	backend, err := cloudBackendFor(build.BuildBackend)
	if err != nil {
		return err
	}
	bound, err := cloudIntegrationForConfig(build.BuildBackend, cfg)
	if err != nil {
		return err
	}
	if err = a.reconnectInstanceRunner(ctx, &cfg, build); err != nil {
		return err
	}
	if err = backend.Cancel(ctx, bound, cfg, build); err != nil {
		return err
	}
	_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{"external_status": "cancelled", "external_last_poll_error": ""})
	a.removeSourceCapsule(build.ID)
	return nil
}

func (a *App) deploymentForBuild(build *Build) (*Deployment, error) {
	d, err := dbGetDeploymentByID(globalCtx.AppDB(), build.DeploymentID)
	if err != nil || d == nil {
		return nil, errors.New("deployment not found for cloud build")
	}
	if build.EnvironmentID > 0 {
		env, err := dbGetEnvironment(globalCtx.AppDB(), build.EnvironmentID)
		if err != nil || env == nil {
			return nil, errors.New("environment not found for cloud build")
		}
		d = effectiveDeploymentForEnvironment(d, env)
	}
	if strings.TrimSpace(build.TargetConfigJSON) != "" && strings.TrimSpace(build.TargetConfigJSON) != "{}" {
		d.TargetConfigJSON = build.TargetConfigJSON
	}
	return d, nil
}

type codemagicBuildBackend struct{}

func (codemagicBuildBackend) Name() string { return buildBackendCodemagic }

func (codemagicBuildBackend) Submit(_ context.Context, bound *sdk.BoundIntegration, cfg cloudBuildConfig, d *Deployment, build *Build, capsule *sourceCapsule) (*externalBuildJob, error) {
	input := map[string]any{"appId": cfg.AppID, "workflowId": cfg.WorkflowID}
	if cfg.Branch != "" {
		input["branch"] = cfg.Branch
	} else {
		input["tag"] = cfg.Tag
	}
	if instanceType := resolvedCodemagicInstanceType(cfg); instanceType != "" {
		input["instanceType"] = instanceType
	}
	variables := cloneStringMap(cfg.Variables)
	contract, err := cloudBuildContractVariables(cfg, d, build, capsule)
	if err != nil {
		return nil, err
	}
	for key, value := range contract {
		variables[key] = value
	}
	environment := map[string]any{"variables": variables}
	if len(cfg.Groups) > 0 {
		environment["groups"] = cfg.Groups
	}
	// Bun/Rust are provisioned by the generic recipe adapter rather than
	// Codemagic's limited softwareVersions API.
	providerVersions := cloneStringMap(cfg.SoftwareVersions)
	for _, key := range []string{"bun", "rust", "rust_targets", "python"} {
		delete(providerVersions, key)
	}
	if len(providerVersions) > 0 {
		environment["softwareVersions"] = providerVersions
	}
	input["environment"] = environment
	data, err := executeIntegration(bound, "start_build", input)
	if err != nil {
		return nil, err
	}
	id := firstRecursiveString(data, "buildId", "build_id", "_id", "id")
	if id == "" {
		return nil, errors.New("Codemagic start_build returned no buildId")
	}
	return &externalBuildJob{ID: id, Status: "queued", MetaJSON: rawOrEmpty(data)}, nil
}

func (codemagicBuildBackend) Inspect(_ context.Context, bound *sdk.BoundIntegration, _ cloudBuildConfig, build *Build) (*externalBuildStatus, error) {
	data, err := executeIntegration(bound, "get_build", map[string]any{"build_id": build.ExternalJobID})
	if err != nil {
		var toolErr *integrationToolError
		if errors.As(err, &toolErr) && toolErr.Status == http.StatusNotFound {
			return nil, &externalJobUnavailableError{
				Provider: buildBackendCodemagic, JobID: build.ExternalJobID,
				Reason: "provider returned HTTP 404 not_found", NotFound: true,
			}
		}
		if errors.As(err, &toolErr) && toolErr.Status >= 200 && toolErr.Status < 300 {
			var contract struct {
				Error  string `json:"error"`
				Detail string `json:"detail"`
			}
			if json.Unmarshal(toolErr.Data, &contract) == nil && contract.Error == "response contract violation" {
				return nil, &externalJobUnavailableError{
					Provider: buildBackendCodemagic, JobID: build.ExternalJobID,
					Reason: "get_build response contract violation: " + contract.Detail,
				}
			}
		}
		return nil, err
	}
	payload, err := codemagicBuildPayload(data)
	if err != nil {
		return nil, &externalJobUnavailableError{
			Provider: buildBackendCodemagic, JobID: build.ExternalJobID, Reason: err.Error(),
		}
	}
	status := strings.ToLower(firstRecursiveString(payload, "status"))
	if status == "" {
		return nil, &externalJobUnavailableError{
			Provider: buildBackendCodemagic, JobID: build.ExternalJobID,
			Reason: "get_build returned a JSON object with no status",
		}
	}
	if status == "finished" {
		status = "succeeded"
	}
	errorText := topLevelProviderError(payload)
	if isFailedCloudStatus(status) {
		if actions, actionErr := executeIntegration(bound, "list_build_actions", map[string]any{
			"build_id": build.ExternalJobID, "page_size": 100,
		}); actionErr == nil {
			errorText = defaultStr(codemagicFailedActionSummary(actions), errorText)
		}
		errorText = defaultStr(errorText, "Codemagic build failed")
	}
	return &externalBuildStatus{
		Status: status, ProviderRaw: append(json.RawMessage(nil), payload...),
		SourceSHA: firstRecursiveString(payload, "commitHash", "commit_hash", "head_sha"),
		Error:     errorText,
	}, nil
}

func codemagicBuildPayload(raw json.RawMessage) (json.RawMessage, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("get_build returned malformed JSON: %w", err)
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("get_build returned a non-object response")
	}
	if nested, exists := object["data"]; exists {
		nestedObject, ok := nested.(map[string]any)
		if !ok {
			return nil, errors.New("get_build returned a non-object data payload")
		}
		object = nestedObject
	}
	payload, err := json.Marshal(object)
	if err != nil {
		return nil, fmt.Errorf("encode get_build payload: %w", err)
	}
	return payload, nil
}

func topLevelProviderError(raw json.RawMessage) string {
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	for _, key := range []string{"error", "error_message", "failure_reason"} {
		switch item := value[key].(type) {
		case string:
			if strings.TrimSpace(item) != "" {
				return strings.TrimSpace(item)
			}
		case map[string]any:
			for _, nested := range []string{"message", "detail", "reason"} {
				if text, ok := item[nested].(string); ok && strings.TrimSpace(text) != "" {
					return strings.TrimSpace(text)
				}
			}
		}
	}
	return ""
}

func isFailedCloudStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failed", "failure", "timed_out", "timeout", "action_required":
		return true
	default:
		return false
	}
}

func codemagicFailedActionSummary(raw json.RawMessage) string {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	var names []string
	var visit func(any)
	visit = func(current any) {
		switch item := current.(type) {
		case []any:
			for _, child := range item {
				visit(child)
			}
		case map[string]any:
			status := ""
			for _, key := range []string{"status", "conclusion"} {
				if text, ok := item[key].(string); ok {
					status = strings.ToLower(strings.TrimSpace(text))
					if status != "" {
						break
					}
				}
			}
			if isFailedCloudStatus(status) {
				name := ""
				for _, key := range []string{"name", "actionName", "displayName", "title"} {
					if text, ok := item[key].(string); ok && strings.TrimSpace(text) != "" {
						name = strings.TrimSpace(text)
						break
					}
				}
				if name != "" {
					names = append(names, name)
				}
			}
			for _, child := range item {
				visit(child)
			}
		}
	}
	visit(value)
	if len(names) == 0 {
		return ""
	}
	return "Codemagic failed action: " + strings.Join(uniqueCloudStrings(names), ", ")
}

func uniqueCloudStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

func (codemagicBuildBackend) Cancel(_ context.Context, bound *sdk.BoundIntegration, _ cloudBuildConfig, build *Build) error {
	_, err := executeIntegration(bound, "cancel_build", map[string]any{"build_id": build.ExternalJobID})
	var toolErr *integrationToolError
	if errors.As(err, &toolErr) && toolErr.Status == http.StatusNotFound {
		return nil
	}
	return err
}

func (codemagicBuildBackend) Artifact(_ context.Context, _ *sdk.BoundIntegration, cfg cloudBuildConfig, _ *Build, status *externalBuildStatus) (*cloudArtifact, error) {
	candidates := recursiveArtifactURLs(status.ProviderRaw)
	for _, candidate := range candidates {
		if cfg.ArtifactName == "" || strings.Contains(strings.ToLower(candidate.Name), strings.ToLower(cfg.ArtifactName)) {
			candidate.Archive = strings.HasSuffix(strings.ToLower(candidate.Name), ".zip")
			candidate.FileName = cfg.ArtifactFile
			return &candidate, nil
		}
	}
	return nil, fmt.Errorf("Codemagic artifact %q not found", cfg.ArtifactName)
}

type githubActionsBuildBackend struct{}

func (githubActionsBuildBackend) Name() string { return buildBackendGitHubActions }

func (githubActionsBuildBackend) Submit(_ context.Context, bound *sdk.BoundIntegration, cfg cloudBuildConfig, d *Deployment, build *Build, capsule *sourceCapsule) (*externalBuildJob, error) {
	inputs := cloneAnyMap(cfg.Inputs)
	if cfg.ContractInputs || cfg.ContractInput != "" {
		contract, err := cloudBuildContractVariables(cfg, d, build, capsule)
		if err != nil {
			return nil, err
		}
		if cfg.ContractInput != "" {
			body, err := json.Marshal(contract)
			if err != nil {
				return nil, err
			}
			inputs[cfg.ContractInput] = string(body)
		} else {
			for key, value := range contract {
				inputs[strings.ToLower(key)] = value
			}
		}
	}
	target, err := parseMobileTargetConfig(d.TargetConfigJSON)
	if err != nil {
		return nil, err
	}
	if isAppPlatform(d.TargetKind) && !target.SmokeOnly {
		setup, err := dbGetMobileSigningSetup(globalCtx.AppDB(), d.ID, d.EnvironmentID, buildBackendGitHubActions)
		if err != nil {
			return nil, err
		}
		if setup == nil || setup.Status != mobileSigningStatusReady || setup.ProviderSecretRef == "" {
			return nil, errors.New("configure managed signing for the selected GitHub Actions repository before building")
		}
		inputs["apteva_signing_prefix"] = setup.ProviderSecretRef
	}

	correlation := fmt.Sprintf("apteva-deploy-%d-%d", build.ID, time.Now().UnixNano())
	inputs["apteva_deploy_run_id"] = correlation
	data, err := executeIntegration(bound, "trigger_workflow", map[string]any{
		"owner": cfg.Owner, "repo": cfg.Repo, "workflow_id": cfg.WorkflowID,
		"ref": cfg.Ref, "inputs": inputs,
	})
	if err != nil {
		return nil, err
	}
	id := firstRecursiveString(data, "workflow_run_id", "run_id", "id")
	if id == "" {
		id = "discover:" + correlation
	}
	return &externalBuildJob{ID: id, Status: "queued", MetaJSON: rawOrEmpty(data)}, nil
}

func (githubActionsBuildBackend) Inspect(_ context.Context, bound *sdk.BoundIntegration, cfg cloudBuildConfig, build *Build) (*externalBuildStatus, error) {
	jobID := build.ExternalJobID
	if strings.HasPrefix(jobID, "discover:") {
		discovered, data, err := discoverGitHubRun(bound, cfg, strings.TrimPrefix(jobID, "discover:"))
		if err != nil {
			return nil, err
		}
		if discovered == "" {
			if submitted, ok := cloudBuildSubmissionTime(build); ok && time.Since(submitted) > 15*time.Minute {
				return nil, &externalJobUnavailableError{Provider: buildBackendGitHubActions, JobID: jobID, Reason: "workflow run correlation timed out; set run-name to inputs.apteva_deploy_run_id"}
			}
			return &externalBuildStatus{Status: "queued", ProviderRaw: data}, nil
		}
		jobID = discovered
		build.ExternalJobID = discovered
		_ = dbUpdateBuild(globalCtx.AppDB(), build.ID, map[string]any{"external_job_id": jobID})
	}
	runID, err := strconv.ParseInt(jobID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid GitHub Actions run id %q", jobID)
	}
	data, err := executeIntegration(bound, "get_workflow_run", map[string]any{
		"owner": cfg.Owner, "repo": cfg.Repo, "run_id": runID,
	})
	if err != nil {
		return nil, err
	}
	status := strings.ToLower(firstRecursiveString(data, "status"))
	conclusion := strings.ToLower(firstRecursiveString(data, "conclusion"))
	if status == "completed" {
		if conclusion == "success" {
			status = "succeeded"
		} else if conclusion != "" {
			status = conclusion
		}
	}
	return &externalBuildStatus{
		Status: status, ProviderRaw: append(json.RawMessage(nil), data...),
		SourceSHA: firstRecursiveString(data, "head_sha", "headSha"),
		Error:     defaultStr(firstRecursiveString(data, "error", "message"), conclusion),
	}, nil
}

func (githubActionsBuildBackend) Cancel(_ context.Context, bound *sdk.BoundIntegration, _ cloudBuildConfig, build *Build) error {
	if strings.HasPrefix(build.ExternalJobID, "discover:") {
		return errors.New("GitHub Actions run has not been discovered yet")
	}
	runID, err := strconv.ParseInt(build.ExternalJobID, 10, 64)
	if err != nil {
		return err
	}
	var cfg cloudBuildConfig
	if err := json.Unmarshal([]byte(defaultStr(build.BuildBackendJSON, "{}")), &cfg); err != nil {
		return err
	}
	_, err = executeIntegration(bound, "cancel_workflow_run", map[string]any{
		"owner": cfg.Owner, "repo": cfg.Repo, "run_id": runID,
	})
	return err
}

func (githubActionsBuildBackend) Artifact(_ context.Context, bound *sdk.BoundIntegration, cfg cloudBuildConfig, build *Build, _ *externalBuildStatus) (*cloudArtifact, error) {
	runID, err := strconv.ParseInt(build.ExternalJobID, 10, 64)
	if err != nil {
		return nil, err
	}
	data, err := executeIntegration(bound, "list_workflow_run_artifacts", map[string]any{
		"owner": cfg.Owner, "repo": cfg.Repo, "run_id": runID,
		"name": cfg.ArtifactName, "per_page": 100,
	})
	if err != nil {
		return nil, err
	}
	var payload struct {
		Artifacts []struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			Expired bool   `json:"expired"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	for _, item := range payload.Artifacts {
		if item.Expired || (cfg.ArtifactName != "" && item.Name != cfg.ArtifactName) {
			continue
		}
		archiveEntry := ""
		if cfg.ContractInput != "" {
			// The shared capsule workflow uploads its sealed ZIP as one file;
			// GitHub's artifact API adds an outer container around that file.
			archiveEntry = item.Name + ".zip"
		}
		return &cloudArtifact{
			Name: item.Name + ".zip",
			URL: fmt.Sprintf("https://api.github.com/repos/%s/%s/actions/artifacts/%d/zip",
				url.PathEscape(cfg.Owner), url.PathEscape(cfg.Repo), item.ID),
			NeedsGitHubAuth: true,
			Archive:         true,
			ArchiveEntry:    archiveEntry,
			FileName:        cfg.ArtifactFile,
		}, nil
	}
	return nil, fmt.Errorf("GitHub Actions artifact %q not found", cfg.ArtifactName)
}

func discoverGitHubRun(bound *sdk.BoundIntegration, cfg cloudBuildConfig, submitted string) (string, json.RawMessage, error) {
	input := map[string]any{
		"owner": cfg.Owner, "repo": cfg.Repo, "workflow_id": cfg.WorkflowID,
		"event": "workflow_dispatch", "per_page": 20,
	}
	if cfg.Ref != "" {
		input["branch"] = cfg.Ref
	}
	data, err := executeIntegration(bound, "list_workflow_runs", input)
	if err != nil {
		return "", nil, err
	}

	var payload struct {
		Runs []struct {
			ID           int64  `json:"id"`
			CreatedAt    string `json:"created_at"`
			HeadBranch   string `json:"head_branch"`
			DisplayTitle string `json:"display_title"`
		} `json:"workflow_runs"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", data, err
	}
	for _, run := range payload.Runs {
		if run.ID > 0 && strings.HasPrefix(submitted, "apteva-deploy-") && run.DisplayTitle == submitted {
			return strconv.FormatInt(run.ID, 10), data, nil
		}
	}
	return "", data, nil
}

func externalStoreArtifactManifest(d *Deployment, build *Build) (artifactManifest, error) {
	targetJSON := d.TargetConfigJSON
	if build != nil && strings.TrimSpace(build.TargetConfigJSON) != "" && strings.TrimSpace(build.TargetConfigJSON) != "{}" {
		targetJSON = build.TargetConfigJSON
	}
	cfg, err := parseMobileTargetConfig(targetJSON)
	if err != nil {
		return artifactManifest{}, err
	}
	platform := d.TargetKind
	if platform == "" || platform == "service" {
		platform = build.Framework
	}
	provider := mobileStoreProvider(platform)
	if provider == "" {
		return artifactManifest{}, errors.New("store_upload artifact mode requires an Apple or Android target")
	}
	if platform == "android" && strings.TrimSpace(cfg.VersionCode) == "" {
		return artifactManifest{}, errors.New("Android store_upload requires target_config_json.version_code")
	}
	cloudCfg, err := parseCloudBuildConfig(build.BuildBackend, build.BuildBackendJSON)
	if err != nil {
		return artifactManifest{}, err
	}
	return artifactManifest{
		Platform: platform, BundleID: cfg.BundleID, PackageName: cfg.PackageName,
		VersionName: cfg.VersionName, BuildNumber: cfg.BuildNumber, VersionCode: cfg.VersionCode,
		DeviceFamilies:   cfg.DeviceFamilies,
		Channel:          cloudCfg.StoreChannel,
		ExternalProvider: provider, ExternalID: build.ExternalJobID,
		ExternalStatus: map[string]string{"ios": "uploaded_processing", "macos": "uploaded_processing", "android": "completed"}[platform],
	}, nil
}

func cloudBuildContractVariables(cfg cloudBuildConfig, d *Deployment, build *Build, capsule *sourceCapsule) (map[string]string, error) {
	if d == nil || build == nil {
		return nil, errors.New("deployment and build are required")
	}
	mode := resolvedCloudArtifactMode(cfg, d)
	spec := runnerBuildSpec{
		BuildID: build.ID, ProjectID: d.ProjectID, Deployment: d.Name,
		Environment: d.EnvironmentName, TargetKind: d.TargetKind,
		Framework: d.Framework, BuildCmd: d.BuildCmd,
		Env: parseEnvJSON(d.EnvJSON), TargetConfigJSON: defaultStr(d.TargetConfigJSON, "{}"),
		MachineClass: resolvedMachineClass(cfg), SoftwareVersions: cfg.SoftwareVersions,
	}
	buildSubdir, err := sourceBuildSubdir(d)
	if err != nil {
		return nil, err
	}
	spec.BuildSubdir = buildSubdir
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	values := map[string]string{
		"APTEVA_PROTOCOL":            cloudBuildProtocolVersion,
		"APTEVA_BUILD_ID":            strconv.FormatInt(build.ID, 10),
		"APTEVA_DEPLOYMENT":          d.Name,
		"APTEVA_ENVIRONMENT":         d.EnvironmentName,
		"APTEVA_TARGET_KIND":         d.TargetKind,
		"APTEVA_FRAMEWORK":           d.Framework,
		"APTEVA_BUILD_CMD":           d.BuildCmd,
		"APTEVA_SOURCE_MODE":         cfg.SourceMode,
		"APTEVA_SOURCE_BUILD_SUBDIR": buildSubdir,
		"APTEVA_ARTIFACT_MODE":       mode,
		"APTEVA_ARTIFACT_NAME":       cfg.ArtifactName,
		"APTEVA_ARTIFACT_FILE":       cfg.ArtifactFile,
		"APTEVA_STORE_CHANNEL":       cfg.StoreChannel,
		"APTEVA_TARGET_CONFIG_B64":   base64.StdEncoding.EncodeToString([]byte(defaultStr(d.TargetConfigJSON, "{}"))),
		"APTEVA_ENV_B64":             base64.StdEncoding.EncodeToString([]byte(defaultStr(d.EnvJSON, "{}"))),
		"APTEVA_BUILD_SPEC_B64":      base64.StdEncoding.EncodeToString(specJSON),
	}
	if d.TargetKind == "android" {
		values["APTEVA_SIGNING_CONTRACT"] = mobileSigningArtifactContractVersion
	}
	if target, targetErr := parseMobileTargetConfig(d.TargetConfigJSON); targetErr == nil {
		values["APTEVA_VERSION_NAME"] = target.VersionName
		values["APTEVA_BUILD_NUMBER"] = target.BuildNumber
		values["APTEVA_VERSION_CODE"] = target.VersionCode
		values["APTEVA_DEVICE_FAMILIES_JSON"] = mustJSON(target.DeviceFamilies)
	}
	if cfg.SourceMode == "bundle" {
		if capsule == nil {
			return nil, errors.New("bundle build requires a prepared source capsule")
		}
		values["APTEVA_SOURCE_URL"] = capsule.URL
		values["APTEVA_SOURCE_SHA256"] = capsule.SHA256
		values["APTEVA_SOURCE_SIZE"] = strconv.FormatInt(capsule.Size, 10)
		values["APTEVA_SOURCE_FORMAT"] = capsule.Format
		values["APTEVA_SOURCE_FILENAME"] = sourceCapsuleFilename
	}
	return values, nil
}

func resolvedCloudArtifactMode(cfg cloudBuildConfig, d *Deployment) string {
	if cfg.InstanceID > 0 && d != nil && d.TargetKind == "ios" {
		if t, e := parseMobileTargetConfig(d.TargetConfigJSON); e == nil && t.SmokeOnly && cfg.ArtifactMode != "store_upload" {
			return "bundle"
		}
	}
	if cfg.ArtifactMode != "" {
		return cfg.ArtifactMode
	}
	// A macOS package can only be inspected and uploaded with Apple's tools.
	// The Deploy service commonly runs on Linux, so let the macOS build runner
	// upload it and track the resulting platform-specific build in ASC.
	if d != nil && d.TargetKind == "macos" {
		if cfg.InstanceID > 0 {
			return "file"
		}
		return "store_upload"
	}
	if d != nil && isApplePlatform(d.TargetKind) && cfg.SourceMode == "bundle" {
		return "file"
	}
	if d != nil && isApplePlatform(d.TargetKind) {
		return "store_upload"
	}
	return "bundle"
}

func (a *App) downloadAndStageCloudArtifact(bound *sdk.BoundIntegration, d *Deployment, build *Build, artifact *cloudArtifact, mode, distDir string) error {
	if artifact == nil || strings.TrimSpace(artifact.URL) == "" {
		return errors.New("cloud backend returned no artifact URL")
	}
	tmp, err := os.CreateTemp(filepath.Dir(distDir), "cloud-artifact-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath)
	if err := downloadCloudArtifact(bound, artifact, tmpPath); err != nil {
		return err
	}
	if artifact.ArchiveEntry != "" {
		inner, err := extractProviderArtifactArchive(tmpPath, artifact.ArchiveEntry)
		if err != nil {
			return err
		}
		defer os.Remove(inner)
		tmpPath = inner
	}
	targetJSON := defaultStr(build.TargetConfigJSON, d.TargetConfigJSON)
	pipeline, err := pipelineConfig(targetJSON)
	if err != nil {
		return err
	}
	if pipeline != nil {
		if mode != "bundle" && !artifact.Archive {
			return errors.New("pipeline artifact must include its tree and evidence in a zip archive")
		}
		return importPipelineArchive(tmpPath, distDir, pipeline, artifact.FileName)
	}
	if mode == "bundle" {
		zr, err := zip.OpenReader(tmpPath)
		if err != nil {
			return errors.New("bundle artifact must be a zip archive")
		}
		defer zr.Close()
		if err := unpackZip(&zr.Reader, distDir); err != nil {
			return err
		}
		return nil
	}
	sourcePath := tmpPath
	sourceName := artifact.Name
	var providerManifest *artifactManifest
	if artifact.Archive {
		unpackedDir, err := os.MkdirTemp(filepath.Dir(distDir), "cloud-file-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(unpackedDir)
		zr, err := zip.OpenReader(tmpPath)
		if err != nil {
			return errors.New("cloud file artifact must be a zip archive")
		}
		if err := unpackZip(&zr.Reader, unpackedDir); err != nil {
			zr.Close()
			return err
		}
		zr.Close()
		if manifest, manifestErr := readArtifactManifestFile(filepath.Join(unpackedDir, artifactManifestFilename)); manifestErr == nil {
			providerManifest = &manifest
		} else if !errors.Is(manifestErr, os.ErrNotExist) {
			return fmt.Errorf("decode cloud artifact manifest: %w", manifestErr)
		}
		sourcePath, sourceName, err = selectCloudArtifactFile(unpackedDir, artifact.FileName)
		if err != nil {
			return err
		}
	}
	name := safeArtifactFilename(sourceName)
	if name == "" {
		name = "artifact"
	}
	dst := filepath.Join(distDir, name)
	if err := os.Rename(sourcePath, dst); err != nil {
		if err := copyMobileFile(sourcePath, dst); err != nil {
			return err
		}
	}
	if isAppPlatform(d.TargetKind) {
		targetJSON := d.TargetConfigJSON
		if strings.TrimSpace(build.TargetConfigJSON) != "" && strings.TrimSpace(build.TargetConfigJSON) != "{}" {
			targetJSON = build.TargetConfigJSON
		}
		cfg, err := parseMobileTargetConfig(targetJSON)
		if err != nil {
			return err
		}
		manifest := artifactManifest{
			Platform: d.TargetKind, Primary: name, PackageName: cfg.PackageName,
			BundleID: cfg.BundleID, VersionName: cfg.VersionName, BuildNumber: cfg.BuildNumber,
			VersionCode: cfg.VersionCode, DeviceFamilies: cfg.DeviceFamilies,
			Files: []artifactFile{mobileArtifactFile(dst, strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), "."))},
		}
		if providerManifest != nil {
			if providerManifest.Primary != "" && filepath.Base(providerManifest.Primary) != filepath.Base(sourceName) {
				return fmt.Errorf(
					"cloud artifact manifest primary %q does not match selected file %q",
					providerManifest.Primary, sourceName,
				)
			}
			manifest.SigningContract = providerManifest.SigningContract
			manifest.CertificateSHA256 = providerManifest.CertificateSHA256
			manifest.SigningVerified = providerManifest.SigningVerified
			manifest.SignedBundles = providerManifest.SignedBundles
		}
		if d.TargetKind == "ios" && len(manifest.DeviceFamilies) == 0 && strings.EqualFold(filepath.Ext(dst), ".ipa") {
			manifest.DeviceFamilies, _ = readIPADeviceFamilies(dst)
		}
		return writeArtifactManifest(distDir, manifest)
	}
	return nil
}

func readArtifactManifestFile(path string) (artifactManifest, error) {
	var manifest artifactManifest
	body, err := os.ReadFile(path)
	if err != nil {
		return manifest, err
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return manifest, err
	}
	return manifest, nil
}

func selectCloudArtifactFile(root, configured string) (string, string, error) {
	configured = filepath.ToSlash(strings.TrimSpace(configured))
	type candidate struct {
		path string
		rel  string
	}
	var files []candidate
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if filepath.Base(rel) == artifactManifestFilename {
			return nil
		}
		if configured != "" && rel != configured && filepath.Base(rel) != filepath.Base(configured) {
			return nil
		}
		files = append(files, candidate{path: path, rel: rel})
		return nil
	})
	if err != nil {
		return "", "", err
	}
	if len(files) == 0 {
		if configured != "" {
			return "", "", fmt.Errorf("artifact_file %q not found in cloud artifact", configured)
		}
		return "", "", errors.New("cloud artifact contains no files")
	}
	if len(files) > 1 {
		return "", "", errors.New("cloud artifact contains multiple files; set artifact_file")
	}
	return files[0].path, filepath.Base(files[0].rel), nil
}

func downloadCloudArtifact(bound *sdk.BoundIntegration, artifact *cloudArtifact, dst string) error {
	req, err := http.NewRequest(http.MethodGet, artifact.URL, nil)
	if err != nil {
		return err
	}
	if artifact.NeedsGitHubAuth {
		creds, err := globalCtx.PlatformAPI().GetConnectionCredentials(bound.ConnectionID)
		if err != nil {
			return err
		}
		token := strings.TrimSpace(creds.Fields["token"])
		if token == "" {
			return errors.New("GitHub connection has no token")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	for key, value := range artifact.Headers {
		req.Header.Set(key, value)
	}
	client := &http.Client{
		Timeout: 30 * time.Minute,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) > 0 && next.URL.Host != via[0].URL.Host {
				next.Header.Del("Authorization")
			}
			if len(via) >= 10 {
				return errors.New("too many artifact redirects")
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("artifact download returned HTTP %d", resp.StatusCode)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(resp.Body, maxCloudArtifactBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written > maxCloudArtifactBytes {
		return fmt.Errorf("artifact exceeds %d bytes", maxCloudArtifactBytes)
	}
	return nil
}

func recursiveArtifactURLs(raw json.RawMessage) []cloudArtifact {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	out := []cloudArtifact{}
	var walk func(any)
	walk = func(current any) {
		switch item := current.(type) {
		case map[string]any:
			name := firstMapString(item, "name", "file_name", "filename", "path")
			link := firstMapString(item, "short_lived_download_url", "download_url", "downloadUrl", "secure_url", "url")
			if name != "" && (strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://")) {
				out = append(out, cloudArtifact{Name: name, URL: link})
			}
			for _, child := range item {
				walk(child)
			}
		case []any:
			for _, child := range item {
				walk(child)
			}
		}
	}
	walk(value)
	return out
}

func firstRecursiveString(raw json.RawMessage, keys ...string) string {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	wanted := map[string]bool{}
	for _, key := range keys {
		wanted[key] = true
	}
	var find func(any) string
	find = func(current any) string {
		switch item := current.(type) {
		case map[string]any:
			for key, child := range item {
				if wanted[key] {
					switch v := child.(type) {
					case string:
						return v
					case float64:
						return strconv.FormatInt(int64(v), 10)
					}
				}
			}
			for _, child := range item {
				if found := find(child); found != "" {
					return found
				}
			}
		case []any:
			for _, child := range item {
				if found := find(child); found != "" {
					return found
				}
			}
		}
		return ""
	}
	return find(value)
}

func firstMapString(item map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := item[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

func appendCloudBuildLog(path, message string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%s %s\n", nowUTC(), message)
	return err
}

func rawOrEmpty(raw json.RawMessage) string {
	if len(raw) == 0 || !json.Valid(raw) {
		return "{}"
	}
	return string(raw)
}

func safeArtifactFilename(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "." || name == string(filepath.Separator) {
		return ""
	}
	return name
}

func cloneAnyMap(in map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range in {
		out[key] = value
	}
	return out
}

func elapsedBuildMs(started, finished string) int64 {
	start, err1 := time.Parse(time.RFC3339, started)
	end, err2 := time.Parse(time.RFC3339, finished)
	if err1 != nil || err2 != nil || end.Before(start) {
		return 0
	}
	return end.Sub(start).Milliseconds()
}
