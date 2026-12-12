package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// Never use thread changes or the number of open asks to infer delegation.
type askLink struct {
	Intent       string `json:"intent,omitempty"`
	ParentTaskID int64  `json:"parent_task_id,omitempty"`
	RootTaskID   int64  `json:"root_task_id,omitempty"`
}

func resolveAskLink(db *sql.DB, from *callIdentity, args map[string]any) (askLink, error) {
	var link askLink
	if raw, ok := args["intent"]; ok {
		if raw != "consultation" && raw != "delegation" {
			return link, errors.New("intent must be consultation or delegation")
		}
		link.Intent = raw.(string)
	}
	raw, ok := args["parent_task_id"]
	if !ok {
		return link, nil
	}
	id, err := strconv.ParseInt(strings.TrimSpace(fmt.Sprint(raw)), 10, 64)
	if err != nil || id <= 0 {
		return link, errors.New("invalid parent_task_id")
	}
	parent, err := getTask(db, from.ProjectID, id)
	if err != nil {
		return link, err
	}
	if parent == nil || parent.Kind != "ask" || parent.ToAgentID != from.AgentID || !openStatuses[parent.Status] {
		return link, errors.New("parent_task_id must reference your open incoming ask")
	}
	link.ParentTaskID = parent.ID
	link.RootTaskID = parent.rootID()
	return link, nil
}

func (task *Task) rootID() int64 {
	if task.RootTaskID > 0 {
		return task.RootTaskID
	}
	return task.ID
}

func (task *Task) initialLeg() string {
	if task.Intent == "delegation" {
		return "delegation"
	}
	return task.Kind
}

// Existing participants may have moved projects since task creation.
// Missing directory information must not interrupt delivery or imply locality.
func (task *Task) verifyLocalProject(app *sdk.AppCtx, sender *callIdentity, recipientID int64) {
	peer, err := app.PlatformAPI().GetAgent(recipientID)
	task.unverifiedProject = sender.agentProject != task.ProjectID || err != nil || peer == nil || peer.ProjectID != task.ProjectID
}
