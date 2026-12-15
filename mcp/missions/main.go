package main

import (
	"context"
	_ "embed"
	"errors"
	"sync"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

//go:embed apteva.yaml
var manifestYAML []byte

//go:embed skills/running-a-mission.md
var missionSkillBody string

const appVersion = "0.12.0"

type App struct {
	ctx   *sdk.AppCtx
	store *store
	// Serialize usage passes, operator controls and changes to mission holds.
	subscriptions sync.Mutex
	watching      sync.Mutex
	stopEvents    func()
}

func main() { sdk.Run(&App{}) }

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest(manifestYAML)
	if err != nil {
		panic("invalid embedded Missions manifest: " + err.Error())
	}
	for i := range m.Provides.Skills {
		if m.Provides.Skills[i].Name == "running-a-mission" {
			m.Provides.Skills[i].Body = missionSkillBody
			m.Provides.Skills[i].BodyFile = ""
		}
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx == nil || ctx.AppDB() == nil {
		return errors.New("missions requires its database")
	}
	a.ctx = ctx
	a.store = &store{db: ctx.AppDB()}
	a.stopEvents = a.store.startPublisher(ctx)
	ctx.Logger().Info("missions mounted", "version", appVersion)
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error {
	if a.stopEvents != nil {
		a.stopEvents()
	}
	return nil
}

func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		a.overviewExportRoute(),
		{Pattern: "/missions", Handler: a.handleMissions},
		{Pattern: "/missions/", Handler: a.handleMissions},
		{Pattern: "/agents", Handler: a.handleAgents},
		{Pattern: "/review-sources", Handler: a.eventSources},
	}
}

func (a *App) MCPTools() []sdk.Tool { return a.tools() }

func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{{
		Name: "mission-watch", Schedule: "@every 1m",
		Run: func(ctx context.Context, app *sdk.AppCtx) error { a.watch(ctx, app); return nil },
	}}
}

func (a *App) Channels() []sdk.ChannelFactory { return nil }
func (a *App) EventHandlers() []sdk.EventHandler {
	return []sdk.EventHandler{{Event: sdk.AppBusDeliveryEvent, Handler: a.businessEvent}}
}
