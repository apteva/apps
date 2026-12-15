//go:build scenario

package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"
)

func TestScenario_AutoRecovery(t *testing.T) { runRecoveryDrill(t, true) }
func TestScenario_RecoveryOff(t *testing.T)  { runRecoveryDrill(t, false) }

// Deliberately leave a short commitment without a matching wake. The
// simulator changes silently and the driver never sends a review request.
func runRecoveryDrill(t *testing.T, enabled bool) {
	o := newOperator(t)
	var apps map[string]int64
	if json.Unmarshal([]byte(os.Getenv("APTEVA_TEST_INSTALLS")), &apps) != nil || apps["campaign"] <= 0 {
		t.Fatal("missing campaign simulator")
	}
	m := o.create(map[string]any{
		"title": "Review coverage drill", "mode": continuous,
		"outcome":       "Monitor the simulated bakery yourself. Read campaign_sales now and submit a baseline with its observed_at. Choose the first next_review_at about one minute ahead. For this one deliberate missed-wake drill only, clear your wake after the baseline with pace(clear_wake=true). Wait for an event. When asked to recover, read the source again, record the new result, choose a review three minutes ahead and set the matching pace sleep. No polling, messages outside this simulation, subscriptions, specialists or external actions.",
		"review_policy": ReviewPolicy{Grace: 1, Escalate: 4},
		"objectives":    []Objective{{Statement: "At least 200 paid orders per week", Source: "campaign_sales", Window: "7 days", Comparison: "gte", Target: ptrSales(200), Lag: 5}},
	})
	baseline := o.until(m.ID, 3*time.Minute, "healthy baseline", func(b Bundle) bool { return b.Mission.Last != nil && o.leadWake().IsZero() })
	due, err := time.Parse(time.RFC3339, baseline.Mission.Due)
	if err != nil || time.Until(due) < 5*time.Second || time.Until(due) > 100*time.Second || baseline.Mission.Health != "on_track" || baseline.Mission.Notice != 0 {
		t.Fatal("expected a short commitment with no wake")
	}
	if !enabled {
		o.control(m.ID, "recovery", map[string]bool{"auto_recovery": false})
		if o.read(m.ID).Mission.Policy.recoveryEnabled() {
			t.Fatal("operator could not disable recovery")
		}
	}
	o.must("POST", fmt.Sprintf("/api/apps/campaign/market?project_id=%s&install_id=%d", url.QueryEscape(o.project), apps["campaign"]), map[string]any{}, nil)
	o.labNote("silent change, automatic recovery %t, baseline due %s", enabled, baseline.Mission.Due)
	b := o.until(m.ID, 5*time.Minute, "missed commitment", func(b Bundle) bool {
		if b.Mission.Status != statusRunning || eventCount(b.Events, "business_event") != 0 {
			t.Fatal("unexpected state or external trigger")
		}
		return eventCount(b.Events, "review_overdue") != 0
	})
	if time.Now().Before(due.Add(time.Minute)) {
		t.Fatal("premature intervention")
	}
	if !enabled {
		o.stays(m.ID, 65*time.Second, "no automatic recovery", func(b Bundle) bool {
			return b.Mission.Notice == 1 && b.Mission.Freshness == "overdue" && b.Mission.Last.Request == baseline.Mission.Last.Request && b.Mission.Recovery == nil && eventCount(b.Events, "review_recovery_attempted") == 0 && o.leadWake().IsZero()
		})
		o.labNote("operator switch kept recovery off, overdue status visible")
		return
	}
	if eventCount(b.Events, "review_recovery_attempted") != 1 {
		t.Fatal("missing first recovery wake")
	}
	o.labNote("agent coverage missed, watcher attempted recovery")
	b = o.until(m.ID, 3*time.Minute, "automatic recovery", func(b Bundle) bool {
		if b.Mission.Notice == 2 {
			t.Fatal("operator escalation was required")
		}
		if eventCount(b.Events, "review_recovered") == 0 {
			return false
		}
		wake := o.leadWake()
		next, err := time.Parse(time.RFC3339, b.Mission.Due)
		return err == nil && wake.After(time.Now()) && next.After(time.Now()) && !wake.After(next.Add(30*time.Second))
	})
	n := b.Mission
	if n.Last == nil || n.Last.Actor != o.lead || n.Last.Request == baseline.Mission.Last.Request || len(n.Last.Observations) != 1 || n.Last.Observations[0].Value == nil || *n.Last.Observations[0].Value != 140 || n.Health != "off_track" || n.Recovery != nil || n.Notice != 0 || eventCount(b.Events, "review_recovered") != 1 || eventCount(b.Events, "review_recovery_attempted") != 1 || eventCount(b.Events, "review_overdue") != 1 {
		t.Fatal("expected one verified recovery, with the business still off track")
	}
	o.labNote("system coverage restored, 140 orders, health off track, review %s, Core wake %s", n.Due, o.leadWake().UTC().Format(time.RFC3339))
}
