// Apteva Simulator v0.1 — iOS + Android sims, controllable from Code.
//
// Architecture: one sidecar with two backends gated by host capability.
// Android needs the Android SDK (adb, emulator, gradle, JDK); iOS needs
// macOS with Xcode and idb_companion. sims_capabilities reports
// availability + hints when something is missing — sims_run short-
// circuits with host_unsupported when the requested platform isn't
// usable on the current host.
//
// The Code app calls sims_run as the entry point — pass a tarball of
// the repo's source plus framework=android|ios, get back a sim_id and
// a stream_url. The browser opens the WS at stream_url to see the
// device live and forward input.
//
// Disk layout (per-install data dir):
//
//	/data/simulator.db              app DB
//	/data/artifacts/<sha>.apk       built APKs (android)
//	/data/artifacts/<sha>.app/      built .app bundles (ios)
//	/data/sim-logs/<sim_run_id>.log per-run build/install/launch log
//	/data/boot-logs/<sim_id>.log    per-sim boot log (emulator stdout)
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

//go:embed apteva.yaml
var manifestYAML []byte

// ─── App ────────────────────────────────────────────────────────────

type App struct {
	dataDir      string
	artifactsDir string
	simLogsDir   string
	bootLogsDir  string
	sup          *simSupervisor
	// appCtx is stashed at OnMount so the NoAuth /stream/ WebSocket
	// route — which the SDK invokes without a per-call AppCtx — can
	// reach the DB + platform client.
	appCtx      *sdk.AppCtx
	bootMu      sync.Mutex
	iosInputs   idbPool
	idle        idleTracker
	streamMu    sync.Mutex
	streams     map[string][]activeStream
	runMu       sync.Mutex
	runLocks    map[string]*sync.Mutex
	cleanupMu   sync.Mutex
	lastCleanup time.Time
}

type activeStream struct {
	id     string
	cancel context.CancelFunc
}

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest(manifestYAML)
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("simulator requires a db block")
	}
	dataDir := ctx.DataDir()
	if dataDir == "" {
		// Older platforms without APTEVA_DATA_DIR — let the host opt
		// us into a custom path via env, then fall back to /data which
		// will only work in container deployments.
		if env := os.Getenv("SIMULATOR_DATA_DIR"); env != "" {
			dataDir = env
		} else {
			dataDir = "/data"
		}
	}
	a.dataDir = dataDir
	a.artifactsDir = filepath.Join(dataDir, "artifacts")
	a.simLogsDir = filepath.Join(dataDir, "sim-logs")
	a.bootLogsDir = filepath.Join(dataDir, "boot-logs")
	for _, d := range []string{a.artifactsDir, a.simLogsDir, a.bootLogsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("mkdir %s: %w", d, err)
		}
	}

	a.appCtx = ctx
	a.sup = newSimSupervisor(a, dataDir)
	a.streams = make(map[string][]activeStream)
	a.runLocks = make(map[string]*sync.Mutex)
	if err := a.sup.reconcileOrphans(ctx); err != nil {
		ctx.Logger().Warn("sim orphan reconcile failed", "err", err)
	}
	if err := a.cleanupStorage(ctx.AppDB()); err != nil {
		ctx.Logger().Warn("sim storage cleanup failed", "err", err)
	}

	a.startIdle(configuredIdlePolicy(ctx), a.shutdownIdleLocal)
	ctx.Logger().Info("simulator mounted",
		"scope_project_id", os.Getenv("APTEVA_PROJECT_ID"),
		"data_dir", dataDir,
		"artifacts_dir", a.artifactsDir)
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error {
	a.idle.close()
	a.stopAllStreams()
	a.iosInputs.stop("")
	if a.sup != nil {
		a.sup.stopAll()
	}
	return nil
}

func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) Workers() []sdk.Worker             { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

// HTTPRoutes — sidecar HTTP surface. /api/sims/* are the read endpoints
// the standalone SimulatorPanel.mjs hits; /stream/<sim_id> is the
// WebSocket the live-stream client opens; /artifacts/<token> is the
// signed artifact download reserved for future cross-host installs.
//
// Both /stream/ and /artifacts/ are NoAuth because they're already
// gated by short-lived tokens (sims_stream_url mints the ws_token; the
// artifact download path is a future hook, no handler yet).
func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		// Live screen stream. NoAuth because the ws_token query param
		// minted by sims_stream_url is the bearer; handleStream
		// validates it before upgrading. See stream.go.
		{Pattern: "/stream/", Handler: a.handleStream, NoAuth: true},
		// Standalone-panel read/action endpoints. See handlers.go.
		{Method: "GET", Pattern: "/api/capabilities", Handler: a.handleCapabilities},
		{Method: "GET", Pattern: "/api/devices", Handler: a.handleDevicesHTTP},
		{Method: "POST", Pattern: "/api/run", Handler: a.handleRunHTTP},
		{Method: "GET", Pattern: "/api/sims", Handler: a.handleSimsList},
		{Method: "POST", Pattern: "/api/sims/boot", Handler: a.handleSimsBootHTTP},
		{Pattern: "/api/sims/", Handler: a.handleSimItem},
	}
}

// MCPTools — registered in tools.go. The split keeps main.go focused
// on boot/lifecycle and concentrates schema declarations next to the
// handlers that use them.

func main() {
	if len(os.Args) >= 3 && os.Args[1] == "--worker" && os.Args[2] != "" {
		if err := runWorker(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	sdk.Run(&App{})
}
