package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const missingAppleReceipt = "Apple returned no delivery ID; check App Store Connect before retrying"

// Older runners rejected Xcode's delivery-uuid even after altool exited zero.
// Recover only that failure with the final altool JSON and a retained artifact.
func recoverAppleRunnerReceipt(job *runnerJob) {
	r := &job.Response
	if r.Status != "failed" || r.Error != missingAppleReceipt || r.DeliveryID != "" {
		return
	}
	info, err := os.Stat(job.ArtifactPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return
	}
	f, err := os.Open(job.LogPath)
	if err != nil {
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.NewSectionReader(f, max(0, stat.Size()-limit), limit))
	if err != nil {
		return
	}
	id := retainedAppleReceipt(data)
	if id == "" {
		return
	}
	r.DeliveryID = id
	r.Status = "succeeded"
	r.ArtifactReady = true
	r.Error = ""
}

func retainedAppleReceipt(log []byte) string {
	pos := bytes.LastIndex(log, []byte("\n+ xcrun altool --upload-package "))
	if pos < 0 {
		return ""
	}
	out := log[pos:]
	start := bytes.LastIndex(out, []byte("\n{"))
	if start < 0 {
		return ""
	}
	var result struct {
		Message string `json:"success-message"`
		Details struct {
			UUID string `json:"delivery-uuid"`
		} `json:"details"`
	}
	if json.Unmarshal(out[start:], &result) != nil || result.Message == "" || !appleUUID.MatchString(result.Details.UUID) || !bytes.Contains(out[:start], []byte("Delivery UUID: "+result.Details.UUID+"\n")) {
		return ""
	}
	return result.Details.UUID
}

func validatedAppleUploadID(raw json.RawMessage, target mobileTargetConfig, platform string) string {
	var doc struct {
		Data []struct {
			ID         string
			Attributes struct {
				Version string
				State   string `json:"processingState"`
			}
			Relationships struct {
				PreReleaseVersion struct{ Data struct{ ID string } }
			}
		}
		Included []struct {
			ID         string
			Type       string
			Attributes struct {
				Version  string
				Platform string
			}
		}
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Data) != 1 {
		return ""
	}
	build := doc.Data[0]
	if build.Attributes.Version != target.BuildNumber || build.Attributes.State != "VALID" {
		return ""
	}
	for _, v := range doc.Included {
		if v.Type == "preReleaseVersions" && v.ID != "" && v.ID == build.Relationships.PreReleaseVersion.Data.ID && v.Attributes.Version == target.VersionName && v.Attributes.Platform == platform {
			return build.ID
		}
	}
	return ""
}

// Re-poll an existing job only. Never trigger a build, release, or group assignment.
func (a *App) toolReconcileAppleUpload(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	project, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64(intArg(args, "build_id"))
	b, err := dbGetBuild(ctx.AppDB(), id)
	if err != nil || b == nil {
		return nil, errors.New("build not found")
	}
	d, err := dbGetDeployment(ctx.AppDB(), project, b.DeploymentID)
	if err != nil || d == nil {
		return nil, errors.New("build not found in this project")
	}
	if b.Status != "failed" || b.Error != missingAppleReceipt || b.ReleaseRequested || b.ExternalJobID == "" || b.BuildBackend != buildBackendRunner || !isApplePlatform(d.TargetKind) {
		return nil, errors.New("requires an Apple runner build with a missing receipt and no release request")
	}
	cfg, err := parseCloudBuildConfig(b.BuildBackend, b.BuildBackendJSON)
	if err != nil || cfg.InstanceID <= 0 || cfg.ArtifactMode != "store_upload" {
		return nil, errors.New("requires an Instances upload")
	}
	target, err := parseMobileTargetConfig(b.TargetConfigJSON)
	if err != nil || target.AppStoreAppID == "" || target.VersionName == "" || target.BuildNumber == "" || target.SmokeOnly {
		return nil, errors.New("missing Apple application or version")
	}
	bound, err := selectedIntegration("app_store", b.TargetConfigJSON)
	if err != nil {
		return nil, err
	}
	platform := appleStorePlatform(d.TargetKind)
	raw, err := executeIntegration(bound, "list_builds", map[string]any{"app_id": target.AppStoreAppID, "platform": platform, "version": target.BuildNumber, "include": "preReleaseVersion", "limit": 2})
	if err != nil {
		return nil, err
	}
	validatedID := validatedAppleUploadID(raw, target, platform)
	if validatedID == "" {
		return nil, fmt.Errorf("Apple has not validated %s build %s for this app", target.VersionName, target.BuildNumber)
	}
	run, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err = a.reconnectInstanceRunner(run, &cfg, b); err != nil {
		return nil, err
	}
	var job runnerJobResponse
	if _, err = runnerDoJSON(run, cfg, "GET", "/v1/jobs/"+b.ExternalJobID, nil, &job); err != nil {
		return nil, err
	}
	if job.ID != b.ExternalJobID || job.Status != "succeeded" || !job.ArtifactReady || job.DeliveryID != validatedID {
		return nil, errors.New("runner has no verified upload receipt and artifact for this job")
	}
	// Limit the transition to the exact failed job. The existing poller performs
	// artifact retrieval, pipeline checks, binary verification and sealing.
	res, err := ctx.AppDB().Exec(`UPDATE builds SET status='running',error='',finished_at='',external_poll_attempts=0,external_next_poll_at='',external_poll_lease_until='',external_status='recovering_receipt'
 WHERE id=? AND deployment_id=? AND status='failed' AND error=? AND external_job_id=? AND release_requested=0`, b.ID, d.ID, missingAppleReceipt, b.ExternalJobID)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, errors.New("build changed while verifying receipt")
	}
	_ = appendCloudBuildLog(b.LogPath, "Apple upload confirmed, retrieving the existing runner artifact")
	return map[string]any{"build_id": b.ID, "delivery_id": job.DeliveryID, "status": "recovering_receipt"}, nil
}
