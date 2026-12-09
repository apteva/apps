package main

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
)

// deviceAccess limits which phones one project may list and reserve on a
// shared (global) Mobile install. A nil policy means unrestricted: project
// installs and callers that predate shared installs keep today's behaviour.
type deviceAccess struct {
	all bool
	ids map[string]bool
}

func (p *deviceAccess) allows(d Device) bool {
	if p == nil || p.all {
		return true
	}
	return p.ids[d.ID] || (d.UDID != "" && p.ids[d.UDID])
}

// allowsID checks a device id alone, before the device itself is resolved.
// Policy keys may be the inventory id (android:SERIAL) or the bare serial.
func (p *deviceAccess) allowsID(id string) bool {
	if p == nil || p.all {
		return true
	}
	if p.ids[id] {
		return true
	}
	if _, serial, ok := strings.Cut(id, ":"); ok && serial != "" {
		return p.ids[serial]
	}
	return false
}

// list is the wire form sent to a remote runner: ["*"] for every phone, an
// explicit (possibly empty) list otherwise. Never nil for a restricted policy.
func (p *deviceAccess) list() []string {
	if p.all {
		return []string{"*"}
	}
	out := make([]string, 0, len(p.ids))
	for id := range p.ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func accessFromList(list []string) *deviceAccess {
	p := &deviceAccess{ids: map[string]bool{}}
	for _, id := range list {
		id = strings.TrimSpace(id)
		if id == "*" {
			p.all = true
		} else if id != "" {
			p.ids[id] = true
		}
	}
	return p
}

type deviceAccessKey struct{}

func withDeviceAccess(ctx context.Context, p *deviceAccess) context.Context {
	if p == nil {
		return ctx
	}
	return context.WithValue(ctx, deviceAccessKey{}, p)
}

func deviceAccessFrom(ctx context.Context) *deviceAccess {
	if ctx == nil {
		return nil
	}
	p, _ := ctx.Value(deviceAccessKey{}).(*deviceAccess)
	return p
}

// deviceProjects is the parsed device_projects_json setting of a shared
// install: device id or serial -> project ids allowed to use it ("*" = all).
type deviceProjects map[string][]string

// parseDeviceProjects accepts {"<device id or serial>": ["<project id>", ...]}
// or {"<device>": "*"}. An empty setting allows no phone to any project.
func parseDeviceProjects(raw string) (deviceProjects, error) {
	out := deviceProjects{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return out, nil
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, problem("invalid_configuration", "device_projects_json must be a JSON object of device id to a list of project ids or \"*\"")
	}
	for device, value := range parsed {
		device = strings.TrimSpace(device)
		if device == "" || len(device) > 256 {
			return nil, problem("invalid_configuration", "device_projects_json has an empty or overlong device id")
		}
		var all string
		if json.Unmarshal(value, &all) == nil {
			if all != "*" {
				return nil, problem("invalid_configuration", "device_projects_json values must be a list of project ids or \"*\"")
			}
			out[device] = []string{"*"}
			continue
		}
		var projects []string
		if err := json.Unmarshal(value, &projects); err != nil {
			return nil, problem("invalid_configuration", "device_projects_json values must be a list of project ids or \"*\"")
		}
		clean := []string{}
		for _, p := range projects {
			if p = strings.TrimSpace(p); p != "" {
				if len(p) > 256 {
					return nil, problem("invalid_configuration", "device_projects_json has an overlong project id")
				}
				clean = append(clean, p)
			}
		}
		out[device] = clean
	}
	return out, nil
}

// forProject returns the phones one project may use. Never nil: a project
// with no entry gets an empty policy, which allows nothing.
func (m deviceProjects) forProject(pid string) *deviceAccess {
	p := &deviceAccess{ids: map[string]bool{}}
	for device, projects := range m {
		for _, allowed := range projects {
			if allowed == "*" || allowed == pid {
				p.ids[device] = true
				break
			}
		}
	}
	return p
}

// projectsFor returns the listed projects allowed on a device and whether the
// device is open to every project.
func (m deviceProjects) projectsFor(deviceID string) (projects []string, all bool) {
	keys := []string{deviceID}
	if _, serial, ok := strings.Cut(deviceID, ":"); ok && serial != "" {
		keys = append(keys, serial)
	}
	seen := map[string]bool{}
	for _, key := range keys {
		for _, p := range m[key] {
			if p == "*" {
				all = true
			} else if !seen[p] {
				seen[p] = true
				projects = append(projects, p)
			}
		}
	}
	return projects, all
}
