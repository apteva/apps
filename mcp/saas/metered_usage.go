package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.22.0 -- metered usage sources.
//
// A usage source marked metered reports a running total per account (e.g.
// minutes rented since the account exists). Every minute SaaS charges the new
// total minus the last charged total through the same authorize and settle
// code as saas_usage_authorize / saas_usage_settle: included usage first,
// then the wallet at the plan meter's unit price.
//
// Exactly once. A charge is first saved as a pending row (from, to, quantity
// and a fixed request id), then made in Credits, then marked charged in the
// transaction that saves the new total. A crash at any point leaves the
// pending row, and the next run finishes that same charge before it reads the
// source again: Credits returns the same hold for the same request id, and a
// repeated commit replays. A lease per account and source keeps two workers
// apart; should it expire under a slow worker, the request id still does.
//
// Partial credit. Only the units the account can pay for are charged and the
// total moves on by exactly those, so the rest stays due until a top-up.

const (
	meteredLeaseTime = 10 * time.Minute
	// meteredFailureAlert is the number of failed readings in a row after
	// which saas.usage.metering_failed is emitted.
	meteredFailureAlert = 5
	// A cancelled account is read for this long, so usage up to the release of
	// its resources is charged. A source that cannot be read gets a day.
	meteredFinalWindow     = time.Hour
	meteredFinalMaxWindow  = 24 * time.Hour
	meteredUnlimited       = int64(math.MaxInt64 / 4)
	meteredChargesMaxLimit = 500

	meteredErrSource    = "source_failed"
	meteredErrDecreased = "total_decreased"
	meteredErrPrice     = "no_unit_price"
	meteredErrCharge    = "charge_failed"
	meteredErrRefused   = "refused"
)

type meteredError struct{ Code, Msg string }

func (e *meteredError) Error() string { return e.Msg }

func meteredErrf(code, format string, args ...any) *meteredError {
	return &meteredError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// ─── Configuration ───────────────────────────────────────────────────

type meteredLink struct {
	Metered   bool
	CountOnly bool
	SourceApp string
	Meter     string
}

// meteredLinkFrom reads and checks the metered fields of
// saas_plan_usage_source_add. Omitted fields keep their stored value, so
// changing a read_path never silently stops the charging.
func (a *App) meteredLinkFrom(ctx *sdk.AppCtx, pid string, args map[string]any) (meteredLink, error) {
	var link meteredLink
	planKey, err := normalizeKey(strArg(args, "plan_key"))
	if err != nil {
		return link, err
	}
	app := strArg(args, "app_name")
	existing, err := dbUsageSourceGet(ctx.AppDB(), pid, planKey, app, strArg(args, "tool_name"))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return link, err
	}
	if err == nil {
		link = meteredLink{Metered: existing.Metered, CountOnly: existing.CountOnly, SourceApp: existing.MeterSourceApp, Meter: existing.Meter}
	}
	link.Metered = boolArgDefault(args, "metered", link.Metered)
	link.CountOnly = boolArgDefault(args, "count_only", link.CountOnly)
	link.Meter = firstNonEmpty(strings.TrimSpace(strArg(args, "meter")), link.Meter)
	link.SourceApp = firstNonEmpty(strings.TrimSpace(strArg(args, "meter_source_app")), link.SourceApp, app)
	if !link.Metered {
		if boolArg(args, "count_only") {
			return link, errors.New("count_only needs metered: true")
		}
		return meteredLink{}, nil
	}
	if link.Meter == "" {
		return link, errors.New("a metered source needs meter: a meter of the plan (saas_plan_meter_set)")
	}
	plan, err := dbPlanGet(ctx.AppDB(), pid, planKey)
	if err != nil || plan == nil {
		return link, firstErr(err, errors.New("plan not found"))
	}
	if !planHasWallet(plan) {
		return link, errors.New("a metered source needs a plan with a wallet: prepaid, or metadata.credits_unit")
	}
	meter, err := a.resolveMeter(ctx, pid, planKey, link.SourceApp, link.Meter)
	if err != nil {
		return link, err
	}
	if err := meteredPriceError(meter); err != nil {
		return link, fmt.Errorf("meter %s/%s: %w", link.SourceApp, link.Meter, err)
	}
	return link, nil
}

// meteredPriceError refuses meters that a plain quantity cannot be charged on.
func meteredPriceError(m *resolvedMeter) error {
	switch {
	case m == nil:
		return errors.New("not found on this plan; add it with saas_plan_meter_set")
	case m.Unit == nil:
		return errors.New("needs a unit_price_id")
	case m.Input != nil || m.Output != nil || m.CachedInput != nil || m.PerRequest != nil:
		return errors.New("must only have a unit_price_id: a metered source has no tokens or requests")
	}
	return nil
}

// meteredTotal reads the running total. Unlike a gauge it is strict: a
// missing or unreadable value must never look like 0.
func meteredTotal(cfg usageSourceConfig, body map[string]any) (int64, error) {
	path := cfg.QuantityPath
	if path == "" {
		if raw, ok := body["usage"].([]any); ok {
			for _, entry := range raw {
				m := mapFromAny(entry)
				if (cfg.FeatureKey == "" && len(raw) == 1) || (cfg.FeatureKey != "" && strArg(m, "feature_key") == cfg.FeatureKey) {
					return strictTotal(m["quantity"])
				}
			}
			return 0, errors.New("usage list has no single total; set feature_key or read_path")
		}
		path = "quantity"
	}
	v, ok := valueAtPath(body, path)
	if !ok {
		return 0, fmt.Errorf("usage source read_path %q not found", path)
	}
	return strictTotal(v)
}

func strictTotal(v any) (int64, error) {
	bad := fmt.Errorf("total %v is not a non-negative number", v)
	switch t := v.(type) {
	case int:
		v = int64(t)
	case json.Number:
		v = t.String()
	}
	if n, ok := v.(int64); ok {
		if n < 0 {
			return 0, bad
		}
		return n, nil
	}
	f, ok := v.(float64)
	if s, isStr := v.(string); isStr {
		s = strings.TrimSpace(s)
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n >= 0 {
			return n, nil
		}
		var err error
		f, err = strconv.ParseFloat(s, 64)
		ok = err == nil
	}
	if !ok || math.IsNaN(f) || f < 0 || f >= 1<<53 {
		return 0, bad
	}
	// A part of a unit is charged once the unit is complete.
	return int64(math.Floor(f)), nil
}

// ─── State ───────────────────────────────────────────────────────────

type meteredState struct {
	ID            string
	ConfigSig     string
	LastTotal     sql.NullInt64
	ObservedTotal sql.NullInt64
	ObservedAt    string
	NeedsBaseline bool
	Seq           int64
	CountPeriod   string
	CountLeft     int64
	ErrorCode     string
	Error         string
	FailureCount  int64
	InactiveSince string
	ClosedAt      string
	AppName       string
	ToolName      string
	SourceApp     string
	Meter         string
}

const meteredStateColumns = `id, config_sig, last_total, observed_total, observed_at, needs_baseline, seq, count_period, count_left,
	error_code, error, failure_count, inactive_since, closed_at, app_name, tool_name, meter_source_app, meter`

func scanMeteredState(r rowScanner) (*meteredState, error) {
	var s meteredState
	err := r.Scan(&s.ID, &s.ConfigSig, &s.LastTotal, &s.ObservedTotal, &s.ObservedAt, &s.NeedsBaseline, &s.Seq, &s.CountPeriod, &s.CountLeft,
		&s.ErrorCode, &s.Error, &s.FailureCount, &s.InactiveSince, &s.ClosedAt, &s.AppName, &s.ToolName, &s.SourceApp, &s.Meter)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func meteredTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// meteredSig identifies how the total is read. Totals read differently
// cannot be compared, so a change starts from a new reading.
func meteredSig(cfg usageSourceConfig) string { return jsonOrEmpty(cfg, "{}") }

func dbMeteredStateGet(db *sql.DB, id string) (*meteredState, error) {
	return scanMeteredState(db.QueryRow(`SELECT `+meteredStateColumns+` FROM saas_metered_state WHERE id=?`, id))
}

// dbMeteredLease claims an account's source for one worker; nil when another
// worker has it.
func dbMeteredLease(db *sql.DB, pid, accountID string, src UsageSource, owner string, now time.Time) (*meteredState, error) {
	key := []any{pid, accountID, src.AppName, src.ToolName, src.MeterSourceApp, src.Meter}
	if _, err := db.Exec(`INSERT OR IGNORE INTO saas_metered_state (id, project_id, account_id, app_name, tool_name, meter_source_app, meter)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, append([]any{newID("mtr")}, key...)...); err != nil {
		return nil, err
	}
	res, err := db.Exec(`UPDATE saas_metered_state SET lease_owner=?, lease_until=?
		WHERE project_id=? AND account_id=? AND app_name=? AND tool_name=? AND meter_source_app=? AND meter=? AND lease_until<=?`,
		append(append([]any{owner, meteredTime(now.Add(meteredLeaseTime))}, key...), meteredTime(now))...)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil
	}
	return scanMeteredState(db.QueryRow(`SELECT `+meteredStateColumns+` FROM saas_metered_state
		WHERE project_id=? AND account_id=? AND app_name=? AND tool_name=? AND meter_source_app=? AND meter=?`, key...))
}

func dbMeteredUnlease(db *sql.DB, id, owner string) {
	_, _ = db.Exec(`UPDATE saas_metered_state SET lease_owner='', lease_until='' WHERE id=? AND lease_owner=?`, id, owner)
}

type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// dbMeteredForgetUnlinked makes accounts on a plan start from a new reading
// for sources the plan does not meter (accountID limits it to one account).
// Usage SaaS was not metering is never charged when metering comes back.
func dbMeteredForgetUnlinked(db sqlExecer, pid, planKey, accountID string) error {
	_, err := db.Exec(`UPDATE saas_metered_state SET needs_baseline=1, updated_at=CURRENT_TIMESTAMP
		WHERE project_id=? AND needs_baseline=0 AND (?='' OR account_id=?)
		  AND account_id IN (SELECT id FROM saas_accounts WHERE project_id=? AND plan_key=?)
		  AND NOT EXISTS (SELECT 1 FROM saas_usage_sources s WHERE s.project_id=saas_metered_state.project_id AND s.plan_key=? AND s.metered=1
		    AND s.app_name=saas_metered_state.app_name AND s.tool_name=saas_metered_state.tool_name
		    AND s.meter_source_app=saas_metered_state.meter_source_app AND s.meter=saas_metered_state.meter)`,
		pid, accountID, accountID, pid, planKey, planKey)
	return err
}

type meteredCharge struct {
	ID           int64  `json:"id"`
	StateID      string `json:"-"`
	Seq          int64  `json:"-"`
	Status       string `json:"status"`
	PlanKey      string `json:"plan_key"`
	SourceApp    string `json:"meter_source_app"`
	Meter        string `json:"meter"`
	FromTotal    int64  `json:"from_total"`
	ToTotal      int64  `json:"to_total"`
	Quantity     int64  `json:"quantity"`
	Included     int64  `json:"included_quantity"`
	Amount       int64  `json:"amount"`
	Committed    int64  `json:"committed"`
	Shortfall    int64  `json:"shortfall,omitempty"`
	AdmissionRef string `json:"-"`
	CreatedAt    string `json:"created_at"`
	SettledAt    string `json:"settled_at,omitempty"`
}

const meteredChargeColumns = `id, state_id, seq, status, plan_key, meter_source_app, meter, from_total, to_total, quantity, included_quantity,
	amount, committed, shortfall, admission_ref, created_at, settled_at`

func scanMeteredCharge(r rowScanner) (*meteredCharge, error) {
	var c meteredCharge
	err := r.Scan(&c.ID, &c.StateID, &c.Seq, &c.Status, &c.PlanKey, &c.SourceApp, &c.Meter, &c.FromTotal, &c.ToTotal, &c.Quantity, &c.Included,
		&c.Amount, &c.Committed, &c.Shortfall, &c.AdmissionRef, &c.CreatedAt, &c.SettledAt)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func dbMeteredPending(db *sql.DB, stateID string) (*meteredCharge, error) {
	c, err := scanMeteredCharge(db.QueryRow(`SELECT `+meteredChargeColumns+` FROM saas_metered_charges WHERE state_id=? AND status='pending'`, stateID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

var errMeteredLeaseLost = errors.New("another worker took over this account's usage source")

// dbMeteredChargeBegin saves a charge before it is made. The state must be
// exactly as this worker read it, and still leased to it.
func dbMeteredChargeBegin(db *sql.DB, pid, accountID, planKey, owner string, st *meteredState, quantity int64, now time.Time) (*meteredCharge, error) {
	return dbMeteredChargeInsert(db, pid, accountID, planKey, owner, st, &meteredCharge{
		Status: "pending", Quantity: quantity, ToTotal: st.LastTotal.Int64 + quantity, CreatedAt: meteredTime(now),
	})
}

func dbMeteredChargeInsert(db *sql.DB, pid, accountID, planKey, owner string, st *meteredState, c *meteredCharge) (*meteredCharge, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	last := st.LastTotal.Int64
	if c.Status == "counted" {
		last = c.ToTotal
	}
	res, err := tx.Exec(`UPDATE saas_metered_state SET seq=seq+1, last_total=?, count_period=?, count_left=?, updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND lease_owner=? AND seq=? AND last_total=?`, last, st.CountPeriod, st.CountLeft, st.ID, owner, st.Seq, st.LastTotal.Int64)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, errMeteredLeaseLost
	}
	res, err = tx.Exec(`INSERT INTO saas_metered_charges
		(project_id, account_id, state_id, seq, status, plan_key, meter_source_app, meter, from_total, to_total, quantity, included_quantity, amount, created_at, settled_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		pid, accountID, st.ID, st.Seq+1, c.Status, planKey, st.SourceApp, st.Meter, st.LastTotal.Int64, c.ToTotal, c.Quantity, c.Included, c.Amount, c.CreatedAt, c.SettledAt)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return scanMeteredCharge(db.QueryRow(`SELECT `+meteredChargeColumns+` FROM saas_metered_charges WHERE id=?`, id))
}

// dbMeteredChargeFinish saves the charge and the new total together.
func dbMeteredChargeFinish(db *sql.DB, c *meteredCharge) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE saas_metered_charges SET status='charged', included_quantity=?, amount=?, committed=?, shortfall=?, settled_at=?
		WHERE id=? AND status='pending'`, c.Included, c.Amount, c.Committed, c.Shortfall, c.SettledAt, c.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if _, err := tx.Exec(`UPDATE saas_metered_state SET last_total=?, updated_at=CURRENT_TIMESTAMP WHERE id=?`, c.ToTotal, c.StateID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ─── Charging ────────────────────────────────────────────────────────

// meteredHook lets tests stop a worker at a named point, like a crash.
var meteredHook = func(point string) {}

func (a *App) runMeteredUsage(ctx *sdk.AppCtx) error {
	pid := projectID(ctx, nil)
	if pid == "" {
		return nil
	}
	ids, err := dbMeteredAccounts(ctx.AppDB(), pid)
	if err != nil {
		return err
	}
	jobs := make(chan string)
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	var first error
	for i := 0; i < min(defaultUsageConcurrency, len(ids)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range jobs {
				acct, err := dbAccountGet(ctx.AppDB(), pid, id)
				if err == nil && acct != nil {
					err = a.meterAccount(ctx, pid, acct)
				}
				if err != nil {
					mu.Lock()
					failed++
					first = firstErr(first, fmt.Errorf("%s: %w", id, err))
					mu.Unlock()
				}
			}
		}()
	}
	for _, id := range ids {
		jobs <- id
	}
	close(jobs)
	wg.Wait()
	if failed > 0 {
		return fmt.Errorf("metered usage failed for %d account(s), first: %w", failed, first)
	}
	return nil
}

// dbMeteredAccounts lists active and past-due accounts on plans with a
// metered source, plus accounts that left those states and still have usage
// to be read.
func dbMeteredAccounts(db *sql.DB, pid string) ([]string, error) {
	rows, err := db.Query(`SELECT a.id FROM saas_accounts a
		WHERE a.project_id=?
		  AND EXISTS (SELECT 1 FROM saas_usage_sources s WHERE s.project_id=a.project_id AND s.plan_key=a.plan_key AND s.metered=1)
		  AND (a.status IN (?, ?)
		       OR EXISTS (SELECT 1 FROM saas_metered_state m WHERE m.project_id=a.project_id AND m.account_id=a.id AND m.closed_at=''))
		ORDER BY a.created_at, a.id`, pid, StatusActive, StatusPastDue)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// meterAccount charges every metered source of the account's plan.
func (a *App) meterAccount(ctx *sdk.AppCtx, pid string, acct *Account) error {
	sources, err := dbUsageSources(ctx.AppDB(), pid, acct.PlanKey)
	if err != nil {
		return err
	}
	timeout := time.Duration(configInt(ctx, "usage_sync_timeout_seconds", int(defaultUsageTimeout/time.Second))) * time.Second
	var first error
	records := 0
	for _, src := range sources {
		if !src.Metered {
			continue
		}
		n, err := a.syncMeteredSource(ctx, pid, acct, src, timeout)
		records += n
		first = firstErr(first, err)
	}
	if records > 0 {
		first = firstErr(first, a.evaluateQuotaTransitions(ctx, pid, acct))
	}
	return first
}

// syncMeteredSource reads one metered source and charges its growth. It
// returns the number of gauges it stored.
func (a *App) syncMeteredSource(ctx *sdk.AppCtx, pid string, acct *Account, src UsageSource, timeout time.Duration) (int, error) {
	db := ctx.AppDB()
	now := includedNow()
	owner := newID("own")
	st, err := dbMeteredLease(db, pid, acct.ID, src, owner, now)
	if err != nil || st == nil {
		return 0, err
	}
	if st, err = dbMeteredActivity(db, acct, st, now); err != nil || (st.ClosedAt != "" && acct.Status == StatusCancelled) {
		dbMeteredUnlease(db, st.ID, owner)
		return 0, err
	}
	run := &meteredRun{app: a, ctx: ctx, pid: pid, acct: acct, src: src, st: st, owner: owner, now: now}
	err = run.sync(timeout)
	run.finish(err)
	dbMeteredUnlease(db, st.ID, owner)
	// Plan actions can be slow, so they run after the lease is released.
	for _, id := range run.episodes {
		if actErr := a.advanceCreditEpisode(ctx, id); actErr != nil {
			ctx.Logger().Warn("credit actions failed; they are retried", "account_id", acct.ID, "err", actErr)
		}
	}
	return run.records, err
}

// dbMeteredActivity tracks since when a cancelled account is only read for
// its final usage; any other status reopens it.
func dbMeteredActivity(db *sql.DB, acct *Account, st *meteredState, now time.Time) (*meteredState, error) {
	since, closed := st.InactiveSince, st.ClosedAt
	if acct.Status != StatusCancelled {
		since, closed = "", ""
	} else if since == "" {
		since = meteredTime(now)
	}
	if since == st.InactiveSince && closed == st.ClosedAt {
		return st, nil
	}
	if _, err := db.Exec(`UPDATE saas_metered_state SET inactive_since=?, closed_at=? WHERE id=?`, since, closed, st.ID); err != nil {
		return st, err
	}
	st.InactiveSince, st.ClosedAt = since, closed
	return st, nil
}

type meteredRun struct {
	app      *App
	ctx      *sdk.AppCtx
	pid      string
	acct     *Account
	src      UsageSource
	st       *meteredState
	owner    string
	now      time.Time
	records  int
	episodes []string // credit episodes to act on
}

func (r *meteredRun) sync(timeout time.Duration) error {
	a, db := r.app, r.ctx.AppDB()
	// Finish what an earlier run started before looking at new usage.
	pending, err := dbMeteredPending(db, r.st.ID)
	if err != nil {
		return err
	}
	if pending != nil {
		if err := r.charge(pending, true); err != nil {
			return err
		}
		if r.st, err = dbMeteredStateGet(db, r.st.ID); err != nil {
			return err
		}
	}

	cfg := parseUsageSourceConfig(r.src.Metadata)
	body, err := callUsageSource(r.ctx, r.pid, r.acct, r.src, cfg, timeout)
	var total int64
	if err == nil {
		total, err = meteredTotal(cfg, body)
	}
	if err != nil {
		_ = dbUsageSourceFailure(db, r.pid, r.acct.ID, r.src.ID, err.Error())
		return meteredErrf(meteredErrSource, "%s.%s: %v", r.src.AppName, r.src.ToolName, err)
	}
	r.storeGauges(cfg, body)
	if _, err := db.Exec(`UPDATE saas_metered_state SET observed_total=?, observed_at=? WHERE id=?`, total, meteredTime(r.now), r.st.ID); err != nil {
		return err
	}
	r.st.ObservedTotal, r.st.ObservedAt = sql.NullInt64{Int64: total, Valid: true}, meteredTime(r.now)

	if !r.st.LastTotal.Valid || r.st.NeedsBaseline || r.st.ConfigSig != meteredSig(cfg) {
		if _, err := db.Exec(`UPDATE saas_metered_state SET last_total=?, config_sig=?, needs_baseline=0, updated_at=CURRENT_TIMESTAMP WHERE id=? AND lease_owner=?`,
			total, meteredSig(cfg), r.st.ID, r.owner); err != nil {
			return err
		}
		_ = recordEvent(db, r.pid, r.acct.ID, "metered_usage.started", "saas", r.payload(map[string]any{"total": total}))
		return nil
	}
	last := r.st.LastTotal.Int64
	if total < last {
		return meteredErrf(meteredErrDecreased, "%s.%s total went down from %d to %d; nothing is charged until it is above %d again or saas_metered_usage_reset accepts it as a new starting point",
			r.src.AppName, r.src.ToolName, last, total, last)
	}

	snap, err := a.accountSnapshotFor(r.ctx, r.pid, r.acct.ID)
	if err != nil || snap == nil {
		return firstErr(err, errors.New("account not found"))
	}
	var meter *resolvedMeter
	if snap.Wallet {
		if meter, err = a.resolveAccountMeter(r.ctx, r.pid, snap, r.src.MeterSourceApp, r.src.Meter); err != nil {
			return meteredErrf(meteredErrCharge, "%v", err)
		}
	}
	if err := meteredPriceError(meter); err != nil {
		return meteredErrf(meteredErrPrice, "meter %s/%s: %v", r.src.MeterSourceApp, r.src.Meter, err)
	}
	delta := total - last
	if r.src.CountOnly {
		return r.count(snap, meter, delta)
	}

	episode, err := dbOpenCreditEpisode(db, r.pid, r.acct.ID)
	if err != nil {
		return err
	}
	if delta == 0 && episode == nil {
		return nil
	}
	capacity, err := a.meteredCapacityFor(r.ctx, r.pid, snap, r.src.MeterSourceApp, r.src.Meter, meter, delta)
	if err != nil {
		return meteredErrf(meteredErrCharge, "%v", err)
	}
	// A top-up since credit ran out ends that episode, even when the usage
	// still due takes all of it below: that starts a new one with a new delay.
	if episode != nil && episode.SourceApp == r.src.MeterSourceApp && episode.Meter == r.src.Meter && capacity.credit() > 0 {
		if ok, err := a.restoreCredit(r.ctx, episode); err != nil {
			return err
		} else if ok {
			r.episodes = append(r.episodes, episode.ID)
		}
	}
	if delta == 0 {
		return nil
	}
	quantity := min(delta, capacity.usable())
	if quantity > 0 {
		c, err := dbMeteredChargeBegin(db, r.pid, r.acct.ID, r.acct.PlanKey, r.owner, r.st, quantity, r.now)
		if err != nil {
			return err
		}
		meteredHook("saved")
		if err := r.charge(c, false); err != nil {
			return err
		}
	}
	if capacity.Blocked != "" && quantity < delta {
		return r.refused(capacity.Blocked, delta-quantity)
	}
	if capacity.usable()-quantity <= 0 {
		return r.outOfCredit()
	}
	return nil
}

// charge makes a saved charge: authorize, settle, then save the result with
// the new total. Every step can be repeated.
func (r *meteredRun) charge(c *meteredCharge, replay bool) error {
	a, db := r.app, r.ctx.AppDB()
	args := map[string]any{
		"_project_id": r.pid, "request_id": fmt.Sprintf("metered:%s:%d", c.StateID, c.Seq),
		"source_app": c.SourceApp, "meter": c.Meter,
		"token_metadata": map[string]any{"account_id": r.acct.ID, "project": c.SourceApp},
	}
	const free = "free"
	if c.AdmissionRef == "" {
		auth := copyMap(args)
		auth["estimated_quantity"] = c.Quantity
		auth["hold_seconds"] = int64(maxHoldSeconds)
		out, err := a.authorizeUsage(r.ctx, auth, authorizeOpts{PastUsage: true, Replay: replay})
		if err != nil {
			return meteredErrf(meteredErrCharge, "authorize: %v", err)
		}
		if !boolArg(out, "allow") {
			// The balance moved since it was read. Nothing was charged; the
			// units stay due under a new request id.
			if _, err := db.Exec(`DELETE FROM saas_metered_charges WHERE id=? AND status='pending' AND admission_ref=''`, c.ID); err != nil {
				return err
			}
			if reason := strArg(out, "reason"); reason != "no_credit" {
				return r.refused(reason, c.Quantity)
			}
			return r.outOfCredit()
		}
		meteredHook("authorized")
		// From here on only settle is repeated, never authorize.
		c.AdmissionRef = firstNonEmpty(strArg(out, "admission_ref"), free)
		if _, err := db.Exec(`UPDATE saas_metered_charges SET admission_ref=? WHERE id=? AND admission_ref=''`, c.AdmissionRef, c.ID); err != nil {
			return err
		}
	}
	if c.AdmissionRef != free {
		settle := copyMap(args)
		settle["admission_ref"] = c.AdmissionRef
		settle["status"] = "completed"
		settle["quantity"] = c.Quantity
		raw, err := a.toolUsageSettle(r.ctx, settle)
		if err != nil {
			return meteredErrf(meteredErrCharge, "settle: %v", err)
		}
		out := mapFromAny(raw)
		if !boolArg(out, "settled") {
			return meteredErrf(meteredErrCharge, "settle did not charge: %s", jsonOrEmpty(out, "{}"))
		}
		c.Included, c.Amount = int64Arg(out, "included_used"), int64Arg(out, "amount")
		c.Committed, c.Shortfall = int64Arg(out, "committed"), int64Arg(out, "shortfall")
	}
	meteredHook("charged")
	c.SettledAt = meteredTime(r.now)
	return dbMeteredChargeFinish(db, c)
}

func (r *meteredRun) refused(reason string, due int64) error {
	return meteredErrf(meteredErrRefused+":"+reason, "%d unit(s) of %s/%s are not charged: %s", due, r.src.MeterSourceApp, r.src.Meter, reason)
}

// outOfCredit opens an episode, whose plan actions run once the lease is
// released. A cancelled account's services are already being released.
func (r *meteredRun) outOfCredit() error {
	if r.acct.Status == StatusCancelled {
		return nil
	}
	id, err := r.app.openCreditEpisode(r.ctx, r.pid, r.acct, r.src.MeterSourceApp, r.src.Meter)
	if err == nil && id != "" {
		r.episodes = append(r.episodes, id)
	}
	return err
}

// count records what a charge would be. The allowance is followed on paper
// from what was left when counting began in this period, because nothing is
// taken from it.
func (r *meteredRun) count(snap *accountSnapshot, meter *resolvedMeter, delta int64) error {
	if delta == 0 {
		return nil
	}
	a := r.app
	var used int64
	if item := matchIncludedUsage(snap.Included, r.src.MeterSourceApp, r.src.Meter); item != nil {
		period := a.overagePeriod(r.ctx, r.pid, r.acct.ID, item, includedNow()).Format(time.RFC3339)
		if r.st.CountPeriod != period {
			a.ensureIncludedIfDue(r.ctx, r.pid, r.acct.ID, snap.IncludedNextCheck)
			left, _, err := a.walletAvailable(r.ctx, r.pid, r.acct.ID, item.Unit)
			if err != nil {
				return meteredErrf(meteredErrCharge, "%v", err)
			}
			r.st.CountPeriod, r.st.CountLeft = period, left
		}
		used = min(delta, r.st.CountLeft)
		r.st.CountLeft -= used
	}
	at := meteredTime(r.now)
	_, err := dbMeteredChargeInsert(r.ctx.AppDB(), r.pid, r.acct.ID, r.acct.PlanKey, r.owner, r.st, &meteredCharge{
		Status: "counted", Quantity: delta, ToTotal: r.st.LastTotal.Int64 + delta, Included: used,
		Amount: priceUsage(meter, usageQuantities{Quantity: delta - used}), CreatedAt: at, SettledAt: at,
	})
	return err
}

// storeGauges keeps the source's plan-limit gauges working for metered
// sources, from the same reading.
func (r *meteredRun) storeGauges(cfg usageSourceConfig, body map[string]any) {
	var gauges []usageGauge
	if cfg.FeatureKey != "" || r.src.FeaturePrefix != "" || cfg.QuantityPath == "" {
		gauges, _ = usageGaugesFromResponse(r.src, cfg, body)
	}
	if err := dbUsageSourceReplace(r.ctx.AppDB(), r.pid, r.acct, r.src, newID("usg"), gauges); err == nil {
		r.records = len(gauges)
	}
}

func (r *meteredRun) payload(extra map[string]any) map[string]any {
	out := map[string]any{
		"account_id": r.acct.ID, "plan_key": r.acct.PlanKey, "app_name": r.src.AppName, "tool_name": r.src.ToolName,
		"meter_source_app": r.src.MeterSourceApp, "meter": r.src.Meter,
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// finish saves the outcome of a run, reports a new problem once, and stops
// reading a cancelled account after its final window.
func (r *meteredRun) finish(err error) {
	db := r.ctx.AppDB()
	if errors.Is(err, errMeteredLeaseLost) {
		return
	}
	if err == nil {
		if r.st.ErrorCode != "" {
			_, _ = db.Exec(`UPDATE saas_metered_state SET error_code='', error='', failure_count=0 WHERE id=?`, r.st.ID)
			_ = recordEvent(db, r.pid, r.acct.ID, "metered_usage.recovered", "saas", r.payload(map[string]any{"code": r.st.ErrorCode}))
		}
	} else {
		code := meteredErrCharge
		var me *meteredError
		if errors.As(err, &me) {
			code = me.Code
		}
		count := int64(1)
		if r.st.ErrorCode == code {
			count = r.st.FailureCount + 1
		}
		_, _ = db.Exec(`UPDATE saas_metered_state SET error_code=?, error=?, failure_count=? WHERE id=?`, code, err.Error(), count, r.st.ID)
		payload := r.payload(map[string]any{"code": code, "error": err.Error(), "failure_count": count})
		if count == 1 {
			_ = recordEvent(db, r.pid, r.acct.ID, "metered_usage.failed", "saas", payload)
		}
		// Calls to other apps fail now and then and are caught up, so they
		// are only reported when they go on.
		alertAt := int64(1)
		if code == meteredErrSource || code == meteredErrCharge {
			alertAt = meteredFailureAlert
		}
		if count == alertAt {
			r.ctx.EmitWithProject("saas.usage.metering_failed", r.pid, payload)
		}
	}
	if r.st.InactiveSince == "" {
		return
	}
	since, _ := time.Parse(time.RFC3339, r.st.InactiveSince)
	window := meteredFinalWindow
	if err != nil {
		window = meteredFinalMaxWindow
	}
	if r.now.Sub(since) < window {
		return
	}
	_, _ = db.Exec(`UPDATE saas_metered_state SET closed_at=?, needs_baseline=1 WHERE id=?`, meteredTime(r.now), r.st.ID)
	out := map[string]any{}
	if st, readErr := dbMeteredStateGet(db, r.st.ID); readErr == nil && st.ObservedTotal.Valid {
		out["uncharged_quantity"] = max(st.ObservedTotal.Int64-st.LastTotal.Int64, 0)
	}
	if err != nil {
		out["error"] = err.Error()
	}
	_ = recordEvent(db, r.pid, r.acct.ID, "metered_usage.closed", "saas", r.payload(out))
}

// ─── What the account can pay for ────────────────────────────────────

type meteredCapacity struct {
	Included int64 // units left in the allowance
	Paid     int64 // units the wallet covers
	// Blocked is why the wallet may not be used although it may have money:
	// it is frozen, or an add-on's rule says so.
	Blocked string
}

func (c meteredCapacity) credit() int64 { return c.Included + c.Paid }

func (c meteredCapacity) usable() int64 {
	if c.Blocked != "" {
		return c.Included
	}
	return c.credit()
}

func (a *App) walletAvailable(ctx *sdk.AppCtx, pid, accountID, unit string) (int64, bool, error) {
	out, err := a.prepaidWallet(ctx, pid, accountID, unit)
	if err != nil {
		return 0, false, err
	}
	w := unwrapMap(out, "wallet")
	frozen := strArg(w, "status") == "frozen"
	if frozen {
		return 0, true, nil
	}
	return max(int64Arg(w, "available"), 0), false, nil
}

// meteredCapacityFor reads how many units the account can pay for; want is
// the quantity about to be charged, for add-on rules.
func (a *App) meteredCapacityFor(ctx *sdk.AppCtx, pid string, snap *accountSnapshot, sourceApp, meterKey string, meter *resolvedMeter, want int64) (meteredCapacity, error) {
	var out meteredCapacity
	if ctx.PlatformAPI() == nil {
		return out, errors.New("platform API unavailable")
	}
	item := matchIncludedUsage(snap.Included, sourceApp, meterKey)
	if item != nil {
		a.ensureIncludedIfDue(ctx, pid, snap.ID, snap.IncludedNextCheck)
		left, _, err := a.walletAvailable(ctx, pid, snap.ID, item.Unit)
		if err != nil {
			return out, err
		}
		out.Included = left
	}
	if meter.Unit.UnitAmountCents <= 0 {
		out.Paid = meteredUnlimited
		return out, nil
	}
	if !snap.Prepaid {
		if err := a.ensureAccountWallet(ctx, pid, snap.ID); err != nil {
			return out, err
		}
	}
	money, frozen, err := a.walletAvailable(ctx, pid, snap.ID, snap.Settings.CreditsUnit)
	if err != nil {
		return out, err
	}
	if frozen {
		out.Blocked = "frozen"
		return out, nil
	}
	// Rounded down, so the price of Paid units never exceeds the balance.
	units := new(big.Int).Mul(big.NewInt(money), big.NewInt(meter.Unit.UnitSize))
	units.Quo(units, new(big.Int).Mul(big.NewInt(meter.Unit.UnitAmountCents), big.NewInt(microUnitsPerCent)))
	out.Paid = meteredUnlimited
	if units.IsInt64() {
		out.Paid = min(units.Int64(), meteredUnlimited)
	}
	if rest := want - out.Included; rest > 0 {
		if deny := a.checkAddonRule(ctx, pid, snap.ID, item, meter, priceUsage(meter, usageQuantities{Quantity: rest})); deny != nil {
			out.Blocked = strArg(deny, "reason")
			if item != nil {
				a.noteUsageExhausted(ctx, pid, snap.ID, sourceApp, item, meter)
			}
		}
	}
	return out, nil
}

// ─── Tools ───────────────────────────────────────────────────────────

func (a *App) toolMeteredUsageGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	acct, err := dbAccountGet(db, pid, strArg(args, "account_id"))
	if err != nil || acct == nil {
		return nil, firstErr(err, errors.New("account not found"))
	}
	since := strings.TrimSpace(strArg(args, "since"))
	if since != "" {
		t, err := time.Parse(time.RFC3339, since)
		if err != nil {
			return nil, errors.New("since must be an RFC3339 time")
		}
		since = meteredTime(t)
	}
	limit := int64Arg(args, "limit")
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, meteredChargesMaxLimit)

	sources := []map[string]any{}
	rows, err := db.Query(`SELECT `+meteredStateColumns+` FROM saas_metered_state WHERE project_id=? AND account_id=? ORDER BY app_name, tool_name, meter`, pid, acct.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		st, err := scanMeteredState(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		entry := map[string]any{
			"app_name": st.AppName, "tool_name": st.ToolName, "meter_source_app": st.SourceApp, "meter": st.Meter,
			"charged_total": nil, "read_total": nil, "read_at": st.ObservedAt, "due_quantity": int64(0),
		}
		if st.LastTotal.Valid {
			entry["charged_total"] = st.LastTotal.Int64
		}
		if st.ObservedTotal.Valid {
			entry["read_total"] = st.ObservedTotal.Int64
			if !st.NeedsBaseline {
				entry["due_quantity"] = max(st.ObservedTotal.Int64-st.LastTotal.Int64, 0)
			}
		}
		if st.ErrorCode != "" {
			entry["error_code"], entry["error"], entry["failure_count"] = st.ErrorCode, st.Error, st.FailureCount
		}
		if st.ClosedAt != "" {
			entry["closed_at"] = st.ClosedAt
		}
		sources = append(sources, entry)
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}

	totals := map[string]any{}
	rows, err = db.Query(`SELECT status, SUM(quantity), SUM(included_quantity), SUM(amount), SUM(committed), SUM(shortfall)
		FROM saas_metered_charges WHERE project_id=? AND account_id=? AND created_at>=? GROUP BY status`, pid, acct.ID, since)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var status string
		var quantity, included, amount, committed, shortfall int64
		if err := rows.Scan(&status, &quantity, &included, &amount, &committed, &shortfall); err != nil {
			rows.Close()
			return nil, err
		}
		totals[status] = map[string]any{"quantity": quantity, "included_quantity": included, "amount": amount, "committed": committed, "shortfall": shortfall}
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}

	charges := []*meteredCharge{}
	rows, err = db.Query(`SELECT `+meteredChargeColumns+` FROM saas_metered_charges WHERE project_id=? AND account_id=? AND created_at>=? ORDER BY id DESC LIMIT ?`, pid, acct.ID, since, limit)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		c, err := scanMeteredCharge(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		charges = append(charges, c)
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	out := map[string]any{"account_id": acct.ID, "plan_key": acct.PlanKey, "sources": sources, "totals": totals, "charges": charges}
	episode, err := dbOpenCreditEpisode(db, pid, acct.ID)
	if err != nil {
		return nil, err
	}
	if episode != nil {
		out["credit_exhausted"] = map[string]any{
			"started_at": episode.StartedAt, "meter": episode.Meter, "delayed_actions": episode.GraceStatus,
			"delayed_actions_at": episode.GraceDueAt, "error": episode.LastError,
		}
	}
	return out, nil
}

func (a *App) toolMeteredUsageReset(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	acct, err := dbAccountGet(db, pid, strArg(args, "account_id"))
	if err != nil || acct == nil {
		return nil, firstErr(err, errors.New("account not found"))
	}
	app, tool, meter := strArg(args, "app_name"), strArg(args, "tool_name"), strArg(args, "meter")
	res, err := db.Exec(`UPDATE saas_metered_state SET needs_baseline=1, updated_at=CURRENT_TIMESTAMP
		WHERE project_id=? AND account_id=? AND app_name=? AND tool_name=? AND (?='' OR meter=?)`, pid, acct.ID, app, tool, meter, meter)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil, errors.New("this account has no metered reading for that app_name and tool_name")
	}
	_ = recordEvent(db, pid, acct.ID, "metered_usage.reset", actor(args), map[string]any{"app_name": app, "tool_name": tool, "meter": meter})
	return map[string]any{"account_id": acct.ID, "reset": n}, nil
}

func (a *App) meteredMCPTools() []sdk.Tool {
	return []sdk.Tool{
		{Name: "saas_metered_usage_get", Description: "Show an account's metered usage: per source the last total read, the last total charged, the quantity still due and any error; the newest charges; and sums by status (charged, counted for count_only sources, pending) since a time. Amounts are wallet micro-units.", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "since": strSchema(), "limit": intSchema(),
		}, []string{"account_id"}), Handler: a.toolMeteredUsageGet},
		{Name: "saas_metered_usage_reset", Description: "Take the next reading of an account's metered source as a new starting point, e.g. after its total went down for good. Usage not charged yet is given up.", InputSchema: schemaObject(map[string]any{
			"account_id": strSchema(), "app_name": strSchema(), "tool_name": strSchema(), "meter": strSchema(), "actor": strSchema(),
		}, []string{"account_id", "app_name", "tool_name"}), Handler: a.toolMeteredUsageReset},
	}
}
