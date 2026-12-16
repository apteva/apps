package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type service struct {
	ctx              *sdk.AppCtx
	db               store
	fixtureMu        sync.Mutex
	catalogMu        sync.Mutex
	catalogValue     map[string]any
	catalogUntil     time.Time
	voiceMu          sync.Mutex
	voiceOperations  map[string]map[*voiceOperation]bool
	runStops         map[string]*runStopOperation
	voiceStopTimeout time.Duration
}

const startingRunGracePeriod = 2 * time.Minute

func (s *service) listDefinitions(options ListOptions) (page *EnvironmentPage, err error) {
	started := time.Now()
	defer func() {
		if s.ctx == nil {
			return
		}
		if err != nil {
			s.logListRejection(err, started)
			return
		}
		raw, _ := json.Marshal(page)
		escaped, _ := json.Marshal(string(raw))
		s.ctx.Logger().Info("environment list", "items", len(page.Items), "response_bytes", len(raw), "encoded_bytes_upper_bound", len(raw)+len(escaped)+512, "duration", time.Since(started))
	}()
	return s.db.listDefinitionSummaries(options)
}

func (s *service) logListRejection(err error, started time.Time) {
	if s.ctx != nil {
		s.ctx.Logger().Warn("environment list rejected", "reason", err.Error(), "duration", time.Since(started))
	}
}

func (s *service) getDefinition(id string) (*Definition, error) {
	d, err := s.db.getDefinition(id)
	if err != nil || d == nil {
		return d, err
	}
	if d.ActiveRun != nil {
		s.decorateRun(d.ActiveRun)
		rt, err := s.runtime().GetRuntime(d.ActiveRun.RuntimeID)
		if err == nil {
			d.Runtime = rt
		}
	}
	return d, nil
}

func (s *service) saveDefinition(d *Definition) (*Definition, error) {
	return s.writeDefinition(d, false)
}

func (s *service) writeDefinition(d *Definition, update bool) (*Definition, error) {
	d.ID = strings.TrimSpace(d.ID)
	d.Name = strings.TrimSpace(d.Name)
	if d.ID == "" {
		d.ID = "env_" + token(10)
	}
	if !validID(d.ID) || len(d.ID) > maxSummaryIDBytes {
		return nil, errors.New("id must be at most 512 bytes and contain only letters, numbers, dash, underscore, and dot")
	}
	if len(d.Name) > maxSummaryNameBytes {
		return nil, errors.New("name must be at most 16384 bytes")
	}
	if d.Name == "" {
		return nil, errors.New("name required")
	}
	if err := validateSpec(d.Spec); err != nil {
		return nil, err
	}
	if err := s.db.writeDefinition(d, update); err != nil {
		return nil, err
	}
	return s.getDefinition(d.ID)
}

func (s *service) startDefinition(id string) (*Run, error) {
	d, err := s.db.getDefinition(id)
	if err != nil || d == nil {
		if err == nil {
			err = errors.New("environment not found")
		}
		return nil, err
	}
	if err := s.db.setDesired(id, "running"); err != nil {
		return nil, err
	}
	// An explicit start is also an explicit retry. Clear a terminal or backed-off
	// state before attempting provisioning again.
	if err := s.db.clearReconcileState(id); err != nil {
		return nil, err
	}
	run, startErr := s.start(id, "interactive", d.Spec)
	if startErr != nil {
		threshold, configErr := reconcileFailureThreshold()
		if configErr != nil {
			return run, fmt.Errorf("%w; reconcile policy: %v", startErr, configErr)
		}
		if stateErr := s.recordReconcileFailure(id, startErr.Error(), threshold); stateErr != nil {
			return run, fmt.Errorf("%w; record reconcile failure: %v", startErr, stateErr)
		}
	}
	return run, startErr
}

func (s *service) start(environmentID, kind string, spec EnvironmentSpec) (*Run, error) {
	return s.startWithID(environmentID, kind, spec, "run_"+token(12))
}

// runPin records which stored definition revision a pinned run was created
// from. A pinned run does not belong to that definition's lifecycle.
type runPin struct {
	EnvironmentID string
	SpecVersion   int
	SpecDigest    string
}

func (s *service) startWithID(environmentID, kind string, spec EnvironmentSpec, id string) (*Run, error) {
	return s.startRun(environmentID, kind, spec, id, nil)
}

// startPinned creates a run from a stored definition only when the caller's
// pinned spec_version and spec_digest still describe it. seed_vars are
// substituted into seeds[].input before the spec takes the same validation and
// startup path as an inline spec.
func (s *service) startPinned(kind, id, environmentID string, version int, digest string, vars map[string]string) (*Run, error) {
	d, err := s.db.getDefinition(environmentID)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, fmt.Errorf("environment %s not found", environmentID)
	}
	if d.SpecVersion != version || d.SpecDigest != digest {
		return nil, fmt.Errorf("environment %s: pinned v%d/%s, found v%d/%s", environmentID, version, shortDigest(digest), d.SpecVersion, shortDigest(d.SpecDigest))
	}
	spec := d.Spec
	spec.Seeds = applySeedVars(spec.Seeds, vars)
	if id == "" {
		id = "run_" + token(12)
	}
	return s.startRun("", kind, spec, id, &runPin{EnvironmentID: d.ID, SpecVersion: d.SpecVersion, SpecDigest: d.SpecDigest})
}

func (s *service) startRun(environmentID, kind string, spec EnvironmentSpec, id string, pin *runPin) (run *Run, err error) {
	if err = validateSpec(spec); err != nil {
		return nil, err
	}
	// Generate fixture credentials once so the persisted protocol fixture and
	// its runtime integration binding use the same signing secret.
	normalizeProtocolFixtureSpecs(&spec)
	if s.runtime() == nil {
		return nil, errors.New("runtime API unavailable")
	}
	if environmentID != "" {
		if active, _ := s.db.activeRun(environmentID); active != nil {
			return active, nil
		}
	}
	runtimeID := "rt_env_" + token(12)
	run = &Run{ID: id, EnvironmentID: environmentID, RuntimeID: runtimeID, Kind: kind, Status: "starting", StartedAt: time.Now().UTC()}
	if pin != nil {
		run.PinnedEnvironmentID, run.SpecVersion, run.SpecDigest = pin.EnvironmentID, pin.SpecVersion, pin.SpecDigest
	}
	if err = s.db.createRun(run); err != nil {
		return nil, err
	}
	created := false
	defer func() {
		if err != nil {
			status := "failed"
			if created {
				if cleanupErr := s.runtime().DestroyRuntime(runtimeID); cleanupErr != nil && !runtimeNotFound(cleanupErr) {
					status = "stopping"
					err = fmt.Errorf("%w; cleanup pending: %v", err, cleanupErr)
				}
			}
			run.Status, run.Error = status, err.Error()
			_ = s.db.updateRun(run.ID, status, err.Error())
			_ = s.db.setWebFixturesStatus(run.ID, status)
			_ = s.db.setProtocolFixturesStatus(run.ID, status)
			s.ctx.Emit("environment.failed", map[string]any{"environment_id": environmentID, "run_id": run.ID, "error": err.Error()})
		}
	}()
	targetsJSON, marshalErr := json.Marshal(spec.Targets)
	if marshalErr != nil {
		return run, marshalErr
	}
	if _, err = s.db.db.Exec(`UPDATE environment_runs SET targets_json=? WHERE id=?`, string(targetsJSON), run.ID); err != nil {
		return run, err
	}
	if err = s.createWebFixtures(run, spec); err != nil {
		return run, fmt.Errorf("create web fixtures: %w", err)
	}
	if err = s.createProtocolFixtures(run, spec); err != nil {
		return run, fmt.Errorf("create protocol fixtures: %w", err)
	}
	req := sdk.RuntimeCreateRequest{ID: runtimeID, ProjectID: s.ctx.CurrentProject(), TTLSeconds: spec.TTLSeconds, Clock: spec.Clock, AppInstallIDs: spec.AppInstallIDs, ConnectionIDs: spec.ConnectionIDs, MCPServerIDs: spec.MCPServerIDs, NetworkMode: spec.NetworkMode, IntegrationMode: spec.IntegrationMode, AllowHostSuffixes: spec.AllowHostSuffixes, HTTPMocks: spec.HTTPMocks, IntegrationFixtures: spec.IntegrationFixtures, IntegrationBindings: protocolFixtureBindings(spec), ConnectionBindings: spec.ConnectionBindings, Subscriptions: spec.Subscriptions, SnapshotID: spec.SnapshotID, AppConfig: spec.AppConfig, Apps: spec.Apps}
	created = true
	var summary *sdk.RuntimeSummary
	if summary, err = s.runtime().CreateRuntime(req); err != nil {
		return run, fmt.Errorf("create runtime: %w", err)
	}
	if missing := runAppsMissing(spec.Apps, summary); len(missing) > 0 {
		return run, fmt.Errorf("create runtime: %s not in the run; this Apteva server does not run apps by name", strings.Join(missing, ", "))
	}
	// Seed results stay addressable so a later seed can reference what an
	// earlier one created, through {"$ref": "<index>.<path>"} in its input.
	targets, targetErr := s.resolveTargets(runtimeID, spec.Targets)
	if targetErr != nil {
		return run, targetErr
	}
	// Agents a seed references with $agent start before the seeds so their
	// runtime ids can be written into app data, for example a Telephony
	// destination. Other agents keep starting after the seeds.
	referenced := seedAgentAliases(spec.Seeds)
	agentIDs := map[string]int64{}
	spawnAgents := func(early bool) error {
		for i, agent := range spec.Agents {
			if referenced[strings.TrimSpace(agent.Alias)] != early {
				continue
			}
			spawned, spawnErr := s.runtime().SpawnRuntimeAgent(runtimeID, sdk.RuntimeAgentSpawnRequest{SourceAgentID: agent.SourceAgentID, Draft: agent.Draft, Directive: agent.Directive, Alias: agent.Alias, StartPaused: agent.StartPaused, Provider: agent.Provider, Model: agent.Model})
			if spawnErr != nil {
				return fmt.Errorf("agent %d: %w", i, spawnErr)
			}
			if early {
				if spawned == nil || spawned.ID <= 0 {
					return fmt.Errorf("agent %d: runtime returned no agent id", i)
				}
				agentIDs[strings.TrimSpace(agent.Alias)] = spawned.ID
			}
		}
		return nil
	}
	if err = spawnAgents(true); err != nil {
		return run, err
	}
	results := make([]any, 0, len(spec.Seeds))
	for i, seed := range spec.Seeds {
		if strings.TrimSpace(seed.App) == "" || strings.TrimSpace(seed.Tool) == "" {
			return run, fmt.Errorf("seed %d: app and tool required", i)
		}
		input, refErr := resolveSeedRefsWithAgents(seed.Input, results, targets, agentIDs)
		if refErr != nil {
			return run, fmt.Errorf("seed %d %s.%s: %w", i, seed.App, seed.Tool, refErr)
		}
		var result any
		if err = s.runtime().CallRuntimeAppResult(runtimeID, seed.App, seed.Tool, input, &result); err != nil {
			return run, fmt.Errorf("seed %d %s.%s: %w", i, seed.App, seed.Tool, err)
		}
		results = append(results, result)
	}
	if err = spawnAgents(false); err != nil {
		return run, err
	}
	transitioned, transitionErr := s.db.transitionRun(run.ID, "starting", "running", "")
	if transitionErr != nil {
		err = transitionErr
		return run, err
	}
	if !transitioned {
		err = errors.New("environment run was stopped while starting")
		return run, err
	}

	run.Status = "running"
	if err = s.db.setWebFixturesStatus(run.ID, "running"); err != nil {
		return run, err
	}
	if err = s.db.setProtocolFixturesStatus(run.ID, "running"); err != nil {
		return run, err
	}
	s.decorateRun(run)
	s.ctx.Emit("environment.started", map[string]any{"environment_id": environmentID, "run_id": run.ID, "runtime_id": runtimeID})
	return run, nil
}

func (s *service) stopDefinition(id string) error {
	if !validID(id) {
		return errors.New("valid environment id required")
	}
	if err := s.db.setDesired(id, "stopped"); err != nil {
		return err
	}
	// A user-requested stop must be able to recover a previously degraded
	// cleanup. It starts a fresh bounded retry sequence if cleanup still fails.
	if err := s.db.clearReconcileState(id); err != nil {
		return err
	}
	runs, err := s.db.activeRuns(id)
	if err != nil {
		return err
	}
	var firstErr error
	for i := range runs {
		if err := s.stopRun(&runs[i]); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		threshold, configErr := reconcileFailureThreshold()
		if configErr != nil {
			return fmt.Errorf("%w; reconcile policy: %v", firstErr, configErr)
		}
		if stateErr := s.recordReconcileFailure(id, firstErr.Error(), threshold); stateErr != nil {
			return fmt.Errorf("%w; record reconcile failure: %v", firstErr, stateErr)
		}
	}
	return firstErr
}
func (s *service) destroyStoppedRun(run *Run) error {
	if err := s.db.setWebFixturesStatus(run.ID, "stopping"); err != nil {
		return err
	}
	if err := s.db.setProtocolFixturesStatus(run.ID, "stopping"); err != nil {
		return err
	}
	err := s.runtime().DestroyRuntime(run.RuntimeID)
	if err != nil && !runtimeNotFound(err) {
		return err
	}
	if _, err := s.db.db.Exec(`UPDATE environment_runs SET status='stopped',stopped_at=COALESCE(stopped_at,?) WHERE id=?`, time.Now().UTC().Format(time.RFC3339Nano), run.ID); err != nil {
		return err
	}
	if err := s.db.setWebFixturesStatus(run.ID, "stopped"); err != nil {
		return err
	}
	if err := s.db.setProtocolFixturesStatus(run.ID, "stopped"); err != nil {
		return err
	}
	s.ctx.Emit("environment.stopped", map[string]any{"environment_id": run.EnvironmentID, "run_id": run.ID, "runtime_id": run.RuntimeID})
	return nil
}

func (s *service) reconcile(context.Context) error {
	threshold, err := reconcileFailureThreshold()
	if err != nil {
		return err
	}
	defs, err := s.db.listDefinitionLifecycles()
	if err != nil {
		return err
	}
	byID := make(map[string]*definitionLifecycle, len(defs))
	for i := range defs {
		byID[defs[i].ID] = &defs[i]
	}
	runs, err := s.db.activeRuns("")
	if err != nil {
		return err
	}
	// Snapshot candidates first. A startup during ListRuntimes must wait
	// for the next pass, rather than being expired against an older inventory.
	live, err := s.liveMap()
	if err != nil {
		return err
	}
	for i := range runs {
		r := &runs[i]
		d := byID[r.EnvironmentID]
		if r.Status == "starting" && time.Since(r.StartedAt) < startingRunGracePeriod {
			continue
		}
		if r.Status == "stopping" {
			if d != nil && reconcileBlocked(d.ReconcileStatus, d.ReconcileNextAt, time.Now()) {
				continue
			}
			if err := s.stopRun(r); err != nil {
				s.ctx.Logger().Error("runtime cleanup retry failed", "run_id", r.ID, "err", err)
				if d != nil {
					if stateErr := s.recordReconcileFailure(d.ID, err.Error(), threshold); stateErr != nil {
						return stateErr
					}
				}
			} else if d != nil && d.DesiredState == "stopped" {
				if err := s.db.clearReconcileState(d.ID); err != nil {
					return err
				}
			}
			continue
		}
		if live[r.RuntimeID] == nil {
			// A partial inventory is not proof of expiration. Only a
			// confirmed missing runtime permits a replacement.
			rt, lookupErr := s.runtime().GetRuntime(r.RuntimeID)
			if lookupErr == nil && rt != nil {
				live[r.RuntimeID] = rt
			} else if !runtimeNotFound(lookupErr) {
				s.ctx.Logger().Warn("runtime presence unknown", "run_id", r.ID, "err", lookupErr)
				continue
			}
		}
		if live[r.RuntimeID] == nil {
			transitioned, transitionErr := s.db.transitionRun(r.ID, r.Status, "expired", "runtime no longer exists")
			if transitionErr != nil {
				return transitionErr
			}
			if !transitioned {
				continue
			}
			if err := s.db.setWebFixturesStatus(r.ID, "expired"); err != nil {
				return err
			}
			if err := s.db.setProtocolFixturesStatus(r.ID, "expired"); err != nil {
				return err
			}
			s.ctx.Emit("environment.expired", map[string]any{"environment_id": r.EnvironmentID, "run_id": r.ID, "runtime_id": r.RuntimeID})
			if d != nil && d.DesiredState == "running" {
				if err := s.recordReconcileFailure(d.ID, "runtime no longer exists", threshold); err != nil {
					return err
				}
			}
			continue
		}
		if r.Status == "running" && live[r.RuntimeID] != nil && d != nil && d.ReconcileStatus != "healthy" {
			if err := s.db.clearReconcileState(d.ID); err != nil {
				return err
			}
		}
	}
	// Reload after active-run recovery because it may have advanced backoff or
	// moved a definition into the terminal degraded state.
	defs, err = s.db.listDefinitionLifecycles()
	if err != nil {
		return err
	}
	for i := range defs {
		d := defs[i]
		if d.DesiredState == "running" {
			if !d.HasActiveRun {
				if reconcileBlocked(d.ReconcileStatus, d.ReconcileNextAt, time.Now()) {
					continue
				}
				if err := s.startReconciledDefinition(d.ID); err != nil {
					s.ctx.Logger().Error("environment reconcile start failed", "id", d.ID, "err", err)
					if stateErr := s.recordReconcileFailure(d.ID, err.Error(), threshold); stateErr != nil {
						return stateErr
					}
				}
			}
		}
	}
	return s.pruneHistory()
}

func (s *service) startReconciledDefinition(id string) error {
	// Read the current spec only for an eligible start. Recheck lifecycle state
	// because a user may have stopped or updated the definition since polling.
	d, err := s.db.getDefinition(id)
	if err != nil || d == nil {
		return err
	}
	if d.DesiredState != "running" || d.ActiveRun != nil || reconcileBlocked(d.ReconcileStatus, d.ReconcileNextAt, time.Now()) {
		return nil
	}
	_, err = s.start(d.ID, "reconcile", d.Spec)
	return err
}

func (s *service) snapshot(environmentID, description string) (*Snapshot, error) {
	run, err := s.db.activeRun(environmentID)
	if err != nil || run == nil {
		if err == nil {
			err = errors.New("environment is not running")
		}
		return nil, err
	}
	x, err := s.runtime().SnapshotRuntime(run.RuntimeID, sdk.RuntimeSnapshotRequest{ID: "snap_" + token(12), Description: description})
	if err != nil {
		return nil, err
	}
	out := &Snapshot{ID: x.ID, EnvironmentID: environmentID, Description: x.Description, CreatedAt: x.CreatedAt}
	if err = s.db.saveSnapshot(*out); err != nil {
		return nil, err
	}
	if err = s.db.saveWebFixtureSnapshots(out.ID, run.ID); err != nil {
		return nil, err
	}
	s.ctx.Emit("snapshot.created", out)
	return out, nil
}

func (s *service) assert(runtimeID string, a Assertion) (AssertionResult, error) {
	if a.MinCalls < 0 {
		return AssertionResult{}, errors.New("min_calls must not be negative")
	}
	switch a.Type {
	case "integration_state":
		return s.assertIntegrationState(runtimeID, a)
	case "app_state":
		var actual any
		if err := s.runtime().CallRuntimeAppResult(runtimeID, a.App, a.Tool, a.Input, &actual); err != nil {
			return AssertionResult{}, err
		}
		got, found := jsonPathLookup(actual, a.Path)
		return AssertionResult{Passed: found && reflect.DeepEqual(got, a.Equals), Actual: got}, nil
	case "mcp_state":
		var actual any
		if err := s.runtime().CallRuntimeManagedMCPResult(runtimeID, a.MCP, a.Tool, a.Input, &actual); err != nil {
			return AssertionResult{}, err
		}
		got, found := jsonPathLookup(actual, a.Path)
		return AssertionResult{Passed: found && reflect.DeepEqual(got, a.Equals), Actual: got}, nil
	case "mcp_tool_call":
		if strings.TrimSpace(a.MCP) == "" {
			return AssertionResult{}, errors.New("mcp required")
		}
		agent := a.AgentAlias
		if agent == "" {
			agent = "main"
		}
		events, err := completeTelemetry(s.runtime(), runtimeID, agent, time.Time{})
		if err != nil {
			return AssertionResult{}, err
		}
		count := 0
		for _, event := range events {
			if event.Type != "tool.call" {
				continue
			}
			var data struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(event.Data, &data) == nil && matchesMCPTool(data.Name, a.MCP, a.Tool) {
				count++
			}
		}
		min := a.MinCalls
		if min == 0 {
			min = 1
		}
		return AssertionResult{Passed: count >= min, Actual: count}, nil
	case "edge_call":
		calls, err := s.runtime().ListRuntimeEdgeCalls(runtimeID)
		if err != nil {
			return AssertionResult{}, err
		}
		n := 0
		for _, c := range calls {
			if (a.Method == "" || strings.EqualFold(c.Method, a.Method)) && (a.Host == "" || strings.EqualFold(c.Host, a.Host)) {
				n++
			}
		}
		min := a.MinCalls
		if min == 0 {
			min = 1
		}
		return AssertionResult{Passed: n >= min, Actual: n}, nil
	case "telemetry":
		events, err := completeTelemetry(s.runtime(), runtimeID, a.AgentAlias, time.Time{})
		if err != nil {
			return AssertionResult{}, err
		}
		n := 0
		for _, e := range events {
			if a.EventType == "" || e.Type == a.EventType {
				n++
			}
		}
		min := a.MinCalls
		if min == 0 {
			min = 1
		}
		return AssertionResult{Passed: n >= min, Actual: n}, nil
	case "web_state":
		run, err := s.db.getRun(runtimeID)
		if err != nil || run == nil {
			if err == nil {
				err = errors.New("run not found")
			}
			return AssertionResult{}, err
		}
		x, err := s.db.getWebFixture(run.ID, a.Fixture)
		if err != nil || x == nil {
			if err == nil {
				err = errors.New("web fixture not found")
			}
			return AssertionResult{}, err
		}
		got, found := jsonPathLookup(x.State, a.Path)
		return AssertionResult{Passed: found && reflect.DeepEqual(got, a.Equals), Actual: got}, nil
	case "web_event":
		run, err := s.db.getRun(runtimeID)
		if err != nil || run == nil {
			if err == nil {
				err = errors.New("run not found")
			}
			return AssertionResult{}, err
		}
		events, err := s.db.listWebFixtureEvents(run.ID, a.Fixture)
		if err != nil {
			return AssertionResult{}, err
		}
		n := 0
		for _, event := range events {
			if a.EventType != "" && event.Type != a.EventType {
				continue
			}
			if got, found := jsonPathLookup(event.Data, a.Path); a.Path != "" && (!found || !reflect.DeepEqual(got, a.Equals)) {
				continue
			}
			n++
		}
		min := a.MinCalls
		if min == 0 {
			min = 1
		}
		return AssertionResult{Passed: n >= min, Actual: n}, nil
	case "protocol_event":
		run, err := s.db.getRun(runtimeID)
		if err != nil || run == nil {
			if err == nil {
				err = errors.New("run not found")
			}
			return AssertionResult{}, err
		}
		events, err := s.db.listProtocolEvents(run.ID, a.Fixture, "")
		if err != nil {
			return AssertionResult{}, err
		}
		count := 0
		for _, event := range events {
			if a.EventType != "" && event.Type != a.EventType {
				continue
			}
			if got, found := jsonPathLookup(event.Data, a.Path); a.Path != "" && (!found || !reflect.DeepEqual(got, a.Equals)) {
				continue
			}
			count++
		}
		min := a.MinCalls
		if min == 0 {
			min = 1
		}
		return AssertionResult{Passed: count >= min, Actual: count}, nil
	default:
		return AssertionResult{}, fmt.Errorf("unsupported assertion type %q", a.Type)
	}
}

func (s *service) runtime() sdk.RuntimeClient { return s.ctx.RuntimeAPI() }
func (s *service) liveMap() (map[string]*sdk.RuntimeSummary, error) {
	list, err := s.runtime().ListRuntimes()
	if err != nil {
		return nil, err
	}
	out := map[string]*sdk.RuntimeSummary{}
	for i := range list {
		rt := list[i]
		out[rt.ID] = &rt
	}
	return out, nil
}
func validateSpec(spec EnvironmentSpec) error {
	if err := validateTargets(spec.Targets); err != nil {
		return err
	}
	if spec.Clock != nil {
		if spec.Clock.Mode != "real" && spec.Clock.Mode != "manual" {
			return errors.New("clock mode must be real or manual")
		}
		if spec.Clock.Mode == "real" && spec.Clock.InitialTime != nil {
			return errors.New("initial_time requires manual clock mode")
		}
	}
	if spec.TTLSeconds != 0 && (spec.TTLSeconds < 60 || spec.TTLSeconds > 86400) {
		return errors.New("ttl_seconds must be between 60 and 86400")
	}
	if spec.NetworkMode == "" {
		spec.NetworkMode = sdk.RuntimeNetworkBlock
	}
	if len(spec.MCPServerIDs) > 16 {
		return errors.New("mcp_server_ids may contain at most 16 entries")
	}
	if err := validateIntegrationBindings(spec); err != nil {
		return err
	}
	if err := validateSeedAgentRefs(spec); err != nil {
		return err
	}
	if err := validateAppConfig(spec.AppConfig); err != nil {
		return err
	}
	if err := validateRunApps(spec); err != nil {
		return err
	}
	for i, seed := range spec.Seeds {
		if err := validateSeedRefs(seed.Input, i, spec.Targets); err != nil {
			return fmt.Errorf("seed %d: %w", i, err)
		}
	}
	seen := map[string]bool{}
	for i, fixture := range spec.WebFixtures {
		if !validID(fixture.ID) {
			return fmt.Errorf("web fixture %d: valid id required", i)
		}
		if seen[fixture.ID] {
			return fmt.Errorf("web fixture %d: duplicate id %q", i, fixture.ID)
		}
		seen[fixture.ID] = true
		if err := validateWebFixtureSpec(fixture); err != nil {
			return fmt.Errorf("web fixture %s: %w", fixture.ID, err)
		}
	}
	for i, fixture := range spec.ProtocolFixtures {
		if seen[fixture.ID] {
			return fmt.Errorf("protocol fixture %d: duplicate id %q", i, fixture.ID)
		}
		seen[fixture.ID] = true
		if err := validateProtocolFixtureSpec(fixture); err != nil {
			return fmt.Errorf("protocol fixture %s: %w", fixture.ID, err)
		}
	}
	return nil
}
func validID(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}
func token(n int) string {
	b := make([]byte, (n+1)/2)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)[:n]
}
func jsonPath(v any, path string) any {
	got, _ := jsonPathLookup(v, path)
	return got
}

// jsonPathLookup walks dotted map keys and reports whether the path resolved,
// which lets callers tell a missing key apart from a value that is really null.
// It walks objects only: a list on the way down is a miss.
func jsonPathLookup(v any, path string) (any, bool) {
	cur := v
	for _, p := range strings.Split(strings.Trim(path, "."), ".") {
		if p == "" {
			continue
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, ok := m[p]
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func runtimeNotFound(err error) bool {
	if err == nil {
		return false
	}
	// The SDK's platformHTTPError is private. Check its status, not an
	// arbitrary "not found" in a gateway error body.
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	if _, status, ok := strings.Cut(msg, ": http "); ok {
		return strings.HasPrefix(status, "404:")
	}
	return msg == "not found" || msg == "runtime not found"
}
func matchesMCPTool(name, mcp, tool string) bool {
	if tool == "" {
		return strings.HasPrefix(name, mcp+"_")
	}
	return name == mcp+"_"+tool
}

func (s *service) updateDefinition(id string, args map[string]any) (*Definition, error) {
	d, err := s.db.getDefinition(id)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, errors.New("environment not found")
	}
	// Merge top-level spec fields as raw JSON, then decode into fresh
	// storage. Unmarshalling into a populated slice reuses nested maps.
	patch := struct {
		Name         string                     `json:"name"`
		Description  string                     `json:"description"`
		DesiredState string                     `json:"desired_state"`
		SpecVersion  int                        `json:"spec_version"`
		Spec         map[string]json.RawMessage `json:"spec"`
	}{Name: d.Name, Description: d.Description, DesiredState: d.DesiredState, SpecVersion: d.SpecVersion}
	previous, err := json.Marshal(d.Spec)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(previous, &patch.Spec); err != nil {
		return nil, err
	}
	if err = decodeArgs(args, &patch); err != nil {
		return nil, err
	}
	if patch.Spec == nil {
		return nil, errors.New("spec must be an object")
	}
	merged, err := json.Marshal(patch.Spec)
	if err != nil {
		return nil, err
	}
	var spec EnvironmentSpec
	if err = json.Unmarshal(merged, &spec); err != nil {
		return nil, err
	}
	d.Name, d.Description, d.DesiredState, d.SpecVersion, d.Spec = patch.Name, patch.Description, patch.DesiredState, patch.SpecVersion, spec
	return s.writeDefinition(d, true)
}
