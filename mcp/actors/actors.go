package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	defaultActorMaxPages    = 10
	defaultActorMaxItems    = 1000
	defaultActorMaxSeconds  = 600
	defaultActorRetries     = 2
	maxActorPages           = 500
	maxActorItems           = 100000
	maxActorSeconds         = 3600
	maxActorSteps           = 100
	maxActorOperations      = 500
	maxActorTraceEvents     = 500
	maxActorPreviewItems    = 20
	maxActorFields          = 100
	maxActorDatasetBytes    = 32 * 1024 * 1024
	maxActorItemBytes       = 256 * 1024
	maxActorDefinitionBytes = 2 * 1024 * 1024
	maxActorInputBytes      = 256 * 1024
	maxActorPreviewBytes    = 32 * 1024
)

type actorDefinition struct {
	Variants               map[string]actorPlatformVariant `json:"variants,omitempty"`
	SelectedPlatform       string                          `json:"selected_platform,omitempty"`
	PrivateScreen          bool                            `json:"private_screen,omitempty"`
	RequiredExplicitInputs []string                        `json:"required_explicit_inputs,omitempty"`
	RecoveryOnly           bool                            `json:"recovery_only,omitempty"`
	ReadOnly               bool                            `json:"read_only,omitempty"`
	Recovery               *actorRecoveryPolicy            `json:"recovery,omitempty"`
	Operations             map[string]actorOperation       `json:"operations,omitempty"`
	SchemaVersion          int                             `json:"schema_version"`
	Crawl                  *crawlDefinition                `json:"crawl,omitempty"`
	Defaults               map[string]any                  `json:"defaults,omitempty"`
	Presets                map[string]map[string]any       `json:"presets,omitempty"`
	Browser                actorBrowser                    `json:"browser"`
	AllowedHosts           []string                        `json:"allowed_hosts"`
	Limits                 actorLimits                     `json:"limits"`
	Steps                  []actorStep                     `json:"steps"`
	OutputSchema           map[string]string               `json:"output_schema"`
}

type actorBrowser struct {
	DeviceID     string              `json:"device_id,omitempty"`
	Target       *actorSessionTarget `json:"target,omitempty"`
	ContextID    string              `json:"context_id,omitempty"`
	Backend      string              `json:"backend,omitempty"`
	ProxyMode    string              `json:"proxy_mode,omitempty"`
	ProxyProfile string              `json:"proxy_profile,omitempty"`
	ProxyCountry string              `json:"proxy_country,omitempty"`
	ProxySticky  string              `json:"proxy_sticky,omitempty"`
	Persist      bool                `json:"persist,omitempty"`
	Viewport     map[string]any      `json:"viewport,omitempty"`
	Environment  map[string]any      `json:"environment,omitempty"`
	// DeviceWaitSeconds caps how long a Mobile open waits for a phone another
	// session holds (0 to 300; 0 fails at once). Unset uses the default.
	DeviceWaitSeconds any `json:"device_wait_seconds,omitempty"`
}

type actorLimits struct {
	MaxPages           any `json:"max_pages,omitempty"`
	MaxItems           any `json:"max_items,omitempty"`
	MaxDurationSeconds any `json:"max_duration_seconds,omitempty"`
	StepRetries        any `json:"step_retries,omitempty"`
}

type actorStep struct {
	NativeValues    map[string]string `json:"native_values,omitempty"`
	NativeApp       string            `json:"native_app,omitempty"`
	NativeRequired  []string          `json:"native_required,omitempty"`
	NativeTarget    string            `json:"native_target,omitempty"`
	NativeChecked   map[string]bool   `json:"native_checked,omitempty"`
	NativeState     *bool             `json:"native_state,omitempty"`
	NativeContainer string            `json:"native_container,omitempty"`
	MaxSwipes       int               `json:"max_swipes,omitempty"`
	// NativeRows is native_read_list's grouping: items, clickable or text.
	NativeRows         string                `json:"native_rows,omitempty"`
	X                  any                   `json:"x,omitempty"`
	Y                  any                   `json:"y,omitempty"`
	ToX                any                   `json:"to_x,omitempty"`
	ToY                any                   `json:"to_y,omitempty"`
	AppID              string                `json:"app_id,omitempty"`
	SecretRef          string                `json:"secret_ref,omitempty"`
	Reveal             *actorReveal          `json:"reveal,omitempty"`
	URLFromField       string                `json:"url_from_field,omitempty"`
	URLMatchPattern    string                `json:"url_match_pattern,omitempty"`
	JSONDocument       *actorJSONDocument    `json:"json_document,omitempty"`
	VideoFrames        *actorVideoFrames     `json:"video_frames,omitempty"`
	Opens              *actorClickOpens      `json:"opens,omitempty"`
	ReadOnly           bool                  `json:"read_only,omitempty"`
	ReadRetries        *int                  `json:"read_retries,omitempty"`
	ReadViews          *actorReadViews       `json:"read_views,omitempty"`
	Text               string                `json:"text,omitempty"`
	Key                string                `json:"key,omitempty"`
	Direction          string                `json:"direction,omitempty"`
	Amount             int                   `json:"amount,omitempty"`
	TargetID           string                `json:"target_id,omitempty"`
	ExpectedName       string                `json:"expected_name,omitempty"`
	ExpectedRole       string                `json:"expected_role,omitempty"`
	Action             string                `json:"action"`
	URLQuery           map[string]string     `json:"url_query,omitempty"`
	URL                string                `json:"url,omitempty"`
	Locator            actorLocator          `json:"locator,omitempty"`
	ExpectedText       string                `json:"expected_text,omitempty"`
	EffectPhase        string                `json:"effect_phase,omitempty"`
	ExpectedEffect     string                `json:"expected_effect,omitempty"`
	ConfirmConsequence string                `json:"confirm_consequence,omitempty"`
	Optional           bool                  `json:"optional,omitempty"`
	Items              string                `json:"items,omitempty"`
	Fields             map[string]actorField `json:"fields,omitempty"`
	MaxPages           any                   `json:"max_pages,omitempty"`
	Duration           any                   `json:"duration_ms,omitempty"`
	Label              string                `json:"label,omitempty"`
	Host               string                `json:"host,omitempty"`
	PathPrefix         string                `json:"path_prefix,omitempty"`
	// Media inputs are generic; Computer resolves the source and attaches it
	// to the semantic target selected by locator.
	ExpectedSHA256  string               `json:"expected_sha256,omitempty"`
	RequirePrepared bool                 `json:"require_prepared,omitempty"`
	SourceURL       string               `json:"source_url,omitempty"`
	Base64          string               `json:"base64,omitempty"`
	FilePath        string               `json:"file_path,omitempty"`
	Filename        string               `json:"filename,omitempty"`
	MIMEType        string               `json:"mime_type,omitempty"`
	Mode            string               `json:"mode,omitempty"`
	NewlineMode     string               `json:"newline_mode,omitempty"`
	Conditions      []actorWaitCondition `json:"conditions,omitempty"`
	Match           string               `json:"match,omitempty"`
	TimeoutMS       any                  `json:"timeout_ms,omitempty"`
	Checked         any                  `json:"checked,omitempty"`
	Labels          any                  `json:"labels,omitempty"`
	Value           string               `json:"value,omitempty"`
	Values          []string             `json:"values,omitempty"`
	Texts           []string             `json:"texts,omitempty"`
	Readability     *bool                `json:"readability,omitempty"`
	OnceKey         string               `json:"once_key,omitempty"`
	OnceScope       string               `json:"once_scope,omitempty"`
	// MinItems/MaxItems turn an extraction into a cardinality gate. They are
	// especially useful before a consequential click: a missing or ambiguous
	// target must fail closed instead of producing an empty successful extract.
	MinItems      int                       `json:"min_items,omitempty"`
	MaxItems      int                       `json:"max_items,omitempty"`
	Assertions    map[string]actorAssertion `json:"assertions,omitempty"`
	VerifiedField string                    `json:"verified_field,omitempty"`
}

// actorAssertion is evaluated against the most recent extraction. It keeps
// validation declarative and site-neutral: values may be compared directly,
// checked for containment, or reconciled arithmetically before a click.
type actorAssertion struct {
	CanonicalMap       map[string]string  `json:"canonical_map,omitempty"`
	EqualsExact        any                `json:"equals_exact,omitempty"`
	GreaterThan        any                `json:"greater_than,omitempty"`
	GreaterThanOrEqual any                `json:"greater_than_or_equal,omitempty"`
	LessThanOrEqual    any                `json:"less_than_or_equal,omitempty"`
	GreaterThanField   string             `json:"greater_than_field,omitempty"`
	EqualsURL          *actorURLAssertion `json:"equals_url,omitempty"`
	NotMatches         string             `json:"not_matches,omitempty"`
	Matches            string             `json:"matches,omitempty"`
	Equals             any                `json:"equals,omitempty"`
	EqualsField        string             `json:"equals_field,omitempty"`
	EqualsSet          any                `json:"equals_set,omitempty"`
	Contains           string             `json:"contains,omitempty"`
	SumOf              []string           `json:"sum_of,omitempty"`
	DifferenceOf       []string           `json:"difference_of,omitempty"`
	Tolerance          float64            `json:"tolerance,omitempty"`
}

type actorWaitCondition struct {
	Type          string `json:"type"`
	Value         string `json:"value,omitempty"`
	Selector      string `json:"selector,omitempty"`
	TargetID      string `json:"target_id,omitempty"`
	State         string `json:"state,omitempty"`
	CaseSensitive bool   `json:"case_sensitive,omitempty"`
}

type actorLocator struct {
	Text              string `json:"text,omitempty"`
	Role              string `json:"role,omitempty"`
	Selector          string `json:"selector,omitempty"`
	Exact             bool   `json:"exact,omitempty"`
	SOMOnly           bool   `json:"som_only,omitempty"`
	TextSuffixPattern string `json:"text_suffix_pattern,omitempty"`
}

type actorField struct {
	Many               bool   `json:"many,omitempty"`
	Selector           string `json:"selector,omitempty"`
	Type               string `json:"type,omitempty"`
	Attribute          string `json:"attribute,omitempty"`
	Required           bool   `json:"required,omitempty"`
	Pattern            string `json:"pattern,omitempty"`
	PreserveLineBreaks bool   `json:"preserve_line_breaks,omitempty"`
	TrimLineEdges      bool   `json:"trim_line_edges,omitempty"`
	OwnText            bool   `json:"own_text,omitempty"`
	All                bool   `json:"all,omitempty"`
	Separator          string `json:"separator,omitempty"`
}

type actorRecord struct {
	ID          int64           `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Enabled     bool            `json:"enabled"`
	Revision    int             `json:"revision"`
	Definition  actorDefinition `json:"definition"`
	CreatedAt   string          `json:"created_at"`
	UpdatedAt   string          `json:"updated_at"`
}

type actorQueuedRun struct {
	ID                 int64
	ProjectID          string
	ActorID            int64
	ActorRevision      int
	InputJSON          string
	DefinitionSnapshot string
	TriggerJSON        string
}

func (a *App) actorTools() []sdk.Tool {
	definitionSchema := map[string]any{"type": "object", "description": "Version 1 operations accept steps or platform variants (ios/android/web); variants contain steps and optional browser settings. Select with input.platform or a preset, or infer from the configured device/context. Version 2 uses crawl.seeds, crawl.routes, crawl.datasets, and a durable frontier. Both use browser, allowed_hosts, and limits."}
	return append([]sdk.Tool{
		{Name: "actors_read_close", Description: "Close an unused read-only continuation and release its browser session. A consumed reference must be replaced by its successor.", InputSchema: schemaObject(map[string]any{"ref": map[string]any{"type": "string"}}, []string{"ref"}), Handler: a.toolReadContinuationClose},
		{
			Name: "actors_save", Description: "Create or update a reusable browser actor. Updating increments its revision; expected_revision prevents lost updates. To update, pass id, or the existing name with expected_revision; a name that already exists is otherwise refused. Omitted enabled and description keep their saved values.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"}, "name": map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"}, "enabled": map[string]any{"type": "boolean"},
				"expected_revision": map[string]any{"type": "integer"}, "definition": definitionSchema,
			}, []string{"name", "definition"}), Handler: a.toolActorSave,
		},
		{
			Name: "actors_get", Description: "Bounded metadata/operation discovery by default. Supply operation for one complete immutable operation contract; add platform to inspect one platform variant. Full definitions require actors_definition_export for editing/debugging.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "name": map[string]any{"type": "string"}, "revision": map[string]any{"type": "integer", "minimum": 1}, "operation": map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9_]{0,63}$"}, "platform": map[string]any{"type": "string", "enum": []string{"ios", "android", "web"}}, "operation_after": map[string]any{"type": "string"}, "operation_limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 100}}, nil), Annotations: map[string]any{"readOnlyHint": true}, Handler: a.toolActorGet,
		},
		{
			Name: "actors_list", Description: "Bounded metadata discovery without definitions; pass next_cursor back as cursor (or after) while has_more.",
			InputSchema: schemaObject(map[string]any{"enabled": map[string]any{"type": "boolean"}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 50}, "after": map[string]any{"type": "integer", "minimum": 0}, "cursor": map[string]any{"type": "integer", "minimum": 0, "description": "next_cursor from the previous page; alias of after."}}, nil), Handler: a.toolActorList,
		},
		{Name: "actors_definition_export", Description: "Explicit editing/debugging export of one immutable definition or operation contract as bounded base64 chunks. Assemble all chunks and verify sha256 before use. Never needed for ordinary discovery or execution.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "name": map[string]any{"type": "string"}, "revision": map[string]any{"type": "integer", "minimum": 1}, "operation": map[string]any{"type": "string"}, "platform": map[string]any{"type": "string", "enum": []string{"ios", "android", "web"}}, "offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": maxActorExportChunkBytes}}, []string{"revision"}), Annotations: map[string]any{"readOnlyHint": true}, Handler: a.toolActorDefinitionExport},

		{
			Name: "actors_context_list", Description: "List the saved logins (Computer contexts) actors can run as: name and backend from Computer, which actors and presets use each one, its last run, and its last completed run with that run's expected_* inputs (the account identity the operation asserted, e.g. expected_store_id). Pass actor_id for one actor's contexts; omit it to also see saved contexts no actor uses yet. Returns no credentials.",
			InputSchema: schemaObject(map[string]any{"actor_id": map[string]any{"type": "integer", "minimum": 1}}, nil), Handler: a.toolContextList,
		},
		{
			Name: "actors_delete", Description: "Delete an actor definition. Existing run snapshots remain reproducible.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}), Handler: a.toolActorDelete,
		},
		{
			Name: "actors_run", Description: "Queue an actor run and return immediately. For variant operations, input.platform (ios/android/web) or a preset selects the implementation; otherwise infer from the configured device/context. The selected variant and device are pinned before queueing. Precedence: defaults, selected preset, schedule_overrides, explicit input. Scheduled callers may pass preset_pool for deterministic per-occurrence profile rotation.",
			InputSchema: schemaObject(map[string]any{
				"idempotency_key": map[string]any{"type": "string", "maxLength": 200},
				"actor_id":        map[string]any{"type": "integer"}, "operation": map[string]any{"type": "string"}, "revision": map[string]any{"type": "integer"}, "preset": map[string]any{"type": "string"},
				"preset_pool":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"schedule_overrides": map[string]any{"type": "object"}, "input": map[string]any{"type": "object"},
				"schedule_key": map[string]any{"type": "string"}, "trigger_bucket": map[string]any{"type": "string"},
				"_schedule_every_seconds": map[string]any{"type": "integer"},
			}, []string{"actor_id"}), Handler: a.toolActorRun,
		},
		{
			Name: "actors_run_get", Description: "Get one Actors run. detail=full (default) includes the definition snapshot, input, bounded output, previews, traces and artifacts. detail=summary returns the compact terminal receipt: status, operation, revision, timings, dataset_count, failure/effect evidence and compact read coverage.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "detail": map[string]any{"type": "string", "enum": []string{"full", "summary"}, "default": "full"}}, []string{"id"}), Handler: a.toolActorRunGet,
		},
		{
			Name: "actors_run_frames", Description: "Look at the video frames a run saved with a read_video_frames step. Returns frame times and sizes as text followed by the frames as images, offset/limit at a time (default 6, max 12); pass next_offset for more. Describe what you need from the images in the same turn: they are not kept in conversation history.",
			InputSchema: schemaObject(map[string]any{"run_id": map[string]any{"type": "integer"}, "offset": map[string]any{"type": "integer", "minimum": 0, "default": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": maxRunFramesPage, "default": defaultRunFramesPage}}, []string{"run_id"}), Handler: a.toolActorRunFrames,
		},
		{
			Name: "actors_run_cancel", Description: "Request cancellation of a queued or running actor run.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}), Handler: a.toolActorRunCancel,
		},
		{
			Name: "actors_run_retry", Description: "Queue a retry using the original run's immutable definition snapshot and input.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}), Handler: a.toolActorRunRetry,
		},
		{
			Name: "actors_run_recover", Description: "Recover a provably uncommitted failed run with an explicitly reviewed replacement revision. Preserves original identity, media, access and once keys; only declared explicitly reviewed copy fields may differ after exact saved-resource inspection. Requires fresh complete read-only duplicate inspection and repeats it before execution. Unknown/successful outcomes block.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "revision": map[string]any{"type": "integer", "minimum": 1}, "reviewed": map[string]any{"type": "boolean"}, "duplicate_check_run_id": map[string]any{"type": "integer"}, "resource_check_run_id": map[string]any{"type": "integer", "description": "Required for same-draft recovery: reviewed read-only draft inspection run."}, "reviewed_copy": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Explicitly approved copy amendments, limited to fields declared by the reviewed same-resource policy and verified by its fresh exact read-only inspection."}}, []string{"id", "revision", "reviewed", "duplicate_check_run_id"}), Handler: a.toolActorRunRecover,
		},
		{
			Name: "actors_schedule", Description: "Create a Jobs-owned schedule that queues this actor. Supports once, every, cron, deterministic random daily schedules, and deterministic rotation across a preset_pool.",
			InputSchema: schemaObject(map[string]any{
				"actor_id": map[string]any{"type": "integer"}, "operation": map[string]any{"type": "string"}, "revision": map[string]any{"type": "integer"}, "name": map[string]any{"type": "string"},
				"preset": map[string]any{"type": "string"}, "schedule": map[string]any{"type": "object"},
				"preset_pool": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"timezone":    map[string]any{"type": "string"}, "input": map[string]any{"type": "object"},
				"schedule_overrides": map[string]any{"type": "object"}, "max_retries": map[string]any{"type": "integer"},
				"backoff_seconds": map[string]any{"type": "integer"}, "replace_job_id": map[string]any{"type": "integer"},
			}, []string{"actor_id", "schedule"}), Handler: a.toolActorSchedule,
		},
		{
			Name: "actors_schedules", Description: "List Jobs-owned Actors actor schedules, optionally with delivery runs for one job.",
			InputSchema: schemaObject(map[string]any{"job_id": map[string]any{"type": "integer"}, "limit": map[string]any{"type": "integer"}}, nil), Handler: a.toolActorSchedules,
		},
		{
			Name: "actors_unschedule", Description: "Cancel a Jobs-owned actor schedule.",
			InputSchema: schemaObject(map[string]any{"job_id": map[string]any{"type": "integer"}}, []string{"job_id"}), Handler: a.toolActorUnschedule,
		},
	}, a.crawlTools()...)
}

func decodeActorDefinition(raw any) (actorDefinition, string, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return actorDefinition{}, "", fmt.Errorf("definition: %w", err)
	}
	var def actorDefinition
	if err := json.Unmarshal(b, &def); err != nil {
		return def, "", fmt.Errorf("definition: %w", err)
	}
	if err := validateActorDefinition(def); err != nil {
		return def, "", err
	}
	canonical, _ := json.Marshal(def)
	if len(canonical) > maxActorDefinitionBytes {
		return def, "", fmt.Errorf("definition exceeds %d bytes", maxActorDefinitionBytes)
	}
	return def, string(canonical), nil
}

func validateActorDefinition(def actorDefinition) error {
	if def.SelectedPlatform != "" && !validActorPlatform(def.SelectedPlatform) {
		return errors.New("selected_platform must be ios, android or web")
	}
	seenInputs := map[string]bool{}
	for _, name := range def.RequiredExplicitInputs {
		if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(name) || seenInputs[name] {
			return fmt.Errorf("invalid or duplicate required explicit input %q", name)
		}
		seenInputs[name] = true
	}
	if def.Recovery != nil {
		if err := recoveryPolicyValid(def.Recovery); err != nil {
			return err
		}
	}
	if def.SchemaVersion == 2 {
		if len(def.Variants) > 0 {
			return errors.New("platform variants require schema version 1 operations")
		}
		if len(def.Operations) > 0 || len(def.Steps) > 0 {
			return errors.New("schema version 2 uses crawl and does not support steps or operations")
		}
		if def.Crawl == nil {
			return errors.New("definition.crawl is required for schema version 2")
		}
		if err := validateCrawlDefinition(*def.Crawl); err != nil {
			return err
		}
		// Reuse the same browser/host validation for both schema versions.
		common := def
		common.SchemaVersion = 1
		common.Crawl = nil
		common.Steps = []actorStep{{Action: "wait"}}
		common.OutputSchema = nil
		if err := validateActorDefinition(common); err != nil {
			return err
		}
		for _, seed := range def.Crawl.Seeds {
			if !strings.Contains(seed, "{{") && !hostAllowed(seed, def.AllowedHosts) {
				return errors.New("crawl seed is outside allowed_hosts")
			}
		}
		return nil
	}
	if len(def.Operations) > 0 {
		if len(def.Variants) > 0 {
			return errors.New("use operation variants or top-level variants, not both")
		}
		if len(def.Steps) > 0 {
			return errors.New("use either steps or named operations")
		}
		if len(def.Operations) > maxActorOperations {
			return fmt.Errorf("definition.operations exceeds the %d named operation limit", maxActorOperations)
		}
		for name, operation := range def.Operations {
			if !operationNamePattern.MatchString(name) {
				return fmt.Errorf("invalid operation name %q", name)
			}
			selected := def
			selected.Operations = nil
			selected.ReadOnly = selected.ReadOnly || operation.ReadOnly
			selected.PrivateScreen = selected.PrivateScreen || operation.PrivateScreen
			selected.RecoveryOnly = operation.RecoveryOnly
			if operation.Limits != nil {
				selected.Limits = *operation.Limits
			}
			if operation.Browser != nil {
				selected.Browser = *operation.Browser
			}
			selected.RequiredExplicitInputs = append(append([]string{}, def.RequiredExplicitInputs...), operation.RequiredExplicitInputs...)
			selected.Recovery = operation.Recovery
			selected.Steps = operation.Steps
			selected.OutputSchema = operation.OutputSchema
			selected.Variants = operation.Variants
			if err := validateActorDefinition(selected); err != nil {
				return fmt.Errorf("operation %s: %w", name, err)
			}
		}
		return nil
	}
	if len(def.Variants) > 0 {
		return validateActorVariants(def)
	}
	if def.SchemaVersion != 1 {
		return errors.New("definition.schema_version must be 1")
	}
	if len(def.Steps) == 0 || len(def.Steps) > maxActorSteps {
		return fmt.Errorf("definition.steps must contain 1-%d steps", maxActorSteps)
	}
	if len(def.AllowedHosts) == 0 && def.Browser.Backend != "mobile" {
		return errors.New("definition.allowed_hosts must contain at least one host")
	}
	if len(def.AllowedHosts) > 100 || len(def.Presets) > 100 {
		return errors.New("definition supports at most 100 allowed_hosts and 100 presets")
	}
	for _, host := range def.AllowedHosts {
		if normalizeAllowedHost(host) == "" {
			return fmt.Errorf("invalid allowed host %q", host)
		}
	}
	if mode := def.Browser.ProxyMode; mode != "" && mode != "none" && mode != "auto" && mode != "direct" && mode != "managed" && mode != "profile" {
		return errors.New("definition.browser.proxy_mode must be auto, direct, managed, or profile")
	}
	if backend := def.Browser.Backend; backend != "" && !strings.Contains(backend, "{{") {
		switch backend {
		case "local", "browserbase", "steel", "browser-engine", "service", "mobile":
		default:
			return fmt.Errorf("definition.browser.backend %q is unsupported", backend)
		}
	}
	mode := normalizedActorProxyMode(def.Browser.ProxyMode)
	if def.Browser.ProxyCountry != "" && mode != "managed" && mode != "profile" {
		return errors.New("definition.browser.proxy_country requires proxy_mode=managed or profile")
	}
	if def.Browser.ProxyProfile != "" && mode != "profile" {
		return errors.New("definition.browser.proxy_profile requires proxy_mode=profile")
	}
	if mode == "profile" && strings.TrimSpace(def.Browser.ProxyProfile) == "" {
		return errors.New("definition.browser.proxy_profile is required when proxy_mode=profile")
	}
	if def.Browser.ProxySticky != "" && mode != "profile" {
		return errors.New("definition.browser.proxy_sticky requires proxy_mode=profile")
	}
	if sticky := def.Browser.ProxySticky; sticky != "" && !strings.Contains(sticky, "{{") && sticky != "rotating" && sticky != "session" && sticky != "context" {
		return errors.New("definition.browser.proxy_sticky must be rotating, session, or context")
	}
	if country := def.Browser.ProxyCountry; country != "" && !strings.Contains(country, "{{") {
		if len(country) != 2 || country[0] < 'A' || country[0] > 'Z' || country[1] < 'A' || country[1] > 'Z' {
			return errors.New("definition.browser.proxy_country must be a two-letter uppercase country code")
		}
	}
	if err := validateDeviceWaitSeconds(def.Browser); err != nil {
		return err
	}
	if len(def.Browser.Viewport) > 0 {
		for _, dimension := range []string{"width", "height"} {
			value, ok := def.Browser.Viewport[dimension]
			if !ok {
				return fmt.Errorf("definition.browser.viewport.%s is required", dimension)
			}
			if text, isText := value.(string); isText && strings.Contains(text, "{{") {
				continue
			}
			pixels := intFromAny(value)
			if pixels < 200 || pixels > 5000 {
				return fmt.Errorf("definition.browser.viewport.%s must be between 200 and 5000", dimension)
			}
		}
	}
	if err := validateActorEnvironment(def.Browser.Environment); err != nil {
		return fmt.Errorf("definition.browser.environment: %w", err)
	}
	if err := validateMobileActor(def, true); err != nil {
		return err
	}
	for i, step := range def.Steps {
		if err := validateReadRetries(step); err != nil {
			return fmt.Errorf("steps[%d]: %w", i, err)
		}
		if step.Action != "scroll" && (step.TargetID != "" || step.ExpectedName != "" || step.ExpectedRole != "") {
			return fmt.Errorf("steps[%d] target_id, expected_name and expected_role are scroll-only fields", i)
		}
		if err := validateEffectPhase(step); err != nil {
			return fmt.Errorf("steps[%d]: %w", i, err)
		}
		if err := validateClickOpens(step); err != nil {
			return fmt.Errorf("steps[%d]: %w", i, err)
		}
		if step.OnceScope != "" && (step.OnceKey == "" || (step.Action != "click" && step.Action != "click_verified" && step.Action != "native_tap") || strings.TrimSpace(step.OnceScope) != step.OnceScope || len(step.OnceScope) > 100) {
			return fmt.Errorf("steps[%d].once_scope requires a guarded click and a nonempty scope of at most 100 bytes", i)
		}
		if (def.ReadOnly || step.ReadOnly) && !readOnlyActorAction(step.Action) {
			return fmt.Errorf("steps[%d]: %s is not allowed in a read_only operation", i, step.Action)
		}
		if suffix := step.Locator.TextSuffixPattern; suffix != "" {
			if !step.Locator.Exact || !step.Locator.SOMOnly {
				return fmt.Errorf("steps[%d].locator.text_suffix_pattern requires exact som_only", i)
			}
			if _, err := regexp.Compile("^(?:" + suffix + ")$"); err != nil {
				return fmt.Errorf("steps[%d].locator.text_suffix_pattern: %w", i, err)
			}
		}
		if step.SecretRef != "" && step.Action != "fill_secret" && step.Action != "goto_secret" && !nativeSecretAction(step.Action) {
			return fmt.Errorf("steps[%d].secret_ref requires a secret action", i)
		}
		if step.ConfirmConsequence == "navigation_only" {
			return errors.New("navigation_only is not an irreversible consequence acknowledgement")
		}
		switch step.Action {
		case "goto_record":
			if (!def.ReadOnly && !step.ReadOnly) || step.Optional || step.VerifiedField == "" {
				return errors.New("goto_record requires a read-only non-optional step and verified_field")
			}
		case "read_navigation":
			if (!def.ReadOnly && !step.ReadOnly) || step.Optional || !step.Locator.Exact || !step.Locator.SOMOnly || step.Locator.Text == "" || step.Locator.Selector != "" {
				return errors.New("read_navigation requires a read-only, non-optional exact som_only name")
			}
		case "goto_secret":
			if strings.TrimSpace(step.SecretRef) == "" || step.URL != "" || step.Text != "" || step.Optional {
				return fmt.Errorf("steps[%d]: goto_secret requires secret_ref without literal URL, text or optional", i)
			}
		case "fill_secret":
			if !locatorHasTarget(step.Locator) || strings.TrimSpace(step.SecretRef) == "" || step.Text != "" || step.Value != "" || step.Optional || step.Mode != "" || step.NewlineMode != "" {
				return fmt.Errorf("steps[%d]: fill_secret requires a locator and secret_ref, without literal text, value, optional or mode", i)
			}
		case "reveal_control":
			if err := validateActorReveal(step); err != nil {
				return fmt.Errorf("steps[%d]: %w", i, err)
			}
		case "inspect_control":
			if !step.Locator.Exact || !step.Locator.SOMOnly || step.Locator.Text == "" || step.Locator.Selector != "" || step.OnceKey != "" || step.ConfirmConsequence != "" || step.ExpectedEffect != "" {
				return errors.New("inspect_control requires an exact som_only name and no write effect")
			}
		case "dismiss_inspection":
			if step.Key != "" || step.OnceKey != "" || step.ConfirmConsequence != "" || step.ExpectedEffect != "" {
				return errors.New("dismiss_inspection sends only fixed Escape")
			}
		case "observe_json":
			if err := validateJSONDocument(step.JSONDocument); err != nil {
				return fmt.Errorf("steps[%d]: %w", i, err)
			}
		case "inspect_views":
			if step.ReadViews != nil && step.ReadViews.ContinuationEnabled && (!def.ReadOnly || len(def.Steps) != 1) {
				return errors.New("continuation reads require an entirely read-only operation with one inspect_views step")
			}
			if (!def.ReadOnly && !step.ReadOnly) || step.Optional {
				return errors.New("inspect_views requires a read_only operation or step and cannot be optional")
			}
			if err := validateReadViews(step.ReadViews); err != nil {
				return fmt.Errorf("steps[%d]: %w", i, err)
			}
			if step.ReadViews.AllowPartial && !def.ReadOnly && !step.ReadOnly {
				return fmt.Errorf("steps[%d]: allow_partial requires a read_only operation or explicit read_only inspection step", i)
			}
			if step.ReadViews.AllowPartial && !def.ReadOnly {
				for _, later := range def.Steps[i+1:] {
					if !readOnlyActorAction(later.Action) {
						return fmt.Errorf("steps[%d]: partial inspection cannot precede write or input actions", i)
					}
				}
			}
		case "fill":
			if !locatorHasTarget(step.Locator) {
				return fmt.Errorf("steps[%d].locator is required for fill", i)
			}
		case "set_text":
			if !locatorHasTarget(step.Locator) {
				return fmt.Errorf("steps[%d].locator is required for set_text", i)
			}
			if step.NewlineMode != "" && !actorTemplateValue(step.NewlineMode) && step.NewlineMode != "preserve" && step.NewlineMode != "compact" {
				return fmt.Errorf("steps[%d].newline_mode must be preserve or compact", i)
			}
		case "set_checked", "select_option", "set_temporal":
			if !locatorHasTarget(step.Locator) && !(step.Action == "set_checked" && step.Labels != nil) {
				return fmt.Errorf("steps[%d].locator is required for %s", i, step.Action)
			}
			if step.Action == "set_checked" {
				if step.Labels != nil {
					if step.Locator.Selector != "" || !step.Locator.Exact || !step.Locator.SOMOnly || step.Locator.Text != "" {
						return fmt.Errorf("steps[%d].labels requires an exact som_only locator without text or selector", i)
					}
					if !actorListTemplate(step.Labels) {
						if _, err := actorLabelList(step.Labels); err != nil {
							return fmt.Errorf("steps[%d].labels: %w", i, err)
						}
					}
				}
				if _, ok := step.Checked.(bool); !ok && !actorTemplateValue(stringFromAny(step.Checked)) {
					return fmt.Errorf("steps[%d].checked must be a boolean or template", i)
				}
			} else if step.Action == "select_option" {
				choices := 0
				for _, present := range []bool{step.Value != "", len(step.Values) > 0, step.Text != "", len(step.Texts) > 0} {
					if present {
						choices++
					}
				}
				if choices != 1 {
					return fmt.Errorf("steps[%d].select_option requires exactly one of value, values, text or texts", i)
				}
				if step.Mode != "" && !actorTemplateValue(step.Mode) && step.Mode != "replace" && step.Mode != "add" && step.Mode != "remove" && step.Mode != "toggle" {
					return fmt.Errorf("steps[%d].select_option mode must be replace, add, remove or toggle", i)
				}
			} else if step.Value == "" {
				return fmt.Errorf("steps[%d].value is required for %s", i, step.Action)
			}
		case "prepare_upload", "upload_file":
			if step.Action == "prepare_upload" && (step.Optional || step.OnceKey != "" || step.ConfirmConsequence != "" || step.ExpectedEffect != "" || step.EffectPhase != "") {
				return errors.New("prepare_upload cannot be optional or dispatch a site effect")
			}
			if step.Action == "upload_file" && !locatorHasTarget(step.Locator) {
				return fmt.Errorf("steps[%d].locator is required for upload_file", i)
			}
			sources := 0
			for _, source := range []string{step.SourceURL, step.Base64, step.FilePath} {
				if strings.TrimSpace(source) != "" {
					sources++
				}
			}
			if sources != 1 {
				return fmt.Errorf("steps[%d] upload_file requires exactly one of source_url, base64, or file_path", i)
			}
			if step.SourceURL != "" && !actorTemplateValue(step.SourceURL) {
				u, err := url.Parse(step.SourceURL)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
					return fmt.Errorf("steps[%d].source_url must be http or https", i)
				}
			}
		case "type":
			if step.Text == "" || (len(step.Text) > 256 && !actorTemplateValue(step.Text)) {
				return fmt.Errorf("steps[%d].text must contain 1-256 bytes for literal typing; use set_text for longer fields", i)
			}
		case "key":
			if step.Key == "" {
				return fmt.Errorf("steps[%d].key is required", i)
			}
		case "scroll":
			if step.Direction != "up" && step.Direction != "down" && step.Direction != "left" && step.Direction != "right" {
				return fmt.Errorf("steps[%d].direction is invalid", i)
			}
			if (step.ExpectedName != "" || step.ExpectedRole != "") && strings.TrimSpace(step.TargetID) == "" {
				return fmt.Errorf("steps[%d] scroll identity guards require target_id", i)
			}
		case "assert_element":
			if step.Locator.Selector == "" {
				return fmt.Errorf("steps[%d].locator.selector is required", i)
			}
		case "goto":
			if strings.TrimSpace(step.URL) == "" && step.URLFromField == "" {
				return fmt.Errorf("steps[%d].url is required", i)
			}
			if step.URLMatchPattern != "" {
				if step.URLFromField == "" {
					return errors.New("url_match_pattern requires url_from_field")
				}
				if _, err := regexp.Compile(step.URLMatchPattern); err != nil {
					return err
				}
			}
		case "click", "paginate":
			if step.Locator.Text == "" && step.Locator.Role == "" && step.Locator.Selector == "" {
				return fmt.Errorf("steps[%d].locator is required", i)
			}
			if step.OnceKey != "" && (step.Action != "click" || step.ExpectedEffect == "" || (!(step.EffectPhase == "prepare" && step.ExpectedEffect == "open_configuration") && step.ConfirmConsequence != step.ExpectedEffect && !(step.ExpectedEffect == "navigation_only" && step.ConfirmConsequence == ""))) {
				return fmt.Errorf("steps[%d].once_key requires a click with an acknowledged expected_effect", i)
			}
		case "observe_page", "extract":
			if strings.TrimSpace(step.Items) == "" || len(step.Fields) == 0 {
				return fmt.Errorf("steps[%d] requires items and fields", i)
			}
			if len(step.Fields) > maxActorFields {
				return fmt.Errorf("steps[%d].fields exceeds the %d field limit", i, maxActorFields)
			}
			if step.MinItems < 0 || step.MaxItems < 0 || (step.MaxItems > 0 && step.MinItems > step.MaxItems) {
				return fmt.Errorf("steps[%d] has invalid min_items/max_items", i)
			}
			for name, field := range step.Fields {
				if err := validateTrimLineEdges(field); err != nil {
					return fmt.Errorf("steps[%d].fields[%q]: %w", i, name, err)
				}
			}
		case "select_record", "assert_no_record":
			if step.VerifiedField == "" || step.Value == "" {
				return errors.New("record checks require verified_field and value")
			}
		case "assert_values", "assert_inputs":
			if len(step.Assertions) == 0 {
				return fmt.Errorf("steps[%d].assertions is required", i)
			}
			for field, assertion := range step.Assertions {
				if err := validateCanonicalAssertion(assertion); err != nil {
					return fmt.Errorf("steps[%d].assertions[%q]: %w", i, field, err)
				}
				if strings.TrimSpace(field) == "" || (assertion.GreaterThan == nil && assertion.GreaterThanOrEqual == nil && assertion.LessThanOrEqual == nil && assertion.EqualsExact == nil && assertion.GreaterThanField == "" && assertion.EqualsURL == nil && assertion.Equals == nil && assertion.EqualsSet == nil && assertion.EqualsField == "" && assertion.Contains == "" && assertion.Matches == "" && assertion.NotMatches == "" && len(assertion.SumOf) == 0 && len(assertion.DifferenceOf) == 0) {
					return fmt.Errorf("steps[%d].assertions[%q] has no comparison", i, field)
				}
				if assertion.EqualsURL != nil {
					if err := assertion.EqualsURL.validate(); err != nil {
						return fmt.Errorf("steps[%d].assertions[%q]: %w", i, field, err)
					}
				}
				if assertion.NotMatches != "" {
					if _, err := regexp.Compile(assertion.NotMatches); err != nil {
						return fmt.Errorf("steps[%d] invalid not_matches: %w", i, err)
					}
				}
				if assertion.Matches != "" {
					if _, err := regexp.Compile(assertion.Matches); err != nil {
						return fmt.Errorf("invalid assertion pattern: %w", err)
					}
				}
				if assertion.EqualsSet != nil && !actorListTemplate(assertion.EqualsSet) {
					if _, err := actorLabelList(assertion.EqualsSet); err != nil {
						return fmt.Errorf("steps[%d].assertions[%q].equals_set: %w", i, field, err)
					}
				}
				if len(assertion.SumOf) > 0 && len(assertion.DifferenceOf) > 0 {
					return fmt.Errorf("steps[%d].assertions[%q] cannot combine sum_of and difference_of", i, field)
				}
			}
		case "click_verified":
			if strings.TrimSpace(step.VerifiedField) == "" {
				return fmt.Errorf("steps[%d].verified_field is required for click_verified", i)
			}
			if step.OnceKey != "" && (step.ExpectedEffect == "" || (!(step.EffectPhase == "prepare" && step.ExpectedEffect == "open_configuration") && step.ConfirmConsequence != step.ExpectedEffect)) {
				return fmt.Errorf("steps[%d].once_key requires an acknowledged expected_effect", i)
			}
		case "assert_url":
			if normalizeAllowedHost(step.Host) == "" {
				return fmt.Errorf("steps[%d].host is required and must be a valid host", i)
			}
			if step.PathPrefix != "" && !strings.HasPrefix(step.PathPrefix, "/") {
				return fmt.Errorf("steps[%d].path_prefix must start with /", i)
			}
		case "wait_for":
			if err := validateWaitStep(step); err != nil {
				return fmt.Errorf("steps[%d]: %w", i, err)
			}
		case "open", "tap", "swipe", "home", "launch_app", "stop_app", "native_read", "native_assert", "native_wait", "native_tap", "native_tap_badged", "native_tap_if_present", "native_type", "native_replace", "native_clear", "native_type_secret", "native_type_private", "native_select", "native_scroll_to", "native_read_list":
			if err := validateScreenStep(step, true); err != nil {
				return fmt.Errorf("steps[%d]: %w", i, err)
			}
		case "read_video_frames":
			if err := validateVideoFramesStep(i, step, def); err != nil {
				return err
			}
		case "wait", "screenshot":
			if step.Action == "screenshot" && def.PrivateScreen {
				return errors.New("private_screen operations cannot save screenshots")
			}
		default:
			return fmt.Errorf("steps[%d].action %q is unsupported", i, step.Action)
		}
	}
	if len(def.OutputSchema) > maxActorFields {
		return fmt.Errorf("definition.output_schema exceeds the %d field limit", maxActorFields)
	}
	for field, typ := range def.OutputSchema {
		switch typ {
		case "string", "number", "integer", "boolean", "url":
		default:
			return fmt.Errorf("output_schema.%s has unsupported type %q", field, typ)
		}
	}
	return nil
}

func normalizedActorProxyMode(mode string) string {
	if mode == "none" {
		return "direct"
	}
	return mode
}

func normalizeAllowedHost(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(raw, ".")))
	if raw == "" || strings.ContainsAny(raw, "/:@?#") {
		return ""
	}
	if strings.HasPrefix(raw, "*.") {
		raw = strings.TrimPrefix(raw, "*.")
	}
	if !strings.Contains(raw, ".") && raw != "localhost" {
		return ""
	}
	return raw
}

func validateActorEnvironment(environment map[string]any) error {
	if len(environment) == 0 {
		return nil
	}
	allowed := map[string]bool{
		"user_agent": true, "locale": true, "languages": true, "timezone": true,
		"geolocation": true, "device_scale_factor": true, "mobile": true,
		"touch": true, "max_touch_points": true,
	}
	for key := range environment {
		if !allowed[key] {
			return fmt.Errorf("unsupported field %q", key)
		}
	}
	for _, key := range []string{"user_agent", "locale", "timezone"} {
		if value, ok := environment[key]; ok && !actorTemplateValue(value) {
			text, ok := value.(string)
			if !ok || strings.TrimSpace(text) == "" {
				return fmt.Errorf("%s must be a non-empty string", key)
			}
			if key == "timezone" {
				if _, err := time.LoadLocation(text); err != nil {
					return fmt.Errorf("timezone must be a valid IANA timezone: %w", err)
				}
			}
		}
	}
	if value, ok := environment["languages"]; ok && !actorTemplateValue(value) {
		languages := stringSliceFromAny(value)
		if len(languages) == 0 || len(languages) > 10 {
			return errors.New("languages must contain between 1 and 10 strings")
		}
		for _, language := range languages {
			if strings.TrimSpace(language) == "" {
				return errors.New("languages cannot contain an empty value")
			}
		}
	}
	if value, ok := environment["device_scale_factor"]; ok && !actorTemplateValue(value) {
		number, ok := numericValue(value)
		if !ok || number < 0.1 || number > 10 {
			return errors.New("device_scale_factor must be between 0.1 and 10")
		}
	}
	for _, key := range []string{"mobile", "touch"} {
		if value, ok := environment[key]; ok && !actorTemplateValue(value) {
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("%s must be boolean", key)
			}
		}
	}
	if value, ok := environment["max_touch_points"]; ok && !actorTemplateValue(value) {
		points, ok := numericValue(value)
		if !ok || points != float64(int(points)) || points < 1 || points > 20 {
			return errors.New("max_touch_points must be an integer between 1 and 20")
		}
		touchValue, exists := environment["touch"]
		if !exists {
			return errors.New("max_touch_points requires touch=true")
		}
		if !actorTemplateValue(touchValue) {
			if touch, concrete := touchValue.(bool); !concrete || !touch {
				return errors.New("max_touch_points requires touch=true")
			}
		}
	}
	if value, ok := environment["geolocation"]; ok {
		location, ok := value.(map[string]any)
		if !ok {
			return errors.New("geolocation must be an object")
		}
		allowedLocation := map[string]bool{"latitude": true, "longitude": true, "accuracy": true, "permission": true}
		for key := range location {
			if !allowedLocation[key] {
				return fmt.Errorf("geolocation has unsupported field %q", key)
			}
		}
		for _, key := range []string{"latitude", "longitude"} {
			value, exists := location[key]
			if !exists {
				return fmt.Errorf("geolocation.%s is required", key)
			}
			if actorTemplateValue(value) {
				continue
			}
			number, ok := numericValue(value)
			limit := 90.0
			if key == "longitude" {
				limit = 180
			}
			if !ok || number < -limit || number > limit {
				return fmt.Errorf("geolocation.%s must be between %g and %g", key, -limit, limit)
			}
		}
		if value, exists := location["accuracy"]; exists && !actorTemplateValue(value) {
			number, ok := numericValue(value)
			if !ok || number < 0 || number > 100000 {
				return errors.New("geolocation.accuracy must be between 0 and 100000")
			}
		}
		if value, exists := location["permission"]; exists && !actorTemplateValue(value) {
			permission, ok := value.(string)
			if !ok || (permission != "grant" && permission != "prompt" && permission != "deny") {
				return errors.New("geolocation.permission must be grant, prompt, or deny")
			}
		}
	}
	return nil
}

func actorTemplateValue(value any) bool {
	text, ok := value.(string)
	return ok && strings.Contains(text, "{{")
}

func (a *App) toolActorSave(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	name := strings.TrimSpace(stringArg(args, "name"))
	if name == "" || len(name) > 120 {
		return nil, errors.New("name is required and must be at most 120 characters")
	}
	if len(stringArg(args, "description")) > 4000 {
		return nil, errors.New("description must be at most 4000 characters")
	}
	def, canonical, err := decodeActorDefinition(args["definition"])
	if err != nil {
		return nil, err
	}
	_ = def
	rec, err := saveActor(ctx, actorSave{id: int64ArgLocal(args, "id"), name: name, description: optionalStringArg(args, "description"), enabled: optionalBoolArg(args, "enabled"), expectedRevision: intArg(args, "expected_revision"), definitionJSON: canonical})
	if err != nil {
		return nil, err
	}
	ctx.Emit("actor.saved", map[string]any{"id": rec.ID, "name": rec.Name, "revision": rec.Revision})
	return map[string]any{"actor": rec}, nil
}

func (a *App) toolActorGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if _, supplied := args["platform"]; supplied && stringArg(args, "operation") == "" {
		return nil, errors.New("platform selection requires an operation")
	}
	if _, supplied := args["operation"]; supplied {
		return a.getActorOperation(ctx, args)
	}
	return a.discoverActor(ctx, args)
}

func loadActorRevision(ctx *sdk.AppCtx, rec *actorRecord, revision int) error {
	if revision <= 0 || revision == rec.Revision {
		return nil
	}
	var raw string
	if err := ctx.AppDB().QueryRow(`SELECT definition_json FROM actors_versions WHERE project_id=? AND actor_id=? AND revision=?`, projectID(ctx), rec.ID, revision).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("actor revision not found")
		}
		return err
	}
	var historical actorDefinition
	if err := json.Unmarshal([]byte(raw), &historical); err != nil {
		return err
	}
	rec.Definition = historical
	rec.Revision = revision
	return nil
}

func (a *App) toolActorList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.discoverActors(ctx, args)
}

func (a *App) toolActorDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := int64ArgLocal(args, "id")
	if id <= 0 {
		return nil, errors.New("id required")
	}
	var taskCount int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM actors_tasks WHERE project_id=? AND actor_id=?`, projectID(ctx), id).Scan(&taskCount); err != nil {
		return nil, err
	}
	if taskCount > 0 {
		return nil, errors.New("actor has saved tasks; delete those tasks first")
	}
	jobIDs, err := actorScheduleJobIDs(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(jobIDs) > 0 {
		return nil, fmt.Errorf("actor has active Jobs schedules %v; unschedule them before deleting", jobIDs)
	}
	// One transaction: a run cannot start between the check and the delete.
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	rows, err := tx.Query(`UPDATE actors_runs SET status='cancelled',cancel_requested_at=?,completed_at=?,error='actor deleted before execution' WHERE project_id=? AND actor_id=? AND status='queued' RETURNING id`, now, now, projectID(ctx), id)
	if err != nil {
		return nil, err
	}
	cancelled := []int64{}
	for rows.Next() {
		var runID int64
		if err := rows.Scan(&runID); err != nil {
			rows.Close()
			return nil, err
		}
		cancelled = append(cancelled, runID)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var running int64
	err = tx.QueryRow(`SELECT id FROM actors_runs WHERE project_id=? AND actor_id=? AND status='running' LIMIT 1`, projectID(ctx), id).Scan(&running)
	if err == nil {
		return nil, fmt.Errorf("actor run %d is still running; cancel it or let it finish before deleting", running)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	res, err := tx.Exec(`DELETE FROM actors_definitions WHERE id=? AND project_id=?`, id, projectID(ctx))
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return map[string]any{"deleted": false, "id": id}, nil
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, runID := range cancelled {
		ctx.Emit("actor.run.cancelled", map[string]any{"run_id": runID, "actor_id": id})
	}
	ctx.Emit("actor.deleted", map[string]any{"id": id})
	return map[string]any{"deleted": true, "id": id, "cancelled_runs": cancelled}, nil
}

func actorScheduleJobIDs(ctx *sdk.AppCtx, actorID int64) ([]int64, error) {
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("jobs", "jobs_list", withProjectID(ctx, map[string]any{"owner_app": "actors", "limit": 500}), &out); err != nil {
		return nil, fmt.Errorf("jobs.jobs_list: %w", err)
	}
	ids := []int64{}
	jobs, _ := out["jobs"].([]any)
	for _, raw := range jobs {
		job := mapFromAny(raw)
		switch stringFromAny(job["status"]) {
		case "done", "failed", "cancelled":
			continue
		}
		target := mapFromAny(job["target"])
		input := mapFromAny(target["input"])
		if target["app"] == "actors" && target["tool"] == "actors_run" && int64ArgLocal(input, "actor_id") == actorID {
			ids = append(ids, int64ArgLocal(job, "id"))
		}
	}
	return ids, nil
}

// actorSave is one create or update. A nil description or enabled keeps the
// saved value on update and uses the default on create.
type actorSave struct {
	id               int64
	name             string
	description      *string
	enabled          *bool
	expectedRevision int
	definitionJSON   string
}

func optionalStringArg(args map[string]any, key string) *string {
	if value, ok := args[key]; !ok || value == nil {
		return nil
	}
	value := stringArg(args, key)
	return &value
}

func optionalBoolArg(args map[string]any, key string) *bool {
	if value, ok := args[key]; !ok || value == nil {
		return nil
	}
	value := boolArgDefault(args, key, true)
	return &value
}

func saveActor(ctx *sdk.AppCtx, save actorSave) (*actorRecord, error) {
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var namedID int64
	var namedRevision int
	err = tx.QueryRow(`SELECT id,revision FROM actors_definitions WHERE project_id=? AND name=?`, projectID(ctx), save.name).Scan(&namedID, &namedRevision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	currentID := save.id
	switch {
	case save.id > 0 && namedID > 0 && namedID != save.id:
		return nil, fmt.Errorf("another actor (id %d) is already named %q", namedID, save.name)
	case save.id <= 0 && namedID > 0 && save.expectedRevision <= 0:
		// A name alone can be a new actor by mistake; replacing one must be deliberate.
		return nil, fmt.Errorf("an actor named %q already exists (id %d, revision %d); pass its id or expected_revision to update it, or choose another name", save.name, namedID, namedRevision)
	case save.id <= 0 && namedID > 0:
		currentID = namedID
	}
	if currentID <= 0 {
		if save.expectedRevision > 0 {
			return nil, errors.New("actor not found")
		}
		description, enabled := "", true
		if save.description != nil {
			description = *save.description
		}
		if save.enabled != nil {
			enabled = *save.enabled
		}
		res, err := tx.Exec(`INSERT INTO actors_definitions(project_id,name,description,enabled,definition_json) VALUES(?,?,?,?,?)`, projectID(ctx), save.name, nullIfEmpty(description), enabled, save.definitionJSON)
		if err != nil {
			return nil, err
		}
		currentID, _ = res.LastInsertId()
	} else {
		var revision int
		var enabled bool
		var description string
		err := tx.QueryRow(`SELECT revision,enabled,COALESCE(description,'') FROM actors_definitions WHERE project_id=? AND id=?`, projectID(ctx), currentID).Scan(&revision, &enabled, &description)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("actor not found")
		}
		if err != nil {
			return nil, err
		}
		if save.expectedRevision > 0 && save.expectedRevision != revision {
			return nil, fmt.Errorf("revision conflict: expected %d, current %d", save.expectedRevision, revision)
		}
		if save.description != nil {
			description = *save.description
		}
		if save.enabled != nil {
			enabled = *save.enabled
		}
		if _, err := tx.Exec(`UPDATE actors_definitions SET name=?,description=?,enabled=?,revision=revision+1,definition_json=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND project_id=?`, save.name, nullIfEmpty(description), enabled, save.definitionJSON, currentID, projectID(ctx)); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO actors_versions(project_id,actor_id,revision,definition_json) SELECT project_id,id,revision,definition_json FROM actors_definitions WHERE id=? AND project_id=?`, currentID, projectID(ctx)); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return getActor(ctx, currentID, "")
}

func getActor(ctx *sdk.AppCtx, id int64, name string) (*actorRecord, error) {
	query := `SELECT id,name,COALESCE(description,''),enabled,revision,definition_json,created_at,updated_at FROM actors_definitions WHERE project_id=? AND id=?`
	arg := any(id)
	if id <= 0 {
		if strings.TrimSpace(name) == "" {
			return nil, errors.New("id or name required")
		}
		query = `SELECT id,name,COALESCE(description,''),enabled,revision,definition_json,created_at,updated_at FROM actors_definitions WHERE project_id=? AND name=?`
		arg = name
	}
	return scanActor(ctx.AppDB().QueryRow(query, projectID(ctx), arg))
}

type rowScanner interface{ Scan(...any) error }

func scanActor(row rowScanner) (*actorRecord, error) {
	var rec actorRecord
	var enabled bool
	var definition string
	var created, updated time.Time
	if err := row.Scan(&rec.ID, &rec.Name, &rec.Description, &enabled, &rec.Revision, &definition, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	rec.Enabled = enabled
	rec.CreatedAt = created.UTC().Format(time.RFC3339)
	rec.UpdatedAt = updated.UTC().Format(time.RFC3339)
	if err := json.Unmarshal([]byte(definition), &rec.Definition); err != nil {
		return nil, fmt.Errorf("decode actor %d: %w", rec.ID, err)
	}
	return &rec, nil
}

func listActors(ctx *sdk.AppCtx, enabled *bool, limit int) ([]actorRecord, error) {
	query := `SELECT id,name,COALESCE(description,''),enabled,revision,definition_json,created_at,updated_at FROM actors_definitions WHERE project_id=?`
	args := []any{projectID(ctx)}
	if enabled != nil {
		query += ` AND enabled=?`
		args = append(args, *enabled)
	}
	query += ` ORDER BY updated_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := ctx.AppDB().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []actorRecord{}
	for rows.Next() {
		rec, err := scanActor(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *rec)
	}
	return out, rows.Err()
}

// pageAfterArg reads a page position. Responses return next_cursor, so
// callers naturally pass it back as "cursor"; "after" is the original name.
// Both are accepted; conflicting values are rejected rather than one being
// silently ignored (which restarted pagination at the first page).
func pageAfterArg(args map[string]any) (int64, error) {
	after, hasAfter := args["after"]
	cursor, hasCursor := args["cursor"]
	hasAfter = hasAfter && after != nil
	hasCursor = hasCursor && cursor != nil
	switch {
	case hasAfter && hasCursor:
		a, c := int64ArgLocal(args, "after"), int64ArgLocal(args, "cursor")
		if a != c {
			return 0, fmt.Errorf("after (%d) and cursor (%d) disagree; pass next_cursor as one of them", a, c)
		}
		return a, nil
	case hasCursor:
		return int64ArgLocal(args, "cursor"), nil
	default:
		return int64ArgLocal(args, "after"), nil
	}
}

func int64ArgLocal(args map[string]any, key string) int64 {
	switch v := args[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	default:
		return 0
	}
}

func (a *App) handleActors(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	args := map[string]any{}
	for _, key := range []string{"after", "cursor", "limit"} {
		if raw := r.URL.Query().Get(key); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				httpErr(w, 400, "invalid "+key)
				return
			}
			args[key] = n
		}
	}
	out, err := a.discoverActors(ctx, args)
	writeJSON(w, out, err)
}

func decodeActorHTTPArgs(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	return decodeActorHTTPArgsWithLimit(w, r, 2*1024*1024)
}

func decodeActorHTTPArgsWithLimit(w http.ResponseWriter, r *http.Request, limit int64) (map[string]any, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	defer r.Body.Close()
	var args map[string]any
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&args); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return nil, false
	}
	if args == nil {
		httpErr(w, http.StatusBadRequest, "expected a JSON object")
		return nil, false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		httpErr(w, http.StatusBadRequest, "expected one JSON object")
		return nil, false
	}
	return args, true
}

func actorHTTPID(r *http.Request) int64 {
	raw := r.PathValue("id")
	if raw == "" {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		for i := len(parts) - 1; i >= 0; i-- {
			if parts[i] == "cancel" || parts[i] == "pause" || parts[i] == "resume" || parts[i] == "retry" || parts[i] == "recover" {
				continue
			}
			if id, err := strconv.ParseInt(parts[i], 10, 64); err == nil {
				return id
			}
		}
	}
	id, _ := strconv.ParseInt(raw, 10, 64)
	return id
}

func (a *App) handleActorSave(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	args, ok := decodeActorHTTPArgsWithLimit(w, r, maxActorDefinitionBytes+1024*1024)
	if !ok {
		return
	}
	out, err := a.toolActorSave(ctx, args)
	writeJSON(w, out, err)
}

func (a *App) handleActorRun(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	args, ok := decodeActorHTTPArgs(w, r)
	if !ok {
		return
	}
	out, err := a.toolActorRun(ctx, args)
	writeJSON(w, out, err)
}

func (a *App) handleActorDelete(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	out, err := a.toolActorDelete(ctx, map[string]any{"id": actorHTTPID(r)})
	writeJSON(w, out, err)
}

func (a *App) handleRunItem(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	out, err := a.toolActorRunGet(ctx, map[string]any{"id": actorHTTPID(r), "detail": r.URL.Query().Get("detail")})
	writeJSON(w, out, err)
}

func (a *App) handleRunCancel(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	out, err := a.toolActorRunCancel(ctx, map[string]any{"id": actorHTTPID(r)})
	writeJSON(w, out, err)
}

func (a *App) handleRunRetry(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	out, err := a.toolActorRunRetry(ctx, map[string]any{"id": actorHTTPID(r)})
	writeJSON(w, out, err)
}

func (a *App) handleActorSchedules(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	args := map[string]any{"limit": 500}
	if jobID, parseErr := strconv.ParseInt(r.URL.Query().Get("job_id"), 10, 64); parseErr == nil && jobID > 0 {
		args["job_id"] = jobID
	}
	out, err := a.toolActorSchedules(ctx, args)
	writeJSON(w, out, err)
}

func (a *App) handleActorSchedule(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	args, ok := decodeActorHTTPArgs(w, r)
	if !ok {
		return
	}
	out, err := a.toolActorSchedule(ctx, args)
	writeJSON(w, out, err)
}

func (a *App) handleActorUnschedule(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	out, err := a.toolActorUnschedule(ctx, map[string]any{"job_id": actorHTTPID(r)})
	writeJSON(w, out, err)
}

func (a *App) handleActorSchedulePause(w http.ResponseWriter, r *http.Request) {
	a.scheduleJobAction(w, r, "jobs_pause")
}

func (a *App) handleActorScheduleResume(w http.ResponseWriter, r *http.Request) {
	a.scheduleJobAction(w, r, "jobs_resume")
}

func (a *App) handleActorScheduleRunNow(w http.ResponseWriter, r *http.Request) {
	a.scheduleJobAction(w, r, "jobs_run_now")
}

func (a *App) scheduleJobAction(w http.ResponseWriter, r *http.Request, tool string) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err := requireActorJob(ctx, actorHTTPID(r)); err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	var out map[string]any
	err = ctx.PlatformAPI().CallAppResult("jobs", tool, withProjectID(ctx, map[string]any{"id": actorHTTPID(r)}), &out)
	if err != nil {
		err = fmt.Errorf("jobs.%s: %w", tool, err)
	}
	writeJSON(w, out, err)
}

func actorHTTPContext(r *http.Request) (*sdk.AppCtx, error) {
	if globalCtx == nil {
		return nil, errors.New("actors app is not mounted")
	}
	ctx := globalCtx
	if pid := strings.TrimSpace(r.URL.Query().Get("project_id")); pid != "" {
		if installed := globalCtx.CurrentProject(); installed != "" && installed != pid {
			return nil, errors.New("project does not match this installation")
		}
		ctx = globalCtx.WithProject(pid)
	}
	return ctx, nil
}

func (a *App) toolActorSchedule(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if oldID := int64ArgLocal(args, "replace_job_id"); oldID > 0 {
		if err := requireActorJob(ctx, oldID); err != nil {
			return nil, err
		}
	}
	actorID := int64ArgLocal(args, "actor_id")
	rec, err := getActor(ctx, actorID, "")
	if err != nil || rec == nil {
		if err == nil {
			err = errors.New("actor not found")
		}
		return nil, err
	}
	if !rec.Enabled {
		return nil, errors.New("actor is disabled")
	}
	if err := loadActorRevision(ctx, rec, intArg(args, "revision")); err != nil {
		return nil, err
	}
	if _, err := selectOperation(rec.Definition, firstNonEmpty(stringArg(args, "operation"), "run")); err != nil {
		return nil, err
	}
	preset := strings.TrimSpace(stringArg(args, "preset"))
	if preset != "" {
		if _, ok := rec.Definition.Presets[preset]; !ok {
			return nil, fmt.Errorf("preset %q not found", preset)
		}
	}
	presetPool, err := actorPresetPool(args["preset_pool"], rec.Definition.Presets)
	if err != nil {
		return nil, err
	}
	if preset != "" && len(presetPool) > 0 {
		return nil, errors.New("preset and preset_pool are mutually exclusive")
	}
	schedule, ok := args["schedule"].(map[string]any)
	if !ok {
		return nil, errors.New("schedule required")
	}
	scheduleKey := "sched_" + randName()
	targetInput := map[string]any{"actor_id": actorID, "schedule_key": scheduleKey, "revision": rec.Revision}
	for _, key := range []string{"preset", "input", "schedule_overrides", "operation"} {
		if v, exists := args[key]; exists {
			targetInput[key] = v
		}
	}
	if len(presetPool) > 0 {
		targetInput["preset_pool"] = presetPool
	}
	if strings.EqualFold(stringFromAny(schedule["kind"]), "every") {
		targetInput["_schedule_every_seconds"] = intFromAny(schedule["every_seconds"])
	}
	if encoded, _ := json.Marshal(targetInput); len(encoded) > maxActorInputBytes {
		return nil, fmt.Errorf("scheduled run input exceeds %d bytes", maxActorInputBytes)
	}
	jobArgs := map[string]any{
		"name": firstNonEmpty(stringArg(args, "name"), rec.Name), "schedule": schedule,
		"timezone": firstNonEmpty(stringArg(args, "timezone"), "UTC"), "owner_app": "actors",
		"target":          map[string]any{"kind": "app_tool", "app": "actors", "tool": "actors_run", "input": targetInput},
		"idempotency_key": scheduleKey, "max_retries": boundedInt(intArg(args, "max_retries"), 3, 0, 20),
		"backoff_seconds": boundedInt(intArg(args, "backoff_seconds"), 30, 1, 86400),
	}
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("jobs", "jobs_schedule", withProjectID(ctx, jobArgs), &out); err != nil {
		return nil, fmt.Errorf("jobs.jobs_schedule: %w", err)
	}
	if oldID := int64ArgLocal(args, "replace_job_id"); oldID > 0 {
		var ignored map[string]any
		if err := ctx.PlatformAPI().CallAppResult("jobs", "jobs_cancel", withProjectID(ctx, map[string]any{"id": oldID}), &ignored); err != nil {
			return nil, fmt.Errorf("new schedule created but old job %d could not be cancelled: %w", oldID, err)
		}
	}
	out["schedule_key"] = scheduleKey
	out["actor"] = map[string]any{"id": rec.ID, "name": rec.Name, "revision": rec.Revision}
	return out, nil
}

func actorPresetPool(raw any, presets map[string]map[string]any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	pool := dedupeStrings(stringSliceFromAny(raw), 100)
	if len(pool) == 0 {
		return nil, errors.New("preset_pool must contain at least one preset name")
	}
	for _, preset := range pool {
		if _, ok := presets[preset]; !ok {
			return nil, fmt.Errorf("preset_pool contains unknown preset %q", preset)
		}
	}
	return pool, nil
}

func (a *App) toolActorSchedules(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if jobID := int64ArgLocal(args, "job_id"); jobID > 0 {
		if err := requireActorJob(ctx, jobID); err != nil {
			return nil, err
		}
		var out map[string]any
		err := ctx.PlatformAPI().CallAppResult("jobs", "jobs_runs", withProjectID(ctx, map[string]any{"id": jobID, "limit": boundedInt(intArg(args, "limit"), 50, 1, 200)}), &out)
		if err != nil {
			return nil, fmt.Errorf("jobs.jobs_runs: %w", err)
		}
		return out, nil
	}
	var out map[string]any
	err := ctx.PlatformAPI().CallAppResult("jobs", "jobs_list", withProjectID(ctx, map[string]any{"owner_app": "actors", "limit": boundedInt(intArg(args, "limit"), 100, 1, 500)}), &out)
	if err != nil {
		return nil, fmt.Errorf("jobs.jobs_list: %w", err)
	}
	if jobs, ok := out["jobs"].([]any); ok {
		filtered := make([]any, 0, len(jobs))
		for _, raw := range jobs {
			job, _ := raw.(map[string]any)
			target, _ := job["target"].(map[string]any)
			if target["app"] == "actors" && target["tool"] == "actors_run" {
				filtered = append(filtered, job)
			}
		}
		out["jobs"] = filtered
		out["count"] = len(filtered)
	}
	return out, nil
}

func (a *App) toolActorUnschedule(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := int64ArgLocal(args, "job_id")
	if id <= 0 {
		return nil, errors.New("job_id required")
	}
	if err := requireActorJob(ctx, id); err != nil {
		return nil, err
	}
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("jobs", "jobs_cancel", withProjectID(ctx, map[string]any{"id": id}), &out); err != nil {
		return nil, fmt.Errorf("jobs.jobs_cancel: %w", err)
	}
	return out, nil
}

func sortedSchemaFields(schema map[string]string) []string {
	keys := make([]string, 0, len(schema))
	for key := range schema {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func hostAllowed(rawURL string, hosts []string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for _, raw := range hosts {
		wildcard := strings.HasPrefix(strings.TrimSpace(raw), "*.")
		allowed := normalizeAllowedHost(raw)
		if host == allowed || (wildcard && strings.HasSuffix(host, "."+allowed)) {
			return true
		}
	}
	return false
}

func (a *App) handleActorGet(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	args := map[string]any{"id": actorHTTPID(r)}
	if raw := r.URL.Query().Get("revision"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			httpErr(w, http.StatusBadRequest, "revision must be positive")
			return
		}
		args["revision"] = n
	}
	for _, key := range []string{"operation", "operation_after"} {
		if values, ok := r.URL.Query()[key]; ok {
			args[key] = values[0]
		}
	}
	if raw := r.URL.Query().Get("operation_limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			httpErr(w, 400, "invalid operation_limit")
			return
		}
		args["operation_limit"] = n
	}
	out, err := a.toolActorGet(ctx, args)
	writeJSON(w, out, err)
}

func (a *App) handleRunRecover(w http.ResponseWriter, r *http.Request) {
	ctx, err := actorHTTPContext(r)
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	args, ok := decodeActorHTTPArgs(w, r)
	if !ok {
		return
	}
	args["id"] = actorHTTPID(r)
	out, err := a.toolActorRunRecover(ctx, args)
	writeJSON(w, out, err)
}
