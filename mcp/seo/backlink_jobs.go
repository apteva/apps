package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Prices in millionths of a dollar. Reserve before dispatch, settle from
// tasks[0].cost. A timeout is not evidence that the provider didn't bill.
const (
	linkTaskPrice = 24000
	linkRowPrice  = 36
	maxLinkPage   = 1000
	maxLinkOffset = 20000
)

type linkPolicy struct {
	Limit     int     `json:"row_limit"`
	Budget    float64 `json:"monthly_budget_usd"`
	Monthly   bool    `json:"monthly"`
	LastMonth string  `json:"last_month,omitempty"`
}

type linkRun struct {
	ID        int64   `json:"id"`
	Status    string  `json:"status"`
	Message   string  `json:"message,omitempty"`
	Updated   int64   `json:"updated_at"`
	Fetched   int     `json:"fetched"`
	Total     *int    `json:"total"`
	Pages     int     `json:"pages"`
	Size      int     `json:"-"`
	Cursor    string  `json:"-"`
	Own       bool    `json:"own"`
	Scheduled bool    `json:"scheduled"`
	Charged   float64 `json:"charged_usd"`
	Held      float64 `json:"held_usd"`
}

func recoverBacklinkRuns(db *sql.DB) error {
	_, err := db.Exec(`UPDATE backlink_runs SET status='paused',message='Interrupted by restart. Resume from the last saved page.' WHERE status='running'`)
	return err
}

func linkSettings(db sqlRunner, id int64) (linkPolicy, error) {
	var s linkPolicy
	err := db.QueryRow(`SELECT row_limit,budget_micros/1000000.0,monthly,last_month FROM backlink_settings WHERE domain_id=?`, id).Scan(&s.Limit, &s.Budget, &s.Monthly, &s.LastMonth)
	if errors.Is(err, sql.ErrNoRows) {
		return linkPolicy{Limit: 1000, Budget: 1}, nil
	}
	return s, err
}

func setLinkSettings(db *sql.DB, d *Domain, s linkPolicy) error {
	if s.Limit < 0 || s.Limit > 1000000000 || s.Budget < 0 || s.Budget > 1000000 || math.IsNaN(s.Budget) {
		return invalidInputf("row limit must be 0–1,000,000,000 and monthly budget $0–$1,000,000")
	}
	_, err := db.Exec(`INSERT INTO backlink_settings(domain_id,row_limit,budget_micros,monthly)
 VALUES(?,?,?,?) ON CONFLICT(domain_id) DO UPDATE SET row_limit=excluded.row_limit,budget_micros=excluded.budget_micros,monthly=excluded.monthly`,
		d.ID, s.Limit, math.Round(s.Budget*1e6), s.Monthly)
	return err
}

func linkSpending(db sqlRunner, d *Domain, now time.Time) (paid, held int64, err error) {
	now = now.UTC()
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	err = db.QueryRow(`SELECT coalesce(sum(actual),0),coalesce(sum(CASE WHEN actual IS NULL THEN reserved ELSE 0 END),0)
 FROM backlink_charges WHERE project_id=? AND host_id=? AND ts>=? AND ts<?`, d.ProjectID, d.HostID, from.Unix(), from.AddDate(0, 1, 0).Unix()).Scan(&paid, &held)
	return
}

func latestLinkRun(db sqlRunner, d *Domain) (r linkRun, err error) {
	err = db.QueryRow(`SELECT id,status,message,updated,fetched,total,pages,page_size,cursor,project_id=? AND domain_id=?,scheduled
 FROM backlink_runs WHERE host_id=? ORDER BY id DESC LIMIT 1`, d.ProjectID, d.ID, d.HostID).Scan(&r.ID, &r.Status, &r.Message, &r.Updated, &r.Fetched, &r.Total, &r.Pages, &r.Size, &r.Cursor, &r.Own, &r.Scheduled)
	if errors.Is(err, sql.ErrNoRows) {
		return linkRun{}, nil
	}
	if err == nil && r.Own {
		err = db.QueryRow(`SELECT coalesce(sum(actual),0)/1000000.0,coalesce(sum(CASE WHEN actual IS NULL THEN reserved ELSE 0 END),0)/1000000.0 FROM backlink_charges WHERE run_id=?`, r.ID).Scan(&r.Charged, &r.Held)
	} else if !r.Own {
		r.Message = ""
		r.Scheduled = false
	}
	return
}

func backlinkStatus(db *sql.DB, d *Domain) (map[string]any, error) {
	s, err := linkSettings(db, d.ID)
	if err != nil {
		return nil, err
	}
	paid, held, err := linkSpending(db, d, time.Now())
	if err != nil {
		return nil, err
	}
	r, err := latestLinkRun(db, d)
	if err != nil {
		return nil, err
	}
	var cached, unique int
	if err = db.QueryRow(`SELECT count(*),count(DISTINCT NULLIF(referring_domain,'')) FROM backlinks WHERE host_id=? AND provider='dataforseo' AND is_lost=0`, d.HostID).Scan(&cached, &unique); err != nil {
		return nil, err
	}
	return map[string]any{"domain_id": d.ID, "provider": "dataforseo", "settings": s, "run": r, "active": cached, "referring_domains": unique, "spent_usd": float64(paid) / 1e6, "held_usd": float64(held) / 1e6}, nil
}

func handleBacklinkAction(ctx *sdk.AppCtx, r *http.Request, id int64, action string) (any, error) {
	pid := projectScopeFromRequest(ctx, r)
	d, err := getDomain(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if action == "settings" {
		var s linkPolicy
		dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096))
		dec.DisallowUnknownFields()
		if err = dec.Decode(&s); err != nil {
			return nil, invalidInputf("invalid backlink settings: %v", err)
		}
		if err = setLinkSettings(ctx.AppDB(), d, s); err != nil {
			return nil, err
		}
		return backlinkStatus(ctx.AppDB(), d)
	}
	ctx = ctx.WithProject(pid)
	provider, err := selectProvider(ctx, "dataforseo")
	if err != nil {
		return nil, err
	}
	return startBacklinkRun(ctx, d, provider.ConnectionID(), freshness{}, false, true)
}

// A running job belongs to one payer. Other projects can read its coverage,
// but cannot resume or change it. Only a sufficient prefix is a cache hit.
func claimLinkRun(db *sql.DB, d *Domain, f freshness, scheduled, resume bool, now time.Time) (linkRun, bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return linkRun{}, false, err
	}
	defer tx.Rollback()
	s, err := linkSettings(tx, d.ID)
	if err != nil {
		return linkRun{}, false, err
	}
	r, err := latestLinkRun(tx, d)
	if err != nil {
		return r, false, err
	}
	month := now.UTC().Format("2006-01")
	if scheduled && (!s.Monthly || s.LastMonth == month) {
		return r, false, nil
	}
	if r.Status == "running" {
		if !r.Own && !scheduled {
			logSpend(tx, d.ProjectID, fetchKindBacklinks, "dataforseo", strconv.FormatInt(d.HostID, 10), 1, true, nil)
			return r, false, tx.Commit()
		}
		return r, false, nil
	}
	hit := !resume && !f.Force && now.Sub(time.Unix(r.Updated, 0)) <= f.MaxAge &&
		(r.Status == "complete" || (s.Limit > 0 && r.Fetched >= s.Limit && (r.Status == "limited" || r.Status == "budget")))
	if scheduled {
		if _, err = tx.Exec("UPDATE backlink_settings SET last_month=? WHERE domain_id=?", month, d.ID); err != nil {
			return r, false, err
		}
	}
	if hit {
		logSpend(tx, d.ProjectID, fetchKindBacklinks, "dataforseo", strconv.FormatInt(d.HostID, 10), 1, true, nil)
		return r, false, tx.Commit()
	}
	if resume {
		if !r.Own || r.Status == "complete" {
			return r, false, invalidInputf("no resumable backlink refresh for this domain")
		}
		_, err = tx.Exec(`UPDATE backlink_runs SET status='running',updated=?,message='',scheduled=0 WHERE id=?`, now.Unix(), r.ID)
		r.Scheduled = false
		r.Message = ""
	} else {
		prev := r
		r = linkRun{Own: true, Scheduled: scheduled}
		// An increased limit or a second project can extend a recent capped
		// import without buying its initial pages again.
		if !f.Force && (prev.Status == "limited" || prev.Status == "budget") &&
			prev.Fetched > 0 && now.Sub(time.Unix(prev.Updated, 0)) <= f.MaxAge {
			r.Fetched, r.Total, r.Cursor, r.Size = prev.Fetched, prev.Total, prev.Cursor, prev.Size
		}
		var res sql.Result
		res, err = tx.Exec(`INSERT INTO backlink_runs(host_id,project_id,domain_id,scheduled,status,started,updated,fetched,total,cursor,page_size)
        VALUES(?,?,?,?,'running',?,?,?,?,?,?)`, d.HostID, d.ProjectID, d.ID, scheduled, now.Unix(), now.Unix(), r.Fetched, r.Total, r.Cursor, r.Size)
		if err == nil {
			r.ID, err = res.LastInsertId()
		}
	}
	if err != nil {
		return r, false, err
	}
	r.Status = "running"
	r.Updated = now.Unix()
	return r, true, tx.Commit()
}

func startBacklinkRun(ctx *sdk.AppCtx, d *Domain, connID int64, f freshness, scheduled, resume bool) (any, error) {
	r, start, err := claimLinkRun(ctx.AppDB(), d, f, scheduled, resume, time.Now())
	if err != nil {
		return nil, err
	}
	if start {
		go func() {
			if err := processLinkRun(ctx, d, connID, r); err != nil {
				ctx.Logger().Warn("backlink refresh stopped", "run", r.ID, "err", err)
			}
		}()
	}
	return map[string]any{"domain_id": d.ID, "provider": "dataforseo", "run": r, "cache_hit": !start && r.Status != "running", "joined": !start && r.Status == "running"}, nil
}

func (a *App) runBacklinkScheduler(c context.Context, ctx *sdk.AppCtx) error {
	pid := projectScope(ctx)
	if pid == "" {
		return nil
	}
	db := ctx.AppDB()
	rows, err := db.Query(`SELECT d.id FROM backlink_settings s JOIN domains d ON d.id=s.domain_id
    WHERE d.project_id=? AND s.monthly=1 AND s.last_month<>? ORDER BY d.id LIMIT 50`, pid, time.Now().UTC().Format("2006-01"))
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(ids) == 0 {
		return err
	}
	provider, err := selectProvider(ctx, "dataforseo")
	if err != nil {
		return err
	}
	for _, id := range ids {
		if c.Err() != nil {
			return c.Err()
		}
		d, err := getDomain(db, pid, id)
		if err != nil {
			return err
		}
		if _, err = startBacklinkRun(ctx, d, provider.ConnectionID(), freshness{MaxAge: defaultFetchMaxAge[fetchKindBacklinks]}, true, false); err != nil {
			return err
		}
	}
	return nil
}

// Recheck policy and available budget for every page, including resumed jobs.
// A DataForSEO cursor requires the same parameters on every subsequent task.
func reserveLinkPage(db *sql.DB, d *Domain, r *linkRun, now time.Time) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var exists bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM domains WHERE id=? AND project_id=? AND host_id=?)", d.ID, d.ProjectID, d.HostID).Scan(&exists); err != nil {
		return 0, err
	}
	s, err := linkSettings(tx, d.ID)
	if err != nil {
		return 0, err
	}
	if !exists || (r.Scheduled && !s.Monthly) {
		r.Status = "paused"
		r.Message = "Domain or monthly schedule removed"
		return 0, nil
	}
	paid, held, err := linkSpending(tx, d, now)
	if err != nil {
		return 0, err
	}
	remaining := int64(math.Round(s.Budget*1e6)) - paid - held
	size := maxLinkPage
	if s.Limit > 0 {
		size = min(size, s.Limit-r.Fetched)
	}
	if size <= 0 {
		r.Status = "limited"
		r.Message = "Row limit reached"
		return 0, nil
	}
	affordable := (remaining - linkTaskPrice) / linkRowPrice
	if affordable < 1 {
		r.Status = "budget"
		r.Message = "Monthly budget reached"
		return 0, nil
	}
	// If the final page is beyond the offset window, align to full
	// pages before entering cursor-only pagination.
	if r.Fetched <= maxLinkOffset && s.Limit > maxLinkOffset+maxLinkPage && r.Fetched+size >= maxLinkOffset {
		if remainder := (s.Limit - r.Fetched) % maxLinkPage; remainder > 0 && r.Fetched+remainder <= maxLinkOffset {
			size = remainder
		}
	}
	size = min(size, int(affordable))
	if r.Fetched <= maxLinkOffset && (r.Size != size || r.Cursor == "") {
		r.Cursor = ""
	} else if r.Fetched > maxLinkOffset && r.Cursor == "" {
		return 0, fmt.Errorf("provider did not return a continuation token beyond offset %d", maxLinkOffset)
	}
	if r.Cursor != "" && r.Size != 0 {
		if size < r.Size {
			r.Status = "limited"
			r.Message = "Increase the row limit to fit another provider page"
			if int(affordable) < r.Size {
				r.Status = "budget"
				r.Message = "Remaining budget cannot cover the next page"
			}
			return 0, nil
		}
		size = r.Size
	}
	r.Size = size
	res, err := tx.Exec(`INSERT INTO backlink_charges(run_id,project_id,host_id,ts,reserved) VALUES(?,?,?,?,?)`,
		r.ID, d.ProjectID, d.HostID, now.Unix(), linkTaskPrice+size*linkRowPrice)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// Settle separately from the page transaction: a successfully billed task
// still costs money if the result cannot be parsed or persisted.
func settleLinkPage(db *sql.DB, id int64, amount *float64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if amount != nil && *amount >= 0 {
		if _, err = tx.Exec("UPDATE backlink_charges SET actual=? WHERE id=?", math.Round(*amount*1e6), id); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO seo_spend(project_id,kind,provider,data_key,units,cache_hit,charged_usd,ts)
 SELECT project_id,'backlinks','dataforseo',CAST(host_id AS TEXT),1,0,actual/1000000.0,ts FROM backlink_charges WHERE id=?`, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func saveLinkPage(db *sql.DB, d *Domain, r *linkRun, page dfsLinkPage) error {
	if page.Total != nil && *page.Total < 0 {
		return fmt.Errorf("invalid provider total")
	}
	if page.Token != "" && page.Token == r.Cursor {
		return fmt.Errorf("provider repeated its pagination token")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Do not keep buying the same page when an integration ignores
	// offsets or cycles through different continuation tokens.
	if len(page.Items) > 0 {
		h := sha256.New()
		encoder := json.NewEncoder(h)
		for _, item := range page.Items {
			if err = encoder.Encode([3]string{item.URLFrom, item.URLTo, item.Anchor}); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("INSERT INTO backlink_pages(run_id,fingerprint) VALUES(?,?)", r.ID, h.Sum(nil)); err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("provider repeated an earlier page")
			}
			return err
		}
	}
	if err = storeLinkPage(tx, d.HostID, page.Items); err != nil {
		return err
	}
	r.Fetched += len(page.Items)
	r.Pages++
	if page.Total != nil {
		r.Total = page.Total
	}
	r.Cursor = page.Token
	if (r.Total != nil && r.Fetched >= *r.Total) || (r.Total == nil && r.Cursor == "" && len(page.Items) < r.Size) {
		r.Status = "complete"
	}
	_, err = tx.Exec(`UPDATE backlink_runs SET fetched=?,pages=?,total=?,cursor=?,page_size=?,updated=unixepoch(),status=? WHERE id=?`,
		r.Fetched, r.Pages, r.Total, r.Cursor, r.Size, r.Status, r.ID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

var linkSlots = make(chan struct{}, 3)

func processLinkRun(ctx *sdk.AppCtx, d *Domain, connID int64, r linkRun) (err error) {
	db := ctx.AppDB()
	defer func() {
		if err != nil {
			r.Status = "failed"
			r.Message = err.Error()
		}
		if r.Status != "complete" {
			_, e := db.Exec(`UPDATE backlink_runs SET status=?,message=?,updated=unixepoch() WHERE id=? AND status='running'`, r.Status, r.Message, r.ID)
			err = errors.Join(err, e)
		}
	}()
	for r.Status == "running" {
		select {
		case <-ctx.Done():
			r.Status = "paused"
			r.Message = "Interrupted by shutdown"
			return nil
		case linkSlots <- struct{}{}:
		}
		err = func() error {
			defer func() { <-linkSlots }()
			id, err := reserveLinkPage(db, d, &r, time.Now())
			if err != nil || id == 0 {
				return err
			}
			page, bill, fetchErr := fetchLinkPage(ctx, connID, d.Host, r)
			if err = settleLinkPage(db, id, bill); err != nil {
				return err
			}
			if fetchErr != nil {
				return fetchErr
			}
			return saveLinkPage(db, d, &r, page)
		}()
		if err != nil {
			return err
		}
	}
	return nil
}
