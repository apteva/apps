package main

import (
	"errors"
	"fmt"
	"net"
	"strings"

	sdk "github.com/apteva/app-sdk"
	"golang.org/x/net/publicsuffix"
)

func canonicalHost(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

func validPublicHost(name string) bool {
	if len(name) > 253 || !strings.Contains(name, ".") || net.ParseIP(name) != nil {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// Only registrable domains get an implicit www alias. Subdomains such as
// api.example.co.uk have independent ownership.
func deploymentHosts(d *Deployment) []string {
	primary := canonicalHost(d.Domain)
	if primary == "" {
		return nil
	}
	hosts := []string{primary}
	seen := map[string]bool{primary: true}
	cfg, _ := genericTarget(d.TargetConfigJSON)
	if root, err := publicsuffix.EffectiveTLDPlusOne(primary); err == nil && root == primary && !cfg.DisableWWW {
		hosts = append(hosts, "www."+primary)
		seen["www."+primary] = true
	}
	for _, s := range cfg.DomainAliases {
		h := canonicalHost(s)
		if !seen[h] && validPublicHost(h) {
			hosts = append(hosts, h)
			seen[h] = true
		}
	}
	return hosts
}

type ingressInventory struct {
	routes      map[string]sdk.IngressRoute
	owners      map[string]*Deployment
	conflict    map[string]bool
	deployments []Deployment
}

func readIngress(ctx *sdk.AppCtx) (*ingressInventory, error) {
	if ctx == nil || ctx.AppDB() == nil {
		return nil, errors.New("ingress database unavailable")
	}
	deps, err := dbListDeploymentsWithDomain(ctx.AppDB())
	if err != nil {
		return nil, err
	}
	inv := &ingressInventory{routes: map[string]sdk.IngressRoute{}, owners: map[string]*Deployment{}, conflict: map[string]bool{}, deployments: deps}
	for i := range deps {
		d := &deps[i]
		if d.ArchivedAt != "" {
			continue
		}
		for _, host := range deploymentHosts(d) {
			if inv.owners[host] != nil {
				inv.conflict[host] = true
			}
			inv.owners[host] = d
		}
	}
	// Even during an ingress outage the public worker can check HTTPS.
	// Callers that mutate routes must always require a successful inventory.
	if ctx.PlatformAPI() == nil {
		return inv, errors.New("ingress platform unavailable")
	}
	routes, err := ctx.PlatformAPI().ListIngressRoutes()
	if err != nil {
		return inv, err
	}
	for _, r := range routes {
		inv.routes[canonicalHost(r.Hostname)] = r
	}
	return inv, nil
}

func ourRoute(r sdk.IngressRoute) bool {
	return r.OwnerKind == "deploy" && (r.OwnerInstallID == 0 || myInstallID() == 0 || r.OwnerInstallID == myInstallID())
}

func (inv *ingressInventory) checkOwner(host string, d *Deployment) error {
	owner := inv.owners[host]
	if inv.conflict[host] || owner != nil && (owner.ID != d.ID || owner.EnvironmentID != d.EnvironmentID) {
		return fmt.Errorf("%s is associated with another deployment", host)
	}
	if r, ok := inv.routes[host]; ok && (!ourRoute(r) || r.ProjectID != "" && r.ProjectID != d.ProjectID) {
		return fmt.Errorf("%s is owned by another project or ingress owner", host)
	}
	return nil
}

func releaseTarget(r *Release) string { return fmt.Sprintf("http://127.0.0.1:%d", r.Port) }

// Remove only routes which no live or adopting environment still claims.
// Keep the lease until teardown has run. The allocator also checks native
// ingress directly, so failed deletions cannot hand a domain to a new app.
func (a *App) sweepPhantomRoutes(ctx *sdk.AppCtx) int {
	a.ingressMu.Lock()
	defer a.ingressMu.Unlock()
	inv, err := readIngress(ctx)
	if err != nil {
		return 0
	}
	return a.removeStaleRoutes(ctx, inv)
}

func (a *App) removeStaleRoutes(ctx *sdk.AppCtx, inv *ingressInventory) int {
	dropped := 0
	for host, r := range inv.routes {
		if !ourRoute(r) || inv.conflict[host] {
			continue
		}
		if d := inv.owners[host]; d != nil {
			if inv.checkOwner(host, d) != nil {
				continue
			}
			if d.CurrentReleaseID != nil {
				rel, err := dbGetRelease(ctx.AppDB(), *d.CurrentReleaseID)
				if err != nil || rel != nil && (rel.Status == "starting" || rel.Status == "live") {
					continue
				}
			}
		}
		if err := a.queueIngress(ctx, host, r.ProjectID, "", 0); err != nil {
			continue
		}
		delete(inv.routes, host)
		emit("deploy.route.phantom_dropped", map[string]any{"hostname": host})
		dropped++
	}
	return dropped
}

func (a *App) unregisterDeployment(ctx *sdk.AppCtx, d *Deployment) {
	a.ingressMu.Lock()
	defer a.ingressMu.Unlock()
	inv, err := readIngress(ctx)
	if err != nil {
		// The periodic sweep retries from current DB state.
		return
	}
	for _, host := range deploymentHosts(d) {
		if err := inv.checkOwner(host, d); err != nil {
			continue
		}
		if owner := inv.owners[host]; owner != nil && owner.CurrentReleaseID != nil && (d.CurrentReleaseID == nil || *owner.CurrentReleaseID != *d.CurrentReleaseID) {
			continue
		}
		unregisterRouteForDeployment(ctx, a, host)
	}
}
