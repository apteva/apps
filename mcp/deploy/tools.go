package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// MCPTools — agent-facing surface. Each tool's HTTP twin lives in
// handlers.go and shares the underlying logic where possible.
func (a *App) MCPTools() []sdk.Tool {
	return []sdk.Tool{
		{Name: "deploy_release_approve", HandlerCtx: a.toolApproveRelease, Description: "Approve one exact tested artifact, target, channel and policy. First call returns a digest; repeat with approval_digest to approve. Restricted to policy approvers.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}, "build_id": map[string]any{"type": "integer"}, "environment": map[string]any{"type": "string"}, "channel": map[string]any{"type": "string"}, "rollout_fraction": map[string]any{"type": "number"}, "submit_for_review": map[string]any{"type": "boolean"}, "approval_digest": map[string]any{"type": "string"}}, "required": []string{"id", "build_id"}}},
		{
			Name: "deploy_init", Handler: a.toolInit,
			Description: "Bind a source to a new service, Android, or iOS deployment. Builds default to local; set build_backend and build_backend_config_json for a capsule runner, Codemagic, or GitHub Actions.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":                      map[string]any{"type": "string"},
					"source_kind":               map[string]any{"type": "string", "enum": []string{"code", "local"}},
					"source_ref":                map[string]any{"type": "string"},
					"source_extra_json":         map[string]any{"type": "string", "description": "Code snapshot_id/subdir and transfer budgets as a JSON object"},
					"target_kind":               map[string]any{"type": "string", "enum": []string{"service", "android", "ios", "macos", "artifact"}},
					"framework":                 map[string]any{"type": "string"},
					"target_config_json":        map[string]any{"type": "string"},
					"build_cmd":                 map[string]any{"type": "string"},
					"build_backend":             map[string]any{"type": "string", "enum": []string{"local", "runner", "codemagic", "github_actions", "bitrise", "appcircle"}},
					"build_backend_config_json": map[string]any{"type": "string", "description": "For runner, set instance_id for an approved Instances host or runner_url for an existing runner."},
					"start_cmd":                 map[string]any{"type": "string"},
					"port_hint":                 map[string]any{"type": "integer"},
					"env_json":                  map[string]any{"type": "string"},
					"domain":                    map[string]any{"type": "string"},
					"description":               map[string]any{"type": "string"},
				},
				"required": []string{"name", "source_kind", "source_ref"},
			},
		},
		{
			Name: "deploy_list", Handler: a.toolList,
			Description: "List deployments in this project. Args: include_archived?",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"include_archived": map[string]any{"type": "boolean"},
				},
			},
		},
		{
			Name: "deploy_get", Handler: a.toolGet,
			Description: "Full detail for one deployment environment. Args: name OR id, environment? (default production).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_env_list", Handler: a.toolEnvList,
			Description: "List environments for a deployment. Args: name OR id, include_archived?",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":             map[string]any{"type": "string"},
					"id":               map[string]any{"type": "integer"},
					"include_archived": map[string]any{"type": "boolean"},
				},
			},
		},
		{
			Name: "deploy_env_create", Handler: a.toolEnvCreate,
			Description: "Create a deployment environment, copying config from production unless from_environment is supplied. Args: name OR id, environment, from_environment?, source_ref?, env_json?, build_cmd?, start_cmd?, framework?, port_hint?, domain?, description?",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":                      map[string]any{"type": "string"},
					"id":                        map[string]any{"type": "integer"},
					"environment":               map[string]any{"type": "string"},
					"from_environment":          map[string]any{"type": "string"},
					"description":               map[string]any{"type": "string"},
					"source_ref":                map[string]any{"type": "string"},
					"source_extra_json":         map[string]any{"type": "string"},
					"framework":                 map[string]any{"type": "string"},
					"build_cmd":                 map[string]any{"type": "string"},
					"build_backend":             map[string]any{"type": "string", "enum": []string{"local", "runner", "codemagic", "github_actions", "bitrise", "appcircle"}},
					"build_backend_config_json": map[string]any{"type": "string", "description": "For runner, set instance_id for an approved Instances host or runner_url for an existing runner."},
					"start_cmd":                 map[string]any{"type": "string"},
					"port_hint":                 map[string]any{"type": "integer"},
					"env_json":                  map[string]any{"type": "string"},
					"target_config_json":        map[string]any{"type": "string"},
					"domain":                    map[string]any{"type": "string"},
				},
				"required": []string{"environment"},
			},
		},
		{
			Name: "deploy_env_update", Handler: a.toolEnvUpdate,
			Description: "Update one environment's config. Args: name OR id, environment, plus mutable fields.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":                      map[string]any{"type": "string"},
					"id":                        map[string]any{"type": "integer"},
					"environment":               map[string]any{"type": "string"},
					"description":               map[string]any{"type": "string"},
					"source_ref":                map[string]any{"type": "string"},
					"source_extra_json":         map[string]any{"type": "string"},
					"framework":                 map[string]any{"type": "string"},
					"build_cmd":                 map[string]any{"type": "string"},
					"build_backend":             map[string]any{"type": "string", "enum": []string{"local", "runner", "codemagic", "github_actions", "bitrise", "appcircle"}},
					"build_backend_config_json": map[string]any{"type": "string", "description": "For runner, set instance_id for an approved Instances host or runner_url for an existing runner."},
					"start_cmd":                 map[string]any{"type": "string"},
					"port_hint":                 map[string]any{"type": "integer"},
					"env_json":                  map[string]any{"type": "string"},
					"target_config_json":        map[string]any{"type": "string"},
					"tests_gate_change_reason":  map[string]any{"type": "string", "description": "Required to remove a required tests_gate, turn required off or change its suite (at least 10 characters)."},
				},
				"required": []string{"environment"},
			},
		},
		{
			Name: "deploy_env_destroy", Handler: a.toolEnvDestroy,
			Description: "Archive a non-production environment and stop its live release. Args: name OR id, environment.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
				},
				"required": []string{"environment"},
			},
		},
		{
			Name: "deploy_build", Handler: a.toolBuild,
			Description: "Create a build using the environment's local or cloud backend. Cloud builds return immediately and are reconciled asynchronously. release=true requests release after success.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":              map[string]any{"type": "string"},
					"id":                map[string]any{"type": "integer"},
					"environment":       map[string]any{"type": "string"},
					"release":           map[string]any{"type": "boolean"},
					"channel":           map[string]any{"type": "string"},
					"rollout_fraction":  map[string]any{"type": "number"},
					"release_notes":     map[string]any{"type": "object"},
					"submit_for_review": map[string]any{"type": "boolean"},
					"beta_group_id":     map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_reconcile_apple_upload", Handler: a.toolReconcileAppleUpload,
			Description: "Recover a missing Apple delivery receipt for an Instances build after App Store Connect validates the upload. Never resubmits or distributes a build.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"build_id": map[string]any{"type": "integer"}}, "required": []string{"build_id"}},
		},
		{
			Name: "deploy_candidate_digest", Handler: a.toolCandidateDigest,
			Description: "Resolve a succeeded build and read its verified artifact SHA-256 for release tests. Args: build_id OR candidate_digest OR build:\"latest_succeeded\" (with name OR id, environment?). Returns {build_id, candidate_digest, source_digest?, source?}.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"build_id":         map[string]any{"type": "integer"},
					"candidate_digest": map[string]any{"type": "string", "description": "64-character hex artifact digest"},
					"build":            map[string]any{"type": "string", "description": "build id, or latest_succeeded with name OR id and environment"},
					"name":             map[string]any{"type": "string"},
					"id":               map[string]any{"type": "integer"},
					"environment":      map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_build_export", Handler: a.toolBuildExport,
			Description: "Read-only export of a sealed build: file list with SHA-256 hashes, env template (keys and placeholders, never values), optional backend/release.json descriptor and a signed archive_url another Deploy install can import. Refuses if a secret env value appears in the artifact. Pins the build until the URL expires. Args: build_id OR candidate_digest OR build:\"latest_succeeded\" (with name OR id, environment?), ttl_seconds? (default 3600, max 86400), public_base_url?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"build_id":         map[string]any{"type": "integer"},
					"candidate_digest": map[string]any{"type": "string", "description": "64-character hex artifact digest"},
					"build":            map[string]any{"type": "string", "description": "build id, or latest_succeeded with name OR id and environment"},
					"name":             map[string]any{"type": "string"},
					"id":               map[string]any{"type": "integer"},
					"environment":      map[string]any{"type": "string"},
					"ttl_seconds":      map[string]any{"type": "integer"},
					"public_base_url":  map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_build_source", Handler: a.toolBuildSource,
			Description: "Read-only: where a build's source can be retrieved and how it was identified. Returns source_digest (workspaces-tree-v1, the same method Workspaces uses), lockfile hashes per package folder, and either the Code snapshot/revision it came from or a signed link to the tar.gz copy Deploy kept for local sources (pinned until the link expires; the copy otherwise follows the build's retention). Args: build_id OR candidate_digest OR build:\"latest_succeeded\" (with name OR id, environment?), ttl_seconds? (default 3600, max 86400), public_base_url?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"build_id":         map[string]any{"type": "integer"},
					"candidate_digest": map[string]any{"type": "string", "description": "64-character hex artifact digest"},
					"build":            map[string]any{"type": "string", "description": "build id, or latest_succeeded with name OR id and environment"},
					"name":             map[string]any{"type": "string"},
					"id":               map[string]any{"type": "integer"},
					"environment":      map[string]any{"type": "string"},
					"ttl_seconds":      map[string]any{"type": "integer"},
					"public_base_url":  map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_build_import", Handler: a.toolBuildImport,
			Description: "Import an exported static build into a framework=static deployment. Downloads archive_url, re-hashes the files and fails unless they match candidate_digest; the imported build is sealed and released with deploy_release like any other. Args: name OR id, environment?, archive_url, candidate_digest.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":             map[string]any{"type": "string"},
					"id":               map[string]any{"type": "integer"},
					"environment":      map[string]any{"type": "string"},
					"archive_url":      map[string]any{"type": "string"},
					"candidate_digest": map[string]any{"type": "string"},
				},
				"required": []string{"archive_url", "candidate_digest"},
			},
		},
		{
			Name: "deploy_build_pin", Handler: a.toolBuildPin,
			Description: "Pin (or unpin with pinned:false) a build so artifact retention never prunes it. Returns active pins, including automatic export and Tests-verdict pins. Args: build_id OR candidate_digest OR build:\"latest_succeeded\" (with name OR id, environment?), pinned? (default true).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"build_id":         map[string]any{"type": "integer"},
					"candidate_digest": map[string]any{"type": "string", "description": "64-character hex artifact digest"},
					"build":            map[string]any{"type": "string", "description": "build id, or latest_succeeded with name OR id and environment"},
					"name":             map[string]any{"type": "string"},
					"id":               map[string]any{"type": "integer"},
					"environment":      map[string]any{"type": "string"},
					"pinned":           map[string]any{"type": "boolean"},
				},
			},
		},
		{
			Name: "deploy_build_cancel", Handler: a.toolBuildCancel,
			Description: "Cancel a pending or running cloud build. Args: build_id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"build_id": map[string]any{"type": "integer"},
				},
				"required": []string{"build_id"},
			},
		},
		{
			Name: "deploy_artifact_download", Handler: a.toolArtifactDownload,
			Description: "Return the authenticated download URL and filename for a retained successful build artifact. Supports service ZIPs and mobile AAB, APK, IPA, or ZIP artifacts. Args: build_id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"build_id": map[string]any{"type": "integer"},
				},
				"required": []string{"build_id"},
			},
		},
		{
			Name: "deploy_cloud_backend_setup", Handler: a.toolCloudBackendSetup,
			Description: "Configure a cloud provider for this deployment environment. Codemagic discovers or creates its adapter app; Bitrise/Appcircle validate existing apps/configurations supplied in build_backend_config_json. All use Deploy's maintained native capsule runner. Args: name OR id, environment?, provider?, repository_url?, team_id?, workflow_id?, branch?, artifact_mode?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":                      map[string]any{"type": "string"},
					"id":                        map[string]any{"type": "integer"},
					"environment":               map[string]any{"type": "string"},
					"provider":                  map[string]any{"type": "string", "enum": []string{"codemagic", "bitrise", "appcircle"}},
					"connection_id":             map[string]any{"type": "integer"},
					"build_backend_config_json": map[string]any{"type": "string", "description": "For runner, set instance_id for an approved Instances host or runner_url for an existing runner."},
					"repository_url":            map[string]any{"type": "string"},
					"team_id":                   map[string]any{"type": "string"},
					"workflow_id":               map[string]any{"type": "string"},
					"branch":                    map[string]any{"type": "string"},
					"artifact_mode":             map[string]any{"type": "string", "enum": []string{"file", "store_upload"}},
				},
			},
		},
		{
			Name: "deploy_mobile_signing_setup", Handler: a.toolMobileSigningSetup,
			Description: "Create, configure, or repair a Deploy-managed Android upload identity or iOS distribution identity for the selected build provider. Existing identities survive deployment deletion and provider changes. rotate=true explicitly replaces key material. Args: name OR id, environment?, provider?, rotate?",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
					"provider":    map[string]any{"type": "string"},
					"rotate":      map[string]any{"type": "boolean"},
				},
			},
		},
		{
			Name: "deploy_mobile_signing_status", Handler: a.toolMobileSigningStatus,
			Description: "Return non-secret mobile signing provisioning status for a deployment environment. Args: name OR id, environment?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_store_get", Handler: a.toolStoreGet,
			Description: "Get the provider-neutral mobile store listing document, persisted provider state, and current readiness findings. Args: name OR id, environment?.",
			InputSchema: storeToolDeploymentSchema(nil),
		},
		{
			Name: "deploy_store_update", Handler: a.toolStoreUpdate,
			Description: "Create or replace the provider-neutral store listing document for an Android or iOS deployment. Existing builds and releases are unchanged. Args: name OR id, environment?, desired.",
			InputSchema: storeToolDeploymentSchema(map[string]any{
				"desired":      map[string]any{"type": "object", "description": "StoreDocument schema v1."},
				"desired_json": map[string]any{"type": "string", "description": "JSON alternative to desired."},
			}),
		},
		{
			Name: "deploy_store_plan", Handler: a.toolStorePlan,
			Description: "Return a non-mutating listing reconciliation plan and readiness findings. Args: name OR id, environment?, build_id?, strict?.",
			InputSchema: storeToolDeploymentSchema(map[string]any{
				"build_id": map[string]any{"type": "integer"},
				"strict":   map[string]any{"type": "boolean"},
			}),
		},
		{
			Name: "deploy_store_preflight", Handler: a.toolStorePreflight,
			Description: "Validate listing metadata, media, compliance attestations, and optional binary version compatibility before submission. Args: name OR id, environment?, build_id?, strict?.",
			InputSchema: storeToolDeploymentSchema(map[string]any{
				"build_id": map[string]any{"type": "integer"},
				"strict":   map[string]any{"type": "boolean"},
			}),
		},
		{
			Name: "deploy_store_apply", Handler: a.toolStoreApply,
			Description: "Idempotently reconcile selected listing scopes with App Store Connect or Google Play without building or submitting. Media can be limited to provider-neutral media_kinds; allow_partial applies each valid media kind independently. Args: name OR id, environment?, build_id?, scopes?, media_kinds?, allow_partial?, review_demo_password?.",
			InputSchema: storeToolDeploymentSchema(map[string]any{
				"build_id":             map[string]any{"type": "integer"},
				"scopes":               map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": storeScopeOrder}},
				"media_kinds":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional media kinds such as icon, feature_graphic, phone_screenshot, tablet_screenshot, app_preview, or review_attachment."},
				"allow_partial":        map[string]any{"type": "boolean", "description": "Apply independent ready scopes and return blocked/failed scopes separately."},
				"review_demo_password": map[string]any{"type": "string", "description": "One-shot Apple review password; sent to Apple and never stored by Deploy."},
			}),
		},
		{
			Name: "deploy_store_sync", Handler: a.toolStoreSync,
			Description: "Read the current listing state from App Store Connect or Google Play, persist a non-secret observed snapshot, and refresh the latest production release and provider review outcome. Args: name OR id, environment?.",
			InputSchema: storeToolDeploymentSchema(nil),
		},
		{
			Name: "deploy_store_release_approved", Handler: a.toolStoreReleaseApproved,
			Description: "Release an App Store version after Apple approval when it is waiting for manual developer release. Args: release_id.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"release_id": map[string]any{"type": "integer"}},
				"required":   []string{"release_id"},
			},
		},
		{
			Name: "deploy_distribution_status", Handler: a.toolDistributionStatus,
			Description: "Read the provider-backed test audience for a mobile channel. Apple returns TestFlight testers; Google Play returns Google Groups. Args: name OR id, environment?, channel?, release_id?, beta_group_id?, group_name?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":          map[string]any{"type": "string"},
					"id":            map[string]any{"type": "integer"},
					"environment":   map[string]any{"type": "string"},
					"channel":       map[string]any{"type": "string"},
					"release_id":    map[string]any{"type": "integer"},
					"beta_group_id": map[string]any{"type": "string"},
					"group_name":    map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_distribution_update", Handler: a.toolDistributionUpdate,
			Description: "Reconcile the desired test audience for a mobile channel and save it once the provider accepts it; a refused update saves nothing. Android uses exact Google Group replacement, including empty-list removal; iOS adds or invites individual testers without removing existing account access. Args: name OR id, environment?, channel?, release_id?, beta_group_id?, group_name?, audience?, google_groups?, install_url?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":          map[string]any{"type": "string"},
					"id":            map[string]any{"type": "integer"},
					"environment":   map[string]any{"type": "string"},
					"channel":       map[string]any{"type": "string"},
					"release_id":    map[string]any{"type": "integer"},
					"beta_group_id": map[string]any{"type": "string"},
					"group_name":    map[string]any{"type": "string"},
					"install_url":   map[string]any{"type": "string", "description": "Optional provider install/opt-in URL. Google Play requires this to be copied from Play Console."},
					"google_groups": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Android shorthand for a complete desired Google Group list."},
					"audience": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"kind":       map[string]any{"type": "string", "enum": []string{"individual", "group"}},
								"email":      map[string]any{"type": "string"},
								"first_name": map[string]any{"type": "string"},
								"last_name":  map[string]any{"type": "string"},
							},
							"required": []string{"kind", "email"},
						},
					},
				},
				"anyOf": []map[string]any{
					{"required": []string{"audience"}},
					{"required": []string{"google_groups"}},
				},
			},
		},
		{
			Name: "deploy_release_sync", Handler: a.toolReleaseSync,
			Description: "Refresh a mobile store release from its provider, including review submission/item state and the exact reviewed artifact when available. Also refreshes store readiness. Returns tester_warning when an internal TestFlight build is waiting and its group has no testers. Args: release_id.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"release_id": map[string]any{"type": "integer"}},
				"required":   []string{"release_id"},
			},
		},
		{
			Name: "deploy_release", Handler: a.toolRelease,
			Description: "Release a build. Services start a process; mobile builds publish to a store channel. A target tests_gate must have a passing verdict for this exact build (and its source digest); tests_override_reason releases anyway in an emergency and is recorded on the release. Args: build_id, environment?, channel?, rollout_fraction?, release_notes?, submit_for_review?, beta_group_id?, tests_override_reason?",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"build_id":              map[string]any{"type": "integer"},
					"environment":           map[string]any{"type": "string"},
					"channel":               map[string]any{"type": "string"},
					"rollout_fraction":      map[string]any{"type": "number"},
					"release_notes":         map[string]any{"type": "object"},
					"submit_for_review":     map[string]any{"type": "boolean"},
					"beta_group_id":         map[string]any{"type": "string"},
					"tests_override_reason": map[string]any{"type": "string", "description": "Emergency only: release even though the environment's Tests gate blocks. At least 10 characters; recorded on the release and emitted as deploy.tests_gate.overridden."},
				},
				"required": []string{"build_id"},
			},
		},
		{
			Name: "deploy_promote", Handler: a.toolPromote,
			Description: "Promote a tested service build between environments, or a mobile store release between channels without rebuilding/re-uploading. Mobile promotions run strict store readiness and provider validation first; validate_only stages and validates without committing. Mobile args: release_id or build_id, target_channel, validate_only?. Service args: source_environment?, target_environment?, build_id?",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":                  map[string]any{"type": "string"},
					"id":                    map[string]any{"type": "integer"},
					"source_environment":    map[string]any{"type": "string"},
					"target_environment":    map[string]any{"type": "string"},
					"build_id":              map[string]any{"type": "integer"},
					"release_id":            map[string]any{"type": "integer"},
					"target_channel":        map[string]any{"type": "string"},
					"rollout_fraction":      map[string]any{"type": "number"},
					"release_notes":         map[string]any{"type": "object"},
					"submit_for_review":     map[string]any{"type": "boolean"},
					"beta_group_id":         map[string]any{"type": "string"},
					"validate_only":         map[string]any{"type": "boolean"},
					"tests_override_reason": map[string]any{"type": "string", "description": "Emergency only: release even though the environment's Tests gate blocks. At least 10 characters; recorded on the release and emitted as deploy.tests_gate.overridden."},
				},
			},
		},
		{
			Name: "deploy_rollout", Handler: a.toolRollout,
			Description: "Change an Android production staged rollout. Args: release_id, fraction (0 < fraction <= 1).",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"release_id": map[string]any{"type": "integer"}, "fraction": map[string]any{"type": "number"},
			}, "required": []string{"release_id", "fraction"}},
		},
		{
			Name: "deploy_halt", Handler: a.toolHalt,
			Description: "Halt an Android staged rollout or expire an iOS TestFlight build. Args: release_id.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"release_id": map[string]any{"type": "integer"}}, "required": []string{"release_id"}},
		},
		{
			Name: "deploy_status", Handler: a.toolStatus,
			Description: "Current build + release status, URL, last 10 builds. Args: name OR id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_logs", Handler: a.toolLogs,
			Description: "Tail build or runtime logs, including Codemagic provider step output. Args: build_id OR release_id, tail? (lines, default 200).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"build_id":   map[string]any{"type": "integer"},
					"release_id": map[string]any{"type": "integer"},
					"tail":       map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name: "deploy_stop", Handler: a.toolStop,
			Description: "Stop the live release. Args: name OR id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_destroy", Handler: a.toolDestroy,
			Description: "Stop, drop deployment, delete builds and artifacts. Args: name OR id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_attach_domain", Handler: a.toolAttachDomain,
			Description: "Attach an FQDN to a deployment via the Domains app. Validates the FQDN sits under a registered domain, then upserts a DNS record pointing at the deploy. Target resolves: explicit `target` -> the deploy app's `public_host` config -> the box's own IP (auto-derived from APTEVA_PUBLIC_URL). Record type is inferred from the target -- IP -> A, hostname -> CNAME -- unless `type` is passed. Args: name OR id, fqdn, target?, type? (CNAME|A), ttl?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
					"fqdn":        map[string]any{"type": "string"},
					"target":      map[string]any{"type": "string"},
					"type":        map[string]any{"type": "string", "enum": []string{"CNAME", "A"}},
					"ttl":         map[string]any{"type": "integer"},
				},
				"required": []string{"fqdn"},
			},
		},
		{
			Name: "deploy_detach_domain", Handler: a.toolDetachDomain,
			Description: "Clear a deployment's domain link. Best-effort deletes the DNS record via the Domains app and clears the deployment's domain field. Args: name OR id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_list_routes", Handler: a.toolListRoutes,
			Description: "List live deployments as a route table for the host-based proxy. Returns [{slug, port, domain, status}]; only deployments with a current_release in 'live' or 'starting' status are returned. Used by the server, not by agents.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name: "deploy_health", Handler: a.toolHealth,
			Description: "Health snapshot for this project's deployments plus build-artifact retention status. Returns deployments whose current release is unexpectedly stopped, crashed, failed, stuck starting, paused or publicly unhealthy. Includes how long each has been unhealthy and the auto-restart attempt count. Designed for a jobs cron / alert worker to poll on a tight interval: an empty `unhealthy` list means releases are fine. Args: (none, project_id from context).",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name: "deploy_update", Handler: a.toolUpdate,
			Description: "Mutate deployment environment config, including build_backend and build_backend_config_json, without recreating it. New values apply to the next build.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":                      map[string]any{"type": "string"},
					"id":                        map[string]any{"type": "integer"},
					"environment":               map[string]any{"type": "string"},
					"description":               map[string]any{"type": "string"},
					"source_ref":                map[string]any{"type": "string"},
					"framework":                 map[string]any{"type": "string"},
					"build_cmd":                 map[string]any{"type": "string"},
					"build_backend":             map[string]any{"type": "string", "enum": []string{"local", "runner", "codemagic", "github_actions", "bitrise", "appcircle"}},
					"build_backend_config_json": map[string]any{"type": "string", "description": "For runner, set instance_id for an approved Instances host or runner_url for an existing runner."},
					"start_cmd":                 map[string]any{"type": "string"},
					"port_hint":                 map[string]any{"type": "integer"},
					"env_json":                  map[string]any{"type": "string"},
					"source_extra_json":         map[string]any{"type": "string"},
					"target_config_json":        map[string]any{"type": "string"},
					"tests_gate_change_reason":  map[string]any{"type": "string", "description": "Required to remove a required tests_gate, turn required off or change its suite (at least 10 characters)."},
				},
			},
		},
		{
			Name: "deploy_restart", Handler: a.toolRestart,
			Description: "Re-spawn the current release with whatever config the deployment row now holds. Authoritative stop (port guaranteed free), then runRelease against the same build_id — so a config-only change (env_json, port_hint, start_cmd) takes effect without rebuilding. Errors if there is no current release to restart. Args: name OR id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name: "deploy_set_env", Handler: a.toolSetEnv,
			Description: "Merge-update the deployment's env_json without round-tripping the full blob. Existing keys are preserved; supplied keys overwrite. Pass `restart: true` to apply immediately via deploy_restart. Args: name OR id, env (object of string→string), restart? (default false).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string"},
					"id":          map[string]any{"type": "integer"},
					"environment": map[string]any{"type": "string"},
					"env":         map[string]any{"type": "object"},
					"restart":     map[string]any{"type": "boolean"},
				},
			},
		},
	}
}

// ─── tool handlers ────────────────────────────────────────────────

func (a *App) toolInit(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	domainArg := strings.TrimSpace(strArg(args, "domain"))
	// When the Domains app is installed, route the inline `domain` arg
	// through the attach flow (validates ownership, writes DNS). When
	// it isn't, fall through to the historical free-text behavior so
	// installs without Domains still work.
	domainsOn := domainArg != "" && a.domainsAvailable(ctx)
	in := CreateDeploymentInput{
		Name:             strArg(args, "name"),
		TargetKind:       normalizeTargetKind(strArg(args, "target_kind")),
		Description:      strArg(args, "description"),
		SourceKind:       strArg(args, "source_kind"),
		SourceRef:        strArg(args, "source_ref"),
		SourceExtraJSON:  strArg(args, "source_extra_json"),
		Framework:        strArg(args, "framework"),
		BuildCmd:         strArg(args, "build_cmd"),
		BuildBackend:     normalizeBuildBackend(strArg(args, "build_backend")),
		BuildBackendJSON: strArg(args, "build_backend_config_json"),
		StartCmd:         strArg(args, "start_cmd"),
		PortHint:         intArg(args, "port_hint"),
		EnvJSON:          strArg(args, "env_json"),
		TargetConfigJSON: strArg(args, "target_config_json"),
	}
	if err := validateBuildBackendSelection(in.BuildBackend, defaultStr(in.BuildBackendJSON, "{}")); err != nil {
		return nil, err
	}
	if _, err := sourceBuildSubdir(&Deployment{SourceKind: in.SourceKind, SourceExtraJSON: in.SourceExtraJSON}); err != nil {
		return nil, err
	}
	if in.TargetKind != "service" && !isAppPlatform(in.TargetKind) && in.TargetKind != "artifact" {
		return nil, fmt.Errorf("target_kind %q not supported (service|android|ios|macos|artifact)", in.TargetKind)
	}
	if isAppPlatform(in.TargetKind) {
		if in.Framework == "" {
			in.Framework = in.TargetKind
		}
		if in.Framework != in.TargetKind {
			return nil, fmt.Errorf("target_kind %q requires framework %q", in.TargetKind, in.TargetKind)
		}
		if domainArg != "" {
			return nil, errors.New("domains apply to service deployments; put the backend URL in the mobile environment config")
		}
	}
	if !domainsOn {
		in.Domain = domainArg
	}
	if err := validateName(in.Name); err != nil {
		return nil, err
	}
	d, err := dbCreateDeployment(ctx.AppDB(), pid, in)
	if err != nil {
		return nil, err
	}
	env, err := dbEnsureProductionEnvironment(ctx.AppDB(), d)
	if err != nil {
		return nil, err
	}
	effective := effectiveDeploymentForEnvironment(d, env)
	emit("deploy.created", map[string]any{
		"deployment_id": d.ID, "name": d.Name, "source_kind": d.SourceKind,
	})
	if domainsOn {
		attachRes, err := a.attachDomain(ctx, effective, attachDomainSpec{FQDN: domainArg})
		if err != nil {
			// Don't roll back the deployment — the user can fix the
			// domain wiring (or detach) without losing the binding.
			return map[string]any{"deployment": d, "domain_error": err.Error()}, nil
		}
		d, _ = dbGetDeployment(ctx.AppDB(), pid, d.ID)
		return map[string]any{"deployment": d, "attach": attachRes}, nil
	}
	return map[string]any{"deployment": d}, nil
}

func (a *App) toolList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	include := boolArg(args, "include_archived")
	rows, err := dbListDeployments(ctx.AppDB(), pid, include)
	if err != nil {
		return nil, err
	}
	return map[string]any{"deployments": rows, "count": len(rows)}, nil
}

func (a *App) toolGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	builds, _ := dbListBuildsForEnv(ctx.AppDB(), d.ID, d.EnvironmentID, 10)
	releases, _ := dbListReleasesForEnv(ctx.AppDB(), d.ID, d.EnvironmentID, 10)
	var current *Release
	if d.CurrentReleaseID != nil {
		current, _ = dbGetRelease(ctx.AppDB(), *d.CurrentReleaseID)
	}
	envs, _ := dbListEnvironments(ctx.AppDB(), d.ID, false)
	return map[string]any{
		"deployment":      d,
		"environments":    envs,
		"builds":          buildsWithArtifactDownloadURLs(builds, d.ProjectID),
		"releases":        releases,
		"current_release": current,
		"routing":         routingStatus(d),
		"url":             a.deploymentURL(d, current),
	}, nil
}

func (a *App) toolEnvList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupBaseDeployment(args)
	if err != nil {
		return nil, err
	}
	envs, err := dbListEnvironments(ctx.AppDB(), d.ID, boolArg(args, "include_archived"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"deployment": d, "environments": envs, "count": len(envs)}, nil
}

func (a *App) toolEnvCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupBaseDeployment(args)
	if err != nil {
		return nil, err
	}
	name := normalizeEnvironmentName(strArg(args, "environment"))
	if name == "" || name == defaultEnvironmentName {
		return nil, errors.New("environment must be a non-production name")
	}
	fromName := normalizeEnvironmentName(strArg(args, "from_environment"))
	from, err := dbGetEnvironmentByName(ctx.AppDB(), d.ID, fromName)
	if err != nil {
		return nil, err
	}
	if from == nil && fromName == defaultEnvironmentName {
		from, err = dbEnsureProductionEnvironment(ctx.AppDB(), d)
	}
	if err != nil {
		return nil, err
	}
	if from == nil {
		return nil, fmt.Errorf("source environment %q not found", fromName)
	}
	in := CreateEnvironmentInput{
		Name: name, Description: from.Description,
		SourceRef: from.SourceRef, SourceExtraJSON: from.SourceExtraJSON,
		Framework: from.Framework, BuildCmd: from.BuildCmd,
		BuildBackend: from.BuildBackend, BuildBackendJSON: from.BuildBackendJSON,
		StartCmd: from.StartCmd,
		PortHint: from.PortHint, EnvJSON: from.EnvJSON, TargetConfigJSON: from.TargetConfigJSON,
	}
	applyEnvironmentInputOverrides(&in, args)
	if err := validateBuildBackendSelection(in.BuildBackend, defaultStr(in.BuildBackendJSON, "{}")); err != nil {
		return nil, err
	}
	env, err := dbCreateEnvironment(ctx.AppDB(), d.ID, in)
	if err != nil {
		return nil, err
	}
	emit("deploy.environment.created", map[string]any{"deployment_id": d.ID, "environment_id": env.ID, "environment": env.Name})
	return map[string]any{"environment": env, "deployment": effectiveDeploymentForEnvironment(d, env)}, nil
}

func (a *App) toolEnvUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, env, err := a.lookupEnvironment(args)
	if err != nil {
		return nil, err
	}
	fields := environmentFieldsFromArgs(args)
	if len(fields) == 0 {
		return nil, errors.New("no mutable fields supplied")
	}
	nextBackend := env.BuildBackend
	nextBackendJSON := env.BuildBackendJSON
	if value, ok := fields["build_backend"].(string); ok {
		nextBackend = normalizeBuildBackend(value)
		fields["build_backend"] = nextBackend
	}
	if value, ok := fields["build_backend_config_json"].(string); ok {
		nextBackendJSON = value
	}
	if err := validateBuildBackendSelection(nextBackend, nextBackendJSON); err != nil {
		return nil, err
	}
	if err := dbUpdateEnvironment(ctx.AppDB(), env.ID, fields); err != nil {
		return nil, err
	}
	if env.Name == defaultEnvironmentName {
		_ = dbUpdateDeployment(ctx.AppDB(), d.ProjectID, d.ID, fields)
	}
	freshEnv, _ := dbGetEnvironment(ctx.AppDB(), env.ID)
	emit("deploy.environment.updated", map[string]any{"deployment_id": d.ID, "environment_id": env.ID, "environment": env.Name, "fields": keysOf(fields)})
	return map[string]any{"environment": freshEnv, "deployment": effectiveDeploymentForEnvironment(d, freshEnv), "applied": keysOf(fields)}, nil
}

func (a *App) toolEnvDestroy(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, env, err := a.lookupEnvironment(args)
	if err != nil {
		return nil, err
	}
	if env.Name == defaultEnvironmentName {
		return nil, errors.New("production environment cannot be destroyed")
	}
	if err := dbUpdateEnvironment(ctx.AppDB(), env.ID, map[string]any{"archived_at": nowUTC()}); err != nil {
		return nil, err
	}
	effective := effectiveDeploymentForEnvironment(d, env)
	a.cancelDeploymentBuilds(effective)
	if _, err := a.stopDeployment(effective); err != nil {
		return nil, err
	}
	if err := a.setIntent(effective, "archived", 0); err != nil {
		return nil, err
	}
	if effective.DomainRecordID != "" || effective.Domain != "" {
		_ = a.detachDomain(ctx, effective)
	}
	if err := a.stopRunningReleasesForDeployment(d.ID, env.ID, 5*time.Second); err != nil {
		return nil, err
	}
	if err := dbUpdateEnvironment(ctx.AppDB(), env.ID, map[string]any{"archived_at": nowUTC(), "current_release_id": nil}); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(filepath.Join(a.dataDir, "store-assets", strconv.FormatInt(d.ID, 10), strconv.FormatInt(env.ID, 10)))
	_ = os.RemoveAll(filepath.Join(a.dataDir, "static-assets", strconv.FormatInt(d.ID, 10), strconv.FormatInt(env.ID, 10)))
	emit("deploy.environment.destroyed", map[string]any{"deployment_id": d.ID, "environment_id": env.ID, "environment": env.Name})
	return map[string]any{"destroyed": true, "environment": env.Name, "environment_id": env.ID}, nil
}

func (a *App) toolBuild(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	var releaseOpts *releaseOptions
	if boolArg(args, "release") {
		opts := releaseOptionsFromArgs(args)
		releaseOpts = &opts
	}
	build, err := a.submitBuild(d, releaseOpts)
	if err != nil {
		return nil, err
	}
	res := map[string]any{"build": buildWithArtifactDownloadURL(build, d.ProjectID)}
	res["release_requested"] = releaseOpts != nil

	return res, nil
}

func (a *App) toolBuildCancel(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	buildID := int64(intArg(args, "build_id"))
	if buildID == 0 {
		return nil, errors.New("build_id required")
	}
	build, err := dbGetBuild(ctx.AppDB(), buildID)
	if err != nil || build == nil {
		return nil, fmt.Errorf("build %d not found", buildID)
	}
	d, err := dbGetDeployment(ctx.AppDB(), pid, build.DeploymentID)
	if err != nil || d == nil {
		return nil, fmt.Errorf("build %d not found in this project", buildID)
	}
	cancelled, err := a.cancelCloudBuild(context.Background(), build)
	if err != nil {
		return nil, err
	}
	return map[string]any{"build": cancelled, "cancelled": cancelled.Status == "cancelled"}, nil
}

func (a *App) toolArtifactDownload(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	buildID := int64(intArg(args, "build_id"))
	if buildID == 0 {
		return nil, errors.New("build_id required")
	}
	build, err := dbGetBuild(ctx.AppDB(), buildID)
	if err != nil || build == nil {
		return nil, fmt.Errorf("build %d not found", buildID)
	}
	deployment, err := dbGetDeployment(ctx.AppDB(), pid, build.DeploymentID)
	if err != nil || deployment == nil {
		return nil, fmt.Errorf("build %d not found in this project", buildID)
	}
	artifact, err := resolveBuildArtifactDownload(deployment, build)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"build":                 buildWithArtifactDownloadURL(build, pid),
		"artifact_download_url": buildArtifactDownloadURL(build.ID, pid),
		"filename":              artifact.Filename,
		"content_type":          "application/octet-stream",
		"size":                  artifact.Size,
	}, nil
}

func (a *App) toolCloudBackendSetup(_ *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	return a.setupCloudBackend(context.Background(), d, cloudBackendSetupInput{
		ConnectionID: int64(intArg(args, "connection_id")), ConfigJSON: strArg(args, "build_backend_config_json"),
		Provider: strArg(args, "provider"), RepositoryURL: strArg(args, "repository_url"),
		TeamID: strArg(args, "team_id"), WorkflowID: strArg(args, "workflow_id"),
		Branch: strArg(args, "branch"), ArtifactMode: strArg(args, "artifact_mode"),
	})
}

func (a *App) toolMobileSigningSetup(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	return a.setupMobileSigning(context.Background(), d, strArg(args, "provider"), boolArg(args, "rotate"))
}

func (a *App) toolMobileSigningStatus(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	setups, err := dbListMobileSigningSetups(ctx.AppDB(), d.ID, d.EnvironmentID)
	if err != nil {
		return nil, err
	}
	identities := []MobileSigningIdentity{}
	seen := map[int64]bool{}
	for i := range setups {
		if setups[i].IdentityID <= 0 || seen[setups[i].IdentityID] {
			continue
		}
		identity, getErr := dbGetMobileSigningIdentityByID(ctx.AppDB(), setups[i].IdentityID)
		if getErr != nil {
			return nil, getErr
		}
		if identity != nil {
			identities = append(identities, *identity)
			seen[identity.ID] = true
		}
	}
	return map[string]any{
		"deployment_id":  d.ID,
		"environment_id": d.EnvironmentID,
		"environment":    d.EnvironmentName,
		"setups":         setups,
		"identities":     identities,
		"signing":        mobileSigningStatusSummary(d, setups, identities),
		"count":          len(setups),
	}, nil
}

func storeToolDeploymentSchema(extra map[string]any) map[string]any {
	properties := map[string]any{
		"name":        map[string]any{"type": "string"},
		"id":          map[string]any{"type": "integer"},
		"environment": map[string]any{"type": "string"},
	}
	for key, value := range extra {
		properties[key] = value
	}
	return map[string]any{"type": "object", "properties": properties}
}

func (a *App) toolStoreGet(_ *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	if mobileStoreProvider(d.TargetKind) == "" {
		return nil, errors.New("store listing is only available for Android and iOS deployments")
	}
	cfg, doc, err := a.mobileStoreConfig(d)
	if err != nil {
		return nil, err
	}
	preflight := validateStoreDocument(a.dataDir, d, nil, cfg, doc, false)
	appendProviderReadinessFindings(&preflight, d, cfg)
	response := map[string]any{
		"deployment_id": d.ID, "environment_id": d.EnvironmentID,
		"platform": d.TargetKind, "provider": mobileStoreProvider(d.TargetKind),
		"config": cfg, "desired": doc, "preflight": preflight,
	}
	release, releaseErr := latestProductionMobileRelease(globalCtx.AppDB(), d)
	addMobileStoreReleaseState(response, release, releaseErr)
	return response, nil
}

func (a *App) toolStoreUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	var doc StoreDocument
	switch desired := args["desired"].(type) {
	case map[string]any:
		raw, marshalErr := json.Marshal(desired)
		if marshalErr != nil {
			return nil, marshalErr
		}
		doc, err = parseStoreDocument(string(raw), d.TargetKind)
	default:
		doc, err = parseStoreDocument(strArg(args, "desired_json"), d.TargetKind)
	}
	if err != nil {
		return nil, err
	}
	cfg, err := dbUpsertMobileStoreConfig(ctx.AppDB(), d, doc)
	if err != nil {
		return nil, err
	}
	a.pruneUnreferencedStoreAssets(d, doc)
	preflight := validateStoreDocument(a.dataDir, d, nil, cfg, doc, false)
	appendProviderReadinessFindings(&preflight, d, cfg)
	_ = dbUpdateMobileStoreState(ctx.AppDB(), cfg.ID, cfg.Status, "", mustJSON(preflight), "", cfg.LastError)
	cfg, _ = dbGetMobileStoreConfig(ctx.AppDB(), d.ID, d.EnvironmentID, d.TargetKind)
	emit("deploy.store.updated", map[string]any{"deployment_id": d.ID, "environment_id": d.EnvironmentID, "provider": cfg.Provider})
	return map[string]any{"config": cfg, "desired": doc, "preflight": preflight}, nil
}

func storeBuildFromArgs(ctx *sdk.AppCtx, d *Deployment, args map[string]any) (*Build, error) {
	id := int64(intArg(args, "build_id"))
	if id == 0 {
		return nil, nil
	}
	build, err := dbGetBuild(ctx.AppDB(), id)
	if err != nil || build == nil || build.DeploymentID != d.ID || (d.EnvironmentID > 0 && build.EnvironmentID != d.EnvironmentID) {
		return nil, fmt.Errorf("build %d not found for deployment environment", id)
	}
	return build, nil
}

func (a *App) toolStorePlan(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	build, err := storeBuildFromArgs(ctx, d, args)
	if err != nil {
		return nil, err
	}
	return a.storePlan(d, build, boolArg(args, "strict"))
}

func (a *App) toolStorePreflight(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	build, err := storeBuildFromArgs(ctx, d, args)
	if err != nil {
		return nil, err
	}
	cfg, doc, err := a.mobileStoreConfig(d)
	if err != nil {
		return nil, err
	}
	preflight := validateStoreDocument(a.dataDir, d, build, cfg, doc, boolArg(args, "strict"))
	appendProviderReadinessFindings(&preflight, d, cfg)
	if err := persistStorePreflightState(ctx.AppDB(), cfg, preflight); err != nil {
		return nil, err
	}
	return preflight, nil
}

func (a *App) toolStoreApply(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	build, err := storeBuildFromArgs(ctx, d, args)
	if err != nil {
		return nil, err
	}
	result, err := a.applyStoreConfigScoped(d, build, true, StoreApplyRequest{
		Scopes: stringSliceValue(args["scopes"]), MediaKinds: stringSliceValue(args["media_kinds"]), AllowPartial: boolArg(args, "allow_partial"),
		ReviewDemoPassword: strArg(args, "review_demo_password"),
	})
	if err != nil {
		return nil, err
	}
	emit("deploy.store.applied", map[string]any{"deployment_id": d.ID, "environment_id": d.EnvironmentID, "provider": result.Config.Provider, "status": result.Status})
	return result, nil
}

func (a *App) toolStoreSync(_ *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	cfg, observed, err := a.observeStoreConfig(d)
	if err != nil {
		return nil, err
	}
	response := map[string]any{"config": cfg, "observed": observed}
	release, releaseErr := a.syncLatestProductionMobileRelease(d)
	addMobileStoreReleaseState(response, release, releaseErr)
	return response, nil
}

func (a *App) toolStoreReleaseApproved(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := int64(intArg(args, "release_id"))
	if id == 0 {
		return nil, errors.New("release_id required")
	}
	rel, err := dbGetRelease(ctx.AppDB(), id)
	if err != nil || rel == nil {
		return nil, fmt.Errorf("release %d not found", id)
	}
	updated, err := a.releaseApprovedMobileVersion(rel)
	if err != nil {
		return nil, err
	}
	return map[string]any{"release": updated, "release_requested": true}, nil
}

func (a *App) toolRelease(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	bid := int64(intArg(args, "build_id"))
	if bid == 0 {
		return nil, errors.New("build_id required")
	}
	build, err := dbGetBuild(ctx.AppDB(), bid)
	if err != nil || build == nil {
		return nil, fmt.Errorf("build %d not found", bid)
	}
	d, err := dbGetDeployment(ctx.AppDB(), pid, build.DeploymentID)
	if err != nil || d == nil {
		return nil, errors.New("deployment not found for that build")
	}
	if envName := strArg(args, "environment"); envName != "" {
		env, err := dbGetEnvironmentByName(ctx.AppDB(), d.ID, envName)
		if err != nil || env == nil {
			return nil, fmt.Errorf("environment %q not found", normalizeEnvironmentName(envName))
		}
		d = effectiveDeploymentForEnvironment(d, env)
	} else if build.EnvironmentID > 0 {
		env, err := dbGetEnvironment(ctx.AppDB(), build.EnvironmentID)
		if err != nil || env == nil {
			return nil, errors.New("environment not found for that build")
		}
		d = effectiveDeploymentForEnvironment(d, env)
	} else if env, err := dbEnsureProductionEnvironment(ctx.AppDB(), d); err == nil && env != nil {
		d = effectiveDeploymentForEnvironment(d, env)
	}
	rel, err := a.runReleaseWithOptions(d, build, releaseOptionsFromArgs(args))
	if err != nil {
		return nil, err
	}
	return map[string]any{"release": rel, "url": a.deploymentURL(d, rel)}, nil
}

func (a *App) toolPromote(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	base, err := a.lookupBaseDeployment(args)
	if err != nil {
		return nil, err
	}
	if base.TargetKind == "artifact" {
		return a.toolPromoteArtifact(ctx, base, args)
	}
	if isAppPlatform(base.TargetKind) {
		return a.toolPromoteMobile(ctx, base, args)
	}
	sourceName := normalizeEnvironmentName(defaultStr(strArg(args, "source_environment"), "staging"))
	targetName := normalizeEnvironmentName(defaultStr(strArg(args, "target_environment"), defaultEnvironmentName))
	targetEnv, err := dbGetEnvironmentByName(ctx.AppDB(), base.ID, targetName)
	if err != nil {
		return nil, err
	}
	if targetEnv == nil && targetName == defaultEnvironmentName {
		targetEnv, err = dbEnsureProductionEnvironment(ctx.AppDB(), base)
	}
	if err != nil {
		return nil, err
	}
	if targetEnv == nil {
		return nil, fmt.Errorf("target environment %q not found", targetName)
	}

	var build *Build
	if bid := int64(intArg(args, "build_id")); bid != 0 {
		build, err = dbGetBuild(ctx.AppDB(), bid)
		if err != nil || build == nil || build.DeploymentID != base.ID {
			return nil, fmt.Errorf("build %d not found for deployment", bid)
		}
	} else {
		sourceEnv, err := dbGetEnvironmentByName(ctx.AppDB(), base.ID, sourceName)
		if err != nil || sourceEnv == nil {
			return nil, fmt.Errorf("source environment %q not found", sourceName)
		}
		if sourceEnv.CurrentReleaseID != nil {
			rel, _ := dbGetRelease(ctx.AppDB(), *sourceEnv.CurrentReleaseID)
			if rel != nil {
				build, _ = dbGetBuild(ctx.AppDB(), rel.BuildID)
			}
		}
		if build == nil {
			builds, _ := dbListBuildsForEnv(ctx.AppDB(), base.ID, sourceEnv.ID, 10)
			for i := range builds {
				if builds[i].Status == "succeeded" {
					build = &builds[i]
					break
				}
			}
		}
	}
	if build == nil {
		return nil, errors.New("no succeeded source build found to promote")
	}
	target := effectiveDeploymentForEnvironment(base, targetEnv)
	rel, err := a.runReleaseWithOptions(target, build, releaseOptions{TestsOverrideReason: strArg(args, "tests_override_reason")})
	if err != nil {
		return nil, err
	}
	emit("deploy.promoted", map[string]any{
		"deployment_id": base.ID, "build_id": build.ID,
		"source_environment": sourceName, "target_environment": targetName,
		"release_id": rel.ID,
	})
	return map[string]any{"build": buildWithArtifactDownloadURL(build, target.ProjectID), "release": rel, "deployment": target, "url": a.deploymentURL(target, rel)}, nil
}

func (a *App) toolStatus(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	builds, _ := dbListBuildsForEnv(ctx.AppDB(), d.ID, d.EnvironmentID, 10)
	releases, _ := dbListReleasesForEnv(ctx.AppDB(), d.ID, d.EnvironmentID, 20)
	var current *Release
	if d.CurrentReleaseID != nil {
		current, _ = dbGetRelease(ctx.AppDB(), *d.CurrentReleaseID)
	}
	return map[string]any{
		"deployment":      d,
		"builds":          buildsWithArtifactDownloadURLs(builds, d.ProjectID),
		"releases":        releases,
		"current_release": current,
		"routing":         routingStatus(d),
		"url":             a.deploymentURL(d, current),
	}, nil
}

func (a *App) toolLogs(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	project, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	tail := intArg(args, "tail")
	if tail == 0 {
		tail = 200
	}
	if bid := int64(intArg(args, "build_id")); bid != 0 {
		b, err := scopedBuild(ctx.AppDB(), project, bid)
		if err != nil || b == nil {
			return nil, fmt.Errorf("build %d not found", bid)
		}
		body, err := a.buildLog(context.Background(), b, tail)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "build", "build_id": bid, "log": body}, nil
	}
	if rid := int64(intArg(args, "release_id")); rid != 0 {
		r, err := scopedRelease(ctx.AppDB(), project, rid)
		if err != nil || r == nil {
			return nil, fmt.Errorf("release %d not found", rid)
		}
		body, err := tailFile(r.LogPath, tail)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "release", "release_id": rid, "log": body}, nil
	}
	return nil, errors.New("build_id or release_id required")
}

func (a *App) toolStop(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	return a.stopDeployment(d)
}

func (a *App) toolDestroy(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	if envName := normalizeEnvironmentName(strArg(args, "environment")); envName != defaultEnvironmentName {
		return a.toolEnvDestroy(ctx, args)
	}
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	if _, err := ctx.AppDB().Exec(`UPDATE deployments SET archived_at=? WHERE id=? AND project_id=?`, nowUTC(), d.ID, pid); err != nil {
		return nil, err
	}
	environments, err := dbListEnvironments(ctx.AppDB(), d.ID, false)
	if err != nil {
		return nil, err
	}
	base, err := dbGetDeploymentByID(ctx.AppDB(), d.ID)
	if err != nil {
		return nil, err
	}
	for i := range environments {
		effective := effectiveDeploymentForEnvironment(base, &environments[i])
		a.cancelDeploymentBuilds(effective)
		if _, err := a.stopDeployment(effective); err != nil {
			return nil, err
		}
		_ = a.setIntent(effective, "archived", 0)
		if effective.Domain != "" || effective.DomainRecordID != "" {
			if err := a.detachDomain(ctx, effective); err != nil {
				return nil, err
			}
		}
	}
	// Drop the DNS record before deleting the row so the deployment's
	// link metadata is still around for detach to work.
	if d.DomainRecordID != "" {
		_ = a.detachDomain(ctx, d)
	}
	// Stop every live/starting release across every environment first
	// so deleting the DB row cannot strand an environment process.
	if err := a.stopRunningReleasesForDeployment(d.ID, 0, 5*time.Second); err != nil {
		return nil, err
	}
	// Capture build rows before the CASCADE wipes them so artifact
	// directories can still be deleted from disk.
	builds, _ := dbListBuilds(ctx.AppDB(), d.ID, 100000)
	// Delete the row (CASCADE wipes builds + releases + events + leases).
	if err := dbDeleteDeployment(ctx.AppDB(), pid, d.ID); err != nil {
		return nil, err
	}
	a.removeBuildDirs(builds)
	_ = os.RemoveAll(filepath.Join(a.dataDir, "store-assets", strconv.FormatInt(d.ID, 10)))
	_ = os.RemoveAll(filepath.Join(a.dataDir, "static-assets", strconv.FormatInt(d.ID, 10)))
	emit("deploy.destroyed", map[string]any{"deployment_id": d.ID, "name": d.Name})
	return map[string]any{"destroyed": true, "id": d.ID}, nil
}

func (a *App) toolAttachDomain(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	if d.TargetKind != "service" {
		return nil, errors.New("domains apply to service deployments, not mobile binaries")
	}
	spec := attachDomainSpec{
		FQDN:   strArg(args, "fqdn"),
		Target: strArg(args, "target"),
		Type:   strArg(args, "type"),
		TTL:    intArg(args, "ttl"),
	}
	attachRes, err := a.attachDomain(ctx, d, spec)
	if err != nil {
		return nil, err
	}
	pid, _ := resolveProjectFromArgs(args)
	out := d
	if d.EnvironmentID > 0 {
		base, _ := dbGetDeployment(ctx.AppDB(), pid, d.ID)
		env, _ := dbGetEnvironment(ctx.AppDB(), d.EnvironmentID)
		if base != nil && env != nil {
			out = effectiveDeploymentForEnvironment(base, env)
		}
	} else {
		out, _ = dbGetDeployment(ctx.AppDB(), pid, d.ID)
	}
	return map[string]any{"deployment": out, "attach": attachRes}, nil
}

func (a *App) toolDetachDomain(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	res := map[string]any{"detached": true, "id": d.ID, "fqdn": d.Domain}
	if err := a.detachDomain(ctx, d); err != nil {
		// Domain row was cleared either way; surface the registrar
		// error so the user can clean it up manually if needed.
		res["registrar_error"] = err.Error()
	}
	return res, nil
}

type RouteEntry struct {
	Slug      string `json:"slug"`
	ProjectID string `json:"project_id,omitempty"`
	Port      int    `json:"port"`
	Domain    string `json:"domain,omitempty"`
	Status    string `json:"status"`
}

// toolListRoutes is the server's pull-side: a small, no-secrets shape
// it can refresh into its route table on a 5-second tick.
func (a *App) toolListRoutes(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	releases, err := dbListLiveReleases(ctx.AppDB())
	if err != nil {
		return nil, err
	}
	out := make([]RouteEntry, 0, len(releases))
	for _, r := range releases {
		d, err := a.deploymentForRelease(&r)
		if err != nil || d == nil {
			continue
		}
		out = append(out, RouteEntry{
			Slug: d.Name, ProjectID: d.ProjectID, Port: r.Port,
			Domain: d.Domain, Status: r.Status,
		})
	}
	return map[string]any{"routes": out, "count": len(out)}, nil
}

// toolHealth includes the latest asynchronous public checks. No outbound
// request runs on the panel or alert sink's polling path.
func (a *App) toolHealth(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	deps, err := dbListDeployments(ctx.AppDB(), pid, false /* include archived */)
	if err != nil {
		return nil, err
	}
	type unhealthyEntry struct {
		DeploymentID  int64           `json:"deployment_id"`
		EnvironmentID int64           `json:"environment_id,omitempty"`
		Environment   string          `json:"environment,omitempty"`
		Name          string          `json:"name"`
		Domain        string          `json:"domain,omitempty"`
		Status        string          `json:"status"`
		ReleaseID     int64           `json:"release_id,omitempty"`
		Reason        string          `json:"reason,omitempty"`
		UnhealthyForS int             `json:"unhealthy_for_s"` // seconds since the bad state began
		AutoRestart   autoRestartInfo `json:"auto_restart"`
	}
	out := []unhealthyEntry{}
	checks := []publicHealthResult{}
	a.publicMu.RLock()
	public := a.publicResults
	a.publicMu.RUnlock()
	now := time.Now().UTC()
	for _, d := range deps {
		envs, err := dbListEnvironments(ctx.AppDB(), d.ID, false)
		if err != nil || len(envs) == 0 {
			if env, err := dbEnsureProductionEnvironment(ctx.AppDB(), &d); err == nil && env != nil {
				envs = []DeploymentEnvironment{*env}
			}
		}
		for _, env := range envs {
			effective := effectiveDeploymentForEnvironment(&d, &env)
			a.autoRestartMu.Lock()
			ar := a.autoRestartState[autoRestartStateKey(d.ID, env.ID)]
			a.autoRestartMu.Unlock()
			id, err := currentOrIntendedRelease(effective)
			if err != nil {
				return nil, err
			}
			if id == 0 {
				continue
			}
			rel, err := dbGetRelease(ctx.AppDB(), id)
			if err != nil {
				return nil, err
			}
			if rel == nil || rel.DeploymentID != d.ID || rel.EnvironmentID != env.ID {
				continue
			}
			if rel.Status == "stopped" || ar.Paused {
				var desired string
				err := ctx.AppDB().QueryRow(`SELECT desired_state FROM deployment_intents WHERE deployment_id=? AND environment_id=?`, d.ID, env.ID).Scan(&desired)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				if desired != "running" {
					continue
				}
			}
			var entry *unhealthyEntry
			switch rel.Status {
			case "live":
				for _, host := range deploymentHosts(effective) {
					result, ok := public[publicCheckKey{rel.ID, host}]
					if !ok || result.ReleaseID != rel.ID {
						continue
					}
					checks = append(checks, result)
					if result.Reason != "" {
						out = append(out, unhealthyEntry{DeploymentID: d.ID, EnvironmentID: env.ID, Environment: env.Name, Name: d.Name, Domain: host, Status: "public_unhealthy", ReleaseID: rel.ID, Reason: result.Reason, UnhealthyForS: int(now.Sub(result.Since).Seconds()), AutoRestart: ar})
					}
				}
			case "crashed", "failed", "stopped":
				since := 0
				if t, err := time.Parse(time.RFC3339, rel.StoppedAt); err == nil {
					since = int(now.Sub(t).Seconds())
				}
				entry = &unhealthyEntry{
					DeploymentID: d.ID, EnvironmentID: env.ID, Environment: env.Name,
					Name: d.Name, Domain: effective.Domain,
					Status: rel.Status, ReleaseID: rel.ID,
					Reason: rel.Error, UnhealthyForS: since,
					AutoRestart: ar,
				}
				if ar.Paused {
					entry.Status = "auto_restart_paused"
					entry.Reason = "max attempts reached: " + rel.Error
				}
			case "starting":
				startedAt, _ := time.Parse(time.RFC3339, rel.StartedAt)
				if !startedAt.IsZero() && now.Sub(startedAt) > 2*time.Minute {
					entry = &unhealthyEntry{
						DeploymentID: d.ID, EnvironmentID: env.ID, Environment: env.Name,
						Name: d.Name, Domain: effective.Domain,
						Status: "starting_stuck", ReleaseID: rel.ID,
						Reason:        "release in starting state > 2min — pid never owned port",
						UnhealthyForS: int(now.Sub(startedAt).Seconds()),
						AutoRestart:   ar,
					}
				}
			}
			if entry != nil {
				out = append(out, *entry)
			}
		}
	}
	retention, _ := a.retentionStatus(ctx.AppDB())
	type cloudBuildEntry struct {
		BuildID       int64  `json:"build_id"`
		DeploymentID  int64  `json:"deployment_id"`
		EnvironmentID int64  `json:"environment_id,omitempty"`
		Backend       string `json:"backend"`
		ExternalJobID string `json:"external_job_id,omitempty"`
		Status        string `json:"status"`
		RunningForS   int    `json:"running_for_s"`
		Stuck         bool   `json:"stuck"`
	}
	activeCloudBuilds := []cloudBuildEntry{}
	pending, _ := dbListPendingCloudBuilds(ctx.AppDB(), 100)
	for _, build := range pending {
		deployment, getErr := dbGetDeploymentByID(ctx.AppDB(), build.DeploymentID)
		if getErr != nil || deployment == nil || deployment.ProjectID != pid {
			continue
		}
		startedAt, _ := time.Parse(time.RFC3339, defaultStr(build.StartedAt, build.CreatedAt))
		runningFor := 0
		if !startedAt.IsZero() {
			runningFor = int(now.Sub(startedAt).Seconds())
		}
		activeCloudBuilds = append(activeCloudBuilds, cloudBuildEntry{
			BuildID: build.ID, DeploymentID: build.DeploymentID,
			EnvironmentID: build.EnvironmentID, Backend: build.BuildBackend,
			ExternalJobID: build.ExternalJobID, Status: build.ExternalStatus,
			RunningForS: runningFor, Stuck: runningFor > int((2 * time.Hour).Seconds()),
		})
	}
	return map[string]any{
		"unhealthy":     out,
		"public_checks": checks,
		"count":         len(out),
		"cloud_builds": map[string]any{
			"active": activeCloudBuilds,
			"count":  len(activeCloudBuilds),
		},
		"retention":  retention,
		"checked_at": now,
	}, nil
}

// toolUpdate is the MCP twin of PATCH /api/deployments/:name. Reads
// the mutable-field allowlist from args and writes them. No-restart
// — operator calls deploy_restart explicitly to apply.
func (a *App) toolUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	fields := environmentFieldsFromArgs(args)
	if len(fields) == 0 {
		return nil, errors.New("no mutable fields supplied")
	}
	nextBackend := d.BuildBackend
	nextBackendJSON := d.BuildBackendJSON
	if value, ok := fields["build_backend"].(string); ok {
		nextBackend = normalizeBuildBackend(value)
		fields["build_backend"] = nextBackend
	}
	if value, ok := fields["build_backend_config_json"].(string); ok {
		nextBackendJSON = value
	}
	if err := validateBuildBackendSelection(nextBackend, nextBackendJSON); err != nil {
		return nil, err
	}
	if d.EnvironmentID > 0 {
		if err := dbUpdateEnvironment(ctx.AppDB(), d.EnvironmentID, fields); err != nil {
			return nil, err
		}
		if d.EnvironmentName == defaultEnvironmentName {
			_ = dbUpdateDeployment(ctx.AppDB(), d.ProjectID, d.ID, fields)
		}
	} else if err := dbUpdateDeployment(ctx.AppDB(), d.ProjectID, d.ID, fields); err != nil {
		return nil, err
	}
	emit("deploy.updated", map[string]any{
		"deployment_id": d.ID, "name": d.Name,
		"fields": keysOf(fields),
	})
	fresh, _ := a.lookupDeployment(args)
	return map[string]any{
		"deployment": fresh,
		"applied":    keysOf(fields),
		"note":       "new values apply on the next build/release; call deploy_restart to apply now without rebuilding",
	}, nil
}

// toolRestart is the MCP twin of POST /api/deployments/:name/restart.
// Re-spawns the current release with whatever config the deployment
// row holds RIGHT NOW (post-update). No new build.
func (a *App) toolRestart(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	if d.CurrentReleaseID == nil {
		return nil, errors.New("no current release to restart — call deploy_release (or deploy_build with release=true) first")
	}
	rel, err := dbGetRelease(ctx.AppDB(), *d.CurrentReleaseID)
	if err != nil || rel == nil {
		return nil, errors.New("current release missing")
	}
	build, err := dbGetBuild(ctx.AppDB(), rel.BuildID)
	if err != nil || build == nil {
		return nil, errors.New("build for current release missing")
	}
	if err := a.stopReleaseAuthoritative(rel, 5*time.Second); err != nil {
		return nil, fmt.Errorf("stop: %w", err)
	}
	a.markStopped(rel.ID)
	fresh, _ := a.lookupDeployment(args)
	if fresh == nil {
		fresh = d
	}
	newRel, err := a.runRelease(fresh, build)
	if err != nil {
		return nil, fmt.Errorf("release: %w", err)
	}
	emit("deploy.restarted", map[string]any{
		"deployment_id": d.ID, "release_id": newRel.ID, "build_id": build.ID,
	})
	return map[string]any{
		"release": newRel,
		"url":     a.deploymentURL(fresh, newRel),
	}, nil
}

// toolSetEnv merges the `env` arg into the deployment's existing
// env_json. Existing keys not in `env` are preserved; supplied keys
// overwrite. To CLEAR a key, pass it with an empty-string value
// (or update the full env_json via deploy_update). Optional restart
// flag triggers a re-release with the merged env.
func (a *App) toolSetEnv(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	d, err := a.lookupDeployment(args)
	if err != nil {
		return nil, err
	}
	envArg, _ := args["env"].(map[string]any)
	if len(envArg) == 0 {
		return nil, errors.New("env required (object of string→string)")
	}
	// Merge: start from existing env_json, overlay supplied keys.
	cur := map[string]string{}
	if d.EnvJSON != "" {
		// Best-effort decode; if env_json was hand-written invalid, treat
		// as empty and let the merge overwrite with the new shape.
		_ = json.Unmarshal([]byte(d.EnvJSON), &cur)
	}
	for k, v := range envArg {
		if s, ok := v.(string); ok {
			cur[k] = s
		}
	}
	merged, err := json.Marshal(cur)
	if err != nil {
		return nil, err
	}
	if d.EnvironmentID > 0 {
		if err := dbUpdateEnvironment(ctx.AppDB(), d.EnvironmentID, map[string]any{"env_json": string(merged)}); err != nil {
			return nil, err
		}
		if d.EnvironmentName == defaultEnvironmentName {
			_ = dbUpdateDeployment(ctx.AppDB(), d.ProjectID, d.ID, map[string]any{"env_json": string(merged)})
		}
	} else if err := dbUpdateDeployment(ctx.AppDB(), d.ProjectID, d.ID, map[string]any{
		"env_json": string(merged),
	}); err != nil {
		return nil, err
	}
	emit("deploy.env_updated", map[string]any{
		"deployment_id": d.ID, "name": d.Name, "keys": keysOfMap(envArg),
	})
	envKeys := make([]string, 0, len(cur))
	for k := range cur {
		envKeys = append(envKeys, k)
	}
	res := map[string]any{
		"deployment_id": d.ID,
		"env_keys":      envKeys,
	}
	if restart, _ := args["restart"].(bool); restart && d.CurrentReleaseID != nil {
		restartRes, rerr := a.toolRestart(ctx, args)
		if rerr != nil {
			res["restart_error"] = rerr.Error()
		} else {
			res["restart"] = restartRes
		}
	} else {
		res["note"] = "env updated; current release still running with the old env. Pass restart=true to apply now, or call deploy_restart later."
	}
	return res, nil
}

func keysOfMap(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// ─── helpers ──────────────────────────────────────────────────────

func (a *App) lookupDeployment(args map[string]any) (*Deployment, error) {
	d, err := a.lookupBaseDeployment(args)
	if err != nil {
		return nil, err
	}
	envName := normalizeEnvironmentName(strArg(args, "environment"))
	env, err := dbGetEnvironmentByName(globalCtx.AppDB(), d.ID, envName)
	if err != nil {
		return nil, err
	}
	if env == nil && envName == defaultEnvironmentName {
		env, err = dbEnsureProductionEnvironment(globalCtx.AppDB(), d)
		if err != nil {
			return nil, err
		}
	}
	if env == nil {
		return nil, fmt.Errorf("environment %q not found", envName)
	}
	return effectiveDeploymentForEnvironment(d, env), nil
}

func (a *App) lookupBaseDeployment(args map[string]any) (*Deployment, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	if id := int64(intArg(args, "id")); id != 0 {
		d, err := dbGetDeployment(globalCtx.AppDB(), pid, id)
		if err != nil || d == nil {
			return nil, fmt.Errorf("deployment %d not found", id)
		}
		return d, nil
	}
	if name := strArg(args, "name"); name != "" {
		d, err := dbGetDeploymentByName(globalCtx.AppDB(), pid, name)
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, fmt.Errorf("deployment %q not found", name)
		}
		return d, nil
	}
	return nil, errors.New("name or id required")
}

func (a *App) lookupEnvironment(args map[string]any) (*Deployment, *DeploymentEnvironment, error) {
	d, err := a.lookupBaseDeployment(args)
	if err != nil {
		return nil, nil, err
	}
	envName := normalizeEnvironmentName(strArg(args, "environment"))
	env, err := dbGetEnvironmentByName(globalCtx.AppDB(), d.ID, envName)
	if err != nil {
		return nil, nil, err
	}
	if env == nil && envName == defaultEnvironmentName {
		env, err = dbEnsureProductionEnvironment(globalCtx.AppDB(), d)
	}
	if err != nil {
		return nil, nil, err
	}
	if env == nil {
		return nil, nil, fmt.Errorf("environment %q not found", envName)
	}
	return d, env, nil
}

func applyEnvironmentInputOverrides(in *CreateEnvironmentInput, args map[string]any) {
	if v, ok := args["description"].(string); ok {
		in.Description = v
	}
	if v, ok := args["source_ref"].(string); ok {
		in.SourceRef = v
	}
	if v, ok := args["source_extra_json"].(string); ok {
		in.SourceExtraJSON = v
	}
	if v, ok := args["framework"].(string); ok {
		in.Framework = v
	}
	if v, ok := args["build_cmd"].(string); ok {
		in.BuildCmd = v
	}
	if v, ok := args["build_backend"].(string); ok {
		in.BuildBackend = normalizeBuildBackend(v)
	}
	if v, ok := args["build_backend_config_json"].(string); ok {
		in.BuildBackendJSON = v
	}
	if v, ok := args["start_cmd"].(string); ok {
		in.StartCmd = v
	}
	if v, ok := args["env_json"].(string); ok {
		in.EnvJSON = v
	}
	if v, ok := args["target_config_json"].(string); ok {
		in.TargetConfigJSON = v
	}
	if v, ok := args["domain"].(string); ok {
		in.Domain = v
	}
	if v, ok := args["port_hint"]; ok {
		switch n := v.(type) {
		case float64:
			in.PortHint = int(n)
		case int:
			in.PortHint = n
		}
	}
}

func environmentFieldsFromArgs(args map[string]any) map[string]any {
	fields := map[string]any{}
	for _, k := range []string{
		"description", "source_ref", "source_extra_json",
		"framework", "build_cmd", "build_backend", "build_backend_config_json",
		"start_cmd", "env_json", "target_config_json", "tests_gate_change_reason",
	} {
		if v, ok := args[k].(string); ok {
			fields[k] = v
		}
	}
	if v, ok := args["port_hint"]; ok {
		switch n := v.(type) {
		case float64:
			fields["port_hint"] = int(n)
		case int:
			fields["port_hint"] = n
		}
	}
	return fields
}

func normalizeTargetKind(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "service"
	}
	return value
}

func (a *App) deploymentURL(d *Deployment, current *Release) string {
	if d.TargetKind != "service" && d.TargetKind != "" {
		return ""
	}
	if d.Domain != "" {
		return "https://" + d.Domain + "/"
	}
	if current == nil || current.Status != "live" {
		return ""
	}
	return fmt.Sprintf("http://localhost:%d/", current.Port)
}

// tailFile returns the last n lines of a log file. Cheap O(file
// size) read since logs are bounded; replace with reverse-seek when
// they grow.
func tailFile(path string, n int) (string, error) {
	if path == "" {
		return "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	const maxTailBytes int64 = 1 << 20
	if info.Size() > maxTailBytes {
		if _, err = f.Seek(-maxTailBytes, io.SeekEnd); err != nil {
			return "", err
		}
	}
	body, err := io.ReadAll(io.LimitReader(f, maxTailBytes))
	if err != nil {
		return "", err
	}
	return tailLines(string(body), n), nil
}

func tailLines(s string, n int) string {
	if n <= 0 {
		return s
	}
	count := 0
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '\n' {
			count++
			if count > n {
				return s[i+1:]
			}
		}
	}
	return s
}

// ─── arg helpers ──────────────────────────────────────────────────

func strArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func intArg(args map[string]any, key string) int {
	switch v := args[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}

func boolArg(args map[string]any, key string) bool {
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1"
	}
	return false
}
