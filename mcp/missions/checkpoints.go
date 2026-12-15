package main

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// These are promises to review, not additional runtime timers. The lead
// schedules one wake for the earliest pending responsibility on its thread.
type Checkpoint struct {
	Name string `json:"name"`
	Due  string `json:"due_at"`
}

func (m *Mission) mergeCheckpoints(r *Assessment, now time.Time) error {
	pending := map[string]string{}
	for _, p := range m.Checkpoints {
		at, _ := time.Parse(time.RFC3339, p.Due)
		if at.After(now) {
			pending[p.Name] = p.Due
		}
	}
	seen := map[string]bool{}
	for i := range r.FollowUps {
		p := &r.FollowUps[i]
		p.Name = strings.TrimSpace(p.Name)
		due, err := time.Parse(time.RFC3339, p.Due)
		if p.Name == "" || len(p.Name) > 96 || seen[p.Name] || err != nil || !due.After(now) || due.Sub(now) > 365*24*time.Hour {
			return errors.New("choose unique follow-up names and future RFC3339 due times within one year")
		}
		p.Due = due.UTC().Format(time.RFC3339)
		seen[p.Name] = true
		if old, ok := pending[p.Name]; ok && p.Due > old {
			return errors.New("do not postpone a pending follow-up")
		}
		pending[p.Name] = p.Due
	}
	if len(pending) > 16 {
		return errors.New("at most 16 pending follow-ups per mission")
	}
	m.Checkpoints = nil
	for name, due := range pending {
		m.Checkpoints = append(m.Checkpoints, Checkpoint{name, due})
	}
	sort.Slice(m.Checkpoints, func(i, j int) bool {
		a, b := m.Checkpoints[i], m.Checkpoints[j]
		if a.Due == b.Due {
			return a.Name < b.Name
		}
		return a.Due < b.Due
	})
	return nil
}
func (m *Mission) earliest(regular string) string {
	if len(m.Checkpoints) > 0 && m.Checkpoints[0].Due < regular {
		return m.Checkpoints[0].Due
	}
	return regular
}

// nextDaily walks instants in chronological order across a local date. This
// selects the first occurrence of a folded time and the first valid minute
// after a gap. A late review never shifts tomorrow's wall clock deadline.
func (p *ReviewPolicy) nextDaily(now time.Time) (time.Time, error) {
	if p == nil || p.DailyAt == "" {
		return time.Time{}, nil
	}
	zone, err := time.LoadLocation(p.Timezone)
	if err != nil || p.Timezone == "" || p.Timezone == "Local" {
		return time.Time{}, errors.New("daily_at requires an IANA timezone")
	}
	clock, err := time.Parse("15:04", p.DailyAt)
	if err != nil || clock.Format("15:04") != p.DailyAt {
		return time.Time{}, errors.New("daily_at must be HH:MM in local time")
	}
	y, m, d := now.In(zone).Date()
	// The UTC offsets of today's IANA zones lie between -12 and +14.
	date := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	for day := 0; day < 3; day++ {
		target := date.AddDate(0, 0, day)
		for t := target.Add(-14 * time.Hour); t.Before(target.Add(36 * time.Hour)); t = t.Add(time.Minute) {
			local := t.In(zone)
			if local.Year() != target.Year() || local.YearDay() != target.YearDay() || local.Hour()*60+local.Minute() < clock.Hour()*60+clock.Minute() {
				continue
			}
			if t.After(now) {
				return t, nil
			}
			break
		}
	}
	return time.Time{}, errors.New("cannot resolve the next daily checkpoint")
}
