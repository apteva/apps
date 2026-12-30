package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Each backend implements the same session-scoped lifecycle. A platform with
// no provider has no reset capabilities, even if it supports UI automation.
type lifecycleProvider interface {
	actions() []string
	execute(context.Context, Session, map[string]any) (any, error)
}

type androidLifecycle struct{ *engine }

func (e *engine) lifecycle(d Device) lifecycleProvider {
	if d.Platform == "android" && d.Driver == "adb" {
		return androidLifecycle{e}
	}
	return nil
}

func (e *engine) deviceTool(ctx context.Context, s Session, args map[string]any) (any, error) {
	provider := e.lifecycle(s.Device)
	action := str(args, "action")
	maintenance := operator(ctx) && maintenanceID(s.ID)
	if diagnostic("mobile_device", args) {
		if !maintenance {
			return nil, problem("forbidden", "private maintenance session required")
		}
		if action == "test_seed" && !boolean(args, "confirm") {
			return nil, problem("invalid_argument", "test_seed requires confirm=true")
		}
	}
	if action == "capabilities" {
		actions := []string{}
		if provider != nil {
			for _, op := range provider.actions() {
				if maintenance || (op != "test_seed" && op != "drill") {
					actions = append(actions, op)
				}
			}
		}
		return map[string]any{"platform": s.Device.Platform, "actions": actions}, nil
	}
	if provider == nil || !slicesContains(provider.actions(), action) {
		return nil, problem("unsupported", "device lifecycle action unavailable for this driver or build")
	}
	if (action == "prepare" || action == "release" || action == "clean") && !boolean(args, "confirm") {
		return nil, problem("invalid_argument", "destructive lifecycle actions require confirm=true")
	}
	if action == "prepare" || action == "release" {
		if access := deviceAccessFrom(ctx); access != nil && !access.all {
			return nil, problem("forbidden", "device management requires operator access")
		}
	}
	return provider.execute(ctx, s, args)
}

type management struct {
	state    string
	required []string
}

func (e *engine) managementFor(s Session) (management, error) {
	var m management
	var project, apps string
	err := e.db.QueryRow("SELECT project_id,state,required_apps FROM mobile_management WHERE device_id=?", s.DeviceID).Scan(&project, &m.state, &apps)
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if project != s.ProjectID {
		return m, problem("forbidden", "device management belongs to another project")
	}
	return m, json.Unmarshal([]byte(apps), &m.required)
}

func longLifecycle(tool string, args map[string]any) bool {
	return tool == "mobile_device" && slicesContains([]string{"reboot", "prepare", "clean", "test_seed"}, str(args, "action"))
}

const lifecycleTimeout = 4 * time.Minute

// A policy states required outcomes. Never downgrade a requested guarantee to
// a best-effort operation or silently switch to a destructive reset.
func (m management) validatePolicy(args map[string]any) (bool, error) {
	raw, present := args["policy"]
	if !present {
		return false, nil
	}
	p, ok := raw.(map[string]any)
	if !ok || str(args, "action") != "clean" {
		return false, problem("invalid_argument", "policy requires clean")
	}
	if m.state != "prepared" {
		return false, problem("setup_required", "a managed reset policy needs a prepared device")
	}
	for key, v := range p {
		switch key {
		case "reset_strategy":
			if v != "auto" && v != "selective" {
				return false, problem("unsupported", "unsupported reset strategy")
			}
		case "reboot_after_clean":
			if _, ok := v.(bool); !ok {
				return false, problem("invalid_argument", "reboot_after_clean must be boolean")
			}
		case "remove_accounts", "clear_screen_lock", "remove_added_apps", "restore_settings", "require_verification", "clear_app_data", "clear_user_files", "clear_clipboard":
			if v != true {
				return false, problem("unsupported", "cannot disable a required managed cleanup step")
			}
		default:
			return false, problem("unsupported", "unsupported cleanup requirement")
		}
	}
	return boolean(p, "reboot_after_clean"), nil
}
