package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	sdk "github.com/apteva/app-sdk"
)

var transferPolicyOptions = policyOptions{"allow": "allow", "deny": "deny"}

// A transfer happens after flow execution has connected the call. Use only
// the call's original flow, even if an operator has since republished it.
func (a *App) transferPolicy(row *callRow) (*routingExecutionContext, error) {
	if row.RoutingFlowVersionID == "" {
		return nil, nil
	}
	var raw string
	err := a.db().db.QueryRow(`SELECT context_json FROM call_route_executions WHERE call_id=? AND project_id=? AND flow_version_id=? AND json_type(context_json,'$.definition.transfer_policy')='object'`, row.ID, row.ProjectID, row.RoutingFlowVersionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ex routingExecutionContext
	if err = json.Unmarshal([]byte(raw), &ex); err != nil {
		return nil, err
	}
	return &ex, nil
}

func (a *App) checkTransferPolicy(ctx *sdk.AppCtx, row *callRow, target *transferTarget, source string, ex *routingExecutionContext) error {
	p, err := parsePolicy(ex.Definition.TransferPolicy, transferPolicyOptions)
	if err != nil {
		return err
	}
	started := time.Now()
	deadline := started.Add(time.Duration(p.TimeoutMS) * time.Millisecond)
	id := "transfer_policy_" + newCallID()
	raw, _ := json.Marshal(map[string]any{"schema_version": 2, "decision_id": id, "call_id": row.ID, "project_id": row.ProjectID, "flow_version_id": row.RoutingFlowVersionID, "caller": row.FromNumber, "called": row.ToNumber, "digits": ex.Digits, "number": routingTemplateVariables(&ex.Route)["number"], "target": map[string]any{"id": target.ID, "kind": target.Kind, "source": source}})
	fields := p.fields(raw, "before_transfer", started)
	work, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	result := p.evaluate(work, ctx, "before_transfer", fields, transferPolicyOptions, "deny", "")
	status := "rejected"
	if result.Outcome == "allow" {
		status = "accepted"
	}
	request, _ := json.Marshal(fields)
	response, _ := json.Marshal(result)
	// An audit-only decision is already applied. It must never be picked up
	// by the worker that delivers routing plans for pending calls.
	_, err = ctx.AppDB().Exec(`INSERT INTO routing_decisions(id,call_id,project_id,flow_version_id,node_id,status,request_json,result_json,reason,created_at,started_at,deadline_at,completed_at,applied) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,1)`,
		id, row.ID, row.ProjectID, row.RoutingFlowVersionID, "#"+id, status, string(request), string(response), result.Reason, ringTime(started), ringTime(started), ringTime(deadline), ringTime(time.Now()))
	if err != nil {
		return err
	}
	if result.Outcome != "allow" {
		return transferRefused(403, "transfer_policy_denied", "the flow's transfer policy did not approve this transfer")
	}
	return nil
}
