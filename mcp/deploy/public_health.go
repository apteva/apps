package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

type publicHealthConfig struct {
	Path             string `json:"path,omitempty"`
	ExpectedCodes    []int  `json:"expected_codes,omitempty"`
	ContentSignature string `json:"content_signature,omitempty"`
	Disabled         bool   `json:"disabled,omitempty"`
}

func (cfg publicHealthConfig) validate() error {
	if cfg.Path != "" {
		u, err := url.ParseRequestURI(cfg.Path)
		if err != nil || !strings.HasPrefix(cfg.Path, "/") || strings.HasPrefix(cfg.Path, "//") || strings.ContainsAny(cfg.Path, "\\#") || u.IsAbs() || u.Host != "" {
			return errors.New("public_health.path must be a relative path starting with /")
		}
	}
	for _, code := range cfg.ExpectedCodes {
		if code < 200 || code > 599 {
			return errors.New("invalid public_health.expected_codes")
		}
	}
	if len(cfg.ContentSignature) > 4096 {
		return errors.New("public_health.content_signature exceeds 4096 bytes")
	}
	return nil
}

// Validate the actual address chosen by the resolver on every connection,
// including redirects. Do not send deployment secrets or use a local proxy.
func publicDialControl(_, address string, _ syscall.RawConn) error {
	addr, err := netip.ParseAddrPort(address)
	ip := addr.Addr().Unmap()
	if err != nil || addr.Port() != 443 || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("64:ff9b::/96").Contains(ip) {
		return errors.New("public health check requires a public address on port 443")
	}
	return nil
}

var publicTransport = &http.Transport{
	DialContext:         (&net.Dialer{Timeout: 4 * time.Second, Control: publicDialControl}).DialContext,
	TLSHandshakeTimeout: 4 * time.Second, MaxResponseHeaderBytes: 64 << 10, IdleConnTimeout: 30 * time.Second,
}

func checkHTTPS(ctx context.Context, transport http.RoundTripper, host string, hosts []string, cfg publicHealthConfig) error {
	if !validPublicHost(host) {
		return errors.New("invalid public hostname")
	}
	if err := cfg.validate(); err != nil {
		return err
	}
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if slices.Contains(cfg.ExpectedCodes, req.Response.StatusCode) {
			return http.ErrUseLastResponse
		}
		if len(via) > 4 || req.URL.Scheme != "https" || req.URL.User != nil || !slices.Contains(hosts, canonicalHost(req.URL.Host)) {
			return errors.New("unexpected public health redirect")
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+defaultStr(cfg.Path, "/"), nil)
	if err != nil {
		return errors.New("invalid public health endpoint")
	}
	resp, err := client.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return fmt.Errorf("HTTPS failed: %w", err)
	}
	defer resp.Body.Close()
	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	if len(cfg.ExpectedCodes) > 0 {
		ok = slices.Contains(cfg.ExpectedCodes, resp.StatusCode)
	}
	if !ok {
		return fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
	}
	if cfg.ContentSignature != "" {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return errors.New("failed to read public health response")
		}
		if !bytes.Contains(body, []byte(cfg.ContentSignature)) {
			return errors.New("content signature missing, possible wrong application")
		}
	}
	return nil
}

type publicCheckKey struct {
	ReleaseID int64
	Host      string
}

type publicHealthResult struct {
	ReleaseID int64     `json:"release_id"`
	Domain    string    `json:"domain"`
	CheckedAt time.Time `json:"checked_at"`
	Reason    string    `json:"reason,omitempty"`
	Since     time.Time `json:"-"`
}

func (a *App) checkPublicHealth(ctx context.Context, transport http.RoundTripper) error {
	if !a.publicChecking.CompareAndSwap(false, true) {
		return nil
	}
	defer a.publicChecking.Store(false)
	inv, inventoryErr := readIngress(globalCtx)
	if inv == nil {
		return inventoryErr
	}
	results := map[publicCheckKey]publicHealthResult{}
	owners := map[int64]*Deployment{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range inv.deployments {
		d := &inv.deployments[i]
		if d.ArchivedAt != "" || d.CurrentReleaseID == nil {
			continue
		}
		rel, err := dbGetRelease(globalCtx.AppDB(), *d.CurrentReleaseID)
		if err != nil || rel == nil || rel.Status != "live" || rel.Provider != "" || rel.DeploymentID != d.ID || rel.EnvironmentID != d.EnvironmentID {
			continue
		}
		owners[rel.ID] = d
		cfg, configErr := genericTarget(d.TargetConfigJSON)
		hosts := deploymentHosts(d)
		for _, host := range hosts {
			if ctx.Err() != nil {
				break
			}
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				problem := inv.checkOwner(host, d)
				if problem == nil {
					switch {
					case inventoryErr != nil:
						if !cfg.PublicHealth.Disabled {
							problem = checkHTTPS(ctx, transport, host, hosts, cfg.PublicHealth)
						}
						if problem == nil {
							problem = errors.New("unable to verify ingress route")
						}
					case inv.routes[host].Target == "":
						problem = errors.New("ingress route missing")
					case inv.routes[host].Target != releaseTarget(rel):
						problem = errors.New("ingress points to another port or deployment")
					case configErr != nil:
						problem = errors.New("invalid public health configuration")
					case !cfg.PublicHealth.Disabled:
						problem = checkHTTPS(ctx, transport, host, hosts, cfg.PublicHealth)
					default:
						return
					}
				}
				result := publicHealthResult{ReleaseID: rel.ID, Domain: host, CheckedAt: time.Now().UTC()}
				if problem != nil {
					result.Reason = problem.Error()
				}
				mu.Lock()
				results[publicCheckKey{rel.ID, host}] = result
				mu.Unlock()
			})
		}
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	a.publicMu.Lock()
	previous := a.publicResults
	for key, r := range results {
		old := previous[key]
		if r.Reason != "" {
			r.Since = r.CheckedAt
			if old.ReleaseID == r.ReleaseID && old.Reason != "" {
				r.Since = old.Since
			}
			results[key] = r
		}
	}
	a.publicResults = results
	a.publicMu.Unlock()
	for key, r := range results {
		old := previous[key]
		if old.ReleaseID == r.ReleaseID && old.Reason == r.Reason {
			continue
		}
		d := owners[r.ReleaseID]
		if d == nil || d.CurrentReleaseID == nil || *d.CurrentReleaseID != r.ReleaseID {
			continue
		}
		fresh, err := a.refreshDeployment(d)
		if err != nil || fresh.CurrentReleaseID == nil || *fresh.CurrentReleaseID != r.ReleaseID {
			continue
		}
		topic := "deploy.public_health.failed"
		if r.Reason == "" {
			if old.Reason == "" {
				continue
			}
			topic = "deploy.public_health.recovered"
		}
		emit(topic, map[string]any{"project_id": d.ProjectID, "deployment_id": d.ID, "environment_id": d.EnvironmentID, "release_id": r.ReleaseID, "domain": r.Domain, "reason": r.Reason})
	}
	return nil
}
