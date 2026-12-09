package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestDashboardBrowsePaginatesFoldersAndFiles(t *testing.T) {
	ctx := newTestCtx(t)
	db := ctx.AppDB()
	add := func(project, name, folder string, i int) {
		t.Helper()
		if _, err := db.Exec("INSERT INTO files(project_id,name,folder,storage_key) VALUES(?,?,?,?)",
			project, name, folder, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 121; i++ {
		add("test-proj", fmt.Sprintf("Photo %d.jpg", i), "/pictures/", i)
	}
	for i := 0; i < 26; i++ {
		add("test-proj", ".placeholder", fmt.Sprintf("/mixed/Folder %d/", i), 200+i)
	}
	add("test-proj", ".placeholder", "/mixed/", 232)
	add("test-proj", "Cover.txt", "/mixed/", 233)
	add("other-project", "Other.jpg", "/pictures/", 234)
	if _, err := db.Exec("UPDATE files SET deleted_at=CURRENT_TIMESTAMP WHERE storage_key='121'"); err != nil {
		t.Fatal(err)
	}
	add("test-proj", "Photo 121.jpg", "/pictures/", 235)

	request := func(query string, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/browse?"+query, nil)
		if auth {
			req.Header.Set("X-User-ID", "1")
		}
		rec := httptest.NewRecorder()
		(&App{}).httpBrowse(rec, req)
		return rec
	}
	read := func(query string) browsePage {
		t.Helper()
		rec := request(query, true)
		if rec.Code != 200 {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		var got browsePage
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if rec := request("folder=/pictures/", false); rec.Code != http.StatusForbidden {
		t.Fatalf("anonymous status %d", rec.Code)
	}
	var seen int
	for offset := 0; offset < 121; offset += 25 {
		result := read(fmt.Sprintf("folder=/pictures/&offset=%d", offset))
		if result.Offset != offset || result.Total != 121 || result.TotalFiles != 121 || result.TotalFolders != 0 ||
			len(result.Files) != min(25, 121-offset) {
			t.Fatalf("invalid page at %d: %+v", offset, result)
		}
		for _, file := range result.Files {
			seen++
			if file.Name != fmt.Sprintf("Photo %d.jpg", seen) || file.IDString != strconv.FormatInt(file.ID, 10) ||
				!file.HasThumbnail || file.StorageKey != "" {
				t.Fatalf("unexpected file %d: %+v", seen, file)
			}
		}
	}
	mixed := read("folder=/mixed/&offset=25")
	if mixed.Total != 27 || mixed.TotalFolders != 26 || mixed.TotalFiles != 1 || len(mixed.Folders) != 1 ||
		mixed.Folders[0].Name != "Folder 25" || len(mixed.Files) != 1 || mixed.Files[0].Name != "Cover.txt" {
		t.Fatalf("mixed page: %+v", mixed)
	}
	descending := read("folder=/pictures/&limit=50&sort=name_desc")
	if len(descending.Files) != 50 || descending.Files[0].Name != "Photo 121.jpg" {
		t.Fatalf("descending: %+v", descending)
	}
	if _, err := db.Exec("UPDATE files SET deleted_at=CURRENT_TIMESTAMP WHERE project_id='test-proj' AND folder='/pictures/' AND (CAST(storage_key AS INTEGER) >= 100)"); err != nil {
		t.Fatal(err)
	}
	last := read("folder=/pictures/&offset=100")
	if last.Offset != 75 || last.Total != 99 || len(last.Files) != 24 {
		t.Fatalf("clamped page: %+v", last)
	}
}

func TestDashboardThumbnailAuthorizesBeforeServingOrRevalidating(t *testing.T) {
	ctx := newTestCtx(t)
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 400, 200))); err != nil {
		t.Fatal(err)
	}
	file := mustUploadTyped(t, ctx, "photo.png", "image/png", original.String())
	t.Setenv("APTEVA_PROJECT_ID", "")
	request := func(project, match string, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/files/%d/thumbnail?project_id=%s", file.ID, project), nil)
		if auth {
			req.Header.Set("X-User-ID", "1")
		}
		req.Header.Set("If-None-Match", match)
		rec := httptest.NewRecorder()
		(&App{}).handleFilesItem(rec, req)
		return rec
	}
	rec := request("test-proj", "", true)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" ||
		rec.Header().Get("Cache-Control") != "private, no-cache" || rec.Header().Get("ETag") == "" {
		t.Fatalf("thumbnail status %d headers %v", rec.Code, rec.Header())
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(rec.Body.Bytes()))
	if err != nil || cfg.Width != 96 || cfg.Height != 48 {
		t.Fatalf("thumbnail dimensions %+v (%v)", cfg, err)
	}
	etag := rec.Header().Get("ETag")
	if got := request("test-proj", etag, true); got.Code != http.StatusNotModified || got.Body.Len() != 0 {
		t.Fatalf("authorized revalidation %d", got.Code)
	}
	if got := request("test-proj", etag, false); got.Code != http.StatusForbidden {
		t.Fatalf("anonymous revalidation %d", got.Code)
	}
	if got := request("other-project", etag, true); got.Code != http.StatusNotFound {
		t.Fatalf("cross-project revalidation %d", got.Code)
	}
	if _, err := ctx.AppDB().Exec("UPDATE files SET deleted_at=CURRENT_TIMESTAMP WHERE id = ?", file.ID); err != nil {
		t.Fatal(err)
	}
	if got := request("test-proj", etag, true); got.Code != http.StatusNotFound {
		t.Fatalf("deleted thumbnail revalidation %d", got.Code)
	}
}

func TestPosterCreatesSmallJPEGWhenFFmpegIsAvailable(t *testing.T) {
	if posterFFmpeg == "" {
		t.Skip("FFmpeg is optional")
	}
	input := filepath.Join(t.TempDir(), "sample.mp4")
	cmd := exec.CommandContext(t.Context(), posterFFmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i",
		"color=c=blue:s=160x80:d=0.1", "-c:v", "mpeg4", input)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("video fixture: %v: %s", err, output)
	}
	ctx := newTestCtx(t)
	source, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	file := mustUploadTyped(t, ctx, "sample.mp4", "video/mp4", string(source))
	poster, err := generateThumbnail(t.Context(), file, thumbnailKind(file))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(poster))
	if err != nil || cfg.Width != 96 || cfg.Height != 48 {
		t.Fatalf("poster dimensions %+v (%v)", cfg, err)
	}
}

// A deep page of a large folder sorts the whole folder. It must run on the
// read pool so it never holds the single writer connection uploads need.
func TestDashboardBrowseDoesNotNeedTheWriter(t *testing.T) {
	ctx := newTestCtx(t)
	writer := ctx.AppDB()
	if _, err := writer.Exec("INSERT INTO files(project_id,name,folder,storage_key) VALUES('test-proj','a.jpg','/pics/','k1')"); err != nil {
		t.Fatal(err)
	}
	// A separate read pool with the same schema stands in for production's.
	reader, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "read.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	rows, err := writer.Query("SELECT sql FROM sqlite_master WHERE type='table' AND sql IS NOT NULL AND name NOT LIKE 'sqlite_%'")
	if err != nil {
		t.Fatal(err)
	}
	var schema []string
	for rows.Next() {
		var stmt string
		_ = rows.Scan(&stmt)
		schema = append(schema, stmt)
	}
	rows.Close()
	for _, stmt := range append(schema, "INSERT INTO files(project_id,name,folder,storage_key) VALUES('test-proj','a.jpg','/pics/','k1')") {
		if _, err := reader.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	defer ctx.SetAppReadDBForTest(reader)()

	// Take the writer's only connection, as a long upload commit would.
	writer.SetMaxOpenConns(1)
	held, err := writer.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/browse?folder=/pics/", nil)
		req.Header.Set("X-User-ID", "1")
		rec := httptest.NewRecorder()
		(&App{}).httpBrowse(rec, req)
		done <- rec
	}()
	select {
	case rec := <-done:
		var page browsePage
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || page.TotalFiles != 1 {
			t.Fatalf("browse: %d %s", rec.Code, rec.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("browse waited for the writer connection")
	}
}
