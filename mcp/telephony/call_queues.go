package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// A call queue is a project resource that several flows, numbers and IVR
// branches share. The queue flow step points at it. Callers wait with music
// and messages; a routing function or a ring group chooses who answers, and
// the oldest waiting caller is served first.

const (
	queueDefaultMaxWait     = 300
	queueMaxWaitLimit       = 1800
	queueDefaultMaxCallers  = 50
	queueMaxCallersLimit    = 500
	queueDefaultEvery       = 45
	queueDefaultRetry       = 5
	queueAttemptLimit       = 100000
	queueDefaultPositionMsg = "You are number {position} in line."
	queueMessageMaxChars    = 1000
)

var queueLanguagePattern = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z]{2,4})?$`)

type queueMessage struct {
	Text          string `json:"text,omitempty"`
	StorageFileID int64  `json:"storage_file_id,omitempty"`
}

func (m queueMessage) empty() bool { return strings.TrimSpace(m.Text) == "" && m.StorageFileID == 0 }

type queueMusic struct {
	StorageFileID int64  `json:"storage_file_id,omitempty"`
	URL           string `json:"url,omitempty"`
	// Off plays silence instead of the project's hold music.
	Off bool `json:"off,omitempty"`
}

type queuePeriodicMessage struct {
	EverySeconds     int    `json:"every_seconds,omitempty"`
	Text             string `json:"text,omitempty"`
	StorageFileID    int64  `json:"storage_file_id,omitempty"`
	AnnouncePosition bool   `json:"announce_position,omitempty"`
	PositionText     string `json:"position_text,omitempty"`
}

func (m queuePeriodicMessage) enabled() bool {
	return strings.TrimSpace(m.Text) != "" || m.StorageFileID > 0 || m.AnnouncePosition
}

type queueSettings struct {
	EntryMessage    queueMessage         `json:"entry_message"`
	Music           queueMusic           `json:"music"`
	PeriodicMessage queuePeriodicMessage `json:"periodic_message"`
	MaxWaitSeconds  int                  `json:"max_wait_seconds"`
	MaxCallers      int                  `json:"max_callers"`
	Voice           string               `json:"voice,omitempty"`
	Language        string               `json:"language,omitempty"`
}

type callQueueRow struct {
	ID        string        `json:"id"`
	ProjectID string        `json:"-"`
	Name      string        `json:"name"`
	Settings  queueSettings `json:"settings"`
	Enabled   bool          `json:"enabled"`
	CreatedAt string        `json:"created_at"`
	UpdatedAt string        `json:"updated_at"`
}

func normalizeQueueSettings(s queueSettings) (queueSettings, error) {
	if s.MaxWaitSeconds == 0 {
		s.MaxWaitSeconds = queueDefaultMaxWait
	}
	if s.MaxCallers == 0 {
		s.MaxCallers = queueDefaultMaxCallers
	}
	s.EntryMessage.Text = strings.TrimSpace(s.EntryMessage.Text)
	s.PeriodicMessage.Text = strings.TrimSpace(s.PeriodicMessage.Text)
	s.PeriodicMessage.PositionText = strings.TrimSpace(s.PeriodicMessage.PositionText)
	s.Voice = strings.TrimSpace(s.Voice)
	s.Language = strings.TrimSpace(s.Language)
	s.Music.URL = strings.TrimSpace(s.Music.URL)
	if s.PeriodicMessage.enabled() && s.PeriodicMessage.EverySeconds == 0 {
		s.PeriodicMessage.EverySeconds = queueDefaultEvery
	}
	if s.PeriodicMessage.AnnouncePosition && s.PeriodicMessage.PositionText == "" {
		s.PeriodicMessage.PositionText = queueDefaultPositionMsg
	}
	switch {
	case s.MaxWaitSeconds < 10 || s.MaxWaitSeconds > queueMaxWaitLimit:
		return s, fmt.Errorf("max_wait_seconds must be between 10 and %d", queueMaxWaitLimit)
	case s.MaxCallers < 1 || s.MaxCallers > queueMaxCallersLimit:
		return s, fmt.Errorf("max_callers must be between 1 and %d", queueMaxCallersLimit)
	case len(s.EntryMessage.Text) > queueMessageMaxChars || len(s.PeriodicMessage.Text) > queueMessageMaxChars || len(s.PeriodicMessage.PositionText) > queueMessageMaxChars:
		return s, fmt.Errorf("queue messages are limited to %d characters", queueMessageMaxChars)
	case s.EntryMessage.Text != "" && s.EntryMessage.StorageFileID != 0:
		return s, errors.New("entry_message takes text or storage_file_id, not both")
	case s.PeriodicMessage.Text != "" && s.PeriodicMessage.StorageFileID != 0:
		return s, errors.New("periodic_message takes text or storage_file_id, not both")
	case s.EntryMessage.StorageFileID < 0 || s.PeriodicMessage.StorageFileID < 0 || s.Music.StorageFileID < 0:
		return s, errors.New("storage file ids must be positive")
	case s.PeriodicMessage.enabled() && (s.PeriodicMessage.EverySeconds < 15 || s.PeriodicMessage.EverySeconds > 600):
		return s, errors.New("periodic_message.every_seconds must be between 15 and 600")
	case !s.PeriodicMessage.enabled() && s.PeriodicMessage.EverySeconds != 0:
		return s, errors.New("periodic_message needs text, a storage file or announce_position")
	case s.PeriodicMessage.AnnouncePosition && !strings.Contains(s.PeriodicMessage.PositionText, "{position}"):
		return s, errors.New("periodic_message.position_text must contain {position}")
	case s.Music.URL != "" && s.Music.StorageFileID != 0:
		return s, errors.New("music takes a storage_file_id or a url, not both")
	case s.Music.Off && (s.Music.URL != "" || s.Music.StorageFileID != 0):
		return s, errors.New("music.off cannot be combined with a music file")
	case len(s.Voice) > 100:
		return s, errors.New("voice is limited to 100 characters")
	case s.Language != "" && !queueLanguagePattern.MatchString(s.Language):
		return s, errors.New("language must look like fr-FR")
	}
	if err := validHoldMusicURL(s.Music.URL); err != nil {
		return s, err
	}
	return s, nil
}

func (a *App) saveCallQueue(project, id, name string, settings queueSettings, enabled *bool) (*callQueueRow, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 {
		return nil, errors.New("queue name is required and must be at most 120 characters")
	}
	settings, err := normalizeQueueSettings(settings)
	if err != nil {
		return nil, err
	}
	if id == "" {
		id = "queue_" + newCallID()
	}
	if !routingIDPattern.MatchString(id) {
		return nil, errors.New("invalid queue id")
	}
	on := true
	if enabled != nil {
		on = *enabled
	} else if existing, err := a.findCallQueue(project, id); err != nil {
		return nil, err
	} else if existing != nil {
		on = existing.Enabled
	}
	raw, _ := json.Marshal(settings)
	now := ringTime(time.Now())
	res, err := a.db().db.Exec(`INSERT INTO call_queues(id,project_id,name,config_json,enabled,created_at,updated_at) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name,config_json=excluded.config_json,enabled=excluded.enabled,updated_at=excluded.updated_at
		WHERE call_queues.project_id=excluded.project_id`, id, project, name, string(raw), on, now, now)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errors.New("queue is not owned by this project")
	}
	a.routingCommitted(project)
	return a.findCallQueue(project, id)
}

const callQueueColumns = `id,project_id,name,config_json,enabled,created_at,updated_at`

func scanCallQueue(s interface{ Scan(...any) error }) (callQueueRow, error) {
	var q callQueueRow
	var raw string
	if err := s.Scan(&q.ID, &q.ProjectID, &q.Name, &raw, &q.Enabled, &q.CreatedAt, &q.UpdatedAt); err != nil {
		return q, err
	}
	if err := json.Unmarshal([]byte(raw), &q.Settings); err != nil {
		return q, fmt.Errorf("queue %s settings: %w", q.ID, err)
	}
	return q, nil
}

func (a *App) findCallQueue(project, id string) (*callQueueRow, error) {
	q, err := scanCallQueue(a.db().db.QueryRow(`SELECT `+callQueueColumns+` FROM call_queues WHERE id=? AND project_id=?`, id, project))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &q, nil
}

func (a *App) listCallQueues(project string) ([]callQueueRow, error) {
	rows, err := a.db().db.Query(`SELECT `+callQueueColumns+` FROM call_queues WHERE project_id=? ORDER BY name,id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []callQueueRow{}
	for rows.Next() {
		q, err := scanCallQueue(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// ─── Queue flow step ───────────────────────────────────────────────────────

type queueNodeConfig struct {
	RoundPolicy   map[string]any `json:"round_policy,omitempty"`
	roundPolicy   *routingPolicy
	exit          string
	QueueID       string          `json:"queue_id"`
	Selection     string          `json:"selection"`
	Decision      json.RawMessage `json:"decision,omitempty"`
	RingGroupID   string          `json:"ring_group_id,omitempty"`
	CallbackDigit string          `json:"callback_digit,omitempty"`
	Priority      int             `json:"priority,omitempty"`
	RetrySeconds  int             `json:"retry_seconds,omitempty"`
	// Forward rings an outside number once after the caller has waited a set
	// time. The caller keeps their place and the waiting audio; when the
	// outside number does not take the call, the queue carries on.
	Forward *queueForward `json:"forward,omitempty"`
}

type queueForward struct {
	Policy        map[string]any    `json:"policy,omitempty"`
	Targets       map[string]string `json:"targets,omitempty"`
	policy        *routingPolicy
	DestinationID string `json:"destination_id"`
	AfterSeconds  int    `json:"after_seconds"`
	RingSeconds   int    `json:"ring_seconds,omitempty"`
}

// parseQueueNode returns the step's settings and the decision policy its
// routing rounds run with. Rounds are bounded by the caller's queue deadline,
// not by an attempt count, and they always allow offering the same adviser
// again: someone busy a minute ago can be free now.
func parseQueueNode(n routingNode) (queueNodeConfig, decisionConfig, error) {
	var q queueNodeConfig
	raw, err := json.Marshal(n.Config)
	if err != nil {
		return q, decisionConfig{}, err
	}
	if err = json.Unmarshal(raw, &q); err != nil {
		return q, decisionConfig{}, fmt.Errorf("invalid queue step: %w", err)
	}
	if len(raw) > 16384 {
		return q, decisionConfig{}, errors.New("queue step configuration exceeds 16 KiB")
	}
	if err := q.parsePolicies(n); err != nil {
		return q, decisionConfig{}, err
	}
	q.QueueID = strings.TrimSpace(q.QueueID)
	q.Selection = strings.TrimSpace(q.Selection)
	q.RingGroupID = strings.TrimSpace(q.RingGroupID)
	if q.Selection == "" {
		q.Selection = "decision"
		if q.RingGroupID != "" && len(q.Decision) == 0 {
			q.Selection = "ring_group"
		}
	}
	if q.RetrySeconds == 0 {
		q.RetrySeconds = queueDefaultRetry
	}
	if q.Forward != nil {
		q.Forward.DestinationID = strings.TrimSpace(q.Forward.DestinationID)
		if q.Forward.RingSeconds == 0 {
			q.Forward.RingSeconds = 20
		}
		switch {
		case !routingIDPattern.MatchString(q.Forward.DestinationID):
			return q, decisionConfig{}, errors.New("forward requires destination_id")
		case q.Forward.AfterSeconds < 5 || q.Forward.AfterSeconds > queueMaxWaitLimit:
			return q, decisionConfig{}, fmt.Errorf("forward.after_seconds must be between 5 and %d", queueMaxWaitLimit)
		case q.Forward.RingSeconds < 5 || q.Forward.RingSeconds > 120:
			return q, decisionConfig{}, errors.New("forward.ring_seconds must be between 5 and 120")
		}
	}
	switch {
	case !routingIDPattern.MatchString(q.QueueID):
		return q, decisionConfig{}, errors.New("requires queue_id")
	case q.Selection != "decision" && q.Selection != "ring_group":
		return q, decisionConfig{}, errors.New("selection must be decision or ring_group")
	case q.Priority < 0 || q.Priority > 9:
		return q, decisionConfig{}, errors.New("priority must be between 0 and 9")
	case q.RetrySeconds < 1 || q.RetrySeconds > 30:
		return q, decisionConfig{}, errors.New("retry_seconds must be between 1 and 30")
	case q.CallbackDigit != "" && (len(q.CallbackDigit) != 1 || !strings.Contains("0123456789*#", q.CallbackDigit)):
		return q, decisionConfig{}, errors.New("callback_digit must be one keypad key")
	case strings.TrimSpace(n.Branches["timeout"]) == "":
		return q, decisionConfig{}, errors.New("needs a timeout branch")
	case q.CallbackDigit != "" && strings.TrimSpace(n.Branches["callback"]) == "":
		return q, decisionConfig{}, errors.New("callback_digit needs a callback branch")
	case q.CallbackDigit == "" && strings.TrimSpace(n.Branches["callback"]) != "":
		return q, decisionConfig{}, errors.New("a callback branch needs callback_digit")
	}
	for key := range n.Branches {
		if key == "exit" && q.roundPolicy != nil && q.exit != "" {
			continue
		}
		if key != "timeout" && key != "full" && key != "callback" {
			return q, decisionConfig{}, fmt.Errorf("unknown queue branch %q (use timeout, full or callback)", key)
		}
	}
	if q.Selection == "ring_group" {
		if !routingIDPattern.MatchString(q.RingGroupID) || len(q.Decision) != 0 {
			return q, decisionConfig{}, errors.New("ring_group selection requires ring_group_id and no decision")
		}
		return q, decisionConfig{TimeoutMS: 1000, RingTimeout: 60, MaxAttempts: queueAttemptLimit, TotalWaitSec: queueMaxWaitLimit, FunctionRetries: queueAttemptLimit, RetryDelaySec: q.RetrySeconds, AllowRepeat: true}, nil
	}
	if q.RingGroupID != "" || len(q.Decision) == 0 {
		return q, decisionConfig{}, errors.New("decision selection requires a decision policy and no ring_group_id")
	}
	var policy struct {
		decisionConfig
		AllowRepeat *bool `json:"allow_repeat,omitempty"`
	}
	policy.decisionConfig = decisionConfig{TimeoutMS: 2000, RingTimeout: 20, RetryDelaySec: 2}
	if err = json.Unmarshal(q.Decision, &policy); err != nil {
		return q, decisionConfig{}, fmt.Errorf("invalid queue decision policy: %w", err)
	}
	c := policy.decisionConfig
	c.AllowRepeat = policy.AllowRepeat == nil || *policy.AllowRepeat
	c.MaxAttempts, c.TotalWaitSec, c.FunctionRetries = queueAttemptLimit, queueMaxWaitLimit, queueAttemptLimit
	if c.FunctionID <= 0 || c.TimeoutMS < 100 || c.TimeoutMS > 5000 || c.RingTimeout < 5 || c.RingTimeout > 60 || len(c.Destinations)+len(c.Prefixes) == 0 || len(c.Destinations) > 100 {
		return q, c, errors.New("decision requires function_id, destination_ids (up to 100) or destination_prefixes, timeout_ms 100–5000 and ring_timeout_seconds 5–60")
	}
	if c.FunctionStage != "" && !functionStagePattern.MatchString(c.FunctionStage) {
		return q, c, errors.New("function_stage must match ^[a-z0-9][a-z0-9-]{0,39}$")
	}
	if c.RetryDelaySec < 1 || c.RetryDelaySec > 30 {
		return q, c, errors.New("retry_delay_seconds must be between 1 and 30")
	}
	if err := validateLinePrefixes(c.Prefixes); err != nil {
		return q, c, err
	}
	seen := map[string]bool{}
	for _, id := range c.Destinations {
		if !routingIDPattern.MatchString(id) || seen[id] {
			return q, c, errors.New("destination_ids must be valid and unique")
		}
		seen[id] = true
	}
	return q, c, nil
}

// nodeDecisionConfig is the decision policy of a decision or queue node.
func nodeDecisionConfig(n routingNode) (decisionConfig, error) {
	if n.Type == "queue" {
		q, c, err := parseQueueNode(n)
		return q.roundBudget(c), err
	}
	return parseDecisionConfig(n)
}

// decisionFallbackNode is where a node goes when its routing gives up: a
// decision's fallback, a queue's timeout.
func decisionFallbackNode(n routingNode) string {
	if n.Type == "queue" {
		return n.Branches["timeout"]
	}
	return n.Branches["fallback"]
}

func queueFullNode(n routingNode) string {
	return firstNonEmpty(strings.TrimSpace(n.Branches["full"]), n.Branches["timeout"])
}

// queueNodeOfPlan returns the queue step a plan belongs to: the step itself
// while the caller waits, or the step that made an offer.
func queueNodeOfPlan(plan *inboundRoutingPlan) (routingNode, queueNodeConfig, bool) {
	if plan == nil || plan.QueueID == "" {
		return routingNode{}, queueNodeConfig{}, false
	}
	var ex routingExecutionContext
	if json.Unmarshal([]byte(plan.ContextJSON), &ex) != nil {
		return routingNode{}, queueNodeConfig{}, false
	}
	base, _ := decisionRuntimeNode(plan.NodeID)
	for _, n := range ex.Definition.Nodes {
		if n.ID == base && n.Type == "queue" {
			q, _, err := parseQueueNode(n)
			return n, q, err == nil
		}
	}
	return routingNode{}, queueNodeConfig{}, false
}

// ─── Admission ─────────────────────────────────────────────────────────────

// queueAdmission answers "can this caller join?" during plan resolution. The
// count excludes the call itself, so resolving again for a caller who is
// already waiting never turns them away. Concurrent arrivals can overshoot
// max_callers by the number of callers admitted at the same instant.
func (a *App) queueAdmission(project, callID string) func(string) bool {
	return func(queueID string) bool {
		if callID != "" {
			var mine int
			if err := a.db().db.QueryRow(`SELECT COUNT(*) FROM call_queue_entries WHERE call_id=? AND queue_id=? AND status IN ('waiting','offering')`, callID, queueID).Scan(&mine); err == nil && mine > 0 {
				return true
			}
		}
		// A disabled queue takes no new callers; those already waiting stay.
		q, err := a.findCallQueue(project, queueID)
		if err != nil || q == nil || !q.Enabled {
			return false
		}
		var waiting int
		if err := a.db().db.QueryRow(`SELECT COUNT(*) FROM call_queue_entries INDEXED BY idx_call_queue_entries_active WHERE project_id=? AND queue_id=? AND status IN ('waiting','offering') AND call_id<>?`, project, queueID, callID).Scan(&waiting); err != nil {
			return false
		}
		return waiting < q.Settings.MaxCallers
	}
}

// ─── Snapshot / validation ─────────────────────────────────────────────────

func (a *App) validateQueueNodeReferences(project string, node routingNode) []string {
	q, cfg, err := parseQueueNode(node)
	if err != nil {
		return nil // reported by validateRoutingDefinition
	}
	errs := []string{}
	queue, err := a.findCallQueue(project, q.QueueID)
	if err != nil {
		errs = append(errs, err.Error())
	} else if queue == nil || !queue.Enabled {
		errs = append(errs, fmt.Sprintf("queue step %q references an unavailable queue", node.ID))
	}
	for _, id := range q.Forward.ids() {
		d, e := a.findRoutingDestination(project, id)
		switch {
		case e != nil:
			errs = append(errs, e.Error())
		case d == nil || !d.Enabled:
			errs = append(errs, fmt.Sprintf("queue step %q forwards to an unavailable destination", node.ID))
		case d.Kind != "pstn" && d.Kind != "sip":
			errs = append(errs, fmt.Sprintf("queue step %q can only forward to a telephone or SIP destination", node.ID))
		}
	}
	if q.Selection == "decision" {
		for _, id := range cfg.Destinations {
			d, e := a.findRoutingDestination(project, id)
			if e != nil {
				errs = append(errs, e.Error())
			} else if e = a.validateDecisionDestination(project, d); e != nil {
				errs = append(errs, e.Error())
			}
		}
		return errs
	}
	groups, err := a.listRingGroups(project)
	if err != nil {
		return append(errs, err.Error())
	}
	found := false
	for _, group := range groups {
		if group.ID != q.RingGroupID {
			continue
		}
		found = group.Enabled
		if err := validateExecutableRingGroup(group); err != nil {
			errs = append(errs, err.Error())
		}
		for _, member := range group.Members {
			if !member.Enabled {
				continue
			}
			dest, err := a.findRoutingDestination(project, member.DestinationID)
			if err != nil || dest == nil || !dest.Enabled {
				errs = append(errs, "ring group member destination is unavailable")
			} else if dest.Kind == "voicemail" {
				errs = append(errs, "voicemail belongs in the queue's timeout branch, not in its ring group")
			}
		}
	}
	if !found {
		errs = append(errs, fmt.Sprintf("queue step %q references an unavailable ring group", node.ID))
	}
	return errs
}

// validateQueueForRoute checks what the route's transport must deliver for a
// queue step. Waiting messages are not checked here: a message the route
// cannot speak is skipped at runtime and logged, never a reason to refuse
// callers.
func (a *App) validateQueueForRoute(project string, node routingNode, route *routeRow, _ localMediaSettings) []string {
	q, _, err := parseQueueNode(node)
	if err != nil {
		return nil
	}
	capabilities := inboundCapabilities(route)
	errs := []string{}
	for _, id := range q.Forward.ids() {
		if !capabilities.ExternalDestinations {
			errs = append(errs, "external ring destinations are not supported on this carrier route")
		} else if dest, _ := a.findRoutingDestination(project, id); dest != nil {
			errs = append(errs, a.validateForwardForRoute(project, dest, route)...)
		}
	}
	if q.Selection != "ring_group" {
		return errs
	}
	groups, err := a.listRingGroups(project)
	if err != nil {
		return append(errs, err.Error())
	}
	for _, group := range groups {
		if group.ID != q.RingGroupID {
			continue
		}
		for _, member := range group.Members {
			if !member.Enabled {
				continue
			}
			dest, _ := a.findRoutingDestination(project, member.DestinationID)
			if dest == nil || !dest.Enabled {
				errs = append(errs, "destination unavailable")
				continue
			}
			if (dest.Kind == "pstn" || dest.Kind == "sip") && !capabilities.ExternalDestinations {
				errs = append(errs, "external ring destinations are not supported on this carrier route")
			}
		}
	}
	return errs
}

// ─── Wake ──────────────────────────────────────────────────────────────────

// wakeQueues starts a routing round now for every caller waiting in the
// project's queues (or one queue). destinationID names an adviser who just
// became free; routing functions receive it as queue.freed_destination_id.
func (a *App) wakeQueues(project, queueID, destinationID, reason string) (int, error) {
	if destinationID != "" && !routingIDPattern.MatchString(destinationID) {
		return 0, errors.New("invalid destination_id")
	}
	if reason == "" {
		reason = "wake"
	}
	now := ringTime(time.Now())
	tx, err := a.db().db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	args := []any{destinationID, reason, now, project}
	where := `project_id=?`
	if queueID != "" {
		where += ` AND id=?`
		args = append(args, queueID)
	}
	res, err := tx.Exec(`UPDATE call_queues SET wake_destination_id=?,wake_reason=?,woken_at=? WHERE `+where, args...)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 && queueID != "" {
		return 0, errors.New("unknown queue")
	}
	args = []any{destinationID, reason, now, project}
	where = `project_id=? AND status='pending' AND queue_id<>''`
	if queueID != "" {
		where += ` AND queue_id=?`
		args = append(args, queueID)
	}
	res, err = tx.Exec(`UPDATE routing_decisions SET not_before='',line_wake_id=?,line_wake_reason=?,line_wake_at=? WHERE `+where, args...)
	if err != nil {
		return 0, err
	}
	woken, _ := res.RowsAffected()
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	if woken > 0 {
		a.wakeRouting(project)
	}
	return int(woken), nil
}

// wakeProjectQueuesAsync is the automatic trigger: an adviser hung up or came
// online. It never blocks the caller's path.
func (a *App) wakeProjectQueuesAsync(project, destinationID, reason string) {
	if destinationID != "" {
		a.wakeAdviserLines(project, []string{destinationID}, reason)
		return
	}
	a.wakeAdviserLines(project, nil, reason)
}
func (a *App) wakeAdviserLines(project string, lines []string, reason string) {
	if project == "" || a == nil || a.db() == nil {
		return
	}
	var waiting int
	if err := a.db().db.QueryRow(`SELECT COUNT(*) FROM call_queue_entries INDEXED BY idx_call_queue_entries_active WHERE project_id=? AND status IN ('waiting','offering')`, project).Scan(&waiting); err != nil || waiting == 0 {
		return
	}
	go func() {
		var err error
		if len(lines) > 0 {
			if reason == "adviser_configured" {
				dest, e := a.findRoutingDestination(project, lines[0])
				if e != nil || a.validateDecisionDestination(project, dest) != nil {
					return
				}
			}
			_, err = a.wakeMatchingRounds(project, lines, reason)
		} else {
			_, err = a.wakeQueues(project, "", "", reason)
		}
		if err != nil && globalCtx != nil {
			globalCtx.Logger().Warn("wake call queues", "project", project, "reason", reason, "err", err)
		}
	}()
}

// ─── Public shapes, tools and HTTP ─────────────────────────────────────────

type queueEntryPublic struct {
	ID            string `json:"entry_id"`
	QueueID       string `json:"queue_id"`
	CallID        string `json:"call_id"`
	NodeID        string `json:"node_id"`
	Status        string `json:"status"`
	Position      int    `json:"position,omitempty"`
	Priority      int    `json:"priority"`
	Caller        string `json:"caller,omitempty"`
	EnteredAt     string `json:"entered_at"`
	DeadlineAt    string `json:"deadline_at"`
	WaitingSec    int    `json:"waiting_seconds"`
	Offers        int    `json:"offers"`
	DestinationID string `json:"destination_id,omitempty"`
	ConnectedAt   string `json:"connected_at,omitempty"`
	EndedAt       string `json:"ended_at,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// queueWaiting lists the callers waiting now, in service order.
func (a *App) queueWaiting(project, queueID string) ([]queueEntryPublic, error) {
	args := []any{project}
	where := `e.project_id=? AND e.status IN ('waiting','offering')`
	if queueID != "" {
		where += ` AND e.queue_id=?`
		args = append(args, queueID)
	}
	rows, err := a.db().db.Query(`SELECT e.id,e.queue_id,e.call_id,e.node_id,e.status,e.priority,e.entered_at,e.deadline_at,e.offers,e.destination_id,c.from_number
		FROM call_queue_entries e JOIN calls c ON c.id=e.call_id
		WHERE `+where+` ORDER BY e.queue_id, e.priority DESC, e.entered_at, e.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []queueEntryPublic{}
	positions := map[string]int{}
	now := time.Now()
	for rows.Next() {
		var e queueEntryPublic
		if err := rows.Scan(&e.ID, &e.QueueID, &e.CallID, &e.NodeID, &e.Status, &e.Priority, &e.EnteredAt, &e.DeadlineAt, &e.Offers, &e.DestinationID, &e.Caller); err != nil {
			return nil, err
		}
		positions[e.QueueID]++
		e.Position = positions[e.QueueID]
		if entered, err := time.Parse(time.RFC3339Nano, e.EnteredAt); err == nil {
			e.WaitingSec = int(now.Sub(entered).Seconds())
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func callQueuePublic(q callQueueRow, waiting []queueEntryPublic) map[string]any {
	count, longest := 0, 0
	for _, e := range waiting {
		if e.QueueID == q.ID {
			count++
			longest = max(longest, e.WaitingSec)
		}
	}
	return map[string]any{"id": q.ID, "name": q.Name, "settings": q.Settings, "enabled": q.Enabled, "created_at": q.CreatedAt, "updated_at": q.UpdatedAt, "waiting": count, "longest_wait_seconds": longest}
}

func (a *App) callQueuesPublic(project string) ([]map[string]any, error) {
	queues, err := a.listCallQueues(project)
	if err != nil {
		return nil, err
	}
	waiting, err := a.queueWaiting(project, "")
	if err != nil {
		return nil, err
	}
	// queueWaiting returns entries grouped by queue. Slice the same
	// backing array once instead of rescanning every caller for each queue.
	byQueue := make(map[string][]queueEntryPublic)
	for start := 0; start < len(waiting); {
		end := start + 1
		for end < len(waiting) && waiting[end].QueueID == waiting[start].QueueID {
			end++
		}
		byQueue[waiting[start].QueueID] = waiting[start:end]
		start = end
	}
	out := make([]map[string]any, 0, len(queues))
	for _, q := range queues {
		out = append(out, callQueuePublic(q, byQueue[q.ID]))
	}
	return out, nil
}

func decodeQueueSettingsArg(v any) (queueSettings, error) {
	var s queueSettings
	if v == nil {
		return s, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return s, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&s); err != nil {
		return s, fmt.Errorf("invalid queue settings: %w", err)
	}
	return s, nil
}

func (a *App) toolQueuesSave(_ context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	settings, err := decodeQueueSettingsArg(args["settings"])
	if err != nil {
		return nil, err
	}
	var enabled *bool
	if v, ok := args["enabled"].(bool); ok {
		enabled = &v
	}
	q, err := a.saveCallQueue(currentProject(ctx), strArg(args, "id", ""), strArg(args, "name", ""), settings, enabled)
	if err != nil {
		return nil, err
	}
	return map[string]any{"queue": q}, nil
}

func (a *App) toolQueuesList(_ context.Context, ctx *sdk.AppCtx, _ map[string]any) (any, error) {
	queues, err := a.callQueuesPublic(currentProject(ctx))
	if err != nil {
		return nil, err
	}
	return map[string]any{"queues": queues}, nil
}

func (a *App) toolQueuesStatus(_ context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	project := currentProject(ctx)
	queueID := strArg(args, "queue_id", "")
	if queueID != "" {
		if q, err := a.findCallQueue(project, queueID); err != nil {
			return nil, err
		} else if q == nil {
			return nil, errors.New("unknown queue")
		}
	}
	waiting, err := a.queueWaiting(project, queueID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"snapshot_at": ringTime(time.Now()), "entries": waiting}, nil
}

func (a *App) toolQueueWake(_ context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	woken, err := a.wakeQueues(currentProject(ctx), strArg(args, "queue_id", ""), strArg(args, "destination_id", ""), firstNonEmpty(strArg(args, "reason", ""), "api"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"woken": woken}, nil
}

func (a *App) toolQueuesStats(_ context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.queueStatistics(currentProject(ctx), strArg(args, "queue_id", ""), strArg(args, "from", ""), strArg(args, "to", ""))
}

// handleQueueRouting serves /routing/queues/* for the panel and operators.
func (a *App) handleQueueRouting(w http.ResponseWriter, r *http.Request, project, path string) {
	switch {
	case r.Method == http.MethodGet && path == "queues":
		queues, err := a.callQueuesPublic(project)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"queues": queues})
	case r.Method == http.MethodGet && path == "queues/live":
		waiting, err := a.queueWaiting(project, r.URL.Query().Get("queue_id"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"snapshot_at": ringTime(time.Now()), "entries": waiting})
	case r.Method == http.MethodGet && path == "queues/stats":
		q := r.URL.Query()
		load := func() (map[string]any, error) {
			return a.queueStatistics(project, q.Get("queue_id"), q.Get("from"), q.Get("to"))
		}
		var stats map[string]any
		var err error
		if q.Get("snapshot") == "1" && q.Get("queue_id") == "" && q.Get("from") == "" && q.Get("to") == "" {
			stats, err = a.queueReports.read(r.Context(), project, load)
		} else {
			stats, err = load()
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, stats)
	case r.Method == http.MethodPost && path == "queues/save":
		var body struct {
			ID       string        `json:"id"`
			Name     string        `json:"name"`
			Settings queueSettings `json:"settings"`
			Enabled  *bool         `json:"enabled"`
		}
		if err := decodeJSONBody(r, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		q, err := a.saveCallQueue(project, body.ID, body.Name, body.Settings, body.Enabled)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"queue": q})
	case r.Method == http.MethodPost && path == "queues/wake":
		var body struct {
			QueueID       string `json:"queue_id"`
			DestinationID string `json:"destination_id"`
			Reason        string `json:"reason"`
		}
		if err := decodeJSONBody(r, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		woken, err := a.wakeQueues(project, body.QueueID, body.DestinationID, firstNonEmpty(body.Reason, "api"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"woken": woken})
	default:
		http.Error(w, "unknown queue route", http.StatusNotFound)
	}
}
