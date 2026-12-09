package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/apteva/app-sdk/testkit"
)

func mcpCall(t *testing.T, a *App, name string, args map[string]any) (any, error) {
	t.Helper()
	for _, tool := range a.MCPTools() {
		if tool.Name == name {
			return tool.HandlerCtx(context.Background(), a.app, args)
		}
	}
	t.Fatalf("%s was not registered", name)
	return nil, nil
}

func TestLinkDefaultsToPublishedRevision(t *testing.T) {
	ctx := testkit.NewAppCtx(t, "apteva.yaml", testkit.WithProjectID("project-a"),
		testkit.WithConfig(map[string]string{"public_base_url": "https://agents.example.com/api/apps/proposals"}))
	a := &App{}
	if err := a.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	live := draftAndPublish(t, a)

	// Omitting revision_id shares the published revision: the call that failed
	// with "proposal not found" in production.
	got, err := mcpCall(t, a, "proposals_link_create", map[string]any{"proposal_id": live.ProposalID})
	if err != nil {
		t.Fatalf("link without revision_id: %v", err)
	}
	link, _ := got.(map[string]any)["url"].(string)
	if !strings.HasSuffix(link, "#"+a.store.token(a.project, live)) {
		t.Fatalf("link without revision_id = %q, want the published revision's token", link)
	}
	explicit, err := mcpCall(t, a, "proposals_link_create", map[string]any{"proposal_id": live.ProposalID, "revision_id": live.ID})
	if err != nil || explicit.(map[string]any)["url"] != link {
		t.Fatalf("explicit revision gave a different link: %v, %v", explicit, err)
	}

	// A revision of another proposal is named as such, not as a missing proposal.
	other := draftAndPublish(t, a)
	_, err = mcpCall(t, a, "proposals_link_create", map[string]any{"proposal_id": live.ProposalID, "revision_id": other.ID})
	if err == nil || errors.Is(err, errNotFound) || !strings.Contains(err.Error(), "is not a revision of proposal") {
		t.Fatalf("foreign revision: %v", err)
	}

	// A proposal with only a draft explains what to do.
	d, err := a.store.create(context.Background(), a.project, sampleContent())
	if err != nil {
		t.Fatal(err)
	}
	_, err = mcpCall(t, a, "proposals_link_create", map[string]any{"proposal_id": d.ID})
	if err == nil || !strings.Contains(err.Error(), "no published revision") {
		t.Fatalf("draft-only proposal: %v", err)
	}
	_, err = mcpCall(t, a, "proposals_link_create", map[string]any{"proposal_id": d.ID, "revision_id": d.Revisions[0].ID})
	if err == nil || !strings.Contains(err.Error(), "is draft, not open") {
		t.Fatalf("draft revision: %v", err)
	}

	// An unknown proposal is still not found.
	if _, err := mcpCall(t, a, "proposals_link_create", map[string]any{"proposal_id": 999}); !errors.Is(err, errNotFound) {
		t.Fatalf("unknown proposal: %v", err)
	}
}

func TestRevisionToolsNameMissingRevision(t *testing.T) {
	a := newTestApp(t)
	live := draftAndPublish(t, a)
	for _, name := range []string{"proposals_update_draft", "proposals_publish", "proposals_withdraw", "proposals_preview"} {
		_, err := mcpCall(t, a, name, map[string]any{"proposal_id": live.ProposalID, "version": 1, "content": sampleContent()})
		if err == nil || !strings.Contains(err.Error(), "revision_id is required") {
			t.Fatalf("%s without revision_id: %v", name, err)
		}
	}
	other := draftAndPublish(t, a)
	for _, name := range []string{"proposals_preview", "proposals_withdraw"} {
		_, err := mcpCall(t, a, name, map[string]any{"proposal_id": live.ProposalID, "revision_id": other.ID})
		if err == nil || !strings.Contains(err.Error(), "is not a revision of proposal") {
			t.Fatalf("%s with a foreign revision: %v", name, err)
		}
	}
}

func TestSharingToolsDoNotRequireRevision(t *testing.T) {
	a := newTestApp(t)
	for _, tool := range a.MCPTools() {
		if tool.Name != "proposals_link_create" && tool.Name != "proposals_send" {
			continue
		}
		required, _ := tool.InputSchema["required"].([]string)
		for _, field := range required {
			if field == "revision_id" {
				t.Fatalf("%s still requires revision_id", tool.Name)
			}
		}
	}
}
