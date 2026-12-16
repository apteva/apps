package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGigDeliveryExplicitOnly(t *testing.T) {
	ctx := newTestCtx(t)
	hash := strings.Repeat("a", 64)
	f := StorageFile{ID: 91, Name: "test.mp4", ContentType: "video/mp4", Source: "gigs-worker", SHA256: hash, Folder: "/.gigs/submissions/42/"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ids") != "91" || r.URL.Query().Get("project_id") != testProj {
			http.Error(w, "scope", 400)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"files": []StorageFile{f}})
	}))
	defer srv.Close()
	t.Setenv("APTEVA_GATEWAY_URL", srv.URL)
	t.Setenv("APTEVA_OUTBOUND_TOKEN", "test")
	if len(filterMediaFiles([]StorageFile{f})) != 0 {
		t.Fatal("hidden drafts discovered")
	}
	check := func(n int) {
		t.Helper()
		got, err := resolvePendingIndexerFiles(t.Context(), newStorageClient(), ctx.AppDB(), testProj, 10)
		if err != nil || len(got) != n {
			t.Fatalf("got %v, %v, expected %d", got, err, n)
		}
	}
	check(0)
	for _, sig := range []string{strings.Repeat("b", 64), hash, hash} {
		_, err := (&App{}).toolIndexGigDelivery(ctx, map[string]any{"file_id": "91", "sha256": sig})
		if (err == nil) != (sig == hash) {
			t.Fatalf("unexpected delivery result %v", err)
		}
	}
	check(1)
	if err := queueGigDelivery(ctx.AppDB(), "another-project", "91", hash); err == nil {
		t.Fatal("changed project")
	}
	other := f
	other.SHA256 = strings.Repeat("c", 64)
	if matchesGigDelivery(ctx.AppDB(), testProj, &other) {
		t.Fatal("checksum changed")
	}
}
