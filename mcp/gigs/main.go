// Gigs — agent→human work assignment with a composable instruction
// library. See README.md and apteva.yaml for the full surface.
package main

import (
	"context"
	_ "embed"
	"errors"
	"net/http"
	"os"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

//go:embed apteva.yaml
var manifestYAML []byte

//go:embed worker_upload.js
var workerUploadJS string

// globalCtx stashes the AppCtx for HTTP handlers — the SDK's http
// signature is (w, r) only, so handlers reach the platform client +
// DB via this package var. Same pattern as CRM/storage/etc.
var globalCtx *sdk.AppCtx

func getAppCtx(_ *http.Request) *sdk.AppCtx { return globalCtx }

type App struct{}

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest(manifestYAML)
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("gigs requires a db block")
	}
	globalCtx = ctx
	// A restarted finalizer can replay Storage's durable completion receipt.
	if _, err := ctx.AppDB().Exec(`UPDATE gig_upload_sessions SET status='uploading',last_stage='finalize',last_error='Server restarted; resume finalization.' WHERE status='finalizing'`); err != nil {
		return err
	}
	go reconcileGigPublicDomains(ctx)
	ctx.Logger().Info("gigs mounted",
		"scope_project_id", os.Getenv("APTEVA_PROJECT_ID"))
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error    { return nil }
func (a *App) Channels() []sdk.ChannelFactory { return nil }
func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{{Name: "media-deliveries", Schedule: "@every 1m", Run: syncMediaDeliveries}, {Name: "financial-sync", Schedule: "@every 1m", Run: runFinancialSync}, {
		Name:     "lifecycle",
		Schedule: "@every 5m",
		Run: func(ctx context.Context, app *sdk.AppCtx) error {
			return runLifecycleSweep(ctx, app)
		},
	}}
}

func (a *App) EventHandlers() []sdk.EventHandler {
	return []sdk.EventHandler{
		{Topic: "bill.payment_recorded", Handler: a.handleFinancialBillEvent},
		{Topic: "bill.approved", Handler: a.handleFinancialBillEvent},
		{Topic: "bill.adjusted", Handler: a.handleFinancialBillEvent},
		{Topic: "bill.voided", Handler: a.handleFinancialBillEvent},
		{Topic: "bill.disputed", Handler: a.handleFinancialBillEvent},
		{Topic: "bill.paid", Handler: a.handleFinancialBillEvent},
		// Only process inbound replies that identify one active assignment
		// and satisfy its result schema without additional form fields.
		{
			Topic:   "conversation.message.received",
			Handler: a.handleContactMessageReceived,
		},
	}
}

// HTTPRoutes registers everything reverse-proxied under
// /api/apps/gigs/*. The dashboard panel hits these; the worker page
// is served from /worker/<token> (the dashboard never sees it).
func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		// Worker magic-link page + submission. NoAuth: the magic_token
		// in the path is the auth. Reachable directly so workers don't
		// need an Apteva login.
		{Pattern: "/worker/", Handler: a.handleWorkerRoot, NoAuth: true},

		// Workers.
		{Pattern: "/workers", Handler: a.handleHTTPWorkersCollection},
		{Pattern: "/workers/", Handler: a.handleHTTPWorkerItem},
		{Pattern: "/skills", Handler: a.handleHTTPSkills},
		{Pattern: "/pay-grades", Handler: a.handleHTTPPayGrades},
		{Pattern: "/rates", Handler: a.handleHTTPRates},
		{Pattern: "/offers", Handler: a.handleHTTPOffersCollection},
		{Pattern: "/offers/", Handler: a.handleHTTPOfferItem},
		{Pattern: "/job-posts", Handler: a.handleHTTPJobPosts},
		{Pattern: "/proposals", Handler: a.handleHTTPProposals},
		{Pattern: "/contracts", Handler: a.handleHTTPContractsCollection},
		{Pattern: "/contracts/", Handler: a.handleHTTPContractItem},

		// Public worker-link hostnames. These operator endpoints remain
		// authenticated; only /worker/ is public.
		{Pattern: "/public-domains", Handler: a.handleHTTPPublicDomainsCollection},
		{Pattern: "/public-domains/", Handler: a.handleHTTPPublicDomainItem},

		{Pattern: "/media", Handler: a.handleMedia},
		// Instructions.
		{Pattern: "/instructions", Handler: a.handleHTTPInstructionsCollection},
		{Pattern: "/instructions/", Handler: a.handleHTTPInstructionItem},

		// Templates.
		{Pattern: "/templates", Handler: a.handleHTTPTemplatesCollection},
		{Pattern: "/templates/", Handler: a.handleHTTPTemplateItem},

		// Gigs.
		{Pattern: "/financials/", Handler: a.handleHTTPFinancials},
		{Pattern: "/gigs", Handler: a.handleHTTPGigsCollection},
		{Pattern: "/gigs/", Handler: a.handleHTTPGigItem},
	}
}

// MCPTools aggregates every tool defined across the surface files.
func (a *App) MCPTools() []sdk.Tool {
	var out []sdk.Tool
	out = append(out, a.workerTools()...)
	out = append(out, a.instructionTools()...)
	out = append(out, a.templateTools()...)
	out = append(out, a.gigTools()...)
	out = append(out, a.marketplaceTools()...)
	out = append(out, a.financialTools()...)
	return out
}

func main() { sdk.Run(&App{}) }
