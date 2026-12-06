package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestBulkFilesValidatesScopesAndReportsIndividualResults(t *testing.T) {
	ctx := newTestCtx(t)
	first := mustUpload(t, ctx, "one.txt", "/source/", "one")
	second := mustUpload(t, ctx, "two.txt", "/source/", "two")
	result, err := ctx.AppDB().Exec(`INSERT INTO files(project_id,name,folder,storage_key)
		VALUES('other-project','other.txt','/source/','other-blob')`)
	if err != nil {
		t.Fatal(err)
	}
	other, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APTEVA_PROJECT_ID", "")

	asID := func(id int64) string { return strconv.FormatInt(id, 10) }
	call := func(body bulkFileRequest, auth bool, wantCode int) []bulkFileResult {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/files/bulk?project_id=test-proj", bytes.NewReader(raw))
		if auth {
			req.Header.Set("X-User-ID", "1")
		}
		rec := httptest.NewRecorder()
		(&App{}).httpBulkFiles(rec, req)
		if rec.Code != wantCode {
			t.Fatalf("status %d, want %d: %s", rec.Code, wantCode, rec.Body)
		}
		if wantCode != http.StatusOK {
			return nil
		}
		var payload struct{ Results []bulkFileResult }
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return payload.Results
	}

	files := []string{asID(first.ID), asID(second.ID)}
	call(bulkFileRequest{IDs: files, Action: "delete"}, false, http.StatusForbidden)
	call(bulkFileRequest{IDs: []string{files[0], files[0]}, Action: "delete"}, true, http.StatusBadRequest)
	call(bulkFileRequest{IDs: files, Action: "move", Folder: "/../"}, true, http.StatusBadRequest)
	moved := call(bulkFileRequest{IDs: append(files, asID(other)), Action: "move", Folder: "/archive/"}, true, http.StatusOK)
	if len(moved) != 3 || moved[0].Error != "" || moved[1].Error != "" || moved[2].Error == "" {
		t.Fatalf("move outcomes: %+v", moved)
	}
	inFolder, err := dbListFolder(ctx.AppDB(), "test-proj", "/archive/", false, 25)
	if err != nil || len(inFolder) != 2 {
		t.Fatalf("moved rows: %+v (%v)", inFolder, err)
	}
	for _, visibility := range []string{"public", "private"} {
		changed := call(bulkFileRequest{IDs: files, Action: "visibility", Visibility: visibility}, true, http.StatusOK)
		for i, item := range changed {
			f, err := dbGetByID(ctx.AppDB(), "test-proj", inFolder[i].ID)
			if item.Error != "" || err != nil || f == nil || f.Visibility != visibility {
				t.Fatalf("visibility %s: %+v, %+v, %v", visibility, item, f, err)
			}
		}
	}
	for range 2 {
		deleted := call(bulkFileRequest{IDs: append(files, asID(other)), Action: "delete"}, true, http.StatusOK)
		for _, item := range deleted {
			if item.Error != "" {
				t.Fatalf("delete outcome: %+v", item)
			}
		}
	}
	inFolder, err = dbListFolder(ctx.AppDB(), "test-proj", "/archive/", false, 25)
	if err != nil || len(inFolder) != 0 {
		t.Fatalf("archive after delete: %+v (%v)", inFolder, err)
	}
	unrelated, err := dbGetByID(ctx.AppDB(), "other-project", other)
	if err != nil || unrelated == nil || unrelated.Folder != "/source/" || unrelated.Visibility != "private" {
		t.Fatalf("unrelated file was changed: %+v (%v)", unrelated, err)
	}
}

func TestDashboardThumbnailSupportsCameraSizedJPEG(t *testing.T) {
	ctx := newTestCtx(t)
	var original bytes.Buffer
	if err := jpeg.Encode(&original, image.NewGray(image.Rect(0, 0, 3879, 5811)), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := readableImage(original.Bytes()); err == nil {
		t.Fatal("camera-sized image also bypassed the agent image budget")
	}
	file := mustUploadTyped(t, ctx, "camera.jpg", "image/jpeg", original.String())
	req := httptest.NewRequest(http.MethodGet, "/files/"+strconv.FormatInt(file.ID, 10)+"/thumbnail", nil)
	req.Header.Set("X-User-ID", "1")
	rec := httptest.NewRecorder()
	(&App{}).handleFilesItem(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("camera thumbnail status %d: %s", rec.Code, rec.Body)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(rec.Body.Bytes()))
	if err != nil || config.Width != 64 || config.Height != 96 {
		t.Fatalf("thumbnail dimensions %+v (%v)", config, err)
	}
}
