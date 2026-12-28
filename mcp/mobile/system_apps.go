package main

import (
	"context"
	"sort"
	"strings"
)

// systemApp is read-only inventory. A matching intent describes what the app
// handles, never whether erasing its data is safe.
type systemApp struct {
	ID       string   `json:"app_id"`
	Roles    []string `json:"roles"`
	Allowed  bool     `json:"allowlisted"`
	Required bool     `json:"required_on_clean"`
}

type systemInventory struct {
	Apps        []systemApp `json:"apps"`
	Unavailable []string    `json:"unavailable_roles"`
}

var androidRoleQueries = []struct {
	role string
	args []string
}{
	{"browser", []string{"-a", "android.intent.action.VIEW", "-c", "android.intent.category.BROWSABLE", "-d", "https://example.invalid/"}},
	{"calendar", []string{"-a", "android.intent.action.MAIN", "-c", "android.intent.category.APP_CALENDAR"}},
	{"contacts", []string{"-a", "android.intent.action.VIEW", "-t", "vnd.android.cursor.dir/contact"}},
	{"files", []string{"-a", "android.intent.action.OPEN_DOCUMENT", "-c", "android.intent.category.OPENABLE", "-t", "*/*"}},
	{"gallery", []string{"-a", "android.intent.action.VIEW", "-t", "image/*"}},
	{"keyboard", nil},
	{"messages", []string{"-a", "android.intent.action.SENDTO", "-d", "smsto:"}},
}

func (d *drivers) systemApps(ctx context.Context, serial string, required []string) (systemInventory, error) {
	result := systemInventory{Apps: []systemApp{}, Unavailable: []string{}}
	raw, err := d.shell(ctx, serial, "pm", "list", "packages", "-s", "--user", "0")
	if err != nil {
		return result, problem("device_unavailable", "cannot list built-in apps")
	}
	apps := map[string]*systemApp{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pkg, ok := strings.CutPrefix(line, "package:")
		if !ok || !appIDPattern.MatchString(pkg) {
			return result, problem("device_unavailable", "unrecognized system package inventory")
		}
		if pkg == ownerPackage {
			continue
		}
		apps[pkg] = &systemApp{ID: pkg, Roles: []string{}, Allowed: slicesContains(d.cfg.CleanSystemApps, pkg), Required: slicesContains(required, pkg)}
	}
	if len(apps) == 0 {
		return result, problem("device_unavailable", "empty system package inventory")
	}
	for _, q := range androidRoleQueries {
		args := []string{"cmd", "package", "query-activities", "--components", "--user", "0"}
		if q.role == "keyboard" {
			args = []string{"ime", "list", "-a", "-s", "--user", "0"}
		} else {
			args = append(args, q.args...)
		}
		out, err := d.shell(ctx, serial, args...)
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if err != nil {
			result.Unavailable = append(result.Unavailable, q.role)
			continue
		}
		recognized := false
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if line == "No activities found" {
				recognized = true
				continue
			}
			if !componentRe.MatchString(line) {
				continue
			}
			recognized = true
			pkg, _, _ := strings.Cut(line, "/")
			if a := apps[pkg]; a != nil && !slicesContains(a.Roles, q.role) {
				a.Roles = append(a.Roles, q.role)
			}
		}
		if !recognized {
			result.Unavailable = append(result.Unavailable, q.role)
		}
	}
	for _, a := range apps {
		result.Apps = append(result.Apps, *a)
	}
	sort.Slice(result.Apps, func(i, j int) bool { return result.Apps[i].ID < result.Apps[j].ID })
	return result, nil
}
