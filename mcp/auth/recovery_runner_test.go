package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// countingMessaging records every send_message call. gate, when set, holds
// each send until it is closed; fail makes every send return an error.
type countingMessaging struct {
	tk.BasePlatformClient
	mu     sync.Mutex
	sent   []string
	fail   bool
	failed int
	gate   chan struct{}
	calls  chan string
}

func (m *countingMessaging) CallAppResult(app, tool string, input map[string]any, out any) error {
	m.mu.Lock()
	gate, fail := m.gate, m.fail
	m.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if fail {
		m.mu.Lock()
		m.failed++
		m.mu.Unlock()
		return errors.New("provider down")
	}
	to, _ := input["to"].(string)
	m.mu.Lock()
	m.sent = append(m.sent, to)
	m.mu.Unlock()
	if m.calls != nil {
		m.calls <- to
	}
	raw, _ := json.Marshal(map[string]any{"status": "sent"})
	return json.Unmarshal(raw, out)
}

func (m *countingMessaging) count(to string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, s := range m.sent {
		if s == to {
			n++
		}
	}
	return n
}

// newRunnerApp mounts the immediate-delivery runner on an install with a
// sender configured, one public client and one unverified user per email.
func newRunnerApp(t *testing.T, platform *countingMessaging, emails ...string) (*App, *sdk.AppCtx, string, *Organization) {
	t.Helper()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("test-proj"), tk.WithPlatform(platform), tk.WithConfig(map[string]string{
		"email_verification_required": "true", "app_url": "http://localhost:8080", "from_email": "noreply@example.test",
	}))
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = nil })
	oid, err := dbCreateOrg(ctx.AppDB(), "test-proj", "default", "Default", "#94a3b8")
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureSigningKey(ctx.AppDB(), "test-proj", oid); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	out, err := app.toolClientsCreate(ctx, map[string]any{
		"organization_slug": "default", "name": "web", "type": "spa",
		"redirect_uris": []any{"http://localhost:3000/callback"},
	})
	if err != nil {
		t.Fatal(err)
	}
	clientID := out.(map[string]any)["client"].(Client).ClientID
	for _, email := range emails {
		if _, err := dbCreateUser(ctx.AppDB(), "test-proj", oid, email, "", "User", emailPending, "{}"); err != nil {
			t.Fatal(err)
		}
	}
	org, err := dbGetOrgByID(ctx.AppDB(), "test-proj", oid)
	if err != nil {
		t.Fatal(err)
	}
	app.recovery.start(ctx, app.deliverRecoveryJobs)
	t.Cleanup(app.recovery.stop)
	return app, ctx, clientID, org
}

func resend(app *App, clientID, email string) (int, string) {
	rec := callJSON(app.handleEmailVerificationResend, http.MethodPost, "/email/verification/resend", map[string]any{
		"client_id": clientID, "email": email,
	})
	return rec.Code, rec.Body.String()
}

func queuedJob(t *testing.T, ctx *sdk.AppCtx) (attempts int, nextAttempt int64, ok bool) {
	t.Helper()
	err := ctx.AppDB().QueryRow(`SELECT attempts,next_attempt FROM auth_recovery_jobs`).Scan(&attempts, &nextAttempt)
	if err != nil {
		return 0, 0, false
	}
	return attempts, nextAttempt, true
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after 1s waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestVerificationResendDeliversWithoutWorkerTick(t *testing.T) {
	platform := &countingMessaging{calls: make(chan string, 4)}
	app, _, clientID, _ := newRunnerApp(t, platform, "new@example.test")
	start := time.Now()
	if code, body := resend(app, clientID, "new@example.test"); code != http.StatusAccepted {
		t.Fatalf("resend = %d %s", code, body)
	}
	select {
	case to := <-platform.calls:
		if to != "new@example.test" {
			t.Fatalf("sent to %s", to)
		}
	case <-time.After(time.Second):
		t.Fatal("no send_message within 1s of the request")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("delivery took %s", elapsed)
	}
}

func TestPasswordResetRequestDeliversWithoutWorkerTick(t *testing.T) {
	platform := &countingMessaging{calls: make(chan string, 4)}
	app, _, clientID, _ := newRunnerApp(t, platform, "reset@example.test")
	rec := callJSON(app.handlePasswordResetRequest, http.MethodPost, "/password/reset/request", map[string]any{
		"client_id": clientID, "email": "reset@example.test",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("reset request = %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-platform.calls:
	case <-time.After(time.Second):
		t.Fatal("no send_message within 1s of the reset request")
	}
}

func TestUnknownEmailWakesRunnerSendsNothingAndRepliesTheSame(t *testing.T) {
	platform := &countingMessaging{}
	app, ctx, clientID, _ := newRunnerApp(t, platform, "known@example.test")
	before := app.recovery.wakes.Load()
	unknownCode, unknownBody := resend(app, clientID, "nobody@example.test")
	if app.recovery.wakes.Load() != before+1 {
		t.Fatal("unknown email did not signal the runner")
	}
	knownCode, knownBody := resend(app, clientID, "known@example.test")
	if unknownCode != knownCode || unknownBody != knownBody {
		t.Fatalf("replies differ: unknown %d %q, known %d %q", unknownCode, unknownBody, knownCode, knownBody)
	}
	waitFor(t, "the known address to be sent", func() bool { return platform.count("known@example.test") == 1 })
	// Give a stray run time to show up, then confirm the unknown address got nothing.
	if err := app.deliverRecoveryJobs(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if n := platform.count("nobody@example.test"); n != 0 {
		t.Fatalf("unknown address received %d emails", n)
	}
}

func TestConcurrentResendsSendOneEmail(t *testing.T) {
	gate := make(chan struct{})
	platform := &countingMessaging{gate: gate}
	app, _, clientID, _ := newRunnerApp(t, platform, "burst@example.test")
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, body := resend(app, clientID, "burst@example.test"); code != http.StatusAccepted {
				t.Errorf("resend = %d %s", code, body)
			}
		}()
	}
	// The first send is held at the provider until every request has
	// replied, so all ten see the same pending job.
	wg.Wait()
	close(gate)
	waitFor(t, "the burst email", func() bool { return platform.count("burst@example.test") >= 1 })
	time.Sleep(50 * time.Millisecond)
	if n := platform.count("burst@example.test"); n != 1 {
		t.Fatalf("10 concurrent resends sent %d emails, want 1", n)
	}
}

func TestFailedImmediateDeliveryIsRetriedByWorker(t *testing.T) {
	platform := &countingMessaging{fail: true}
	app, ctx, clientID, _ := newRunnerApp(t, platform, "retry@example.test")
	start := time.Now()
	if code, body := resend(app, clientID, "retry@example.test"); code != http.StatusAccepted {
		t.Fatalf("resend = %d %s", code, body)
	}
	waitFor(t, "the failed send", func() bool {
		platform.mu.Lock()
		defer platform.mu.Unlock()
		return platform.failed == 1
	})
	// Let the immediate run finish before simulating the worker tick.
	app.recovery.stop()
	attempts, next, ok := queuedJob(t, ctx)
	if !ok || attempts != 1 {
		t.Fatalf("after a failed send: queued=%v attempts=%d, want 1", ok, attempts)
	}
	if want := start.Add(recoveryRetryDelay).Unix(); next < want-2 || next > want+2 {
		t.Fatalf("next_attempt=%d, want about %d", next, want)
	}
	// The scheduled worker retries once the delay has passed.
	platform.mu.Lock()
	platform.fail = false
	platform.mu.Unlock()
	if _, err := ctx.AppDB().Exec(`UPDATE auth_recovery_jobs SET next_attempt=?`, time.Now().Add(-time.Second).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := app.deliverRecoveryJobs(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if n := platform.count("retry@example.test"); n != 1 {
		t.Fatalf("worker retry sent %d emails", n)
	}
	if _, _, ok := queuedJob(t, ctx); ok {
		t.Fatal("delivered job is still queued")
	}
}

func TestExhaustedJobDoesNotBlockNewRequest(t *testing.T) {
	platform := &countingMessaging{}
	app, ctx, clientID, org := newRunnerApp(t, platform, "stuck@example.test")
	app.recovery.stop() // drive delivery by hand
	client, err := dbGetClientByClientID(ctx.AppDB(), "test-proj", clientID)
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueRecovery(ctx, "test-proj", org, client, "stuck@example.test", "verify_email", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.AppDB().Exec(`UPDATE auth_recovery_jobs SET attempts=?,next_attempt=?`, maxRecoveryAttempts, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := enqueueRecovery(ctx, "test-proj", org, client, "stuck@example.test", "verify_email", ""); err != nil {
		t.Fatal(err)
	}
	attempts, next, ok := queuedJob(t, ctx)
	if !ok || attempts != 0 || next > time.Now().Unix() {
		t.Fatalf("exhausted job not reset: ok=%v attempts=%d next=%d", ok, attempts, next)
	}
	// A job that still has attempts left keeps its retry schedule.
	if _, err := ctx.AppDB().Exec(`UPDATE auth_recovery_jobs SET attempts=2,next_attempt=?`, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := enqueueRecovery(ctx, "test-proj", org, client, "stuck@example.test", "verify_email", ""); err != nil {
		t.Fatal(err)
	}
	if attempts, next, _ = queuedJob(t, ctx); attempts != 2 || next <= time.Now().Unix() {
		t.Fatalf("pending job changed: attempts=%d next=%d", attempts, next)
	}
}

// TestImmediateRunAndWorkerOverlap runs the immediate runner and several
// scheduled-worker runs at once; under -race every user gets one email.
func TestImmediateRunAndWorkerOverlap(t *testing.T) {
	const users = 30
	emails := make([]string, users)
	for i := range emails {
		emails[i] = fmt.Sprintf("u%02d@example.test", i)
	}
	platform := &countingMessaging{}
	app, ctx, clientID, _ := newRunnerApp(t, platform, emails...)
	var wg sync.WaitGroup
	for _, email := range emails {
		wg.Add(1)
		go func(email string) {
			defer wg.Done()
			if code, body := resend(app, clientID, email); code != http.StatusAccepted {
				t.Errorf("resend %s = %d %s", email, code, body)
			}
		}(email)
	}
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				if err := app.deliverRecoveryJobs(context.Background(), ctx); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	app.recovery.wake()
	waitFor(t, "every user to be sent", func() bool {
		for _, e := range emails {
			if platform.count(e) == 0 {
				return false
			}
		}
		return true
	})
	if err := app.deliverRecoveryJobs(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	for _, e := range emails {
		if n := platform.count(e); n != 1 {
			t.Errorf("%s received %d emails", e, n)
		}
	}
}
