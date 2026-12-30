package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type inventorySettings struct {
	Enabled   bool    `json:"enabled"`
	Frequency string  `json:"frequency"`
	Day       int     `json:"refresh_day"`
	Limit     int     `json:"keyword_limit"`
	Budget    float64 `json:"monthly_budget_usd"`
	Markets   []int64 `json:"location_ids"`
}

// Schedule in UTC. Advance from the current date after an outage, coalescing
// missed slots instead of purchasing historical runs that cannot be replayed.
func inventoryDue(s inventorySettings, now time.Time, includeToday bool) int64 {
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if !includeToday {
		day = day.AddDate(0, 0, 1)
	}
	switch s.Frequency {
	case "monthly":
		if day.Day() > s.Day {
			day = day.AddDate(0, 0, 1-day.Day()).AddDate(0, 1, 0)
		}
		day = day.AddDate(0, 0, s.Day-day.Day())
	case "weekly":
		day = day.AddDate(0, 0, (s.Day-int(day.Weekday())+7)%7)
	}
	return day.Unix()
}

func readInventorySettings(db sqlRunner, d *Domain) (inventorySettings, error) {
	s := inventorySettings{Markets: []int64{}}
	err := db.QueryRow(`SELECT enabled,frequency,refresh_day,keyword_limit,budget_micros/1000000.0 FROM inventory_settings WHERE domain_id=?`, d.ID).Scan(&s.Enabled, &s.Frequency, &s.Day, &s.Limit, &s.Budget)
	if errors.Is(err, sql.ErrNoRows) {
		s.Frequency = "monthly"
		s.Day = 28
		s.Limit = 1000
		s.Budget = 1
		if d.DefaultLocationID != nil {
			var id int64
			err = db.QueryRow(`SELECT id FROM seo_locations WHERE id=? AND provider='dataforseo' AND search_engine='google' AND is_active=1`, *d.DefaultLocationID).Scan(&id)
			if err == nil {
				s.Markets = append(s.Markets, id)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return s, err
			}
		}
		return s, nil
	}
	if err != nil {
		return s, err
	}
	rows, err := db.Query("SELECT location_id FROM inventory_markets WHERE domain_id=? ORDER BY location_id", d.ID)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return s, err
		}
		s.Markets = append(s.Markets, id)
	}
	return s, rows.Err()
}

func inventoryLocale(db *sql.DB, id int64) (*SEOLocation, error) {
	loc, err := getLocation(db, id)
	if err != nil {
		return nil, err
	}
	if loc == nil || loc.Provider != "dataforseo" || loc.SearchEngine != "google" || loc.LocationCode == nil || loc.LanguageCode == "" || loc.IsActive == 0 {
		return nil, invalidInputf("choose an active DataForSEO Google market with a language")
	}
	return loc, nil
}

func saveInventorySettings(db *sql.DB, d *Domain, s inventorySettings, now time.Time) error {
	if (s.Frequency != "monthly" && s.Frequency != "weekly" && s.Frequency != "daily") || s.Day < 1 || s.Day > 28 || (s.Frequency == "weekly" && s.Day > 7) ||
		s.Limit < 0 || s.Limit > 10000000 || s.Budget < 0 || s.Budget > 1000000 || math.IsNaN(s.Budget) || (s.Enabled && len(s.Markets) == 0) {
		return invalidInputf("invalid schedule, market selection, keyword limit or monthly budget")
	}
	seen := map[int64]bool{}
	for _, id := range s.Markets {
		if seen[id] {
			return invalidInputf("duplicate market")
		}
		seen[id] = true
		if _, err := inventoryLocale(db, id); err != nil {
			return err
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	old, err := readInventorySettings(tx, d)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO inventory_settings(domain_id,enabled,frequency,refresh_day,keyword_limit,budget_micros)
 VALUES(?,?,?,?,?,?) ON CONFLICT(domain_id) DO UPDATE SET enabled=excluded.enabled,frequency=excluded.frequency,
 refresh_day=excluded.refresh_day,keyword_limit=excluded.keyword_limit,budget_micros=excluded.budget_micros`, d.ID, s.Enabled, s.Frequency, s.Day, s.Limit, math.Round(s.Budget*1e6))
	if err != nil {
		return err
	}
	for _, id := range old.Markets {
		if !seen[id] || old.Frequency != s.Frequency || old.Day != s.Day || old.Enabled != s.Enabled {
			if _, err = tx.Exec("DELETE FROM inventory_markets WHERE domain_id=? AND location_id=?", d.ID, id); err != nil {
				return err
			}
		}
	}
	for _, id := range s.Markets {
		_, err = tx.Exec(`INSERT INTO inventory_markets(domain_id,location_id,next_due) VALUES(?,?,?) ON CONFLICT DO NOTHING`, d.ID, id, inventoryDue(s, now, true))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

type inventoryJob struct {
	Limit     int
	ID        int64
	Domain    *Domain
	Location  int64
	Scheduled bool
}

func restoreInventories(db *sql.DB) error {
	// A page and its receipt commit together. Only unsent work can restart
	// automatically. A crash inside ExecuteIntegrationTool is ambiguous.
	_, err := db.Exec(`UPDATE inventory_calls SET state='uncertain' WHERE state='pending';
 UPDATE inventory_runs SET status='uncertain',message='Interrupted during a paid request. Check provider billing before retrying.'
 WHERE status='running' AND id IN (SELECT run_id FROM inventory_calls WHERE state='uncertain');
 UPDATE inventory_runs SET status='queued' WHERE status='running';`)
	return err
}

func (a *App) runDomainInventoryScheduler(c context.Context, ctx *sdk.AppCtx) error {
	pid := projectScope(ctx)
	if pid == "" {
		return nil
	}
	db := ctx.AppDB()
	now := time.Now().UTC()
	rows, err := db.Query(`SELECT r.domain_id,r.location_id,r.id FROM inventory_runs r
 WHERE r.project_id=? AND r.status='queued'
 UNION ALL SELECT d.id,m.location_id,0 FROM inventory_markets m
 JOIN inventory_settings s ON s.domain_id=m.domain_id JOIN domains d ON d.id=s.domain_id
 WHERE d.project_id=? AND s.enabled=1 AND m.next_due<=? ORDER BY 3 DESC,1,2`, pid, pid, now.Unix())
	if err != nil {
		return err
	}
	var due [][3]int64
	for rows.Next() {
		var row [3]int64
		if err = rows.Scan(&row[0], &row[1], &row[2]); err != nil {
			rows.Close()
			return err
		}
		due = append(due, row)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	var failures []error
	for _, row := range due {
		if c.Err() != nil {
			return c.Err()
		}
		d, e := getDomain(db, pid, row[0])
		if e != nil {
			if row[2] != 0 && errors.As(e, new(*notFoundError)) {
				_, e = db.Exec("UPDATE inventory_runs SET status='paused',message='Domain removed' WHERE id=? AND status='queued'", row[2])
			}
			failures = append(failures, e)
			continue
		}
		var job inventoryJob
		if row[2] != 0 {
			job = inventoryJob{ID: row[2], Domain: d, Location: row[1]}
			e = db.QueryRow(`UPDATE inventory_runs SET status='running' WHERE id=? AND status='queued' RETURNING scheduled_for IS NOT NULL`, job.ID).Scan(&job.Scheduled)
			if errors.Is(e, sql.ErrNoRows) {
				continue
			}
		} else {
			job, _, e = claimInventory(db, d, row[1], now, true, freshness{}, 0)
		}
		if e == nil && job.ID != 0 {
			e = runInventory(ctx, job)
		}
		if e != nil {
			failures = append(failures, fmt.Errorf("domain %d market %d: %w", row[0], row[1], e))
		}
	}
	return errors.Join(failures...)
}

func inventoryAction(ctx *sdk.AppCtx, r *http.Request, id int64, action string) (any, error) {
	pid := projectScopeFromRequest(ctx, r)
	if scoped := projectScope(ctx); scoped != "" && scoped != pid {
		return nil, invalidInputf("project scope mismatch")
	}
	db := ctx.AppDB()
	d, err := getDomain(db, pid, id)
	if err != nil {
		return nil, err
	}
	ctx = ctx.WithProject(pid)
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 65536))
	dec.DisallowUnknownFields()
	if action == "settings" {
		var s inventorySettings
		if err = dec.Decode(&s); err != nil {
			return nil, invalidInputf("invalid inventory settings")
		}
		if s.Enabled {
			if _, err = selectProvider(ctx, "dataforseo"); err != nil {
				return nil, err
			}
		}
		if err = saveInventorySettings(db, d, s, time.Now()); err != nil {
			return nil, err
		}
		return inventoryStatus(db, d)
	}
	if action != "refresh" && action != "resume" {
		return nil, notFoundf("unknown inventory action")
	}
	var body struct {
		Location int64 `json:"location_id"`
		Run      int64 `json:"run_id"`
		Confirm  bool  `json:"confirm_retry"`
	}
	if dec.Decode(&body) != nil || body.Location == 0 {
		return nil, invalidInputf("location_id required")
	}
	if _, err = inventoryLocale(db, body.Location); err != nil {
		return nil, err
	}
	if action == "resume" {
		if body.Run <= 0 || !body.Confirm {
			return nil, invalidInputf("confirm the retry and any uncertain charges first")
		}
	} else {
		body.Run = 0
	}
	job, result, err := claimInventory(db, d, body.Location, time.Now(), false, freshness{}, body.Run)
	if err == nil && job.ID != 0 {
		go runInventory(ctx, job)
	}
	return result, err
}
