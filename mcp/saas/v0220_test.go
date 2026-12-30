package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.22.0: metered usage sources. One unit costs 2 cents = 20,000
// micro-units (Catalog price 21).

const unitMicros = int64(20_000)

// meteredStub adds a product app to the Credits stub: rental_totals is the
// metered source; pause, resume and wipe are plan actions.
type meteredStub struct {
	*includedStub
	mu         sync.Mutex
	total      any
	sourceErr  error
	actionErr  map[string]error
	walletErr  error
	actions    []string
	calls      int // calls to Credits
	crashAt    int // panic around this Credits call (1-based)
	crashAfter bool
	onRead     func()
}

type crash struct{}

func (p *meteredStub) CallAppResult(appName, tool string, input map[string]any, out any) error {
	if appName == "phones" && tool == "rental_totals" && p.onRead != nil {
		p.onRead()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if appName == "phones" {
		if tool != "rental_totals" {
			p.actions = append(p.actions, tool)
			return p.actionErr[tool]
		}
		if p.sourceErr != nil {
			return p.sourceErr
		}
		*(out.(*map[string]any)) = map[string]any{"minutes": p.total}
		return nil
	}
	if appName == "credits" {
		if p.walletErr != nil {
			return p.walletErr
		}
		p.calls++
		if p.calls == p.crashAt && !p.crashAfter {
			panic(crash{})
		}
		err := p.includedStub.CallAppResult(appName, tool, input, out)
		if p.calls == p.crashAt {
			panic(crash{})
		}
		return err
	}
	return p.includedStub.CallAppResult(appName, tool, input, out)
}

type recordedEvents struct {
	mu     sync.Mutex
	topics []string
}

func (r *recordedEvents) EmitWithProject(topic, _ string, _ any) {
	r.mu.Lock()
	r.topics = append(r.topics, topic)
	r.mu.Unlock()
}

func (r *recordedEvents) count(topic string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, t := range r.topics {
		if t == topic {
			n++
		}
	}
	return n
}

type meteredEnv struct {
	t      *testing.T
	app    *App
	ctx    *sdk.AppCtx
	db     *sql.DB
	pf     *meteredStub
	clock  *testClock
	acct   *Account
	events *recordedEvents
}

// newMeteredEnv has one active prepaid account; allowance is its included
// minutes (0: none).
func newMeteredEnv(t *testing.T, allowance int64, source map[string]any) *meteredEnv {
	t.Helper()
	pricing = &pricingCache{}
	walletEnsured.Clear()
	clock := useClock(t, time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	pf := &meteredStub{includedStub: newIncludedStub(clock.now), total: 0, actionErr: map[string]error{}}
	ctx, db := newTestCtx(t, pf)
	t.Cleanup(func() { db.Close() })
	e := &meteredEnv{t: t, app: &App{}, ctx: ctx, db: db, pf: pf, clock: clock, events: &recordedEvents{}}
	ctx.SetEmitter(e.events)
	e.plan("phone", allowance)
	add := map[string]any{"plan_key": "phone", "app_name": "phones", "tool_name": "rental_totals", "read_path": "minutes", "metered": true, "meter": "phone:minutes"}
	for k, v := range source {
		add[k] = v
	}
	e.must(e.app.toolPlanUsageSourceAdd(ctx, add))
	for event, tool := range map[string]string{"credit_exhausted": "pause", "credit_grace_ended": "wipe", "credit_restored": "resume"} {
		e.must(e.app.toolPlanActionAdd(ctx, map[string]any{"plan_key": "phone", "event": event, "app_name": "phones", "tool_name": tool, "args": map[string]any{"account": "{{credit.account_id}}"}}))
	}
	created := e.must(e.app.toolAccountCreate(ctx, map[string]any{"owner_email": "p@example.com", "slug": "p-1", "plan_key": "phone"}))
	e.acct = created["account"].(*Account)
	// Creating an account reads its sources, so a new account starts there.
	if s := e.source(); s["charged_total"] != int64(0) {
		t.Fatalf("starting point of a new account=%v", s)
	}
	// The tests begin like an account from before metering: never read.
	if _, err := db.Exec(`DELETE FROM saas_metered_state`); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *meteredEnv) plan(key string, allowance int64) {
	e.t.Helper()
	meta := map[string]any{"credits_unit": "usd", "credit_grace_minutes": 60}
	if allowance > 0 {
		meta["included_usage"] = []any{map[string]any{"source_app": "phones", "meter": "phone:minutes", "amount": allowance, "unit": "minutes"}}
	}
	e.must(e.app.toolPlanUpsert(e.ctx, map[string]any{"key": key, "name": key, "billing_mode": "prepaid", "metadata": meta}))
	e.must(e.app.toolPlanMeterSet(e.ctx, map[string]any{"plan_key": key, "source_app": "phones", "meter": "phone:minutes", "unit_price_id": 21}))
}

func (e *meteredEnv) must(out any, err error) map[string]any {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
	return asMap(e.t, out)
}

// minute moves the clock one minute and runs both workers.
func (e *meteredEnv) minute(total any) error {
	e.t.Helper()
	e.clock.t = e.clock.t.Add(time.Minute)
	e.pf.total = total
	err := e.app.runMeteredUsage(e.ctx)
	return firstErr(err, e.app.runCreditEpisodes(e.ctx))
}

func (e *meteredEnv) ok(total any) {
	e.t.Helper()
	if err := e.minute(total); err != nil {
		e.t.Fatal(err)
	}
}

func (e *meteredEnv) spent(units int64) {
	e.t.Helper()
	if got := 5_000_000 - e.pf.usdAvail; got != units*unitMicros {
		e.t.Fatalf("spent %d micro-units, want %d units = %d", got, units, units*unitMicros)
	}
}

func (e *meteredEnv) source() map[string]any {
	e.t.Helper()
	out := e.must(e.app.toolMeteredUsageGet(e.ctx, map[string]any{"account_id": e.acct.ID}))
	list := out["sources"].([]map[string]any)
	if len(list) != 1 {
		e.t.Fatalf("sources=%v", list)
	}
	return list[0]
}

func (e *meteredEnv) wantActions(want string) {
	e.t.Helper()
	if got := strings.Join(e.pf.actions, ","); got != want {
		e.t.Fatalf("actions=%q, want %q", got, want)
	}
}

func TestV0220_FirstReadingThenGrowthOnce(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	e.ok(1000) // used before SaaS looked: only the starting point
	e.spent(0)
	e.ok(1003)
	e.spent(3)
	e.ok(1003) // same reading twice
	e.ok(1003)
	e.spent(3)
	e.ok("1005.9") // a started unit waits until it is complete
	e.spent(5)
	e.ok(1006)
	e.spent(6)
	out := e.must(e.app.toolMeteredUsageGet(e.ctx, map[string]any{"account_id": e.acct.ID}))
	if n := len(out["charges"].([]*meteredCharge)); n != 3 {
		t.Fatalf("charges=%d, want 3", n)
	}
	if got := asMap(t, asMap(t, out["totals"])["charged"]); got["quantity"] != int64(6) || got["committed"] != 6*unitMicros {
		t.Fatalf("totals=%v", got)
	}
}

// A crash before or after any single call to Credits, and at every save,
// ends in the same balances as a run without a crash.
func TestV0220_CrashAnywhereChargesOnce(t *testing.T) {
	run := func(t *testing.T, e *meteredEnv) (crashed bool) {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(crash); !ok {
					panic(r)
				}
				crashed = true
			}
		}()
		e.clock.t = e.clock.t.Add(time.Minute)
		e.pf.total = 105
		if err := e.app.meterAccount(e.ctx, "proj-test", e.acct); err != nil {
			t.Fatal(err)
		}
		return false
	}
	check := func(t *testing.T, name string, arm func(e *meteredEnv)) bool {
		// 5 units: 3 from the allowance, 2 from the wallet.
		e := newMeteredEnv(t, 3, nil)
		e.ok(100)
		e.pf.calls = 0
		arm(e)
		crashed := run(t, e)
		e.pf.crashAt = 0
		meteredHook = func(string) {}
		if crashed {
			// The dead worker's lease still stands: nobody else goes on yet.
			before := e.pf.usdAvail
			e.ok(105)
			if e.pf.usdAvail != before {
				t.Fatalf("%s: charged under another worker's lease", name)
			}
			e.clock.t = e.clock.t.Add(meteredLeaseTime)
		}
		e.ok(107) // 2 more units arrived meanwhile
		e.ok(107)
		if left := e.pf.available("minutes"); left != 0 || e.pf.usdAvail != 5_000_000-4*unitMicros {
			t.Fatalf("%s: allowance left %d, spent %d micro-units; want 0 and %d", name, left, 5_000_000-e.pf.usdAvail, 4*unitMicros)
		}
		if s := e.source(); s["charged_total"] != int64(107) {
			t.Fatalf("%s: source=%v", name, s)
		}
		var units int64
		if err := e.db.QueryRow(`SELECT SUM(quantity) FROM saas_metered_charges WHERE status='charged'`).Scan(&units); err != nil || units != 7 {
			t.Fatalf("%s: %d units logged (%v), want 7", name, units, err)
		}
		return crashed
	}
	t.Cleanup(func() { meteredHook = func(string) {} })
	for _, point := range []string{"saved", "authorized", "charged"} {
		if !check(t, point, func(*meteredEnv) {
			meteredHook = func(at string) {
				if at == point {
					panic(crash{})
				}
			}
		}) {
			t.Fatalf("point %s was not reached", point)
		}
	}
	calls := 0
	for _, after := range []bool{false, true} {
		for n := 1; ; n++ {
			if !check(t, fmt.Sprintf("call %d after=%v", n, after), func(e *meteredEnv) { e.pf.crashAt, e.pf.crashAfter = n, after }) {
				break
			}
			calls++
		}
	}
	if calls < 12 {
		t.Fatalf("only %d crash points at Credits calls", calls)
	}
}

func TestV0220_TwoWorkers(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	e.ok(0)
	e.clock.t = e.clock.t.Add(time.Minute)
	e.pf.total = 10
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.app.runMeteredUsage(e.ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	e.spent(10)

	// The first worker hangs in the source call past its lease with an old
	// total; a second one charges a newer total meanwhile.
	e.clock.t = e.clock.t.Add(time.Minute)
	first := true
	e.pf.onRead = func() {
		if !first {
			return
		}
		first = false
		e.clock.t = e.clock.t.Add(meteredLeaseTime + time.Minute)
		e.pf.total = 15
		if err := e.app.meterAccount(e.ctx, "proj-test", e.acct); err != nil {
			t.Error(err)
		}
		e.pf.total = 12
	}
	_ = e.app.meterAccount(e.ctx, "proj-test", e.acct)
	e.spent(15)
	e.ok(16)
	e.spent(16)
	if s := e.source(); s["error"] != nil || s["charged_total"] != int64(16) {
		t.Fatalf("source=%v", s)
	}
}

func TestV0220_TotalGoesDown(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	e.ok(100)
	e.ok(110)
	for i := 0; i < 3; i++ {
		if err := e.minute(4); err == nil || !strings.Contains(err.Error(), "went down from 110 to 4") {
			t.Fatalf("err=%v", err)
		}
	}
	e.spent(10)
	if s := e.source(); s["error_code"] != "total_decreased" || s["failure_count"] != int64(3) {
		t.Fatalf("source=%v", s)
	}
	if n := e.events.count("saas.usage.metering_failed"); n != 1 {
		t.Fatalf("alerts=%d, want 1", n)
	}
	e.ok(112) // back above the last charged total
	e.spent(12)
	_ = e.minute(5)
	e.must(e.app.toolMeteredUsageReset(e.ctx, map[string]any{"account_id": e.acct.ID, "app_name": "phones", "tool_name": "rental_totals"}))
	e.ok(5)
	e.ok(6)
	e.spent(13)
}

func TestV0220_SourceFailureCatchesUp(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	e.ok(100)
	e.pf.sourceErr = errors.New("phones is down")
	for i := 0; i < 6; i++ {
		if err := e.minute(nil); err == nil {
			t.Fatal("want an error")
		}
	}
	e.pf.sourceErr = nil
	// Unreadable totals must not count as 0.
	for _, bad := range []any{nil, "", "abc", -1, true} {
		if err := e.minute(bad); err == nil {
			t.Fatalf("total %v was accepted", bad)
		}
	}
	e.spent(0)
	if n := e.events.count("saas.usage.metering_failed"); n != 1 {
		t.Fatalf("alerts=%d, want 1", n)
	}
	e.ok(111)
	e.spent(11)
	if s := e.source(); s["error"] != nil {
		t.Fatalf("source=%v", s)
	}

	// Credits down: nothing is charged, and later everything once.
	e.pf.walletErr = errors.New("credits is down")
	if err := e.minute(113); err == nil {
		t.Fatal("want an error")
	}
	e.pf.walletErr = nil
	e.ok(114)
	e.spent(14)
}

func TestV0220_PartialCreditAndDelayedActions(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	e.pf.usdAvail = 4*unitMicros + 5
	e.ok(0)
	e.ok(10) // pays for 4 of 10
	if e.pf.usdAvail != 5 || e.pf.shortfalls["usd"] != 0 {
		t.Fatalf("left=%d shortfalls=%v", e.pf.usdAvail, e.pf.shortfalls)
	}
	if s := e.source(); s["charged_total"] != int64(4) || s["due_quantity"] != int64(6) {
		t.Fatalf("source=%v", s)
	}
	e.wantActions("pause")
	for i := 0; i < 59; i++ {
		e.ok(10)
	}
	e.wantActions("pause")
	// An unreadable balance postpones the delayed action.
	e.pf.walletErr = errors.New("credits is down")
	_ = e.minute(10)
	_ = e.minute(10)
	e.wantActions("pause")
	e.pf.walletErr = nil
	e.ok(10)
	e.ok(10)
	e.wantActions("pause,wipe")
	if e.events.count("saas.credit.exhausted") != 1 || e.events.count("saas.credit.grace_ended") != 1 {
		t.Fatalf("events=%v", e.events.topics)
	}
	e.pf.usdAvail = 100 * unitMicros
	e.ok(10)
	if e.pf.usdAvail != 94*unitMicros { // the 6 units still due
		t.Fatalf("left=%d", e.pf.usdAvail)
	}
	e.wantActions("pause,wipe,resume")
}

func TestV0220_TopUpDuringDelayCancelsDelayedAction(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	e.pf.usdAvail = 4 * unitMicros
	e.ok(0)
	e.ok(4) // exactly used up
	e.wantActions("pause")
	e.clock.t = e.clock.t.Add(30 * time.Minute)
	topup := func(units int64) {
		e.pf.usdAvail += units * unitMicros
		if err := e.app.handleCreditsTopupPaid(e.ctx, sdk.Event{SourceApp: "credits", ProjectID: "proj-test", Data: map[string]any{
			"subject_type": "saas_account", "subject_id": e.acct.ID, "unit": "usd", "topup_id": e.clock.t.Unix(),
		}}); err != nil {
			t.Fatal(err)
		}
	}
	topup(50)
	e.wantActions("pause,resume") // at once, not at the next minute
	e.clock.t = e.clock.t.Add(2 * time.Hour)
	e.ok(4)
	e.ok(5)
	e.wantActions("pause,resume")

	// A top-up smaller than the usage due starts a new delay.
	e.ok(60) // 55 due, 49 paid
	e.wantActions("pause,resume,pause")
	e.clock.t = e.clock.t.Add(50 * time.Minute)
	e.pf.usdAvail += 2 * unitMicros // no event this time: seen by the worker
	e.ok(60)
	e.wantActions("pause,resume,pause,pause")
	e.clock.t = e.clock.t.Add(30 * time.Minute)
	e.ok(60)
	e.wantActions("pause,resume,pause,pause")
	e.clock.t = e.clock.t.Add(30 * time.Minute)
	e.ok(60)
	e.wantActions("pause,resume,pause,pause,wipe")
}

func TestV0220_FailedCreditActionIsRetried(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	e.pf.usdAvail = 0
	e.pf.actionErr["pause"] = errors.New("phones is busy")
	e.ok(0)
	_ = e.minute(1)
	e.wantActions("pause")
	delete(e.pf.actionErr, "pause")
	e.ok(1)
	e.ok(1)
	e.ok(1)
	e.wantActions("pause,pause")
}

func TestV0220_FinalMinutesAfterRelease(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	e.ok(100)
	e.ok(101)
	// Used until the account was cancelled, between two readings, while the
	// source is down.
	e.must(e.app.toolAccountCancel(e.ctx, map[string]any{"account_id": e.acct.ID, "immediate": true}))
	e.pf.sourceErr = errors.New("phones is down")
	_ = e.minute(nil)
	e.pf.sourceErr = nil
	e.ok(104)
	e.spent(4)
	e.ok(104)
	e.clock.t = e.clock.t.Add(meteredFinalWindow)
	e.ok(105)
	e.spent(5)
	if s := e.source(); s["closed_at"] == nil {
		t.Fatalf("source=%v", s)
	}
	reads := 0
	e.pf.onRead = func() { reads++ }
	e.ok(120)
	e.spent(5)
	if reads != 0 {
		t.Fatal("a closed account is still read")
	}

	// A suspended account is charged up to the release too.
	s := newMeteredEnv(t, 0, nil)
	s.ok(0)
	s.must(s.app.toolAccountSuspend(s.ctx, map[string]any{"account_id": s.acct.ID}))
	s.ok(2)
	s.spent(2)
}

func TestV0220_CountOnly(t *testing.T) {
	e := newMeteredEnv(t, 3, map[string]any{"count_only": true})
	e.pf.usdAvail = 0
	e.ok(10)
	e.ok(12)
	e.ok(15)
	e.ok(15)
	if e.pf.usdAvail != 0 || e.pf.available("minutes") != 3 || len(e.pf.holds) != 0 {
		t.Fatalf("usd=%d minutes=%d holds=%d", e.pf.usdAvail, e.pf.available("minutes"), len(e.pf.holds))
	}
	e.wantActions("")
	out := e.must(e.app.toolMeteredUsageGet(e.ctx, map[string]any{"account_id": e.acct.ID}))
	got := asMap(t, asMap(t, out["totals"])["counted"])
	if got["quantity"] != int64(5) || got["included_quantity"] != int64(3) || got["amount"] != 2*unitMicros || got["committed"] != int64(0) {
		t.Fatalf("counted=%v", got)
	}
	// Going live charges only what comes after; omitted fields are kept.
	e.pf.usdAvail = 5_000_000
	src := e.must(e.app.toolPlanUsageSourceAdd(e.ctx, map[string]any{"plan_key": "phone", "app_name": "phones", "tool_name": "rental_totals", "read_path": "minutes", "count_only": false}))["usage_source"].(*UsageSource)
	if !src.Metered || src.CountOnly || src.Meter != "phone:minutes" || src.MeterSourceApp != "phones" {
		t.Fatalf("source=%+v", src)
	}
	e.ok(20)
	if e.pf.available("minutes") != 0 {
		t.Fatalf("minutes=%d", e.pf.available("minutes"))
	}
	e.spent(2)
}

// Usage while the source was not metered is never charged afterwards.
func TestV0220_UnmeteredTimeIsNotCharged(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	e.ok(100)
	e.ok(101)
	set := func(metered bool) {
		e.must(e.app.toolPlanUsageSourceAdd(e.ctx, map[string]any{"plan_key": "phone", "app_name": "phones", "tool_name": "rental_totals", "read_path": "minutes", "metered": metered, "meter": "phone:minutes"}))
	}
	set(false)
	e.ok(500)
	set(true)
	e.ok(900)
	e.ok(901)
	e.spent(2)
}

// A plan change charges the last minutes on the old plan and goes on from the
// same total on a plan with the same source.
func TestV0220_PlanChange(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	e.plan("phone-plus", 0)
	e.must(e.app.toolPlanUsageSourceAdd(e.ctx, map[string]any{"plan_key": "phone-plus", "app_name": "phones", "tool_name": "rental_totals", "read_path": "minutes", "metered": true, "meter": "phone:minutes"}))
	e.must(e.app.toolPlanUpsert(e.ctx, map[string]any{"key": "plain", "name": "Plain"}))
	e.ok(100)
	move := func(to string) {
		if _, err := e.db.Exec(`INSERT INTO saas_plan_changes (id, project_id, account_id, subscription_id, idempotency_key, request_fingerprint, from_plan_key, target_plan_key, change_kind, effective_mode, proration_policy, status, stage)
			SELECT 'chg-'||?, project_id, id, 0, 'chg-'||?, '', plan_key, ?, 'lateral', 'immediate', 'none', 'applying', 'x' FROM saas_accounts`, to, to, to); err != nil {
			t.Fatal(err)
		}
		if err := e.app.finalizePlanChange(e.ctx, "proj-test", "chg-"+to); err != nil {
			t.Fatal(err)
		}
	}
	e.pf.total = 103
	move("phone-plus")
	e.spent(3)
	e.ok(105)
	e.spent(5)
	e.pf.total = 106
	move("plain")
	e.spent(6)
	e.ok(400)
	move("phone") // starts again from 400
	e.ok(401)
	e.spent(7)
}

func TestV0220_Validation(t *testing.T) {
	e := newMeteredEnv(t, 0, nil)
	base := map[string]any{"plan_key": "phone", "app_name": "x", "tool_name": "y", "metered": true}
	try := func(want string, extra map[string]any) {
		t.Helper()
		args := copyMap(base)
		for k, v := range extra {
			args[k] = v
		}
		if _, err := e.app.toolPlanUsageSourceAdd(e.ctx, args); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err=%v, want %q", err, want)
		}
	}
	try("needs meter", nil)
	try("not found on this plan", map[string]any{"meter": "nope"})
	try("count_only needs metered", map[string]any{"metered": false, "count_only": true})
	e.must(e.app.toolPlanUpsert(e.ctx, map[string]any{"key": "nowallet", "name": "No wallet"}))
	try("wallet", map[string]any{"plan_key": "nowallet", "meter": "m"})
	if _, err := e.app.toolPlanActionAdd(e.ctx, map[string]any{"plan_key": "nowallet", "event": "credit_grace_ended", "app_name": "a", "tool_name": "b"}); err == nil {
		t.Fatal("a delayed action without a delay was accepted")
	}
	for _, bad := range []any{0, -5, 1.5, "soon"} {
		if _, err := e.app.toolPlanUpsert(e.ctx, map[string]any{"key": "bad", "name": "Bad", "metadata": map[string]any{"credit_grace_minutes": bad}}); err == nil {
			t.Fatalf("credit_grace_minutes %v was accepted", bad)
		}
	}
}
