package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type service struct {
	ctx *sdk.AppCtx
	db  store
	*workerState
}

type workerState struct {
	runnerMu    sync.Mutex
	schedulerMu sync.Mutex
	controlMu   sync.Mutex
	improveMu   sync.Mutex
	controls    map[string]*evalRunControl
}

func (s *service) saveSuite(item *Suite, creating bool) (*Suite, error) {
	item.ID, item.Name = strings.TrimSpace(item.ID), strings.TrimSpace(item.Name)
	if item.ID == "" {
		item.ID = "suite_" + token(10)
	}
	if !validID(item.ID) {
		return nil, errors.New("invalid suite id")
	}
	if item.Name == "" {
		return nil, errors.New("suite name required")
	}
	if item.RequiredPassRate < 0 || item.RequiredPassRate > 1 {
		return nil, errors.New("required_pass_rate must be between 0 and 1")
	}
	if item.ScheduleMinutes < 0 {
		return nil, errors.New("schedule_minutes must not be negative")
	}
	if creating {
		item.Enabled = true
		if item.RequiredPassRate == 0 {
			item.RequiredPassRate = 1
		}
	}
	if item.ScheduleMinutes > 0 && len(item.ContinuousTargets) == 0 {
		return nil, errors.New("continuous suites require at least one target")
	}
	if err := s.db.saveSuite(item); err != nil {
		return nil, err
	}
	return s.db.getSuite(item.ID)
}

func (s *service) saveCase(item *Case, creating bool) (*Case, error) {
	item.ID, item.SuiteID, item.Name, item.Prompt = strings.TrimSpace(item.ID), strings.TrimSpace(item.SuiteID), strings.TrimSpace(item.Name), strings.TrimSpace(item.Prompt)
	item.Mode = strings.ToLower(strings.TrimSpace(item.Mode))
	if item.Mode == "" {
		item.Mode = "text"
	}
	if item.ID == "" {
		item.ID = "case_" + token(10)
	}
	if !validID(item.ID) {
		return nil, errors.New("invalid case id")
	}
	if item.SuiteID == "" || item.Name == "" || item.Prompt == "" {
		return nil, errors.New("suite_id, name, and prompt required")
	}
	item.EnvironmentID = strings.TrimSpace(item.EnvironmentID)
	if item.EnvironmentID != "" && len(item.Environment) > 0 {
		return nil, errors.New("environment_id and inline environment are mutually exclusive")
	}
	if err := validateInlineEnvironment(item.Environment); err != nil {
		return nil, err
	}
	if item.Mode != "text" && item.Mode != "voice" {
		return nil, errors.New("mode must be text or voice")
	}
	if item.Mode == "voice" {
		if item.Voice == nil {
			return nil, errors.New("voice settings required")
		}
		switch item.Voice.MicrophoneMode {
		case "", "auto", "continuous", "discontinuous":
		default:
			return nil, errors.New("invalid microphone_mode")
		}
		item.Voice.CallerGoal = strings.TrimSpace(item.Voice.CallerGoal)
		if item.Voice.CallerGoal == "" {
			item.Voice.CallerGoal = item.Prompt
		}
		if item.TimeoutSeconds == 0 {
			item.TimeoutSeconds = 300
		}
		if item.TimeoutSeconds > 300 {
			return nil, errors.New("voice timeout_seconds must be at most 300")
		}
		item.Voice.Transport = strings.ToLower(strings.TrimSpace(item.Voice.Transport))
		if item.Voice.Transport == "" {
			item.Voice.Transport = "direct"
		}
		if item.Voice.Transport != "direct" && item.Voice.Transport != "carrier" {
			return nil, errors.New("voice transport must be direct or carrier")
		}
		if item.Voice.Transport == "carrier" && strings.TrimSpace(item.Voice.ProtocolFixture) == "" {
			return nil, errors.New("voice protocol_fixture required for carrier transport")
		}
	} else {
		item.Voice = nil
	}
	if suite, err := s.db.getSuite(item.SuiteID); err != nil {
		return nil, err
	} else if suite == nil {
		return nil, errors.New("suite not found")
	}
	goals := make([]Goal, 0, len(item.Goals))
	for _, goal := range item.Goals {
		goal.Text = strings.TrimSpace(goal.Text)
		goal.Category = strings.TrimSpace(goal.Category)
		if goal.Text != "" {
			if goal.Weight < 0 {
				return nil, errors.New("goal weight must not be negative")
			}
			goals = append(goals, goal)
		}
	}
	item.Goals = goals
	item.RatingProfile = strings.TrimSpace(item.RatingProfile)
	if item.RatingProfile != "" && item.RatingProfile != agenticQualityV2Profile {
		return nil, fmt.Errorf("unsupported rating_profile %q", item.RatingProfile)
	}
	if len(item.Goals) == 0 && len(item.Assertions) == 0 {
		return nil, errors.New("case requires a goal or deterministic assertion")
	}
	if err := s.validateAssertions(item.Assertions); err != nil {
		return nil, err
	}
	if item.TimeoutSeconds < 0 || item.TimeoutSeconds > 1800 {
		return nil, errors.New("timeout_seconds must be at most 1800")
	}
	if item.MaxTurns < 0 || item.MaxTurns > 100 {
		return nil, errors.New("max_turns must be at most 100")
	}
	if creating {
		item.Enabled = true
	}
	if item.Assertions == nil {
		item.Assertions = []Assertion{}
	}
	if err := s.db.saveCase(item); err != nil {
		return nil, err
	}
	return s.db.getCase(item.ID)
}

func validateInlineEnvironment(spec map[string]any) error {
	if len(spec) == 0 {
		return nil
	}
	if version, ok := spec["version"]; ok {
		switch value := version.(type) {
		case float64:
			if value != 1 {
				return errors.New("inline environment version must be 1")
			}
		case int:
			if value != 1 {
				return errors.New("inline environment version must be 1")
			}
		default:
			return errors.New("inline environment version must be a number")
		}
	}
	if apps, ok := spec["apps"]; ok {
		values, ok := apps.([]any)
		if !ok {
			if typed, typedOK := apps.([]string); typedOK {
				values = make([]any, len(typed))
				for i := range typed {
					values[i] = typed[i]
				}
			} else {
				return errors.New("inline environment apps must be an array of app names")
			}
		}
		seen := map[string]bool{}
		for _, raw := range values {
			name, ok := raw.(string)
			name = strings.TrimSpace(name)
			if !ok || name == "" {
				return errors.New("inline environment apps must contain non-empty app names")
			}
			if seen[name] {
				return fmt.Errorf("inline environment contains duplicate app %q", name)
			}
			seen[name] = true
		}
	}
	return nil
}

const outputEqualsAssertionType = "output_equals"

func (s *service) validateAssertions(assertions []Assertion) error {
	if len(assertions) == 0 {
		return nil
	}
	assertionTypes, err := s.loadAssertionTypes()
	if err != nil {
		return fmt.Errorf("load supported assertion types: %w", err)
	}
	supported := make(map[string]bool, len(assertionTypes))
	for _, assertionType := range assertionTypes {
		supported[assertionType] = true
	}
	for i := range assertions {
		if assertions[i].Weight < 0 {
			return fmt.Errorf("assertion %q: weight must not be negative", assertions[i].Name)
		}
		if len(assertions[i].EvidenceAnyOf) > 0 {
			if assertions[i].Type != "" {
				return fmt.Errorf("assertion %q: type and evidence_any_of are mutually exclusive", assertions[i].Name)
			}
			if err := s.validateAssertions(assertions[i].EvidenceAnyOf); err != nil {
				return fmt.Errorf("assertion %q: %w", assertions[i].Name, err)
			}
			continue
		}
		assertions[i].Type = strings.TrimSpace(assertions[i].Type)
		if !supported[assertions[i].Type] {
			return fmt.Errorf("unsupported assertion type %q; supported types: %s. For agent output, use goals or the Evals-native %s assertion", assertions[i].Type, strings.Join(assertionTypes, ", "), outputEqualsAssertionType)
		}
		if assertions[i].Type == outputEqualsAssertionType {
			if _, ok := assertions[i].Equals.(string); !ok {
				return fmt.Errorf("assertion %q: output_equals requires equals to be a string", assertions[i].Name)
			}
		}
	}
	return nil
}

func (s *service) loadAssertionTypes() ([]string, error) {
	var environmentCatalog map[string]any
	if err := s.ctx.PlatformAPI().CallAppResult("environments", "environment_catalog", map[string]any{}, &environmentCatalog); err != nil {
		return nil, err
	}
	return evalAssertionTypes(environmentCatalog), nil
}

func evalAssertionTypes(environmentCatalog map[string]any) []string {
	result := []string{}
	seen := map[string]bool{}
	appendType := func(value string) {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	switch values := environmentCatalog["assertion_types"].(type) {
	case []string:
		for _, value := range values {
			appendType(value)
		}
	case []any:
		for _, value := range values {
			if text, ok := value.(string); ok {
				appendType(text)
			}
		}
	}
	appendType(outputEqualsAssertionType)
	return result
}

// experimentOptions narrows an experiment to part of a suite.
type experimentOptions struct {
	// caseFilter is "", "training", "held_out" or "improvement".
	caseFilter string
	// skip leaves out case and target pairs that need no run.
	skip func(Case, int) bool
}

func (s *service) createExperiment(suiteID, name, trigger string, targets []Target, repetitions, baseline int, judgeModel string) (*Experiment, error) {
	return s.createExperimentWith(suiteID, name, trigger, targets, repetitions, baseline, judgeModel, experimentOptions{})
}

func (s *service) createExperimentWith(suiteID, name, trigger string, targets []Target, repetitions, baseline int, judgeModel string, options experimentOptions) (*Experiment, error) {
	switch options.caseFilter {
	case "", "training", "held_out", "improvement":
	default:
		return nil, errors.New("case_filter must be training or held_out")
	}
	suite, err := s.db.getSuite(strings.TrimSpace(suiteID))
	if err != nil || suite == nil {
		if err == nil {
			err = errors.New("suite not found")
		}
		return nil, err
	}
	if len(targets) == 0 {
		return nil, errors.New("at least one target required")
	}
	if repetitions <= 0 {
		repetitions = 1
	}
	if repetitions > 20 {
		return nil, errors.New("repetitions must be at most 20")
	}
	if baseline < 0 || baseline >= len(targets) {
		baseline = 0
	}
	if trigger == "" {
		trigger = "manual"
	}
	if name == "" {
		name = suite.Name + " - " + time.Now().UTC().Format("2006-01-02 15:04")
	}
	switch judgeModel {
	case "":
		judgeModel = suite.JudgeModel
	case "deterministic":
		judgeModel = ""
	}
	judgeModel, err = s.resolveJudgeModel(judgeModel)
	if err != nil {
		return nil, err
	}

	cases := []Case{}
	validatedEnvironments := map[string]bool{}
	for _, item := range suite.Cases {
		if !item.Enabled {
			continue
		}
		if options.caseFilter == "training" && item.HeldOut || options.caseFilter == "held_out" && !item.HeldOut {
			continue
		}
		if item.EnvironmentID == "" && len(item.Environment) == 0 {
			item.EnvironmentID = suite.EnvironmentID
		}
		if item.EnvironmentID != "" && !validatedEnvironments[item.EnvironmentID] {
			var definition EnvironmentDefinition
			if err := s.ctx.PlatformAPI().CallAppResult("environments", "environment_get", map[string]any{"id": item.EnvironmentID}, &definition); err != nil {
				return nil, fmt.Errorf("case %s: load environment %s: %w", item.ID, item.EnvironmentID, err)
			}
			if definition.ID != item.EnvironmentID {
				return nil, fmt.Errorf("case %s: environment %s not found or inaccessible", item.ID, item.EnvironmentID)
			}
			validatedEnvironments[item.EnvironmentID] = true
		}
		if len(item.Assertions) == 0 && judgeModel == "" {
			return nil, fmt.Errorf("case %q needs an evaluation model or a deterministic check", item.Name)
		}
		cases = append(cases, item)
	}
	if len(cases) == 0 {
		if options.caseFilter != "" {
			return nil, fmt.Errorf("suite has no enabled %s cases", strings.ReplaceAll(options.caseFilter, "_", "-"))
		}
		return nil, errors.New("suite has no enabled cases")
	}

	byID := map[int64]sdk.RuntimeCatalogAgent{}
	needsCatalog := false
	for i := range targets {
		hasAgent, hasDraft := targets[i].AgentID > 0, targets[i].Draft != nil
		if hasAgent == hasDraft {
			return nil, fmt.Errorf("target %d: exactly one of agent_id or draft is required", i)
		}
		needsCatalog = needsCatalog || hasAgent
	}
	if needsCatalog {
		runtimeAPI := s.ctx.RuntimeAPI()
		if runtimeAPI == nil {
			return nil, errors.New("runtime catalog API unavailable")
		}
		agents, listErr := runtimeAPI.ListRuntimeCatalogAgents(s.ctx.CurrentProject())
		if listErr != nil {
			return nil, fmt.Errorf("list target agents: %w", listErr)
		}
		for _, agent := range agents {
			byID[agent.ID] = agent
		}
	}
	for i := range targets {
		if targets[i].Draft != nil {
			if err := normalizeRuntimeDraft(targets[i].Draft); err != nil {
				return nil, fmt.Errorf("target %d: %w", i, err)
			}
			targets[i].AgentName = targets[i].Draft.Name
			targets[i].Directive = targets[i].Draft.Directive
			targets[i].DirectiveETag = ""
		} else {
			agent, ok := byID[targets[i].AgentID]
			if !ok {
				return nil, fmt.Errorf("target %d: agent not found", i)
			}
			targets[i].AgentName, targets[i].Directive, targets[i].DirectiveETag = agent.Name, agent.Directive, agent.DirectiveETag
			if candidate := strings.TrimSpace(targets[i].CandidateDirective); candidate != "" {
				// The judge and the stored snapshot must describe what actually ran.
				targets[i].CandidateDirective, targets[i].Directive = candidate, candidate
				targets[i].AgentName = agent.Name + " (candidate)"
			}
		}
		if targets[i].Draft != nil && strings.TrimSpace(targets[i].CandidateDirective) != "" {
			return nil, fmt.Errorf("target %d: candidate_directive applies to agent_id targets only", i)
		}
		if targets[i].Provider == "" && strings.Contains(targets[i].Model, "/") {
			parts := strings.SplitN(targets[i].Model, "/", 2)
			targets[i].Provider, targets[i].Model = parts[0], parts[1]
		}
	}
	exp := &Experiment{ID: "exp_" + token(12), SuiteID: suite.ID, SuiteRevision: suite.Revision, Name: strings.TrimSpace(name), TriggerType: trigger, Status: "queued", Targets: targets, Repetitions: repetitions, JudgeModel: judgeModel, BaselineTarget: baseline, CaseFilter: options.caseFilter, CreatedAt: time.Now().UTC()}
	if err := s.db.createExperimentSkipping(exp, cases, options.skip); err != nil {
		return nil, err
	}
	s.ctx.Emit("eval.experiment.created", map[string]any{"experiment_id": exp.ID, "suite_id": suite.ID, "trigger_type": trigger})
	return s.db.getExperiment(exp.ID)
}

func normalizeRuntimeDraft(draft *sdk.RuntimeAgentDraft) error {
	draft.Name = strings.TrimSpace(draft.Name)
	if draft.Name == "" {
		return errors.New("draft.name required")
	}
	if strings.TrimSpace(draft.Directive) == "" {
		return errors.New("draft.directive required")
	}
	draft.Mode = strings.TrimSpace(draft.Mode)
	if draft.Mode == "" {
		draft.Mode = "autonomous"
	}
	switch draft.Mode {
	case "autonomous", "cautious", "learn":
	default:
		return errors.New("draft.mode must be autonomous, cautious, or learn")
	}
	draft.Config = strings.TrimSpace(draft.Config)
	if draft.Config == "" {
		draft.Config = "{}"
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(draft.Config), &config); err != nil || config == nil {
		return errors.New("draft.config must be a JSON object")
	}
	return nil
}

func (s *service) resolveJudgeModel(requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return "", nil
	}

	var catalog LLMModels
	if err := s.ctx.PlatformAPI().CallAppResult("llm", "llm_models_list", map[string]any{}, &catalog); err != nil {
		return "", fmt.Errorf("resolve judge_model %q from LLM catalog: %w", requested, err)
	}

	canonicalMatches := map[string]struct{}{}
	aliasMatches := map[string]struct{}{}
	for _, model := range catalog.Models {
		gatewayModel := strings.TrimSpace(model.GatewayModel)
		if gatewayModel == "" {
			continue
		}
		if requested == gatewayModel {
			canonicalMatches[gatewayModel] = struct{}{}
		}
		if requested == strings.TrimSpace(model.ModelID) {
			aliasMatches[gatewayModel] = struct{}{}
		}
	}
	if len(canonicalMatches) == 1 {
		for gatewayModel := range canonicalMatches {
			return gatewayModel, nil
		}
	}
	if len(aliasMatches) == 1 {
		for gatewayModel := range aliasMatches {
			return gatewayModel, nil
		}
	}
	if len(aliasMatches) > 1 {
		matches := make([]string, 0, len(aliasMatches))
		for gatewayModel := range aliasMatches {
			matches = append(matches, gatewayModel)
		}
		sort.Strings(matches)
		return "", fmt.Errorf("judge_model %q is ambiguous; matching gateway models: %s; select eval_catalog.models[].gateway_model", requested, strings.Join(matches, ", "))
	}
	return "", fmt.Errorf("judge_model %q is not available; select eval_catalog.models[].gateway_model", requested)
}

func (s *service) catalog() (map[string]any, error) {
	var environmentCatalog map[string]any
	if err := s.ctx.PlatformAPI().CallAppResult("environments", "environment_catalog", map[string]any{}, &environmentCatalog); err != nil {
		return nil, err
	}
	environments, err := s.listEnvironments(map[string]any{})
	if err != nil {
		return nil, err
	}
	var models LLMModels
	if err := s.ctx.PlatformAPI().CallAppResult("llm", "llm_models_list", map[string]any{}, &models); err != nil {
		return nil, err
	}
	if environmentCatalog == nil {
		environmentCatalog = map[string]any{}
	}
	environmentCatalog["assertion_types"] = evalAssertionTypes(environmentCatalog)
	environmentCatalog["environments"] = environments.Items
	environmentCatalog["environment_next_cursor"] = environments.NextCursor
	environmentCatalog["environment_has_more"] = environments.HasMore
	environmentCatalog["models"] = models.Models
	return environmentCatalog, nil
}

func (s *service) createEnvironment(input map[string]any) (*EnvironmentDefinition, error) {
	var created EnvironmentDefinition
	if err := s.ctx.PlatformAPI().CallAppResult("environments", "environment_create", input, &created); err != nil {
		return nil, err
	}
	return &created, nil
}

func (s *service) schedule(ctx context.Context) error {
	if !s.schedulerMu.TryLock() {
		return nil
	}
	defer s.schedulerMu.Unlock()
	now := time.Now().UTC()
	suites, err := s.db.dueSuites(now)
	if err != nil {
		return err
	}
	for _, suite := range suites {
		reserved, err := s.db.reserveSchedule(suite, now)
		if err != nil {
			return err
		}
		if !reserved || len(suite.ContinuousTargets) == 0 {
			continue
		}
		_, createErr := s.createExperiment(suite.ID, suite.Name+" continuous", "schedule", suite.ContinuousTargets, 1, 0, suite.JudgeModel)
		if createErr != nil {
			s.ctx.Logger().Error("queue continuous eval", "suite_id", suite.ID, "error", createErr)
		}

		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) runNext(ctx context.Context) error {
	if !s.runnerMu.TryLock() {
		return nil
	}
	defer s.runnerMu.Unlock()
	if err := s.recoverCancellations(); err != nil {
		return err
	}
	if err := s.recoverInterrupted(); err != nil {
		return err
	}
	run, err := s.db.claimRun()
	if err != nil || run == nil {
		return err
	}
	s.ctx.Emit("eval.run.started", map[string]any{
		"run_id": run.ID, "experiment_id": run.ExperimentID, "stage": run.Stage,
	})
	return s.executeRun(ctx, run)
}

func (s *service) cancelExperiment(id string) error {
	experiment, err := scanExperiment(s.db.db.QueryRow(experimentSelect+" WHERE id=?", id))
	if err != nil {
		return err
	}
	if experiment == nil {
		return errors.New("experiment not found")
	}
	if experiment.Status == "completed" {
		return nil
	}
	if err := s.db.cancelExperiment(id); err != nil {
		return err
	}
	// Queued rows are already terminal. Active workers observe the durable
	// request even when cancellation races with registration.
	s.controlMu.Lock()
	for _, c := range s.controls {
		if c.experiment == id {
			c.notifyOnce.Do(func() { close(c.requested) })
		}
	}
	s.controlMu.Unlock()
	if s.runnerMu.TryLock() {
		defer s.runnerMu.Unlock()
		if err := s.recoverCancelledExperiment(id); err != nil {
			return err
		}
	}
	s.emitExperimentCompleted(id)
	return nil
}

func (s *service) applySuggestion(id string) (*sdk.RuntimeCatalogAgent, error) {
	item, err := s.db.getSuggestion(id)
	if err != nil || item == nil {
		if err == nil {
			err = errors.New("suggestion not found")
		}
		return nil, err
	}
	if item.Status != "proposed" {
		return nil, errors.New("suggestion is not pending")
	}
	updated, err := s.ctx.RuntimeAPI().UpdateAgentDirective(item.AgentID, sdk.AgentDirectiveUpdateRequest{Directive: item.Directive, ExpectedETag: item.ExpectedETag, Reason: "accepted eval suggestion from run " + item.RunID})
	if err != nil {
		return nil, err
	}
	if err := s.db.markSuggestionApplied(id); err != nil {
		return nil, err
	}
	return updated, nil
}

func token(bytes int) string {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}

func validID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, char := range value {
		if !(char >= 'a' && char <= 'z') && !(char >= 'A' && char <= 'Z') && !(char >= '0' && char <= '9') && char != '-' && char != '_' && char != '.' {
			return false
		}
	}
	return true
}

// Forward exactly one page. Never drain the upstream list into the catalog.
func (s *service) listEnvironments(input map[string]any) (*EnvironmentPage, error) {
	var page EnvironmentPage
	if err := s.ctx.PlatformAPI().CallAppResult("environments", "environment_list", input, &page); err != nil {
		return nil, err
	}
	return &page, nil
}
