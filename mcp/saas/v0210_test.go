package main

import (
	"database/sql"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func seedActivity(t *testing.T) (*App, *sdk.AppCtx, *sql.DB) {
	t.Helper()
	ctx, db := newTestCtx(t, &platformStub{})
	t.Cleanup(func() { db.Close() })
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO saas_accounts (id, project_id, customer_id, slug, owner_email, plan_key, status) VALUES
		('sac_a', 'proj-test', 1, 'acme', 'owner@acme.test', 'free', 'active'),
		('sac_b', 'proj-test', 2, 'beta-co', 'Boss@Beta.test', 'free', 'past_due'),
		('sac_c', 'proj-test', 3, 'gamma_1', 'x@gamma.test', 'free', 'active')`)
	exec(`INSERT INTO saas_customers (id, project_id, email) VALUES (1, 'proj-test', 'owner@acme.test'), (2, 'proj-test', 'boss@beta.test'), (3, 'proj-test', 'x@gamma.test')`)
	exec(`INSERT INTO saas_events (project_id, account_id, event_type, payload_json, created_at) VALUES
		('proj-test', 'sac_a', 'account.created', '{"plan_key":"free"}', '2026-12-01 10:00:00'),
		('other', 'sac_a', 'account.created', '{}', '2026-12-01 12:00:00')`)
	exec(`INSERT INTO saas_fulfillment_runs (project_id, account_id, plan_action_id, event, app_name, tool_name, status, error, created_at, updated_at, completed_at, transition_id) VALUES
		('proj-test', 'sac_a', 1, 'account_active', 'mail', 'mailbox_create', 'failed', 'quota exceeded', '2026-12-01 11:00:00', '2026-12-01 11:00:00', '2026-12-01T11:00:00Z', 't1'),
		('proj-test', 'sac_b', 1, 'account_active', 'mail', 'mailbox_create', 'succeeded', '', '2026-12-01 09:00:00', '2026-12-01 09:00:00', '2026-12-01T09:00:00Z', 't2')`)
	exec(`INSERT INTO saas_checkouts (id, project_id, idempotency_key, request_fingerprint, customer_id, account_id, plan_key, slug, owner_email, status, last_error, updated_at) VALUES
		('chk_1', 'proj-test', 'k1', 'f1', 2, 'sac_b', 'free', 'beta-co', 'boss@beta.test', 'failed', 'card declined', '2026-12-01 13:00:00')`)
	exec(`INSERT INTO saas_plan_changes (id, project_id, account_id, subscription_id, idempotency_key, request_fingerprint, from_plan_key, target_plan_key, change_kind, effective_mode, proration_policy, status, updated_at) VALUES
		('pch_1', 'proj-test', 'sac_a', 5, 'k2', 'f2', 'free', 'pro', 'upgrade', 'immediate', 'prorate', 'applied', '2026-12-01 08:00:00')`)
	return &App{}, ctx, db
}

func activityItems(t *testing.T, app *App, ctx *sdk.AppCtx, args map[string]any) []*ActivityItem {
	t.Helper()
	out, err := app.toolActivityList(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	return out.(map[string]any)["items"].([]*ActivityItem)
}

func TestV0210_ActivityMergesNewestFirst(t *testing.T) {
	app, ctx, _ := seedActivity(t)
	items := activityItems(t, app, ctx, map[string]any{})
	var got []string
	for _, it := range items {
		got = append(got, it.Kind+":"+it.ID)
	}
	want := []string{"checkout:chk_1", "fulfillment:1", "event:1", "fulfillment:2", "plan_change:pch_1"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order: got %v, want %v", got, want)
		}
	}
	first := items[0]
	if first.AccountSlug != "beta-co" || first.Error != "card declined" || first.At != "2026-12-01T13:00:00Z" || first.Detail == nil {
		t.Fatalf("checkout item: %+v", first)
	}
	if items[1].Title != "mail.mailbox_create" || items[1].Status != "failed" || items[1].Type != "account_active" {
		t.Fatalf("fulfillment item: %+v", items[1])
	}
}

func TestV0210_ActivityFilters(t *testing.T) {
	app, ctx, _ := seedActivity(t)
	items := activityItems(t, app, ctx, map[string]any{"problems": true})
	if len(items) != 2 || items[0].ID != "chk_1" || items[1].ID != "1" {
		t.Fatalf("problems: %+v", items)
	}
	items = activityItems(t, app, ctx, map[string]any{"account_id": "sac_a"})
	if len(items) != 3 {
		t.Fatalf("account filter: %d items", len(items))
	}
	for _, it := range items {
		if it.AccountID != "sac_a" {
			t.Fatalf("other account leaked: %+v", it)
		}
	}
	items = activityItems(t, app, ctx, map[string]any{"kind": "plan_change"})
	if len(items) != 1 || items[0].Title != "free to pro" {
		t.Fatalf("kind filter: %+v", items)
	}
	out, err := app.toolActivityList(ctx, map[string]any{"limit": 2})
	if err != nil {
		t.Fatal(err)
	}
	items = out.(map[string]any)["items"].([]*ActivityItem)
	if len(items) != 2 || out.(map[string]any)["has_more"] != true {
		t.Fatalf("paging: %+v", out)
	}
	if _, err := app.toolActivityList(ctx, map[string]any{"kind": "nope"}); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestV0210_AccountSearchQ(t *testing.T) {
	app, ctx, _ := seedActivity(t)
	search := func(q string) []string {
		t.Helper()
		out, err := app.toolAccountList(ctx, map[string]any{"q": q})
		if err != nil {
			t.Fatal(err)
		}
		var slugs []string
		for _, a := range out.(map[string]any)["accounts"].([]*Account) {
			slugs = append(slugs, a.Slug)
		}
		return slugs
	}
	if got := search("BETA"); len(got) != 1 || got[0] != "beta-co" {
		t.Fatalf("email/slug search: %v", got)
	}
	if got := search("sac_c"); len(got) != 1 || got[0] != "gamma_1" {
		t.Fatalf("id search: %v", got)
	}
	// "_" is literal, not a LIKE wildcard.
	if got := search("a_1"); len(got) != 1 || got[0] != "gamma_1" {
		t.Fatalf("escaped underscore: %v", got)
	}
	if got := search("gamm_"); len(got) != 0 {
		t.Fatalf("underscore matched a wildcard: %v", got)
	}
}
