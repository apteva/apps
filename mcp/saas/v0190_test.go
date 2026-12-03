package main

import (
	"strings"
	"testing"

	tk "github.com/apteva/app-sdk/testkit"
)

// SaaS v0.19.0: saas_account_metadata_set and the account list metadata filter.

func (e *addonEnv) setMeta(meta map[string]any) (map[string]any, error) {
	out, err := e.app.toolAccountMetadataSet(e.ctx, map[string]any{"account_id": e.acct.ID, "metadata": meta})
	if err != nil {
		return nil, err
	}
	return asMap(e.t, out), nil
}

func (e *addonEnv) accountMeta() map[string]any {
	e.t.Helper()
	acct, err := dbAccountGet(e.ctx.AppDB(), projectID(e.ctx, nil), e.acct.ID)
	if err != nil || acct == nil {
		e.t.Fatalf("acct=%v err=%v", acct, err)
	}
	return mapFromAny(acct.Metadata)
}

func TestV0190_MetadataSetMergesAndRemoves(t *testing.T) {
	e := setupAddons(t, nil)
	recorder := tk.NewEmitRecorder()
	e.ctx.SetEmitter(recorder)
	before := e.accountMeta()
	out, err := e.setMeta(map[string]any{"mail_name": "acme", "region": "eu", "prefs": map[string]any{"theme": "dark"}, "with.dot": 1})
	if err != nil {
		t.Fatal(err)
	}
	if acct := out["account"].(*Account); mapFromAny(acct.Metadata)["mail_name"] != "acme" {
		t.Fatalf("returned account=%v", acct.Metadata)
	}
	meta := e.accountMeta()
	if meta["mail_name"] != "acme" || meta["region"] != "eu" || mapFromAny(meta["prefs"])["theme"] != "dark" || int64FromAny(meta["with.dot"]) != 1 {
		t.Fatalf("meta=%v", meta)
	}
	for k, v := range before {
		if meta[k] == nil && v != nil {
			t.Fatalf("lost key %s", k)
		}
	}
	// null removes; other keys stay.
	if _, err := e.setMeta(map[string]any{"region": nil}); err != nil {
		t.Fatal(err)
	}
	if meta := e.accountMeta(); meta["region"] != nil || meta["mail_name"] != "acme" {
		t.Fatalf("meta=%v", meta)
	}
	ev := recorder.EventsByTopic("saas.account.metadata_changed")
	if len(ev) != 2 {
		t.Fatalf("events=%d", len(ev))
	}
	if d := mapFromAny(ev[1].Data); len(sliceFromAny(d["unset"])) != 1 || len(sliceFromAny(d["set"])) != 0 {
		t.Fatalf("payload=%v", d)
	}
}

func TestV0190_MetadataSetKeepsConcurrentSaaSKeys(t *testing.T) {
	e := setupAddons(t, nil)
	// Something else in SaaS writes after the caller last read the account.
	if _, err := e.ctx.AppDB().Exec(`UPDATE saas_accounts SET metadata_json=json_set(metadata_json, '$.past_due_since', '2026-12-01T00:00:00Z') WHERE id=?`, e.acct.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.setMeta(map[string]any{"mail_name": "acme"}); err != nil {
		t.Fatal(err)
	}
	if meta := e.accountMeta(); meta["past_due_since"] != "2026-12-01T00:00:00Z" || meta["mail_name"] != "acme" {
		t.Fatalf("meta=%v", meta)
	}
}

func TestV0190_MetadataSetRefuses(t *testing.T) {
	e := setupAddons(t, nil)
	if _, err := e.app.toolPlanActionAdd(e.ctx, map[string]any{"plan_key": "go", "event": "account_active", "app_name": "instances", "tool_name": "create",
		"store": map[string]any{"metadata.instance.id": "id"}}); err != nil {
		t.Fatal(err)
	}
	cases := map[string]map[string]any{
		"owned by SaaS":               {"checkout_id": "x"},
		"included_usage_state":        {"included_usage_state": nil},
		"addons":                      {"addons": map[string]any{}},
		"stored by plan go's actions": {"instance": "i-1"},
		"limit is 16384":              {"blob": strings.Repeat("x", 16<<10)},
		"must not contain quotes":     {`a"b`: 1},
		"no keys":                     {},
	}
	for want, meta := range cases {
		if _, err := e.setMeta(meta); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v: err=%v, want %q", meta, err, want)
		}
	}
	if _, err := e.app.toolAccountMetadataSet(e.ctx, map[string]any{"account_id": e.acct.ID, "metadata": "x"}); err == nil {
		t.Fatal("non-object accepted")
	}
	if _, err := e.app.toolAccountMetadataSet(e.ctx, map[string]any{"account_id": "nope", "metadata": map[string]any{"a": 1}}); err == nil {
		t.Fatal("unknown account accepted")
	}
	// A refused call changes nothing.
	if _, has := e.accountMeta()["blob"]; has {
		t.Fatal("refused call wrote")
	}
}

func TestV0190_AccountListMetadataFilter(t *testing.T) {
	e := setupAddons(t, nil)
	if _, err := e.setMeta(map[string]any{"mail_name": "acme", "seats": 3, "beta": true}); err != nil {
		t.Fatal(err)
	}
	other, err := e.app.toolAccountCreate(e.ctx, map[string]any{"owner_email": "b@example.com", "slug": "beta-co", "plan_key": "go"})
	if err != nil {
		t.Fatal(err)
	}
	_ = other
	list := func(args map[string]any) []string {
		t.Helper()
		out, err := e.app.toolAccountList(e.ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, raw := range sliceFromAny(asMap(t, out)["accounts"]) {
			m := mapFromAny(raw)
			ids = append(ids, firstNonEmpty(strArg(m, "id"), strArg(mapFromAny(m["account"]), "id")))
		}
		return ids
	}
	cases := []struct {
		args map[string]any
		want int
	}{
		{map[string]any{"metadata_key": "mail_name", "metadata_value": "acme"}, 1},
		{map[string]any{"metadata_key": "mail_name", "metadata_value": "other"}, 0},
		{map[string]any{"metadata_key": "mail_name"}, 1},
		{map[string]any{"metadata_key": "seats", "metadata_value": float64(3)}, 1},
		{map[string]any{"metadata_key": "beta", "metadata_value": true}, 1},
		{map[string]any{"metadata_key": "beta", "metadata_value": false}, 0},
		{map[string]any{}, 2},
	}
	for _, c := range cases {
		if got := list(c.args); len(got) != c.want {
			t.Fatalf("%v: got %v, want %d", c.args, got, c.want)
		}
	}
	if got := list(map[string]any{"metadata_key": "mail_name", "metadata_value": "acme"}); got[0] != e.acct.ID {
		t.Fatalf("got %v", got)
	}
	if _, err := e.app.toolAccountList(e.ctx, map[string]any{"metadata_value": "acme"}); err == nil {
		t.Fatal("metadata_value without key accepted")
	}
}

func TestV0190_CheckoutDropsOwnedKeys(t *testing.T) {
	e := setupAddons(t, nil)
	out, err := e.app.toolCheckoutCreate(e.ctx, map[string]any{"owner_email": "c@example.com", "slug": "ck", "plan_key": "go",
		"metadata": map[string]any{"initial_admin_password": "p", "included_usage_state": map[string]any{"x": 1}, "connections": "c"}})
	if err != nil {
		t.Fatal(err)
	}
	acct := out.(map[string]any)["account"].(*Account)
	fresh, _ := dbAccountGet(e.ctx.AppDB(), projectID(e.ctx, nil), acct.ID)
	meta := mapFromAny(fresh.Metadata)
	if meta["initial_admin_password"] != "p" || meta["connections"] != nil || mapFromAny(meta["included_usage_state"])["x"] != nil {
		t.Fatalf("meta=%v", meta)
	}
}
