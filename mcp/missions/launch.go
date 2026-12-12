package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

const launchPermission = "missions.launch"

// The dashboard and Helper provision the same role, with the same limited
// management tools. The approved outcome is delivered only after commit.
//
//go:embed ui/manager.json
var managerPolicy []byte

func (a *App) launchTool() sdk.Tool {
	return sdk.Tool{
		Name:        "mission_launch",
		Description: "Launch a saved draft in this project only on the operator's explicit instruction in chat. Use mission_get to verify the exact mission_id and draft_revision the operator reviewed. If the plan changed or the request is ambiguous, ask again. If manager_required is returned, follow the returned provisioning steps with Apteva Server tools, then call mission_launch again with the same revision and manager_id. Never substitute mission_start. Only launched=true confirms launch. After an uncertain response, check mission_get.",
		InputSchema: object([]string{"mission_id", "draft_revision"}, map[string]any{
			"mission_id":     map[string]any{"type": "integer", "minimum": 1},
			"draft_revision": map[string]any{"type": "string", "minLength": 1, "description": "Exact reviewed draft_revision from mission_get."},
			"manager_id":     map[string]any{"type": "integer", "minimum": 1, "description": "Only when requested, the running Manager provisioned for this revision."},
		}),
		HandlerCtx: a.toolLaunch,
	}
}

func (a *App) toolLaunch(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	if !conversationGrant(ctx, app, launchPermission) {
		return nil, errors.New("launch requires an operator conversation with an explicit missions.launch grant for this installation")
	}
	id, ok := num(args, "mission_id")
	revision := str(args, "draft_revision")
	if !ok || id < 1 || id != float64(int64(id)) || revision == "" {
		return nil, errors.New("provide the reviewed mission_id and draft_revision from mission_get")
	}
	for key := range args {
		// The app proxy injects the authenticated project into every MCP call.
		if key == "_project_id" && args[key] == app.CurrentProject() {
			continue
		}
		if key != "mission_id" && key != "draft_revision" && key != "manager_id" {
			return nil, errors.New("launch cannot change the approved plan")
		}
	}
	var managerID int64
	if _, present := args["manager_id"]; present {
		n, ok := num(args, "manager_id")
		if !ok || n < 1 || n != float64(int64(n)) {
			return nil, errors.New("manager_id must be a positive integer")
		}
		managerID = int64(n)
	}
	m, err := a.store.Get(app.CurrentProject(), int64(id))
	if err != nil {
		return nil, err
	}
	if m.Status != statusDraft || revision != m.DraftRevision {
		return nil, errStaleDraft
	}
	if m.LeadAgentID == 0 && managerID == 0 {
		if err := checkDraftTeam(app, m, 0); err != nil {
			return nil, err
		}
		return managerSteps(m)
	}
	launched, err := a.launchDraft(ctx, app, m, managerID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"launched": true, "mission": launched}, nil
}

// App sidecars have no authority to create agents. Helper already has the
// operator's project-scoped agents_create/update/start tools. This is a plan,
// never a claim of success or an instruction to run more than one agent.
func managerSteps(m *Mission) (any, error) {
	install, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("APTEVA_INSTALL_ID")), 10, 64)
	if err != nil || install <= 0 {
		return nil, errors.New("Missions installation unavailable")
	}
	var policy struct {
		Directive string
		Tools     []string
	}
	if err = json.Unmarshal(managerPolicy, &policy); err != nil {
		return nil, err
	}
	return map[string]any{
		"manager_required": true, "launched": false, "mission_id": m.ID, "draft_revision": m.DraftRevision,
		"agents_create": map[string]any{
			"project_id": m.ProjectID, "name": "Manager", "directive": policy.Directive, "mode": "cautious", "start": false, "unconscious": false,
			"labels":                map[string]string{"mission_proposal": m.DraftRevision},
			"idempotency_key":       fmt.Sprintf("missions:%d:%s:manager", install, m.DraftRevision),
			"bound_app_install_ids": []int64{install},
		},
		"agents_update": map[string]any{"mcp_action": "add", "apteva_server_tools": policy.Tools},
		"next": []string{
			"Use apps_list and list_mcp_servers in this project. Find the built-in apteva-server MCP ID. Append the running default A2A installation ID to bound_app_install_ids if available. Do not attach Storage or other specialist apps to Manager.",
			"Call agents_create with the supplied arguments and unchanged idempotency key. Only reuse the returned Manager in this project for this revision. Do not substitute another agent.",
			"On the stopped Manager, call agents_update with its id, mcp_server_ids containing only that apteva-server ID, and the supplied mcp_action and apteva_server_tools. Verify with agents_get before agents_start. On retry, verify an already-running Manager instead of starting another.",
			"Once Manager is running, repeat mission_launch with the same mission_id and draft_revision and its manager_id. Leave specialist creation to Manager after launch. If any step fails, report the blocker and check mission_get before retrying.",
		},
	}, nil
}
