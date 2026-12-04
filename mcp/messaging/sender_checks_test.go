package main

// Messaging 0.21.0: parent identity validation + creator tracking.

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func mustIdentity(t *testing.T, ctx *sdk.AppCtx, pid, domain string) int64 {
	t.Helper()
	id, err := dbUpsertIdentity(ctx.AppDB(), &identityUpsert{ProjectID: pid, Kind: "email_domain", Address: domain, Provider: "aws-ses", ProviderConnectionID: 1, Verified: true, VerificationStatus: "verified"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mailbox(pid, addr string, parent int64) *senderUpsert {
	return &senderUpsert{ProjectID: pid, Channel: "email", Kind: "email_mailbox", Address: addr, Provider: "aws-ses", ProviderConnectionID: 1, Verified: true, ParentIdentityID: parent}
}

func TestUpsertSender_RefusesBadParent(t *testing.T) {
	ctx := newTestCtx(t, &stubPlatform{})
	db := ctx.AppDB()
	other := mustIdentity(t, ctx, "other-proj", "other.com")
	dead := mustIdentity(t, ctx, "test-proj", "dead.com")
	if err := dbSoftDeleteIdentity(db, "test-proj", "email_domain", "dead.com"); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		parent int64
		want   string
	}{
		"missing":       {999999, "does not exist"},
		"other project": {other, "another project"},
		"deleted":       {dead, "was deleted"},
	}
	for name, tc := range cases {
		if _, err := dbUpsertSender(db, mailbox("test-proj", "sylwia@ontapcomedy.com", tc.parent)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err=%v, want %q", name, err, tc.want)
		}
	}
	if s, _ := dbFindSender(db, "test-proj", "email", "sylwia@ontapcomedy.com"); s != nil {
		t.Fatalf("refused mailbox was saved: %+v", s)
	}
	live := mustIdentity(t, ctx, "test-proj", "ontapcomedy.com")
	if _, err := dbUpsertSender(db, mailbox("test-proj", "sylwia@ontapcomedy.com", live)); err != nil {
		t.Fatal(err)
	}
}

// The dead-link path: mailbox deleted, its domain deleted, mailbox
// re-created with no parent. The revived row must not keep the old link.
func TestUpsertSender_ReviveDropsOldParent(t *testing.T) {
	ctx := newTestCtx(t, &stubPlatform{})
	db := ctx.AppDB()
	pid := mustIdentity(t, ctx, "test-proj", "acme.com")
	if _, err := dbUpsertSender(db, mailbox("test-proj", "a@acme.com", pid)); err != nil {
		t.Fatal(err)
	}
	if err := dbSoftDeleteSender(db, "test-proj", "email", "a@acme.com"); err != nil {
		t.Fatal(err)
	}
	if err := dbSoftDeleteIdentity(db, "test-proj", "email_domain", "acme.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbUpsertSender(db, mailbox("test-proj", "a@acme.com", 0)); err != nil {
		t.Fatal(err)
	}
	s, _ := dbFindSender(db, "test-proj", "email", "a@acme.com")
	if s == nil || s.ParentIdentityID != nil {
		t.Fatalf("revived row kept parent: %+v", s)
	}
}

func TestRefreshSES_RelinksDeadParent(t *testing.T) {
	plat := &stubPlatform{replyByTool: map[string]*sdk.ExecuteResult{
		"list_identities": {Success: true, Status: 200, Data: json.RawMessage(
			`{"EmailIdentities":[{"IdentityName":"acme.com","IdentityType":"DOMAIN","SendingEnabled":true,"VerificationStatus":"SUCCESS"}],"NextToken":""}`)},
	}}
	ctx := newTestCtx(t, plat)
	db := ctx.AppDB()
	live := mustIdentity(t, ctx, "test-proj", "acme.com")
	if _, err := dbUpsertSender(db, mailbox("test-proj", "a@acme.com", live)); err != nil {
		t.Fatal(err)
	}
	// Simulate a legacy row pointing at an identity that no longer exists.
	if _, err := db.Exec(`UPDATE senders SET parent_identity_id=999999 WHERE address='a@acme.com'`); err != nil {
		t.Fatal(err)
	}
	if err := (&App{}).refreshSESIdentities(ctx, "test-proj", 1); err != nil {
		t.Fatal(err)
	}
	s, _ := dbFindSender(db, "test-proj", "email", "a@acme.com")
	if s == nil || s.ParentIdentityID == nil || *s.ParentIdentityID != live || !s.Verified {
		t.Fatalf("row=%+v", s)
	}
}

func TestCreatorFromCaller(t *testing.T) {
	cases := []struct {
		c    *sdk.Caller
		want creator
	}{
		{nil, creator{}},
		{&sdk.Caller{AgentID: 7, ThreadRole: "main"}, creator{"agent", "7", "main"}},
		{&sdk.Caller{AgentID: 7, AppName: "crm", AppInstallID: 12}, creator{"app", "12", "crm"}},
		{&sdk.Caller{SubjectType: "user", SubjectID: "u1", SubjectEmail: "a@b.c"}, creator{"user", "u1", "a@b.c"}},
	}
	for _, tc := range cases {
		if got := creatorFromCaller(tc.c); got != tc.want {
			t.Errorf("%+v -> %+v, want %+v", tc.c, got, tc.want)
		}
	}
	r := httptest.NewRequest("POST", "/senders/create", nil)
	r.Header.Set("X-Apteva-Operator-ID", "42")
	if got := creatorFromRequest(r); got != (creator{Type: "user", ID: "42"}) {
		t.Errorf("operator header -> %+v", got)
	}
}

func TestSendersCreate_RecordsCreator(t *testing.T) {
	plat := &stubPlatform{replyByTool: map[string]*sdk.ExecuteResult{
		"verify_domain": {Success: true, Status: 200, Data: json.RawMessage(`{"DkimAttributes":{"Tokens":["t1","t2","t3"],"Status":"PENDING"}}`)},
	}}
	ctx := newTestCtx(t, plat)
	app := &App{}
	agent := sdk.WithCaller(context.Background(), &sdk.Caller{AgentID: 5, ThreadRole: "main"})
	if _, err := app.toolSendersCreateCtx(agent, ctx, map[string]any{"address": "newdomain.com", "inbound": "false"}); err != nil {
		t.Fatal(err)
	}
	d, _ := dbFindIdentity(ctx.AppDB(), "test-proj", "email_domain", "newdomain.com")
	if d == nil || d.CreatedByType != "agent" || d.CreatedByID != "5" {
		t.Fatalf("domain creator=%+v", d)
	}
	// A second caller re-running the idempotent create doesn't take over.
	app2 := sdk.WithCaller(context.Background(), &sdk.Caller{AppName: "crm", AppInstallID: 9})
	if _, err := app.toolSendersCreateCtx(app2, ctx, map[string]any{"address": "newdomain.com", "inbound": "false"}); err != nil {
		t.Fatal(err)
	}
	d, _ = dbFindIdentity(ctx.AppDB(), "test-proj", "email_domain", "newdomain.com")
	if d.CreatedByType != "agent" {
		t.Fatalf("creator overwritten: %+v", d)
	}
	m := identityRowToMap(d)
	if by, _ := m["created_by"].(map[string]any); by["type"] != "agent" {
		t.Fatalf("created_by not exposed: %v", m)
	}
}
