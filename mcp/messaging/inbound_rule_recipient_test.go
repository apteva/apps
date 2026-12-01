package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func TestInboundRuleRecipient(t *testing.T) {
	cases := []struct {
		domain, requested, want string
		ok                      bool
	}{
		{"acme.apteva.dev", "", "acme.apteva.dev", true},
		{"acme.apteva.dev", "ACME.apteva.dev", "acme.apteva.dev", true},
		{"acme.apteva.dev", ".apteva.dev", ".apteva.dev", true},
		{"acme.apteva.dev", ".dev", "", false},
		{"acme.apteva.dev", "apteva.dev", "", false},
		{"acme.apteva.dev", ".example.com", "", false},
	}
	for _, c := range cases {
		got, err := inboundRuleRecipient(c.domain, c.requested)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("inboundRuleRecipient(%q, %q) = %q, %v", c.domain, c.requested, got, err)
		}
	}
}

func TestMergeRuleRecipients(t *testing.T) {
	cases := []struct {
		name              string
		existing          []string
		domain, recipient string
		want              []string
		changed           bool
	}{
		{"adds domain", []string{"other.com"}, "a.apteva.dev", "", []string{"other.com", "a.apteva.dev"}, true},
		{"exact already there", []string{"a.apteva.dev"}, "a.apteva.dev", "", []string{"a.apteva.dev"}, false},
		{"parent covers domain", []string{".apteva.dev"}, "b.apteva.dev", "", []string{".apteva.dev"}, false},
		{"parent requested and present", []string{"x.com", ".apteva.dev"}, "b.apteva.dev", ".apteva.dev", []string{"x.com", ".apteva.dev"}, false},
		{"parent replaces covered subdomains", []string{"a.apteva.dev", "x.com", "c.apteva.dev"}, "b.apteva.dev", ".apteva.dev", []string{"x.com", ".apteva.dev"}, true},
		{"parent leaves other domains", []string{"apteva.dev", "x.com"}, "b.apteva.dev", ".apteva.dev", []string{"apteva.dev", "x.com", ".apteva.dev"}, true},
	}
	for _, c := range cases {
		got, changed := mergeRuleRecipients(c.existing, c.domain, c.recipient)
		if changed != c.changed || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v changed=%v, want %v changed=%v", c.name, got, changed, c.want, c.changed)
		}
	}
}

func TestRemoveRuleRecipient(t *testing.T) {
	got, changed := removeRuleRecipient([]string{"a.apteva.dev", ".apteva.dev", "x.com"}, "a.apteva.dev")
	if !changed || !reflect.DeepEqual(got, []string{".apteva.dev", "x.com"}) {
		t.Fatalf("got %v changed=%v", got, changed)
	}
	got, changed = removeRuleRecipient([]string{".apteva.dev"}, "b.apteva.dev")
	if changed || !reflect.DeepEqual(got, []string{".apteva.dev"}) {
		t.Fatalf("parent entry must stay: got %v changed=%v", got, changed)
	}
}

// A domain with both a senders row and an identities row: deleting it drops
// its own receipt-rule entry, retires both rows and (unless kept) deletes the
// SES identity.
func seedInboundDomain(t *testing.T, plat *stubPlatform, recipients string) *sdk.AppCtx {
	t.Helper()
	rule := strings.Replace(sesDescribeReceiptRuleReal, `["existing-one.com","existing-two.com"]`, recipients, 1)
	plat.replyByTool = map[string]*sdk.ExecuteResult{
		"describe_receipt_rule": {Success: true, Data: json.RawMessage(rule)},
		"update_receipt_rule":   {Success: true, Data: json.RawMessage(`{}`)},
		"delete_receipt_rule":   {Success: true, Data: json.RawMessage(`{}`)},
		"delete_identity":       {Success: true, Data: json.RawMessage(`{}`)},
	}
	ctx := newTestCtx(t, plat)
	preseedSender(t, ctx, senderUpsert{
		Channel: "email", Address: "acme.apteva.dev", Kind: "email_domain",
		Provider: "aws-ses", ProviderIdentityID: "acme.apteva.dev",
		Verified: true, VerificationStatus: "verified", SendingEnabled: true,
	})
	if _, err := dbUpsertIdentity(ctx.AppDB(), &identityUpsert{
		ProjectID: "test-proj", Kind: "email_domain", Address: "acme.apteva.dev", Provider: "aws-ses",
		Verified: true, VerificationStatus: "verified", InboundBootstrapped: true,
		InboundConfig: `{"rule_set_name":"apteva-default","rule_name":"messaging-inbound-47"}`,
	}); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func toolsCalled(plat *stubPlatform) []string {
	out := []string{}
	for _, c := range plat.executeCalls {
		out = append(out, c.Tool)
	}
	return out
}

func TestSendersDelete_DomainLeavesReceiptRule(t *testing.T) {
	plat := &stubPlatform{}
	ctx := seedInboundDomain(t, plat, `["acme.apteva.dev","other.com"]`)
	if _, err := (&App{}).toolSendersDelete(ctx, map[string]any{"address": "acme.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	if got := toolsCalled(plat); !reflect.DeepEqual(got, []string{"describe_receipt_rule", "update_receipt_rule", "delete_identity"}) {
		t.Fatalf("calls=%v", got)
	}
	upd := plat.executeCalls[1].Input
	if upd["Rule.Recipients.member.1"] != "other.com" || upd["Rule.Recipients.member.2"] != nil {
		t.Fatalf("rule recipients after delete: %v", upd)
	}
	if id, _ := dbFindIdentity(ctx.AppDB(), "test-proj", "email_domain", "acme.apteva.dev"); id == nil || id.DeletedAt == nil {
		t.Fatalf("identity row should be retired: %+v", id)
	}
}

func TestSendersDelete_ParentEntryStaysAndIdentityKept(t *testing.T) {
	plat := &stubPlatform{}
	ctx := seedInboundDomain(t, plat, `[".apteva.dev"]`)
	out, err := (&App{}).toolSendersDelete(ctx, map[string]any{"address": "acme.apteva.dev", "keep_provider_identity": true})
	if err != nil {
		t.Fatal(err)
	}
	if got := toolsCalled(plat); !reflect.DeepEqual(got, []string{"describe_receipt_rule"}) {
		t.Fatalf("parent entry must stay and SES identity must be kept; calls=%v", got)
	}
	if out.(map[string]any)["provider_identity_kept"] != true {
		t.Fatalf("result %v", out)
	}
	if row, _ := dbFindSender(ctx.AppDB(), "test-proj", "email", "acme.apteva.dev"); row == nil || row.DeletedAt == nil {
		t.Fatalf("sender row should be retired: %+v", row)
	}
}

func TestSendersDelete_LastRecipientDeletesRule(t *testing.T) {
	plat := &stubPlatform{}
	ctx := seedInboundDomain(t, plat, `["acme.apteva.dev"]`)
	if _, err := (&App{}).toolSendersDelete(ctx, map[string]any{"address": "acme.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	if got := toolsCalled(plat); !reflect.DeepEqual(got, []string{"describe_receipt_rule", "delete_receipt_rule", "delete_identity"}) {
		t.Fatalf("an empty recipient list would match all mail; calls=%v", got)
	}
}

func TestSendersDelete_AlreadyDeletedDomainLeavesReceiptRule(t *testing.T) {
	plat := &stubPlatform{}
	ctx := seedInboundDomain(t, plat, `["acme.apteva.dev","other.com"]`)
	if err := dbSoftDeleteIdentity(ctx.AppDB(), "test-proj", "email_domain", "acme.apteva.dev"); err != nil {
		t.Fatal(err)
	}
	if err := dbSoftDeleteSender(ctx.AppDB(), "test-proj", "email", "acme.apteva.dev"); err != nil {
		t.Fatal(err)
	}
	out, err := (&App{}).toolSendersDelete(ctx, map[string]any{"address": "acme.apteva.dev"})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["already_absent"] != true {
		t.Fatalf("result %v", out)
	}
	if got := toolsCalled(plat); !reflect.DeepEqual(got, []string{"describe_receipt_rule", "update_receipt_rule"}) {
		t.Fatalf("stale rule entry should be removed; calls=%v", got)
	}
}
