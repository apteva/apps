package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	goproto "google.golang.org/protobuf/proto"
)

func imageMsg(caption string) *waProto.Message {
	m := &waProto.ImageMessage{
		URL: goproto.String("https://mmg.whatsapp.net/x"), DirectPath: goproto.String("/v/x"),
		MediaKey: bytes.Repeat([]byte{7}, 32), FileSHA256: []byte{1}, FileEncSHA256: []byte{2},
		FileLength: goproto.Uint64(1234), Mimetype: goproto.String("image/jpeg"), JPEGThumbnail: []byte{0xff, 0xd8, 0xff, 0xd9},
	}
	if caption != "" {
		m.Caption = goproto.String(caption)
	}
	return &waProto.Message{ImageMessage: m}
}

func TestMediaOfRoundTrip(t *testing.T) {
	mi := mediaOf(imageMsg(""))
	if mi == nil || mi.Type != "image" || mi.Mime != "image/jpeg" || mi.Size != 1234 {
		t.Fatalf("media = %+v", mi)
	}
	dm, err := decodeMedia(mi.Type, mi.Proto)
	if err != nil || dm.GetDirectPath() != "/v/x" || len(dm.GetMediaKey()) != 32 {
		t.Fatalf("decode = %v, %v", dm, err)
	}
	if string(thumbnailOf(mi.Type, mi.Proto)) != "\xff\xd8\xff\xd9" {
		t.Fatal("thumbnail lost")
	}
	doc := mediaOf(&waProto.Message{DocumentMessage: &waProto.DocumentMessage{FileName: goproto.String("ventes.xlsx"), Mimetype: goproto.String("application/vnd.ms-excel")}})
	if doc.Type != "document" || doc.Name != "ventes.xlsx" {
		t.Fatalf("doc = %+v", doc)
	}
	if !mediaPlaceholder("[image]", mi) || !mediaPlaceholder("[ventes.xlsx]", doc) || mediaPlaceholder("look at this", mi) {
		t.Fatal("placeholder detection")
	}
	if mediaOf(&waProto.Message{Conversation: goproto.String("hi")}) != nil {
		t.Fatal("text has no media")
	}
}

func TestHistoryImportKeepsMediaAndBackfillsOnRelink(t *testing.T) {
	t.Setenv("APTEVA_DATA_DIR", t.TempDir())
	app, ctx, _ := newTestApp(t)
	own := types.NewJID("33600000001", types.DefaultUserServer)
	client := newSavedClient(t, own)
	app.client = client
	bob := types.NewJID("14155550123", types.DefaultUserServer)

	// A row imported by 0.4.x: placeholder body, no media columns.
	if _, err := ctx.AppDB().Exec(`INSERT INTO messages (project_id, direction, from_addr, to_addr, chat_jid, chat_type, thread_id, message_id, body_text, occurred_at)
		VALUES ('project-1', 'in', '+14155550123', '+33600000001', ?, 'direct', '+14155550123', 'img-old', '[image]', '2026-12-01T10:00:00Z')`, bob.String()); err != nil {
		t.Fatal(err)
	}
	withMedia := func(id, caption string, ts int64) *waHistorySync.HistorySyncMsg {
		h := webMsg(bob.String(), false, id, "x", ts, "")
		h.Message.Message = imageMsg(caption)
		return h
	}
	app.importHistory(client, &events.HistorySync{Data: &waHistorySync.HistorySync{
		SyncType: waHistorySync.HistorySync_INITIAL_BOOTSTRAP.Enum(),
		Conversations: []*waHistorySync.Conversation{{
			ID:       goproto.String(bob.String()),
			Messages: []*waHistorySync.HistorySyncMsg{withMedia("img-old", "", 1764583200), withMedia("img-new", "the invoice", 1765270000)},
		}},
	}})
	msgs := app.recentMessages(messageFilter{Chat: "+14155550123"})
	if len(msgs) != 2 {
		t.Fatalf("got %d messages", len(msgs))
	}
	byID := map[string]messageRow{}
	for _, m := range msgs {
		byID[m.MessageID] = m
	}
	old, fresh := byID["img-old"], byID["img-new"]
	if old.Media == nil || old.Media.Type != "image" || old.Media.Caption != "" || !old.Media.Thumb {
		t.Fatalf("old row not backfilled: %+v", old.Media)
	}
	if old.Media.URL != "/media?id="+itoa(old.ID) {
		t.Fatalf("url = %q", old.Media.URL)
	}
	if fresh.Media == nil || fresh.Media.Caption != "the invoice" || fresh.BodyText != "the invoice" {
		t.Fatalf("new row: %+v %+v", fresh, fresh.Media)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestMediaRouteServesCacheSafely(t *testing.T) {
	t.Setenv("APTEVA_DATA_DIR", t.TempDir())
	app, ctx, _ := newTestApp(t)
	insert := func(project, id, kind, mimeType, name string, proto []byte) int64 {
		res, err := ctx.AppDB().Exec(`INSERT INTO messages (project_id, direction, from_addr, to_addr, chat_jid, chat_type, thread_id, message_id, body_text, occurred_at,
			media_type, media_mime, media_name, media_size, media_proto) VALUES (?, 'in', '+1', '+2', 'c@s.whatsapp.net', 'direct', '+1', ?, '[x]', '2026-12-09T10:00:00Z', ?, ?, ?, 4, ?)`,
			project, id, kind, mimeType, name, proto)
		if err != nil {
			t.Fatal(err)
		}
		n, _ := res.LastInsertId()
		return n
	}
	img := mediaOf(imageMsg(""))
	imgID := insert("project-1", "m-img", "image", "image/jpeg", "", img.Proto)
	htmlID := insert("project-1", "m-html", "document", "text/html", "page.html", []byte{})
	otherID := insert("project-2", "m-other", "image", "image/jpeg", "", img.Proto)
	app.cacheMedia("project-1", "m-img", []byte("JPEG"))
	app.cacheMedia("project-1", "m-html", []byte("<script>alert(1)</script>"))

	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		app.handleMedia(rec, httptest.NewRequest(http.MethodGet, "/media?"+q, nil))
		return rec
	}
	r := get("id=" + itoa(imgID))
	if r.Code != 200 || r.Body.String() != "JPEG" || r.Header().Get("Content-Type") != "image/jpeg" || !strings.HasPrefix(r.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("image: %d %q %v", r.Code, r.Body.String(), r.Header())
	}
	r = get("id=" + itoa(imgID) + "&download=1")
	if !strings.HasPrefix(r.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download disposition = %q", r.Header().Get("Content-Disposition"))
	}
	r = get("id=" + itoa(imgID) + "&thumb=1")
	if r.Code != 200 || r.Body.String() != "\xff\xd8\xff\xd9" {
		t.Fatalf("thumb: %d", r.Code)
	}
	r = get("id=" + itoa(htmlID))
	if r.Header().Get("Content-Type") != "application/octet-stream" || !strings.Contains(r.Header().Get("Content-Disposition"), `attachment; filename=page.html`) ||
		!strings.Contains(r.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("html must download, not render: %v", r.Header())
	}
	if r = get("id=" + itoa(otherID)); r.Code != http.StatusNotFound {
		t.Fatalf("other project's media visible: %d", r.Code)
	}
	// Not cached and no client: a clear error, not a crash.
	_ = insert("project-1", "m-nocache", "image", "image/jpeg", "", img.Proto)
	if r = get("message_id=m-nocache"); r.Code != http.StatusBadGateway || !strings.Contains(r.Body.String(), "not connected") {
		t.Fatalf("uncached: %d %s", r.Code, r.Body.String())
	}
}

func TestBackfillMediaFromRawJSON(t *testing.T) {
	app, ctx, _ := newTestApp(t)
	raw, _ := json.Marshal(&waProto.Message{DeviceSentMessage: &waProto.DeviceSentMessage{Message: imageMsg("hello")}})
	if _, err := ctx.AppDB().Exec(`INSERT INTO messages (project_id, direction, from_addr, to_addr, chat_jid, chat_type, thread_id, message_id, body_text, raw_json, occurred_at)
		VALUES ('project-1', 'out', '+2', '+1', 'c@s.whatsapp.net', 'direct', '+1', 'live1', 'hello', ?, '2026-12-09T10:00:00Z')`, string(raw)); err != nil {
		t.Fatal(err)
	}
	app.backfillMediaFromRaw()
	msgs := app.recentMessages(messageFilter{})
	if len(msgs) != 1 || msgs[0].Media == nil || msgs[0].Media.Type != "image" || msgs[0].Media.Caption != "hello" {
		t.Fatalf("not backfilled: %+v", msgs)
	}
	rec, err := app.mediaRecord(msgs[0].ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if dm, err := decodeMedia(rec.Info.Type, rec.Info.Proto); err != nil || len(dm.GetMediaKey()) != 32 {
		t.Fatalf("keys lost: %v", err)
	}
}

func TestMediaFromArgs(t *testing.T) {
	data, mt, name, err := mediaFromArgs(map[string]any{"media_base64": "data:application/pdf;base64," + base64.StdEncoding.EncodeToString([]byte("%PDF-1")), "filename": "a.pdf"})
	if err != nil || string(data) != "%PDF-1" || mt != "application/pdf" || name != "a.pdf" {
		t.Fatalf("base64: %q %q %q %v", data, mt, name, err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG"))
	}))
	defer srv.Close()
	data, mt, name, err = mediaFromArgs(map[string]any{"MediaUrl": []any{srv.URL + "/files/chart.png"}})
	if err != nil || string(data) != "\x89PNG" || mt != "image/png" || name != "chart.png" {
		t.Fatalf("url: %q %q %q %v", data, mt, name, err)
	}
	if _, _, _, err = mediaFromArgs(map[string]any{"MediaUrl": "file:///etc/passwd"}); err == nil {
		t.Fatal("file URL accepted")
	}
	if data, _, _, err = mediaFromArgs(map[string]any{"Body": "hi"}); data != nil || err != nil {
		t.Fatal("no media expected")
	}
	if detectMime([]byte("x"), "", "report.xlsx") == "" || detectMime([]byte("\xff\xd8\xff"), "application/octet-stream", "") != "image/jpeg" {
		t.Fatal("mime detection")
	}
}

func TestSendRoutesNeedFileAndConnection(t *testing.T) {
	app, _, _ := newTestApp(t)
	post := func(withFile bool) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("to", "+33612345678")
		_ = mw.WriteField("caption", "here")
		if withFile {
			fw, _ := mw.CreateFormFile("file", "../../etc/x.pdf")
			_, _ = fw.Write([]byte("%PDF"))
		}
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/send-media", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		app.handleSendMedia(rec, req)
		return rec
	}
	if r := post(false); r.Code != 400 || !strings.Contains(r.Body.String(), "file required") {
		t.Fatalf("no file: %d %s", r.Code, r.Body.String())
	}
	if r := post(true); r.Code != 400 || !strings.Contains(r.Body.String(), "not connected") {
		t.Fatalf("offline: %d %s", r.Code, r.Body.String())
	}
	if _, err := app.sendText(nil, map[string]any{"To": "+33612345678"}); err == nil || !strings.Contains(err.Error(), "Body required") {
		t.Fatalf("empty send: %v", err)
	}
}
