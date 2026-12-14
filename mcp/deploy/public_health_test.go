package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

type healthResponder func(*http.Request) (*http.Response, error)

func (f healthResponder) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestPublicHealthHTTPS(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ready" || r.TLS == nil {
			http.Error(w, "bad request", 400)
			return
		}
		w.WriteHeader(202)
		io.WriteString(w, "app-one")
	}))
	defer s.Close()
	// Route only this test's public name to the local TLS fixture.
	transport := healthResponder(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		req.URL.Host = s.Listener.Addr().String()
		return s.Client().Transport.RoundTrip(req)
	})
	cfg := publicHealthConfig{Path: "/ready", ExpectedCodes: []int{200, 202}, ContentSignature: "app-one"}
	check := func() error {
		return checkHTTPS(context.Background(), transport, "example.com", []string{"example.com"}, cfg)
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	cfg.ContentSignature = "app-two"
	if err := check(); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("signature: %v", err)
	}
	cfg.ExpectedCodes = []int{200}
	if err := check(); err == nil || !strings.Contains(err.Error(), "202") {
		t.Fatalf("status: %v", err)
	}
	cfg.Path = "//other.example"
	if err := check(); err == nil {
		t.Fatal("accepted off-site endpoint")
	}
	for _, addr := range []string{"127.0.0.1:443", "[::1]:443", "10.0.1.1:443", "169.254.169.254:443", "100.64.0.1:443", "1.1.1.1:80"} {
		if publicDialControl("tcp", addr, nil) == nil {
			t.Errorf("allowed %s", addr)
		}
	}
}

type healthPlatform struct {
	deployIngressPlatform
	listErr error
}

func (p *healthPlatform) ListIngressRoutes() ([]sdk.IngressRoute, error) { return p.list, p.listErr }

func TestPublicHealthReportsDriftOutageAndRecovery(t *testing.T) {
	pf := &healthPlatform{}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("proj-1"), tk.WithPlatform(pf))
	setBootRecoveryGlobalCtx(t, ctx)
	d, err := dbCreateDeployment(ctx.AppDB(), "proj-1", CreateDeploymentInput{Name: "site", SourceKind: "local", SourceRef: "/src", Domain: "example.com", TargetConfigJSON: `{"public_health":{"path":"/ready","content_signature":"correct app"}}`})
	if err != nil {
		t.Fatal(err)
	}
	e, err := dbEnsureProductionEnvironment(ctx.AppDB(), d)
	if err != nil {
		t.Fatal(err)
	}
	b := createBootRecoveryBuild(t, ctx, t.TempDir(), d.ID, e.ID, "site")
	createBootRecoveryRelease(t, ctx, d.ID, e.ID, b.ID, 7401)
	pf.list = []sdk.IngressRoute{{Hostname: "example.com", OwnerKind: "deploy", Target: "http://127.0.0.1:7401"}, {Hostname: "www.example.com", OwnerKind: "deploy", Target: "http://127.0.0.1:7402"}}
	a := &App{}
	body := "other app"
	transport := healthResponder(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || req.URL.Path != "/ready" {
			t.Errorf("unexpected URL %s", req.URL)
		}
		if body == "" {
			return nil, errors.New("connection failed")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})
	check := func() string {
		t.Helper()
		if err := a.checkPublicHealth(context.Background(), transport); err != nil {
			t.Fatal(err)
		}
		return healthJSON(t, a, ctx, "proj-1")
	}
	if got := check(); !strings.Contains(got, "signature") || !strings.Contains(got, "another port") || !strings.Contains(got, "www.example.com") {
		t.Fatal(got)
	}
	pf.list[1].Target = pf.list[0].Target
	body = ""
	if got := check(); !strings.Contains(got, "connection failed") {
		t.Fatal(got)
	}
	body = "correct app"
	pf.listErr = errors.New("ingress offline")
	if got := check(); !strings.Contains(got, "unable to verify ingress") {
		t.Fatal(got)
	}
	pf.listErr = nil
	if got := check(); got != "[]" {
		t.Fatal(got)
	}
}

func TestAliasCutoverAndCleanup(t *testing.T) {
	pf := &deployIngressPlatform{}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("proj-1"), tk.WithPlatform(pf))
	setBootRecoveryGlobalCtx(t, ctx)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	d := seedLiveDeploymentForIngress(t, ctx, "site", "example.co.uk", 7401, os.Getpid())
	if err := dbUpdateDeployment(ctx.AppDB(), d.ProjectID, d.ID, map[string]any{"target_config_json": `{"domain_aliases":["docs.example.co.uk","WWW.Example.co.uk."]}`}); err != nil {
		t.Fatal(err)
	}
	old, _ := dbGetRelease(ctx.AppDB(), *d.CurrentReleaseID)
	r, err := dbCreateRelease(ctx.AppDB(), d.ID, old.BuildID)
	if err != nil {
		t.Fatal(err)
	}
	if err := dbUpdateRelease(ctx.AppDB(), r.ID, map[string]any{"status": "starting", "pid": os.Getpid(), "port": port}); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"example.co.uk", "www.example.co.uk", "docs.example.co.uk"} {
		pf.list = append(pf.list, sdk.IngressRoute{OwnerKind: "deploy", Hostname: h, Target: releaseTarget(old)})
	}
	a := &App{registry: NewSupervisorRegistry()}
	a.promoteToLive(r.ID, os.Getpid(), port)
	if len(pf.exposed) != 3 {
		t.Fatalf("missing aliases: %+v", pf.exposed)
	}
	for i, route := range pf.exposed {
		if route.Hostname != pf.list[i].Hostname || route.Target != "http://127.0.0.1:"+itoa(port) {
			t.Fatalf("wrong destination %+v", route)
		}
		pf.list[i].Target = route.Target
	}
	pf.list[1].Target = "http://127.0.0.1:7402"
	if err := a.reconcileIngress(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(pf.exposed) != 4 || pf.exposed[3].Hostname != "www.example.co.uk" || pf.exposed[3].Target != pf.list[0].Target {
		t.Fatalf("alias drift not repaired: %v", pf.exposed)
	}
	pf.list[1].Target = pf.list[0].Target
	if a.sweepPhantomRoutes(ctx) != 0 {
		t.Fatal("sweep dropped a live alias")
	}
	a.markStopped(old.ID)
	if len(pf.unexposed) != 0 {
		t.Fatal("old release removed current aliases")
	}
	a.markStopped(r.ID)
	if len(pf.unexposed) != 3 {
		t.Fatalf("cleanup: %v", pf.unexposed)
	}
}

type blockedRemoval struct{ deployIngressPlatform }

func (*blockedRemoval) UnexposeIngress(string) error { return errors.New("unavailable") }

func TestAllocationRejectsStaleNativeIngress(t *testing.T) {
	port := availableTestPort(t)
	pf := &blockedRemoval{}
	pf.list = []sdk.IngressRoute{{OwnerKind: "deploy", Hostname: "www.old.example", Target: "http://127.0.0.1:" + itoa(port)}}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithPlatform(pf))
	setBootRecoveryGlobalCtx(t, ctx)
	if _, err := (&App{}).allocatePort(port, 1); err == nil || !strings.Contains(err.Error(), "maps a hostname") {
		t.Fatalf("route was ignored: %v", err)
	}
}

func TestConflictingAliasDoesNotOverwriteAnotherDeployment(t *testing.T) {
	pf := &deployIngressPlatform{}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithPlatform(pf))
	setBootRecoveryGlobalCtx(t, ctx)
	seedLiveDeploymentForIngress(t, ctx, "first", "example.com", 7401, os.Getpid())
	other := seedLiveDeploymentForIngress(t, ctx, "second", "www.example.com", 7402, os.Getpid())
	if err := registerRouteForDeployment(ctx, &App{}, other); err == nil || !strings.Contains(err.Error(), "another deployment") || len(pf.exposed) > 0 {
		t.Fatalf("conflict: %v, routes %v", err, pf.exposed)
	}
}
