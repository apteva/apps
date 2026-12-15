package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func policyQueueHistory(e *queueEntryRow) map[string]any {
	entered, _ := time.Parse(time.RFC3339Nano, e.EnteredAt)
	end, _ := time.Parse(time.RFC3339Nano, firstNonEmpty(e.EndedAt, e.ConnectedAt))
	if end.IsZero() {
		end = time.Now()
	}
	return map[string]any{"queue_id": e.QueueID, "entry_id": e.ID, "waiting_seconds": max(0, int(end.Sub(entered).Seconds())), "entered_at": e.EnteredAt, "priority": e.Priority, "offers": e.Offers, "status": e.Status, "reason": e.Reason}
}

func (f *queueForward) ids() []string {
	if f == nil {
		return nil
	}
	ids := []string{f.DestinationID}
	for _, id := range f.Targets {
		ids = append(ids, id)
	}
	return ids
}

func (f *queueForward) options() policyOptions {
	m := policyOptions{"allow": f.DestinationID, "deny": "deny", "defer": "defer"}
	for label, id := range f.Targets {
		m[label] = id
	}
	return m
}

func (q queueNodeConfig) roundOptions() policyOptions {
	m := policyOptions{"continue": "continue", "wait": "wait"}
	if q.exit != "" {
		m["exit"] = q.exit
	}
	return m
}

func (q *queueNodeConfig) parsePolicies(n routingNode) error {
	var err error
	q.exit = n.Branches["exit"]
	if q.RoundPolicy != nil {
		if q.exit != "" && !routingIDPattern.MatchString(q.exit) {
			return errors.New("invalid queue exit step")
		}
		q.roundPolicy, err = parsePolicy(q.RoundPolicy, q.roundOptions())
		if err != nil {
			return fmt.Errorf("round policy: %w", err)
		}
	}
	f := q.Forward
	if f == nil {
		return nil
	}
	if len(f.Targets) > 16 {
		return errors.New("at most 16 alternate forward targets")
	}
	for label, id := range f.Targets {
		if !policyKey.MatchString(label) || label == "allow" || label == "deny" || label == "defer" || !routingIDPattern.MatchString(id) || f.Policy == nil {
			return fmt.Errorf("invalid forward target %q or missing policy", label)
		}
	}
	if f.Policy != nil {
		f.policy, err = parsePolicy(f.Policy, f.options())
		if err != nil {
			return fmt.Errorf("forward policy: %w", err)
		}
	}
	return nil
}

// The decision worker and its queue deadline bound the entire round. Each
// configured function also gets its own, possibly shorter, deadline.
func (q queueNodeConfig) roundBudget(cfg decisionConfig) decisionConfig {
	for _, p := range []*routingPolicy{q.roundPolicy, q.forwardPolicy()} {
		if p != nil && p.FunctionID > 0 {
			cfg.TimeoutMS += p.TimeoutMS
		}
	}
	return cfg
}

func (q queueNodeConfig) forwardPolicy() *routingPolicy {
	if q.Forward == nil {
		return nil
	}
	return q.Forward.policy
}

func (a *App) queuePolicyDue(d decisionRecord, f *queueForward) bool {
	var entered string
	if err := a.db().db.QueryRow(`SELECT entered_at FROM call_queue_entries WHERE call_id=? AND queue_id=? AND status IN ('waiting','offering') AND forwarded_at='' AND forward_attempts<?`, d.CallID, d.QueueID, queueForwardAttempts).Scan(&entered); err != nil {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, entered)
	return err == nil && time.Since(at) >= time.Duration(f.AfterSeconds)*time.Second
}

func (a *App) queuePolicies(work context.Context, ctx *sdk.AppCtx, d decisionRecord, ex routingExecutionContext, q queueNodeConfig) (decisionResponse, bool) {
	response := decisionResponse{DecisionID: d.ID}
	evaluate := func(p *routingPolicy, event string, options policyOptions, fallback string) string {
		fields := p.fields(d.Request, event, time.Now())
		fields["number"] = routingTemplateVariables(&ex.Route)["number"]
		fields["decision_id"] = d.ID + ":" + event
		if event == "before_forward" {
			fields["target"] = map[string]any{"id": q.Forward.DestinationID, "kind": ex.Definition.Destinations[q.Forward.DestinationID].Kind}
		}
		result := p.evaluate(work, ctx, event, fields, options, fallback, "")
		response.policies = append(response.policies, result)
		return result.Outcome
	}
	if q.roundPolicy != nil {
		switch evaluate(q.roundPolicy, "queue_round", q.roundOptions(), "wait") {
		case "wait":
			response.Action, response.RetryAfterSec = "wait_retry", q.RetrySeconds
			return response, true
		case "exit":
			response.Action, response.branch = "branch", "exit"
			return response, true
		}
	}
	if q.Forward == nil {
		return response, false
	}
	if p := q.forwardPolicy(); p != nil {
		if !a.queuePolicyDue(d, q.Forward) {
			return response, false
		}
		outcome := evaluate(p, "before_forward", q.Forward.options(), "deny")
		switch outcome {
		case "deny", "defer":
			return response, false // still try the usual internal team
		case "allow":
		default:
			response.forwardTarget = outcome
			q.Forward.DestinationID = q.Forward.Targets[outcome]
		}
	}
	if work.Err() != nil || !a.queueForwardDue(d, q) {
		return response, false
	}
	response.Action, response.forward = "offer", true
	return response, true
}

func (input routingSimulationContext) simulatePolicy(p *routingPolicy, id, event string, at time.Time, options policyOptions, fallback string) policyResult {
	raw, _ := json.Marshal(map[string]any{"caller": input.Caller, "called": input.Called, "digits": input.Digits, "number": input.Number, "queue": input.QueueInfo, "node_id": id, "previous_offers": input.PreviousOffers, "previous_decisions": input.PreviousDecisions, "attempt": len(input.PreviousDecisions) + 1, "node_attempt": 1})
	fields := p.fields(raw, event, at)
	if event == "before_forward" || event == "before_transfer" {
		fields["target"] = input.Target
	}
	key := id
	if event == "before_transfer" {
		key = event
		for _, k := range []string{"node_id", "queue", "attempt", "node_attempt", "last_decision", "previous_decisions", "last_offer", "previous_offers"} {
			delete(fields, k)
		}
		fields["offer_count"] = float64(0)
	} else if event != "branch" {
		key += "." + event
	}
	return p.evaluate(context.Background(), nil, event, fields, options, fallback, input.Outcomes[key])
}

func simulateQueuePolicies(q queueNodeConfig, node routingNode, input routingSimulationContext, at time.Time, trace *routingTraceStep, result *routingSimulation) string {
	trace.Outcome = "continue"
	if q.roundPolicy != nil {
		r := input.simulatePolicy(q.roundPolicy, node.ID, "queue_round", at, q.roundOptions(), "wait")
		trace.Policies = append(trace.Policies, r)
		trace.Outcome = r.Outcome
		if r.Outcome == "exit" {
			return node.Branches["exit"]
		}
	}
	result.QueueID = q.QueueID
	result.TerminalNodeID, result.TerminalType = node.ID, "queue"
	if f := q.Forward; f != nil && trace.Outcome == "continue" && intValue(input.QueueInfo["waiting_seconds"]) >= f.AfterSeconds {
		outcome := "allow"
		if f.policy != nil {
			input.Target = map[string]any{"id": f.DestinationID, "kind": input.DestinationKinds[f.DestinationID]}
			r := input.simulatePolicy(f.policy, node.ID, "before_forward", at, f.options(), "deny")
			trace.Policies = append(trace.Policies, r)
			outcome = r.Outcome
		}
		trace.Outcome = outcome
		if outcome != "deny" && outcome != "defer" {
			result.DestinationID = f.options()[outcome]
		}
	}
	return ""
}
