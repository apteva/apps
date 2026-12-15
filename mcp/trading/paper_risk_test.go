package main

import (
	"context"
	"testing"
)

func TestRiskReportsScope(t *testing.T) {
	ctx := newTestCtx(t)
	id := mustCreatePortfolio(t, ctx, "Risk reports", []string{"equity"})
	args := map[string]any{"portfolio_id": id, "_project_id": "test-proj"}
	if _, err := publishPaperRisk(context.Background(), ctx, args); err == nil {
		t.Fatal("untrusted caller wrote report")
	}
	if err := reportPortfolio(ctx, "another", id); err == nil {
		t.Fatal("cross-project read")
	}
	if err := reportPortfolio(ctx, "test-proj", id); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.AppDB().Exec("UPDATE portfolios SET execution_environment='broker_paper' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if err := reportPortfolio(ctx, "test-proj", id); err == nil {
		t.Fatal("broker accepted")
	}
}
