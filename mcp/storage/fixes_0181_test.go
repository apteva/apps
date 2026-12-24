package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func serveJSON(handler http.HandlerFunc, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-User-ID", "1")
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func TestRenameFolderRefusesToMergeUnlessAsked(t *testing.T) {
	ctx := newTestCtx(t)
	mustUpload(t, ctx, "a.txt", "/A/", "one")
	mustUpload(t, ctx, "a.txt", "/B/sub/", "two")
	mustUpload(t, ctx, "up.txt", "/only/inner/", "three")
	a := &App{}
	const path = "/folders?project_id=test-proj"
	if w := serveJSON(a.handleFolders, "PATCH", path, `{"from":"/A/","to":"/B/"}`); w.Code != http.StatusConflict {
		t.Fatal(w.Code, w.Body)
	}
	if _, err := a.toolRenameFolderCtx(context.Background(), ctx, map[string]any{"from": "/A/", "to": "/B/"}); err == nil {
		t.Fatal("agent rename merged two folders silently")
	}
	if w := serveJSON(a.handleFolders, "PATCH", path, `{"from":"/A/","to":"/B/","merge":true}`); w.Code != 200 || strings.Contains(w.Body.String(), "files") {
		t.Fatal(w.Code, w.Body)
	}
	// Moving a folder's contents up into its own otherwise empty parent.
	if w := serveJSON(a.handleFolders, "PATCH", path, `{"from":"/only/inner/","to":"/only/"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := serveJSON(a.handleFolders, "PATCH", path, `{"from":"/gone/","to":"/C/"}`); w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
}

func TestPlainReuploadKeepsLaterChanges(t *testing.T) {
	ctx := newTestCtx(t)
	a := &App{}
	f := mustUpload(t, ctx, "p.txt", "/", "pub")
	if _, err := dbUpdate(ctx.AppDB(), "test-proj", f.ID, map[string]any{"visibility": "public", "tags": `["kept"]`}); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"name": "p.txt", "folder": "/", "content_base64": b64("pub")}
	out, err := a.toolUpload(ctx, args)
	if err != nil || out.(map[string]any)["was_existing"] != true {
		t.Fatal(out, err)
	}
	init := `{"filename":"p.txt","size":3,"sha256":"` + f.SHA256 + `","content_type":"application/octet-stream"%s}`
	if w := serveJSON(a.handleUploadsCollection, "POST", "/uploads?project_id=test-proj", fmt.Sprintf(init, "")); w.Code != 200 || !strings.Contains(w.Body.String(), `"was_existing":true`) {
		t.Fatal(w.Code, w.Body)
	}
	if w := serveJSON(a.handleUploadsCollection, "POST", "/uploads?project_id=test-proj", fmt.Sprintf(init, `,"visibility":"private"`)); w.Code != 409 {
		t.Fatal(w.Code, w.Body)
	}
	args["visibility"] = "private"
	if _, err = a.toolUpload(ctx, args); err == nil {
		t.Fatal("an explicit visibility must still conflict")
	}
	if g, _ := dbGetByID(ctx.AppDB(), "test-proj", f.ID); g.Visibility != "public" || len(g.Tags) != 1 {
		t.Fatalf("%+v", g)
	}
}

func TestHTTPStatusForMissingAndInvalid(t *testing.T) {
	ctx := newTestCtx(t)
	a := &App{}
	f := mustUpload(t, ctx, "a.txt", "/", "x")
	id := fmt.Sprintf("/files/%d", f.ID)
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"PATCH", "/files/999", `{"visibility":"public"}`, 404},
		{"PATCH", id, `{"name":""}`, 400},
		{"PATCH", id, `{"folder":"/../x"}`, 400},
		{"POST", id + "/url", `{"delivery":"nope"}`, 400},
		{"POST", id + "/url", `{"disposition":"nope"}`, 400},
	} {
		if w := serveJSON(a.handleFilesItem, c.method, c.path+"?project_id=test-proj", c.body); w.Code != c.want {
			t.Errorf("%s %s %s: %d %s", c.method, c.path, c.body, w.Code, w.Body)
		}
	}
	if w := serveJSON(a.httpFromURL, "POST", "/files/from-url?project_id=test-proj", `{"url":"ftp://x/y"}`); w.Code != 400 {
		t.Error(w.Code, w.Body)
	}
}

func TestEmptyFolderCountsNoFiles(t *testing.T) {
	ctx := newTestCtx(t)
	if _, err := (&App{}).toolCreateFolderCtx(context.Background(), ctx, map[string]any{"path": "/empty/"}); err != nil {
		t.Fatal(err)
	}
	folders, err := dbListChildFolderInfos(ctx.AppDB(), "test-proj", "/")
	if err != nil || len(folders) != 1 || folders[0].FileCount != 0 {
		t.Fatal(folders, err)
	}
}

// photo is a 40x20 JPEG, red on the left and blue on the right, with an EXIF
// orientation tag.
func photo(t *testing.T, orientation uint16, order binary.ByteOrder) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			c := color.RGBA{R: 255, A: 255}
			if x >= 20 {
				c = color.RGBA{B: 255, A: 255}
			}
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	mark := "MM"
	if order == binary.LittleEndian {
		mark = "II"
	}
	tiff := []byte(mark)
	for _, v := range []any{uint16(42), uint32(8), uint16(1), uint16(0x0112), uint16(3), uint32(1), orientation, uint16(0), uint32(0)} {
		var b bytes.Buffer
		_ = binary.Write(&b, order, v)
		tiff = append(tiff, b.Bytes()...)
	}
	segment := append([]byte("Exif\x00\x00"), tiff...)
	out := []byte{0xff, 0xd8, 0xff, 0xe1}
	out = binary.BigEndian.AppendUint16(out, uint16(len(segment)+2))
	return append(append(out, segment...), buf.Bytes()[2:]...)
}

func TestPhotoOrientation(t *testing.T) {
	// Which corner region shows red after turning the photo upright.
	for orientation, want := range map[uint16]struct {
		w, h     int
		redX, rY int
	}{
		1: {40, 20, 5, 10}, 2: {40, 20, 35, 10}, 3: {40, 20, 35, 10}, 4: {40, 20, 5, 10},
		5: {20, 40, 10, 5}, 6: {20, 40, 10, 5}, 7: {20, 40, 10, 35}, 8: {20, 40, 10, 35},
	} {
		for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			img, err := decodeBoundedImage(photo(t, orientation, order), readMaxPixels)
			if err != nil {
				t.Fatal(err)
			}
			b := img.Bounds()
			r, _, blue, _ := img.At(want.redX, want.rY).RGBA()
			if b.Dx() != want.w || b.Dy() != want.h || r < blue {
				t.Errorf("orientation %d: %v red=%d blue=%d", orientation, b, r>>8, blue>>8)
			}
		}
	}
	broken := photo(t, 6, binary.LittleEndian)
	for n := range 60 { // truncated headers must not panic
		jpegOrientation(broken[:n])
	}
}

func TestChecksumQueueGetsPastUnreadableFiles(t *testing.T) {
	ctx := newTestCtx(t)
	s3 := newFakeS3()
	globalBackend = s3
	t.Cleanup(func() { globalBackend = nil })
	for i := range 230 {
		key := fmt.Sprintf("00/k%d", i)
		if i >= 200 {
			s3.objects[key] = []byte("abc")
		}
		if _, err := ctx.AppDB().Exec(`INSERT INTO files(project_id,name,storage_key,object_key,size_bytes,sha256) VALUES('test-proj','f',?,?,3,'')`, fmt.Sprintf("k%d", i), key); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 { // each scan picks up the next batch, not the same failures
		enqueueChecksumScan(ctx, checksumScanBatch)
		processChecksumJobs(context.Background(), ctx, math.MaxInt)
	}
	var done int
	if err := ctx.AppDB().QueryRow(`SELECT count(*) FROM files WHERE checksum_status='verified'`).Scan(&done); err != nil || done != 30 {
		t.Fatal(done, err)
	}
}

func TestCatalogQueriesUseIndexes(t *testing.T) {
	ctx := newTestCtx(t)
	for query, index := range map[string]string{
		`SELECT count(*) FROM files WHERE ` + objectKeySQL + `='x'`:                                                                                      "ix_files_object_key",
		`SELECT id FROM files WHERE deleted_at IS NULL AND (sha256 IS NULL OR sha256='' OR checksum_status IN ('pending','failed')) ORDER BY id LIMIT 5`: "ix_files_unverified",
	} {
		var a, b, c int
		var plan string
		if err := ctx.AppDB().QueryRow("EXPLAIN QUERY PLAN "+query).Scan(&a, &b, &c, &plan); err != nil || !strings.Contains(plan, index) {
			t.Error(plan, err)
		}
	}
}

func TestThumbnailIsCachedAndRemovedWithTheFile(t *testing.T) {
	ctx := newTestCtx(t)
	f := mustUploadTyped(t, ctx, "p.jpg", "image/jpeg", string(photo(t, 6, binary.LittleEndian)))
	get := func() *httptest.ResponseRecorder {
		return serveJSON((&App{}).handleFilesItem, "GET", fmt.Sprintf("/files/%d/thumbnail?project_id=test-proj", f.ID), "")
	}
	first := get()
	config, _, err := image.DecodeConfig(bytes.NewReader(first.Body.Bytes()))
	if first.Code != 200 || err != nil || config.Height <= config.Width {
		t.Fatal(first.Code, config, err)
	}
	cached := thumbnailCachePath(ctx, fileObjectKey(f), "image")
	if err := os.WriteFile(cached, []byte("cached"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := get().Body.String(); got != "cached" {
		t.Fatal("thumbnail was generated again")
	}
	if _, err := deleteFile(ctx, "test-proj", f.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cached); !os.IsNotExist(err) {
		t.Fatal("thumbnail outlived its file", err)
	}
	for i := range 5 {
		writeCachedThumbnail(ctx, fmt.Sprint(i), "image", []byte("x"))
	}
	pruneThumbnailCache(ctx, 2)
	if left, _ := os.ReadDir(thumbnailCacheDir(ctx)); len(left) != 2 {
		t.Fatal(len(left))
	}
}
