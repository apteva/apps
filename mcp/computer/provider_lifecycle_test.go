package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
	backends "github.com/apteva/apps/mcp/computer/internal/browser"
	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/providerhttp"
	"github.com/apteva/apps/mcp/computer/internal/browser/remote"
	"github.com/apteva/apps/mcp/computer/internal/browser/replay"
)

type cloudFakeComp struct {
	historyFakeComp
	open func(backends.OpenOptions) error
}

func (c *cloudFakeComp) OpenSession(o backends.OpenOptions) error {
	if c.open == nil {
		return nil
	}
	return c.open(o)
}

func lifecycleApp(t *testing.T) (app *App, base, a, b *sdk.AppCtx) {
	t.Helper()
	oldBackend, oldCtx, oldRelease := newBackend, globalCtx, releaseProviderLease
	t.Cleanup(func() { newBackend, globalCtx, releaseProviderLease = oldBackend, oldCtx, oldRelease })
	base, a, b = globalInstallCtxs(t)
	globalCtx = base
	releaseProviderLease = func(_ *sdk.AppCtx, l providerLease) error {
		t.Errorf("unexpected release of %s", l.ProviderID)
		return nil
	}
	return &App{reg: &registry{m: map[string]*session{}}}, base, a, b
}

func useBackend(comp backends.Computer) {
	newBackend = func(backends.Config) (backends.Computer, error) { return comp, nil }
}

func openLifecycle(t *testing.T, app *App, ctx *sdk.AppCtx, args map[string]any) string {
	t.Helper()
	request := map[string]any{"action": "open", "url": "https://example.test/"}
	for key, value := range args {
		request[key] = value
	}
	out, err := app.toolBrowserSession(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	return out.(map[string]any)["session_id"].(string)
}

func insertPendingLease(t *testing.T, ctx *sdk.AppCtx, id, retryAfter, pendingSince string) {
	t.Helper()
	if _, err := ctx.AppDB().Exec(`INSERT INTO computer_provider_leases(session_id,backend,provider_id,project_id,pending,retry_after,pending_since) VALUES(?,'steel',?,'proj-a',1,?,?)`, id, id, retryAfter, pendingSince); err != nil {
		t.Fatal(err)
	}
}

func TestFailedOpenIsReleasedLater(t *testing.T) {
	for _, reports := range []bool{true, false} {
		t.Run(fmt.Sprintf("reports=%v", reports), func(t *testing.T) {
			app, base, a, _ := lifecycleApp(t)
			useBackend(&cloudFakeComp{
				historyFakeComp: historyFakeComp{sessionID: "paid-1", closeHook: func() error { return errors.New("HTTP 503") }},
				open: func(o backends.OpenOptions) error {
					if reports {
						if err := o.OnProviderSession("paid-1"); err != nil {
							return err
						}
					}
					return errors.New("navigate: timeout")
				},
			})
			if _, err := app.toolBrowserSession(a, map[string]any{"action": "open", "backend": "steel", "url": "https://x.test/"}); err == nil {
				t.Fatal("open unexpectedly succeeded")
			}
			var released []providerLease
			releaseProviderLease = func(_ *sdk.AppCtx, l providerLease) error { released = append(released, l); return nil }
			app.reconcileProviderCleanup(base)
			app.reconcileProviderCleanup(base)
			if len(released) != 1 || released[0].ProviderID != "paid-1" || released[0].ProjectID != "proj-a" {
				t.Fatalf("released %+v, want paid-1 exactly once", released)
			}
			var left int
			if err := base.AppDB().QueryRow(`SELECT COUNT(*) FROM computer_provider_leases`).Scan(&left); err != nil || left != 0 {
				t.Fatalf("%d leases left (%v)", left, err)
			}
		})
	}
}

func TestSuccessfulCloseOfFailedOpenLeavesNothing(t *testing.T) {
	app, base, a, _ := lifecycleApp(t)
	useBackend(&cloudFakeComp{open: func(o backends.OpenOptions) error {
		return errors.Join(o.OnProviderSession("paid-2"), errors.New("navigate: timeout"))
	}})
	if _, err := app.toolBrowserSession(a, map[string]any{"action": "open", "backend": "steel"}); err == nil {
		t.Fatal("open unexpectedly succeeded")
	}
	app.reconcileProviderCleanup(base) // The default stub rejects any release.
	var left int
	if err := base.AppDB().QueryRow(`SELECT COUNT(*) FROM computer_provider_leases`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d leases left (%v)", left, err)
	}
}

// The process dies while the browser is still connecting.
func TestCrashDuringOpenIsReleasedOnMountWithoutBlockingIt(t *testing.T) {
	app, base, a, _ := lifecycleApp(t)
	connecting, crash := make(chan struct{}), make(chan struct{})
	useBackend(&cloudFakeComp{open: func(o backends.OpenOptions) error {
		if err := o.OnProviderSession("paid-3"); err != nil {
			return err
		}
		close(connecting)
		<-crash
		return errors.New("process gone")
	}})
	opened := make(chan struct{})
	go func() {
		defer close(opened)
		_, _ = app.toolBrowserSession(a, map[string]any{"action": "open", "backend": "steel"})
	}()
	<-connecting

	releasing, proceed := make(chan string, 1), make(chan struct{})
	releaseProviderLease = func(_ *sdk.AppCtx, l providerLease) error { releasing <- l.ProviderID; <-proceed; return nil }
	restarted := &App{}
	mounted := make(chan error, 1)
	go func() { mounted <- restarted.OnMount(base) }()
	select {
	case err := <-mounted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("mount waited for a slow provider release")
	}
	select {
	case id := <-releasing:
		if id != "paid-3" {
			t.Fatalf("released %q", id)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("mount did not release the interrupted open")
	}
	close(proceed)
	close(crash)
	<-opened
	waitFor(t, "release to be recorded", func() bool {
		_, err := leaseForSession(base.AppDB(), firstLeaseID(base))
		return err != nil
	})
}

func firstLeaseID(ctx *sdk.AppCtx) (id string) {
	_ = ctx.AppDB().QueryRow(`SELECT session_id FROM computer_provider_leases LIMIT 1`).Scan(&id)
	return id
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestProviderSessionOfAnotherProjectLooksUnknown(t *testing.T) {
	app, _, a, b := lifecycleApp(t)
	attached := 0
	comp := func(id string) *cloudFakeComp {
		return &cloudFakeComp{historyFakeComp: historyFakeComp{sessionID: id}, open: func(o backends.OpenOptions) error {
			if o.SessionID == "" {
				return nil
			}
			attached++
			if o.SessionID == "nobody" {
				return fmt.Errorf("browserbase: lookup session: %w", &providerhttp.StatusError{Status: http.StatusNotFound})
			}
			return nil
		}}
	}
	useBackend(comp("prov-b1"))
	openLifecycle(t, app, b, map[string]any{"backend": "browserbase"})

	attach := func(ctx *sdk.AppCtx, action, id string) error {
		useBackend(comp(id))
		_, err := app.toolBrowserSession(ctx, map[string]any{"action": action, "backend": "browserbase", "backend_session_id": id})
		return err
	}
	for _, action := range []string{"resume", "open"} {
		unknown := attach(a, action, "nobody")
		if unknown == nil {
			t.Fatal("unknown id attached")
		}
		attached = 0
		for _, id := range []string{"prov-b1", "PROV-B1", "provb1", "prov-b1?x=1", "prov-b1/", "./prov-b1"} {
			err := attach(a, action, id)
			if err == nil || attached != 0 {
				t.Fatalf("%s: project A reached project B's session as %q: %v", action, id, err)
			}
			if got, want := strings.ReplaceAll(err.Error(), id, "ID"), strings.ReplaceAll(unknown.Error(), "nobody", "ID"); got != want {
				t.Fatalf("%s %q is distinguishable from an unknown id:\n%s\n%s", action, id, got, want)
			}
		}
	}
	if err := attach(b, "resume", "prov-b1"); err != nil {
		t.Fatalf("owner lost its own session: %v", err)
	}
	if err := attach(a, "resume", "made-elsewhere"); err != nil {
		t.Fatalf("id created outside this install is no longer attachable: %v", err)
	}
}

func TestOnlyPendingLeaseAlsoProvesOwnership(t *testing.T) {
	_, base, a, b := lifecycleApp(t)
	if err := storeProviderLeaseID(b, "br_open", "prov-b2", backends.Config{Type: "browser-engine"}); err != nil {
		t.Fatal(err)
	}
	for ctx, allowed := range map[*sdk.AppCtx]bool{a: false, b: true, base: false} {
		if err := authorizeProviderAttach(ctx, "browser-engine", "prov-b2"); (err == nil) != allowed {
			t.Fatalf("project %q: %v", ctx.CurrentProject(), err)
		}
	}
}

// componentPlatform answers the private browser component.
type componentPlatform struct {
	tk.BasePlatformClient
	mu      sync.Mutex
	offline bool
	closed  []string
	calls   int
}

func (*componentPlatform) CallAppContext(context.Context, string, string, map[string]any) (json.RawMessage, error) {
	return nil, errors.New("raw calls are not supported")
}
func (*componentPlatform) CallAppBatchContext(context.Context, string, []sdk.AppCall, sdk.AppBatchOptions) ([]sdk.AppCallResult, error) {
	return nil, errors.New("batch unavailable")
}
func (p *componentPlatform) CallAppResultContext(_ context.Context, _, _ string, input map[string]any, out any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.offline {
		return errors.New("gateway 502")
	}
	var q remote.Request
	if err := json.Unmarshal([]byte(input["request"].(string)), &q); err != nil {
		return err
	}
	if q.Op == "close" {
		p.closed = append(p.closed, q.Session)
	}
	response, _ := json.Marshal(remote.Response{Protocol: remote.Protocol, Session: "private-handle", Active: "tab"})
	return json.Unmarshal(response, out)
}

func (p *componentPlatform) setOffline(v bool) { p.mu.Lock(); p.offline = v; p.mu.Unlock() }
func (p *componentPlatform) closedHandles() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.closed, ",")
}

func remoteApp(t *testing.T) (*App, *sdk.AppCtx, *sdk.AppCtx, *componentPlatform) {
	t.Helper()
	realRelease := releaseProviderLease
	lifecycleApp(t) // Restores the globals.
	releaseProviderLease = realRelease
	platform := &componentPlatform{}
	base := tk.NewAppCtx(t, "apteva.yaml", tk.WithPlatform(platform))
	globalCtx = base
	return &App{reg: &registry{m: map[string]*session{}}}, base, base.WithProject("proj-a"), platform
}

func TestFailedRemoteCloseIsRetried(t *testing.T) {
	app, base, a, platform := remoteApp(t)
	id := openLifecycle(t, app, a, map[string]any{"backend": "remote", "proxy_mode": "direct"})
	platform.setOffline(true)
	if _, err := app.toolBrowserClose(a, map[string]any{"session_id": id}); err == nil {
		t.Fatal("failed close was reported as done")
	}
	platform.setOffline(false)
	app.reconcileProviderCleanup(base)
	app.reconcileProviderCleanup(base)
	row, err := dbGetSessionMetadata(a.AppDB(), id)
	if err != nil || row.Status != "closed" || platform.closedHandles() != "private-handle" {
		t.Fatalf("status %+v closed=%q err=%v", row, platform.closedHandles(), err)
	}
	encoded, _ := json.Marshal(row)
	if strings.Contains(string(encoded), "private-handle") {
		t.Fatalf("worker handle exposed in history: %s", encoded)
	}
}

func TestCleanupLeavesReconnectableRemoteBrowserAlone(t *testing.T) {
	app, base, a, platform := remoteApp(t)
	id := openLifecycle(t, app, a, map[string]any{"backend": "remote", "proxy_mode": "direct"})
	if err := app.OnUnmount(base); err != nil {
		t.Fatal(err)
	}
	restarted := &App{}
	if err := restarted.OnMount(base); err != nil {
		t.Fatal(err)
	}
	restarted.reconcileProviderCleanup(base)
	if platform.closedHandles() != "" {
		t.Fatal("restart closed a browser that could be reconnected")
	}
	if _, err := restarted.toolBrowserSession(a, map[string]any{"action": "reconnect", "session_id": id}); err != nil {
		t.Fatal(err)
	}
	// Once taken over it is an ordinary open session again.
	if lease, err := leaseForSession(base.AppDB(), id); err != nil || lease.Pending || lease.RetryAfter != "" {
		t.Fatalf("reconnected lease %+v %v", lease, err)
	}
	if _, err := restarted.toolBrowserClose(a, map[string]any{"session_id": id}); err != nil || platform.closedHandles() != "private-handle" {
		t.Fatalf("close after reconnect: %q %v", platform.closedHandles(), err)
	}
}

func TestSlowCloseDoesNotBlockOtherSessions(t *testing.T) {
	app, _, a, b := lifecycleApp(t)
	started, finish := make(chan struct{}), make(chan struct{})
	slow := &cloudFakeComp{historyFakeComp: historyFakeComp{closeHook: func() error { close(started); <-finish; return nil }}}
	now := time.Now()
	app.reg.put("br_slow", &session{comp: slow, backend: "steel", projectID: "proj-a", openedAt: now, lastUsed: now})
	app.reg.put("br_fast", &session{comp: &historyFakeComp{}, backend: "local", projectID: "proj-b", openedAt: now, lastUsed: now})
	slowDone, fastDone := make(chan error, 1), make(chan error, 1)
	go func() { _, err := app.toolBrowserClose(a, map[string]any{"session_id": "br_slow"}); slowDone <- err }()
	<-started
	go func() { _, err := app.toolBrowserClose(b, map[string]any{"session_id": "br_fast"}); fastDone <- err }()
	select {
	case err := <-fastDone:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("one project's slow close blocked another project")
	}
	close(finish)
	if err := <-slowDone; err != nil {
		t.Fatal(err)
	}
}

func TestSessionIsFinalizedOnceUnderConcurrentCleanup(t *testing.T) {
	app, base, a, _ := lifecycleApp(t)
	var closes, releases atomic.Int32
	releaseProviderLease = func(*sdk.AppCtx, providerLease) error { releases.Add(1); return nil }
	useBackend(&cloudFakeComp{historyFakeComp: historyFakeComp{sessionID: "paid-4", closeHook: func() error {
		closes.Add(1)
		time.Sleep(50 * time.Millisecond)
		return nil
	}}})
	id := openLifecycle(t, app, a, map[string]any{"backend": "steel"})
	s, _ := app.reg.peek(id)
	stop := make(chan struct{})
	var reconciler, closers sync.WaitGroup
	reconciler.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				app.reconcileProviderCleanup(base)
			}
		}
	})
	for i := range 6 {
		closers.Go(func() {
			if _, err := app.finalizeSession(a, id, s, "closed", fmt.Sprintf("caller-%d", i), "session.closed"); err != nil {
				t.Error(err)
			}
		})
	}
	closers.Wait()
	close(stop)
	reconciler.Wait()
	if closes.Load()+releases.Load() != 1 {
		t.Fatalf("closed %d times and released %d times, want one release", closes.Load(), releases.Load())
	}
}

func TestUnmountClosesSessionsTogether(t *testing.T) {
	app, base, _, _ := lifecycleApp(t)
	var active, peak atomic.Int32
	now := time.Now()
	for i := range 2 * unmountWorkers {
		app.reg.put(fmt.Sprintf("br_%d", i), &session{backend: "steel", openedAt: now, lastUsed: now, comp: &historyFakeComp{closeHook: func() error {
			trackPeak(&active, &peak, 100*time.Millisecond)
			return nil
		}}})
	}
	if err := app.OnUnmount(base); err != nil {
		t.Fatal(err)
	}
	if got := peak.Load(); got < 2 || got > unmountWorkers {
		t.Fatalf("%d sessions closed at once, want 2..%d", got, unmountWorkers)
	}
}

func trackPeak(active, peak *atomic.Int32, hold time.Duration) {
	n := active.Add(1)
	for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
	}
	time.Sleep(hold)
	active.Add(-1)
}

func TestReconcilerIsBoundedAndStartsWithTheLongestOverdue(t *testing.T) {
	app, base, _, _ := lifecycleApp(t)
	due := time.Now().Add(-time.Hour)
	const total = cleanupBatch + 10
	for i := range total {
		// Inserted newest first, so insertion order is the wrong order.
		at := due.Add(-time.Duration(i) * time.Minute).UTC().Format(time.RFC3339Nano)
		insertPendingLease(t, base, fmt.Sprintf("lease-%02d", i), at, at)
	}
	var active, peak atomic.Int32
	var mu sync.Mutex
	seen := map[string]int{}
	releaseProviderLease = func(_ *sdk.AppCtx, l providerLease) error {
		trackPeak(&active, &peak, 5*time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		seen[l.ProviderID]++
		return errors.New("provider down")
	}
	app.reconcileProviderCleanup(base)
	if len(seen) != cleanupBatch || seen[fmt.Sprintf("lease-%02d", total-1)] != 1 || seen["lease-00"] != 0 {
		t.Fatalf("first batch was not the longest overdue: %v", seen)
	}
	if got := peak.Load(); got < 2 || got > cleanupWorkers {
		t.Fatalf("%d releases at once, want 2..%d", got, cleanupWorkers)
	}
	app.reconcileProviderCleanup(base)
	for id, count := range seen {
		if count != 1 {
			t.Fatalf("%s retried %d times before its delay", id, count)
		}
	}
	if len(seen) != total {
		t.Fatalf("failing leases starved the rest: %d of %d tried", len(seen), total)
	}
}

func TestCleanupGivesUpOnlyAfterEveryProviderLimit(t *testing.T) {
	app, base, _, _ := lifecycleApp(t)
	now := time.Now().UTC()
	old := now.Add(-cleanupGiveUpAfter - time.Minute).Format(time.RFC3339Nano)
	recent := now.Add(-cleanupGiveUpAfter + time.Hour).Format(time.RFC3339Nano)
	insertPendingLease(t, base, "br_old", "", old)
	insertPendingLease(t, base, "br_recent", "", recent)
	insertPendingLease(t, base, "br_undated", "", "") // Queued before 0.25.
	for _, id := range []string{"br_old", "br_recent", "br_undated"} {
		if err := dbPutSession(base.AppDB(), &ComputerSession{ID: id, Backend: "steel", BackendSessionID: id, Status: "cleanup_pending", OpenedAt: old, UpdatedAt: old, RecordingStatus: "processing"}); err != nil {
			t.Fatal(err)
		}
	}
	calls := map[string]int{}
	var mu sync.Mutex
	releaseProviderLease = func(_ *sdk.AppCtx, l providerLease) error {
		mu.Lock()
		defer mu.Unlock()
		calls[l.SessionID]++
		return errors.New("credentials revoked")
	}
	app.reconcileProviderCleanup(base)
	for id, want := range map[string]string{"br_old": "closed", "br_recent": "cleanup_pending", "br_undated": "cleanup_pending"} {
		row, err := dbGetSessionMetadata(base.AppDB(), id)
		if err != nil || row.Status != want || calls[id] != 1 {
			t.Fatalf("%s: status %+v attempts=%d err=%v, want %s after one last attempt", id, row, calls[id], err, want)
		}
	}
	if lease, err := leaseForSession(base.AppDB(), "br_undated"); err != nil || lease.PendingSince == "" {
		t.Fatalf("undated lease would be retried forever: %+v %v", lease, err)
	}
}

func TestInterruptedRecordingRequestKeepsItsStatus(t *testing.T) {
	previous := newReplayResolver
	t.Cleanup(func() { newReplayResolver = previous })
	recorder := tk.NewEmitRecorder()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithEmitter(recorder))
	put := func(id string) {
		row := &ComputerSession{ID: id, Backend: "steel", BackendSessionID: "p-" + id, Status: "closed", RecordingStatus: "ready", OpenedAt: nowUTC(), UpdatedAt: nowUTC()}
		if err := dbPutSession(ctx.AppDB(), row); err != nil {
			t.Fatal(err)
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	httpError := func(status int) error { return &replay.HTTPError{Provider: "steel", Op: "recording", Status: status} }
	for name, test := range map[string]struct {
		request context.Context
		err     error
		want    string
	}{
		"cancelled": {cancelled, context.Canceled, "ready"},
		"deadline":  {context.Background(), context.DeadlineExceeded, "ready"},
		"network":   {context.Background(), errors.New("connection reset"), "ready"},
		"throttled": {context.Background(), httpError(429), "ready"},
		"outage":    {context.Background(), httpError(503), "ready"},
		"key":       {context.Background(), httpError(401), "ready"},
		"refused":   {context.Background(), httpError(422), "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			put(name)
			newReplayResolver = func(*sdk.AppCtx, string) (replay.Resolver, error) {
				return &fakeReplayResolver{metadataErr: test.err}, nil
			}
			out, err := (&App{}).recordingMetadata(test.request, ctx, name)
			if (err != nil) != (test.request.Err() != nil) {
				t.Fatalf("output %v err %v", out, err)
			}
			row, err := dbGetSessionMetadata(ctx.AppDB(), name)
			if err != nil || row.RecordingStatus != test.want {
				t.Fatalf("saved status %q, want %q (%v)", row.RecordingStatus, test.want, err)
			}
			if err == nil && out != nil && (out["retryable"] == true) != (test.want == "ready") {
				t.Fatalf("output %v", out)
			}
		})
	}
	put("credentials")
	newReplayResolver = func(*sdk.AppCtx, string) (replay.Resolver, error) { return nil, errors.New("platform unavailable") }
	if _, err := (&App{}).recordingMetadata(context.Background(), ctx, "credentials"); err != nil {
		t.Fatal(err)
	}
	if row, _ := dbGetSessionMetadata(ctx.AppDB(), "credentials"); row.RecordingStatus != "ready" {
		t.Fatalf("credential lookup changed the recording to %q", row.RecordingStatus)
	}
}

type countingCredentials struct {
	tk.BasePlatformClient
	calls atomic.Int32
}

func (p *countingCredentials) GetConnectionCredentials(int64) (*sdk.ConnectionCredentials, error) {
	p.calls.Add(1)
	return &sdk.ConnectionCredentials{Fields: map[string]string{"api_key": "key"}}, nil
}

func TestRecordingSegmentsShareOneCredentialLookup(t *testing.T) {
	platform := &countingCredentials{}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithPlatform(platform))
	app := &App{}
	for _, id := range []string{"br_one", "br_two"} {
		if err := dbPutSession(ctx.AppDB(), &ComputerSession{ID: id, Backend: "steel", BackendSessionID: "p-" + id, Status: "closed", RecordingStatus: "ready", OpenedAt: nowUTC(), UpdatedAt: nowUTC()}); err != nil {
			t.Fatal(err)
		}
		if _, err := ctx.AppDB().Exec(`INSERT INTO computer_provider_leases(session_id,backend,provider_id,connection_id,terminal_status) VALUES(?,'steel',?,7,'released')`, id, "p-"+id); err != nil {
			t.Fatal(err)
		}
	}
	platform.calls.Store(0)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, _, err := app.recordingResolver(ctx, "br_one"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := platform.calls.Load(); got != 1 {
		t.Fatalf("8 segments made %d credential lookups, want 1", got)
	}
	if _, _, err := app.recordingResolver(ctx, "br_two"); err != nil || platform.calls.Load() != 2 {
		t.Fatalf("another recording reused the first one's resolver: %d %v", platform.calls.Load(), err)
	}
	// A rejected key is looked up again at once.
	_ = app.recordingError("br_one", &replay.HTTPError{Provider: "steel", Status: 401})
	if _, _, err := app.recordingResolver(ctx, "br_one"); err != nil || platform.calls.Load() != 3 {
		t.Fatalf("revoked credentials stayed cached: %d %v", platform.calls.Load(), err)
	}
}

type streamingResolver struct {
	fakeReplayResolver
	resource func() *replay.Resource
}

func (*streamingResolver) SignResource(_, raw string) (string, error) { return "signed-" + raw, nil }
func (*streamingResolver) Resource(context.Context, string, string) ([]byte, string, error) {
	return nil, "", errors.New("buffered path used")
}
func (r *streamingResolver) OpenResource(context.Context, string, string) (*replay.Resource, error) {
	return r.resource(), nil
}

type chunkReader struct{ chunks chan []byte }

func (c chunkReader) Read(p []byte) (int, error) {
	chunk, ok := <-c.chunks
	if !ok {
		return 0, errors.New("provider connection lost")
	}
	return copy(p, chunk), nil
}
func (chunkReader) Close() error { return nil }

func TestRecordingSegmentIsStreamed(t *testing.T) {
	previous, previousCtx := newReplayResolver, globalCtx
	t.Cleanup(func() { newReplayResolver, globalCtx = previous, previousCtx })
	ctx := tk.NewAppCtx(t, "apteva.yaml")
	globalCtx = ctx
	putRecordingHistory(t, ctx, "br_stream", "steel", time.Now().Add(-time.Minute))
	body := chunkReader{chunks: make(chan []byte)}
	newReplayResolver = func(*sdk.AppCtx, string) (replay.Resolver, error) {
		return &streamingResolver{resource: func() *replay.Resource {
			return &replay.Resource{Reader: body, Closer: body, ContentType: "video/mp2t", Size: 64 << 10}
		}}, nil
	}
	server := httptest.NewServer(http.HandlerFunc((&App{}).handleRecordingAsset))
	defer server.Close()
	first := make(chan error, 1)
	go func() {
		body.chunks <- make([]byte, 32<<10)
		first <- nil
	}()
	response, err := http.Get(server.URL + "/sessions/br_stream/recording/0/asset?token=x")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	// Headers and data arrive while the provider is still sending.
	if n, err := response.Body.Read(make([]byte, 1024)); n == 0 || err != nil || response.ContentLength != 64<<10 {
		t.Fatalf("read %d bytes, length %d, err %v", n, response.ContentLength, err)
	}
	<-first
	close(body.chunks)
	buffer := make([]byte, 64<<10)
	for err == nil {
		_, err = response.Body.Read(buffer)
	}
	if err.Error() == "EOF" {
		t.Fatal("a truncated segment looked complete")
	}
}

func TestBackendErrorsReachTheCallerWithoutCredentials(t *testing.T) {
	app, _, a, _ := lifecycleApp(t)
	secret := "SECRET-KEY"
	useBackend(&cloudFakeComp{open: func(backends.OpenOptions) error {
		return providerhttp.Redact(fmt.Errorf("could not dial %q", "wss://connect.test/?apiKey="+secret), secret)
	}})
	_, err := app.toolBrowserSession(a, map[string]any{"action": "open", "backend": "steel"})
	if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "connect.test") {
		t.Fatalf("error %v", err)
	}
}

var _ api.SessionOpener = (*cloudFakeComp)(nil)
