package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Queue runtime. A queued caller's routing rounds are ordinary routing
// decisions on the queue step (runtime nodes q, q#2, q#3, ...). This file adds
// what a queue needs on top: the entry that records the caller's place, the
// oldest-first gate in the decision dispatcher, the queue facts a routing
// function receives, and the queue events.

type queueEntryRow struct {
	ID, ProjectID, QueueID, CallID, NodeID, Status string
	EnteredAt, DeadlineAt, SettingsJSON            string
	DestinationID, LastOfferAt, ConnectedAt        string
	EndedAt, Reason                                string
	Priority, Offers                               int
	IntroText, AudioState, AudioNextAt             string
	AudioSeq                                       int
}

const queueEntryColumns = `id,project_id,queue_id,call_id,node_id,status,entered_at,deadline_at,settings_json,destination_id,last_offer_at,connected_at,ended_at,reason,priority,offers,intro_text,audio_state,audio_next_at,audio_seq`

func scanQueueEntry(s interface{ Scan(...any) error }) (queueEntryRow, error) {
	var e queueEntryRow
	err := s.Scan(&e.ID, &e.ProjectID, &e.QueueID, &e.CallID, &e.NodeID, &e.Status, &e.EnteredAt, &e.DeadlineAt, &e.SettingsJSON, &e.DestinationID, &e.LastOfferAt, &e.ConnectedAt, &e.EndedAt, &e.Reason, &e.Priority, &e.Offers, &e.IntroText, &e.AudioState, &e.AudioNextAt, &e.AudioSeq)
	return e, err
}

func (e queueEntryRow) settings() queueSettings {
	var s queueSettings
	_ = json.Unmarshal([]byte(e.SettingsJSON), &s)
	if s.MaxWaitSeconds == 0 {
		s, _ = normalizeQueueSettings(s)
	}
	return s
}

func (a *App) activeQueueEntry(callID string) (*queueEntryRow, error) {
	e, err := scanQueueEntry(a.db().db.QueryRow(`SELECT `+queueEntryColumns+` FROM call_queue_entries WHERE call_id=? AND status IN ('waiting','offering')`, callID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// latestQueueEntry is the call's most recent visit to any queue.
func (a *App) latestQueueEntry(callID string) (*queueEntryRow, error) {
	return latestQueueEntryIn(a.db().db, callID)
}

func latestQueueEntryIn(db interface{ QueryRow(string, ...any) *sql.Row }, callID string) (*queueEntryRow, error) {
	e, err := scanQueueEntry(db.QueryRow(`SELECT `+queueEntryColumns+` FROM call_queue_entries WHERE call_id=? ORDER BY entered_at DESC,id DESC LIMIT 1`, callID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// queuePosition is the caller's place in service order: higher priority first,
// then the longest wait.
func queuePosition(q interface {
	QueryRow(string, ...any) *sql.Row
}, e queueEntryRow) (position, waiting int) {
	_ = q.QueryRow(`SELECT
		COALESCE(SUM(CASE WHEN priority>? OR (priority=? AND (entered_at<? OR (entered_at=? AND id<=?))) THEN 1 ELSE 0 END),0),
		COUNT(*)
		FROM call_queue_entries INDEXED BY idx_call_queue_entries_active WHERE project_id=? AND queue_id=? AND status IN ('waiting','offering')`,
		e.Priority, e.Priority, e.EnteredAt, e.EnteredAt, e.ID, e.ProjectID, e.QueueID).Scan(&position, &waiting)
	return max(position, 1), waiting
}

// syncQueueEntryTx keeps the caller's queue entry in step with routing
// progress, inside the same transaction: joining a queue step creates the
// entry, an offer from it marks it offering, a new round marks it waiting
// again, and moving on to any other step closes it.
func syncQueueEntryTx(tx *sql.Tx, callID, project string, plan *inboundRoutingPlan) error {
	if plan == nil {
		return nil
	}
	now := time.Now()
	if plan.QueueFullID != "" {
		if err := recordQueueFullTx(tx, callID, project, plan, now); err != nil {
			return err
		}
	}
	active, err := scanQueueEntry(tx.QueryRow(`SELECT `+queueEntryColumns+` FROM call_queue_entries WHERE call_id=? AND status IN ('waiting','offering')`, callID))
	hasActive := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	base, _ := decisionRuntimeNode(plan.NodeID)
	if plan.QueueID != "" {
		if hasActive && active.QueueID == plan.QueueID && active.NodeID == base {
			status := "waiting"
			if plan.TerminalType == "ring_group" {
				status = "offering"
			}
			if status == active.Status && status == "waiting" {
				return nil
			}
			if status == "offering" {
				if _, err := tx.Exec(`UPDATE call_queue_entries SET status='offering',offers=offers+1,last_offer_at=? WHERE id=? AND status IN ('waiting','offering')`, ringTime(now), active.ID); err != nil {
					return err
				}
				destinations := []string{}
				for id := range plan.GroupDestinations {
					destinations = append(destinations, id)
				}
				sort.Strings(destinations)
				return queueEventTx(tx, active.ID, "offered", map[string]any{"destination_ids": destinations, "runtime_node_id": plan.NodeID})
			}
			_, err := tx.Exec(`UPDATE call_queue_entries SET status='waiting' WHERE id=? AND status='offering'`, active.ID)
			return err
		}
		if hasActive {
			if err := closeQueueEntryTx(tx, active, "left", "moved", now); err != nil {
				return err
			}
		}
		return enterQueueTx(tx, callID, project, plan, base, now)
	}
	if !hasActive {
		return nil
	}
	status, reason := "left", firstNonEmpty(plan.RoutingResolution, "routed")
	switch plan.RoutingResolution {
	case "queue_timeout":
		status, reason = "timed_out", "max_wait"
	case "queue_callback":
		status, reason = "callback", "caller_requested_callback"
	}
	return closeQueueEntryTx(tx, active, status, reason, now)
}

func enterQueueTx(tx *sql.Tx, callID, project string, plan *inboundRoutingPlan, base string, now time.Time) error {
	var raw string
	var enabled bool
	err := tx.QueryRow(`SELECT config_json,enabled FROM call_queues WHERE id=? AND project_id=?`, plan.QueueID, project).Scan(&raw, &enabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var settings queueSettings
	_ = json.Unmarshal([]byte(firstNonEmpty(raw, "{}")), &settings)
	if settings, err = normalizeQueueSettings(settings); err != nil {
		settings, _ = normalizeQueueSettings(queueSettings{})
	}
	priority := 0
	if _, q, ok := queueNodeOfPlan(plan); ok {
		priority = q.Priority
	}
	encoded, _ := json.Marshal(settings)
	id := "qe_" + callID + "_" + base
	entered := ringTime(now)
	deadline := ringTime(now.Add(time.Duration(settings.MaxWaitSeconds) * time.Second))
	status := "waiting"
	if plan.TerminalType == "ring_group" {
		status = "offering"
	}
	res, err := tx.Exec(`INSERT OR IGNORE INTO call_queue_entries(id,project_id,queue_id,call_id,node_id,status,priority,entered_at,deadline_at,settings_json,intro_text) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		id, project, plan.QueueID, callID, base, status, priority, entered, deadline, string(encoded), terminalAnnouncementText(plan))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil // a replay of an entry this call already made
	}
	entry := queueEntryRow{ID: id, ProjectID: project, QueueID: plan.QueueID, EnteredAt: entered, Priority: priority}
	position, waiting := queuePosition(tx, entry)
	return queueEventTx(tx, id, "entered", map[string]any{"position": position, "waiting_callers": waiting})
}

// recordQueueFullTx keeps a turned-away caller in the queue's history and
// statistics. One record per call, queue step and visit.
func recordQueueFullTx(tx *sql.Tx, callID, project string, plan *inboundRoutingPlan, now time.Time) error {
	node := ""
	for _, step := range plan.Trace {
		if step.NodeType == "queue" && step.Outcome == "full" {
			node = step.NodeID
		}
	}
	id := "qe_" + callID + "_" + node + "_full"
	at := ringTime(now)
	res, err := tx.Exec(`INSERT OR IGNORE INTO call_queue_entries(id,project_id,queue_id,call_id,node_id,status,entered_at,deadline_at,ended_at,reason) VALUES(?,?,?,?,?,'full',?,?,?,'queue_full')`,
		id, project, plan.QueueFullID, callID, node, at, at, at)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	return queueEventTx(tx, id, "left", nil)
}

func closeQueueEntryTx(tx *sql.Tx, e queueEntryRow, status, reason string, now time.Time) error {
	res, err := tx.Exec(`UPDATE call_queue_entries SET status=?,reason=?,ended_at=? WHERE id=? AND status IN ('waiting','offering')`, status, reason, ringTime(now), e.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	return queueEventTx(tx, e.ID, "left", nil)
}

// markQueueConnectedTx records that an adviser claimed a queued call.
func markQueueConnectedTx(tx *sql.Tx, callID, destinationID string) error {
	var id string
	var offers int
	err := tx.QueryRow(`SELECT id,offers FROM call_queue_entries WHERE call_id=? AND status IN ('waiting','offering')`, callID).Scan(&id, &offers)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	now := ringTime(time.Now())
	if _, err = tx.Exec(`UPDATE call_queue_entries SET status='connected',connected_at=?,ended_at=?,destination_id=?,reason='answered' WHERE id=?`, now, now, destinationID, id); err != nil {
		return err
	}
	return queueEventTx(tx, id, "connected", map[string]any{"attempt": offers})
}

// reopenQueueClaimTx undoes markQueueConnectedTx when the answer's media setup
// failed and the call returned to its ring offers.
func reopenQueueClaimTx(tx *sql.Tx, callID string) error {
	_, err := tx.Exec(`UPDATE call_queue_entries SET status='offering',connected_at='',ended_at='',destination_id='',reason='' WHERE call_id=? AND status='connected' AND NOT EXISTS(SELECT 1 FROM call_queue_entries a WHERE a.call_id=? AND a.status IN ('waiting','offering')) AND id=(SELECT id FROM call_queue_entries WHERE call_id=? AND status='connected' ORDER BY connected_at DESC LIMIT 1)`, callID, callID, callID)
	return err
}

// queueEventTx journals telephony.queue.<kind> in the call's retryable
// lifecycle outbox.
func queueEventTx(tx *sql.Tx, entryID, kind string, extra map[string]any) error {
	e, err := scanQueueEntry(tx.QueryRow(`SELECT `+queueEntryColumns+` FROM call_queue_entries WHERE id=?`, entryID))
	if err != nil {
		return err
	}
	key := kind
	switch kind {
	case "offered":
		key = fmt.Sprintf("offered:%d", e.Offers)
	case "connected":
		key = fmt.Sprintf("connected:%d", e.Offers)
	}
	eventID := "queue:" + entryID + ":" + key
	var exists int
	if err = tx.QueryRow(`SELECT 1 FROM call_events WHERE event_id=?`, eventID).Scan(&exists); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var from, to string
	if err = tx.QueryRow(`SELECT from_number,to_number FROM calls WHERE id=?`, e.CallID).Scan(&from, &to); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE calls SET lifecycle_revision=lifecycle_revision+1 WHERE id=?`, e.CallID); err != nil {
		return err
	}
	var revision int64
	if err = tx.QueryRow(`SELECT lifecycle_revision FROM calls WHERE id=?`, e.CallID).Scan(&revision); err != nil {
		return err
	}
	at := ringTime(time.Now())
	waited := 0
	if entered, err := time.Parse(time.RFC3339Nano, e.EnteredAt); err == nil {
		end := time.Now()
		if ended, err := time.Parse(time.RFC3339Nano, firstNonEmpty(e.ConnectedAt, e.EndedAt)); err == nil {
			end = ended
		}
		waited = max(0, int(end.Sub(entered).Seconds()))
	}
	topic := "telephony.queue." + kind
	payload := map[string]any{"schema_version": 1, "event_id": eventID, "revision": revision, "topic": topic, "occurred_at": at,
		"project_id": e.ProjectID, "call_id": e.CallID, "queue_id": e.QueueID, "entry_id": e.ID, "node_id": e.NodeID,
		"status": e.Status, "reason": e.Reason, "priority": e.Priority, "entered_at": e.EnteredAt, "deadline_at": e.DeadlineAt,
		"waited_seconds": waited, "offers": e.Offers, "destination_id": e.DestinationID, "caller": from, "called": to}
	for k, v := range extra {
		payload[k] = v
	}
	markTestCall(payload, e.CallID)
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO call_events(event_id,call_id,project_id,topic,revision,occurred_at,payload_json,created_at) VALUES(?,?,?,?,?,?,?,?)`, eventID, e.CallID, e.ProjectID, topic, revision, at, string(raw), at)
	return err
}

// ─── Routing rounds ────────────────────────────────────────────────────────

// queueDecisionRequest finishes a queued caller's routing request at the
// moment it is sent: their position and wait change while they queue, and
// the function's deadline starts now rather than when the round was queued.
func (a *App) queueDecisionRequest(d decisionRecord) (json.RawMessage, string, error) {
	cfg, err := a.decisionSettings(d)
	if err != nil {
		return nil, "", err
	}
	entry, err := a.activeQueueEntry(d.CallID)
	if err != nil {
		return nil, "", err
	}
	if entry == nil {
		return nil, "", errors.New("caller is no longer queued")
	}
	var request map[string]any
	if err = json.Unmarshal(d.Request, &request); err != nil {
		return nil, "", err
	}
	now := time.Now()
	deadline := now.Add(time.Duration(cfg.TimeoutMS) * time.Millisecond)
	if entryDeadline, err := time.Parse(time.RFC3339Nano, entry.DeadlineAt); err == nil && entryDeadline.Before(deadline) {
		deadline = entryDeadline
	}
	position, waiting := queuePosition(a.db().db, *entry)
	waited := 0
	if entered, err := time.Parse(time.RFC3339Nano, entry.EnteredAt); err == nil {
		waited = max(0, int(now.Sub(entered).Seconds()))
	}
	info := map[string]any{"queue_id": entry.QueueID, "entry_id": entry.ID, "position": position, "waiting_callers": waiting,
		"waiting_seconds": waited, "entered_at": entry.EnteredAt, "deadline_at": entry.DeadlineAt, "priority": entry.Priority, "offers": entry.Offers}
	var freed, reason, wokenAt string
	if err = a.db().db.QueryRow(`SELECT line_wake_id,line_wake_reason,line_wake_at FROM routing_decisions WHERE queue_id=? AND project_id=? AND id=?`, entry.QueueID, entry.ProjectID, d.ID).Scan(&freed, &reason, &wokenAt); err == nil && wokenAt != "" && wokenAt >= d.CreatedAt {
		info["wake_reason"] = reason
		if freed != "" {
			info["freed_destination_id"] = freed
		}
	}
	request["queue"] = info
	request["deadline_at"] = ringTime(deadline)
	request["total_deadline_at"] = entry.DeadlineAt
	raw, err := json.Marshal(request)
	return raw, ringTime(deadline), err
}

// queueDispatchOrder returns the ready queued rounds to start now: at most one
// per queue, the oldest caller (by priority, then wait) first, and none for a
// queue that already has a round in flight. A ring-group queue also waits
// while one of its callers is being offered, so its callers ring one at a
// time, oldest first.
func (a *App) queueDispatchOrder(workerCtx context.Context, project string, now time.Time) ([]decisionRecord, error) {
	at := ringTime(now)
	rows, err := a.db().db.QueryContext(workerCtx, `SELECT `+prefixedDecisionColumns("d")+` FROM routing_decisions d
		JOIN call_queue_entries e ON e.call_id=d.call_id AND e.queue_id=d.queue_id AND e.status IN ('waiting','offering')
		WHERE d.project_id=? AND d.queue_id<>'' AND d.status='pending' AND d.deadline_at>? AND (d.not_before='' OR d.not_before<=?)
			AND NOT EXISTS(SELECT 1 FROM routing_decisions r WHERE r.project_id=d.project_id AND r.queue_id=d.queue_id AND r.status='running')
		ORDER BY d.queue_id, e.priority DESC, e.entered_at, e.id LIMIT 200`, project, at, at)
	ready, err := readDecisionRows(rows, err)
	if err != nil {
		return nil, err
	}
	out := []decisionRecord{}
	seen := map[string]bool{}
	for _, d := range ready {
		if seen[d.QueueID] {
			continue
		}
		seen[d.QueueID] = true
		ringing, err := a.queueRingGroupBusy(d)
		if err != nil {
			return nil, err
		}
		if ringing {
			continue
		}
		out = append(out, d)
	}
	// Rounds left behind are ready: clear their timers so they are not
	// reported overdue again. The running round's completion wakes the queue.
	if len(ready) > len(out) {
		_, _ = a.db().db.ExecContext(workerCtx, `UPDATE routing_decisions SET not_before='' WHERE project_id=? AND queue_id<>'' AND status='pending' AND not_before<>'' AND not_before<=?`, project, at)
	}
	return out, nil
}

// queueRingGroupBusy reports whether the queue's ring group is ringing for
// another caller. A caller who is being rung at the queue step's outside
// number keeps no adviser busy, so that ring does not hold the others back.
func (a *App) queueRingGroupBusy(d decisionRecord) (bool, error) {
	cfg, err := a.queueStepOfDecision(d)
	if err != nil || cfg.Selection != "ring_group" {
		return false, nil
	}
	var offering int
	// The waiting-or-offering term lets the index of active entries apply.
	err = a.db().db.QueryRow(`SELECT COUNT(*) FROM call_queue_entries e INDEXED BY idx_call_queue_entries_active WHERE e.project_id=? AND e.queue_id=? AND e.status IN ('waiting','offering') AND e.status='offering' AND e.call_id<>?
		AND NOT EXISTS(SELECT 1 FROM call_ring_runs r WHERE r.call_id=e.call_id AND r.status='ringing' AND substr(r.ring_group_id,1,?)=?
			AND NOT EXISTS(SELECT 1 FROM ring_groups g WHERE g.id=r.ring_group_id))`,
		d.ProjectID, d.QueueID, d.CallID, len(queueForwardGroup), queueForwardGroup).Scan(&offering)
	return offering > 0, err
}

func (a *App) queueStepOfDecision(d decisionRecord) (queueNodeConfig, error) {
	var raw string
	if err := a.db().db.QueryRow(`SELECT context_json FROM call_route_executions WHERE call_id=?`, d.CallID).Scan(&raw); err != nil {
		return queueNodeConfig{}, err
	}
	var ex routingExecutionContext
	if err := json.Unmarshal([]byte(raw), &ex); err != nil {
		return queueNodeConfig{}, err
	}
	n, err := decisionNode(ex, d.NodeID)
	if err != nil || n.Type != "queue" {
		return queueNodeConfig{}, errors.New("not a queue step")
	}
	q, _, err := parseQueueNode(n)
	return q, err
}

func prefixedDecisionColumns(alias string) string {
	out := ""
	for i, c := range splitColumns(decisionColumns) {
		if i > 0 {
			out += ","
		}
		out += alias + "." + c
	}
	return out
}

func splitColumns(columns string) []string {
	out := []string{}
	start := 0
	for i := 0; i <= len(columns); i++ {
		if i == len(columns) || columns[i] == ',' {
			out = append(out, columns[start:i])
			start = i + 1
		}
	}
	return out
}

// localQueueRingDecision is a ring-group queue's routing round. There is no
// routing function: the round offers the call to the group when at least one
// member can take a call, and waits retry_seconds otherwise.
func (a *App) localQueueRingDecision(d decisionRecord, ex routingExecutionContext, q queueNodeConfig) (decisionResponse, string) {
	group, ok := ex.Definition.Groups[q.RingGroupID]
	if !ok {
		return decisionResponse{}, "invalid_config"
	}
	for _, m := range group.Members {
		if !m.Enabled {
			continue
		}
		dest, ok := ex.Definition.Destinations[m.DestinationID]
		if !ok {
			continue
		}
		live, err := a.findRoutingDestination(d.ProjectID, dest.ID)
		if err != nil || live == nil || !live.Enabled {
			continue
		}
		capacity, err := readDestinationCapacity(live.ConfigJSON)
		if err != nil {
			continue
		}
		if capacity.Limit == 0 || !a.capacityBusy(d.ProjectID, d.CallID, capacity) {
			return decisionResponse{DecisionID: d.ID, Action: "offer"}, ""
		}
	}
	return decisionResponse{DecisionID: d.ID, Action: "wait_retry", RetryAfterSec: q.RetrySeconds}, ""
}

// capacityBusy is a read-only capacity check; the offer still reserves
// capacity atomically when it rings.
func (a *App) capacityBusy(project, callID string, c destinationCapacity) bool {
	if c.Limit == 0 {
		return false
	}
	limit := c.Limit
	if live, err := a.capacityForIdentity(project, c.Identity); err == nil && live.Limit > 0 {
		limit = min(limit, live.Limit)
	}
	principal := c.Identity.key()
	var count int
	if err := a.db().db.QueryRow(`SELECT COUNT(*) FROM (SELECT call_id FROM phone_capacity WHERE project_id=? AND principal=? AND call_id<>? AND (expires_at='' OR expires_at>?) UNION SELECT o.call_id FROM telephony_call_owners o JOIN calls c ON c.id=o.call_id WHERE o.project_id=? AND o.principal=? AND o.call_id<>? AND c.status NOT IN ('completed','failed','busy','no-answer','canceled'))`,
		project, principal, callID, ringTime(time.Now()), project, principal, callID).Scan(&count); err != nil {
		return true
	}
	return count >= limit
}

// queueRingGroupPlan offers a queued caller to the queue's ring group. A run
// that ends without an answer returns to the queue step for the next round.
func (a *App) queueRingGroupPlan(row *callRow, d decisionRecord, ex routingExecutionContext, raw string, q queueNodeConfig) (*inboundRoutingPlan, error) {
	group, ok := ex.Definition.Groups[q.RingGroupID]
	if !ok {
		return nil, errors.New("ring group snapshot unavailable")
	}
	group.Members = append([]ringGroupMemberRow(nil), group.Members...)
	p := &inboundRoutingPlan{FlowID: row.RoutingFlowID, VersionID: d.VersionID, NodeID: d.NodeID, TerminalType: "ring_group", RingGroupID: group.ID, AnswerMode: answerModeAgent, TimeoutSec: 600, ContextJSON: raw, OverflowNodeID: d.NodeID, QueueID: q.QueueID, GroupDestinations: map[string]routingDestinationRow{}}
	for i, m := range group.Members {
		if !m.Enabled {
			continue
		}
		dest, ok := ex.Definition.Destinations[m.DestinationID]
		live, err := a.findRoutingDestination(row.ProjectID, m.DestinationID)
		if err != nil {
			return nil, err
		}
		if !ok || !dest.Enabled || live == nil || !live.Enabled {
			group.Members[i].Enabled = false
			continue
		}
		var config map[string]any
		if err := json.Unmarshal([]byte(dest.ConfigJSON), &config); err != nil {
			return nil, err
		}
		expanded, _ := json.Marshal(expandRoutingValue(config, routingTemplateVariables(&ex.Route)))
		dest.ConfigJSON = string(expanded)
		p.GroupDestinations[dest.ID] = dest
		if dest.Kind == "browser" {
			p.AnswerMode = answerModeHumanBrowser
		}
	}
	if len(p.GroupDestinations) == 0 {
		return nil, errors.New("ring group has no enabled destinations")
	}
	p.Group = &group
	base, _ := decisionRuntimeNode(d.NodeID)
	p.Trace = []routingTraceStep{{NodeID: base, NodeType: "queue", Outcome: "offered"}}
	return p, nil
}

// queueForwardAttempts is how many rounds of one visit to a queue may try the
// queue step's outside number before it has rung.
const queueForwardAttempts = 3

// queueForwardGroup names the one-member ring group of a queue step's forward.
// A ring run or offer belongs to a forward when its group carries this name
// and is not a saved ring group: someone may have named a real group alike.
const queueForwardGroup = "forward_"

// queueForwardDue reports whether this round rings the queue step's outside
// number: the caller has waited long enough, the number is free and it has
// not rung for this visit to the queue yet. The visit's one forward is used
// when the number is dialed (see useQueueForward); a round that could not
// dial it leaves the forward for a later round, a few times at most.
func (a *App) queueForwardDue(d decisionRecord, q queueNodeConfig) bool {
	if q.Forward == nil {
		return false
	}
	entry, err := a.activeQueueEntry(d.CallID)
	if err != nil || entry == nil || entry.QueueID != q.QueueID {
		return false
	}
	entered, err := time.Parse(time.RFC3339Nano, entry.EnteredAt)
	if err != nil || time.Since(entered) < time.Duration(q.Forward.AfterSeconds)*time.Second {
		return false
	}
	dest, err := a.findRoutingDestination(d.ProjectID, q.Forward.DestinationID)
	if err != nil || dest == nil || !dest.Enabled {
		return false
	}
	if limit := forwardSettingsOf(dest.ConfigJSON).CallLimit; limit > 0 {
		tx, err := a.db().db.Begin()
		if err != nil {
			return false
		}
		busy, err := forwardBusyTx(tx, d.ProjectID, dest.ID, d.CallID, time.Now())
		tx.Rollback()
		if err != nil || busy >= limit {
			return false // busy now; a later round tries again
		}
	}
	res, err := a.db().db.Exec(`UPDATE call_queue_entries SET forward_attempts=forward_attempts+1 WHERE id=? AND forwarded_at='' AND forward_attempts<? AND status IN ('waiting','offering')`, entry.ID, queueForwardAttempts)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// useQueueForward records that a queue step's outside number is being dialed
// for the caller, which uses this visit's one forward. Offers of anything else
// than a queue forward change nothing.
func (a *App) useQueueForward(callID, offerID string) {
	a.setQueueForward(callID, offerID, ringTime(time.Now()))
}

// returnQueueForward gives the visit its forward back: the dial certainly
// placed no call.
func (a *App) returnQueueForward(callID, offerID string) {
	a.setQueueForward(callID, offerID, "")
}

func (a *App) setQueueForward(callID, offerID, at string) {
	_, _ = a.db().db.Exec(`UPDATE call_queue_entries SET forwarded_at=? WHERE call_id=? AND (forwarded_at='' OR ?='') AND status IN ('waiting','offering')
		AND EXISTS(SELECT 1 FROM call_offers o WHERE o.id=? AND substr(o.ring_group_id,1,?)=? AND NOT EXISTS(SELECT 1 FROM ring_groups g WHERE g.id=o.ring_group_id))`,
		at, callID, at, offerID, len(queueForwardGroup), queueForwardGroup)
}

// queueForwardPlan offers a queued caller to the queue step's outside number.
// The caller stays in the queue: a ring that ends without an answer returns
// to the queue step for the next round.
func (a *App) queueForwardPlan(row *callRow, d decisionRecord, ex routingExecutionContext, raw string, q queueNodeConfig) (*inboundRoutingPlan, error) {
	dest, ok := ex.Definition.Destinations[q.Forward.DestinationID]
	live, err := a.findRoutingDestination(row.ProjectID, q.Forward.DestinationID)
	if err != nil {
		return nil, err
	}
	if !ok || !dest.Enabled || live == nil || !live.Enabled || (dest.Kind != "pstn" && dest.Kind != "sip") {
		return nil, errors.New("forward destination unavailable")
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(dest.ConfigJSON), &config); err != nil {
		return nil, err
	}
	expanded, _ := json.Marshal(expandRoutingValue(config, routingTemplateVariables(&ex.Route)))
	dest.ConfigJSON = string(expanded)
	timeout := q.Forward.RingSeconds
	group := ringGroupRow{ID: queueForwardGroup + dest.ID, ProjectID: row.ProjectID, Name: "Queue forward", Strategy: "sequential", TimeoutSec: timeout, Enabled: true, Members: []ringGroupMemberRow{{DestinationID: dest.ID, TimeoutSec: timeout, Enabled: true}}}
	p := &inboundRoutingPlan{FlowID: row.RoutingFlowID, VersionID: d.VersionID, NodeID: d.NodeID, TerminalType: "ring_group", RingGroupID: group.ID, AnswerMode: answerModeAgent, TimeoutSec: 600, ContextJSON: raw, OverflowNodeID: d.NodeID, QueueID: q.QueueID, GroupDestinations: map[string]routingDestinationRow{dest.ID: dest}}
	p.Group = &group
	base, _ := decisionRuntimeNode(d.NodeID)
	p.Trace = []routingTraceStep{{NodeID: base, NodeType: "queue", Outcome: "forwarded"}}
	return p, nil
}

// queueNextPlan is the queue step's next routing round, or its timeout branch
// once the caller's wait is over.
func (a *App) queueNextPlan(row *callRow, d decisionRecord, ex routingExecutionContext, n routingNode, delay time.Duration) (*inboundRoutingPlan, bool, error) {
	q, _, err := parseQueueNode(n)
	if err != nil {
		return nil, false, err
	}
	base, attempt := decisionRuntimeNode(d.NodeID)
	version := &routingFlowVersionRow{ID: d.VersionID, FlowID: row.RoutingFlowID}
	entry, err := a.activeQueueEntry(row.ID)
	if err != nil {
		return nil, false, err
	}
	remaining := time.Duration(0)
	if entry != nil {
		if deadline, err := time.Parse(time.RFC3339Nano, entry.DeadlineAt); err == nil {
			remaining = time.Until(deadline)
		}
	}
	if remaining <= 0 {
		plan, err := a.resolveRoutingDefinitionFor(row.ID, &ex.Route, row.FromNumber, ex.Digits, version, ex.Definition, n.Branches["timeout"])
		if err == nil {
			plan.RoutingResolution = "queue_timeout"
		}
		return plan, false, err
	}
	if q.Selection == "ring_group" && delay == 0 {
		delay = time.Duration(q.RetrySeconds) * time.Second
	}
	plan, err := a.resolveRoutingDefinitionFor(row.ID, &ex.Route, row.FromNumber, ex.Digits, version, ex.Definition, base)
	if err != nil {
		return nil, false, err
	}
	if plan.TerminalType != "queue" {
		// The caller left the queue meanwhile, for example after a disable.
		return plan, false, nil
	}
	plan.NodeID = decisionAttemptNode(base, attempt+1)
	if delay > 0 {
		plan.DecisionNotBefore = ringTime(time.Now().Add(min(delay, remaining)))
	}
	return plan, true, nil
}

// ─── Call transitions ──────────────────────────────────────────────────────

// queueCallTransition runs after every call status change. A queued caller who
// hangs up leaves the queue; an adviser who hangs up wakes the queues.
func (a *App) queueCallTransition(row *callRow) {
	if row == nil || !isTerminalStatus(row.Status) {
		return
	}
	entry, err := a.activeQueueEntry(row.ID)
	if err == nil && entry != nil {
		reason := "caller_hung_up"
		if row.TerminationInitiator != "" && row.TerminationInitiator != "caller" && row.TerminationInitiator != terminationByCarrier {
			reason = "ended_" + row.TerminationInitiator
		}
		if tx, err := a.db().db.Begin(); err == nil {
			if err = closeQueueEntryTx(tx, *entry, "abandoned", reason, time.Now()); err == nil {
				err = tx.Commit()
			} else {
				tx.Rollback()
			}
			if err == nil {
				a.wakeRoutingEvents(row.ProjectID)
			}
		}
	}
	if row.PeerKind == peerKindHuman && row.MediaConnectedAt != "" {
		a.wakeProjectQueuesAsync(row.ProjectID, row.RoutingDestinationID, "adviser_free")
	}
}

// runQueueSweep closes entries whose call ended without passing through a
// transition hook, for example after a restart.
func (a *App) runQueueSweep(workerCtx context.Context, ctx *sdk.AppCtx) error {
	project := ctx.CurrentProject()
	if project == "" {
		return nil
	}
	if err := a.runQueueAudioTick(ctx, project, time.Now()); err != nil {
		ctx.Logger().Warn("queue audio tick", "err", err)
	}
	rows, err := ctx.AppDB().QueryContext(workerCtx, `SELECT `+prefixedQueueEntryColumns("e")+` FROM call_queue_entries e INDEXED BY idx_call_queue_entries_active JOIN calls c ON c.id=e.call_id
		WHERE e.project_id=? AND e.status IN ('waiting','offering') AND c.status IN ('completed','failed','busy','no-answer','canceled') LIMIT 100`, project)
	if err != nil {
		return err
	}
	entries := []queueEntryRow{}
	for rows.Next() {
		e, err := scanQueueEntry(rows)
		if err != nil {
			rows.Close()
			return err
		}
		entries = append(entries, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(entries) == 0 {
		return err
	}
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range entries {
		if err := closeQueueEntryTx(tx, e, "abandoned", "call_ended", time.Now()); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	a.wakeRoutingEvents(project)
	return nil
}

func prefixedQueueEntryColumns(alias string) string {
	out := ""
	for i, c := range splitColumns(queueEntryColumns) {
		if i > 0 {
			out += ","
		}
		out += alias + "." + c
	}
	return out
}
