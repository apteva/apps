package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func browseNames(t *testing.T, query string) (browsePage, string) {
	t.Helper()
	w := serveJSON((&App{}).httpBrowse, "GET", "/browse?project_id=test-proj&"+query, "")
	var page browsePage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != 200 {
		t.Fatal(w.Code, err, w.Body)
	}
	names := []string{}
	for _, f := range page.Folders {
		names = append(names, f.Name+"/")
	}
	for _, f := range page.Files {
		names = append(names, f.Name)
	}
	return page, strings.Join(names, " ")
}

func TestBrowseSearchAndSort(t *testing.T) {
	ctx := newTestCtx(t)
	for i, f := range []struct{ name, folder, body string }{
		{"b.txt", "/", "333"}, {"a.txt", "/", "22222"}, {"c.txt", "/", "1"},
		{"a 100%.txt", "/docs/deep/", "x"}, {"A_other.txt", "/docs/", "y"}, {"a.txt", "/docsother/", "z"}, {"z.txt", "/docsother/", "zz"},
	} {
		file := mustUpload(t, ctx, f.name, f.folder, f.body)
		if _, err := ctx.AppDB().Exec(`UPDATE files SET updated_at=? WHERE id=?`, fmt.Sprintf("2026-01-0%d 00:00:00", 9-i), file.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := (&App{}).toolCreateFolderCtx(context.Background(), ctx, map[string]any{"path": "/a-empty/"}); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]string{
		"sort=name_asc":           "a-empty/ docs/ docsother/ a.txt b.txt c.txt",
		"sort=bogus;drop":         "a-empty/ docs/ docsother/ a.txt b.txt c.txt",
		"sort=size_desc":          "docs/ docsother/ a-empty/ a.txt b.txt c.txt",
		"sort=size_asc":           "a-empty/ docs/ docsother/ c.txt b.txt a.txt",
		"sort=modified_asc":       "docsother/ docs/ a-empty/ c.txt a.txt b.txt",
		"sort=modified_desc":      "a-empty/ docs/ docsother/ b.txt a.txt c.txt",
		"q=A.TXT":                 "a.txt a.txt",
		"q=100%25":                "a 100%.txt",
		"q=a_":                    "A_other.txt",
		"q=a&folder=/docs/":       "a 100%.txt A_other.txt",
		"q=placeholder":           "",
		"q=nothing&sort=size_asc": "",
	} {
		page, got := browseNames(t, strings.ReplaceAll(query, ";", "%3B"))
		if got != want || page.Total != len(page.Files)+len(page.Folders) {
			t.Errorf("%s: %q, want %q (total %d)", query, got, want, page.Total)
		}
	}
}

func TestDeleteFolder(t *testing.T) {
	ctx := newTestCtx(t)
	a := &App{cleanupWake: make(chan struct{}, 1)}
	inside := mustUpload(t, ctx, "a.txt", "/docs/", "a")
	for i := range folderDeleteBatch + 3 {
		mustUpload(t, ctx, fmt.Sprint(i), "/docs/deep/", fmt.Sprint(i))
	}
	outside := mustUpload(t, ctx, "a.txt", "/docsother/", "b")
	const path = "/folders?project_id=test-proj&path="
	for _, bad := range []string{"", "/", "/../x"} {
		if w := serveJSON(a.handleFolders, "DELETE", path+bad, ""); w.Code != 400 {
			t.Fatal(bad, w.Code)
		}
	}
	w := serveJSON(a.handleFolders, "DELETE", path+"/docs/", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf(`"deleted":%d`, folderDeleteBatch+4)) {
		t.Fatal(w.Code, w.Body)
	}
	if len(a.cleanupWake) != 1 {
		t.Fatal("byte cleanup was not started")
	}
	drainBlobCleanup(context.Background(), ctx)
	if _, err := os.Stat(blobPath(ctx, inside.SHA256, inside.StorageKey)); !os.IsNotExist(err) {
		t.Fatal("bytes were kept", err)
	}
	if _, err := os.Stat(blobPath(ctx, outside.SHA256, outside.StorageKey)); err != nil {
		t.Fatal("deleted a neighbouring folder", err)
	}
	if _, names := browseNames(t, ""); names != "docsother/" {
		t.Fatal(names)
	}
	if w := serveJSON(a.handleFolders, "DELETE", path+"/docs/", ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
}
