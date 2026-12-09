package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	goproto "google.golang.org/protobuf/proto"
)

const (
	maxMediaBytes      = 100 << 20 // largest file sent or fetched
	maxToolMediaBytes  = 10 << 20  // largest file returned inline by whatsapp_web_media
	mediaDownloadLimit = 90 * time.Second
	mediaRetryWait     = 25 * time.Second
)

var errNoMedia = errors.New("this message has no attachment")

// mediaInfo is an attachment as stored with its message: what it is, and the
// WhatsApp sub-message (URL, keys, hashes) needed to download it later.
type mediaInfo struct {
	Type  string // image, video, audio, document, sticker
	Mime  string
	Name  string
	Size  int64
	Proto []byte
}

// mediaOf extracts the attachment of an (unwrapped) message, or nil.
func mediaOf(msg *waProto.Message) *mediaInfo {
	if msg == nil {
		return nil
	}
	var (
		kind string
		sub  goproto.Message
		mt   string
		name string
		size uint64
	)
	switch {
	case msg.GetImageMessage() != nil:
		m := msg.GetImageMessage()
		kind, sub, mt, size = "image", m, m.GetMimetype(), m.GetFileLength()
	case msg.GetVideoMessage() != nil:
		m := msg.GetVideoMessage()
		kind, sub, mt, size = "video", m, m.GetMimetype(), m.GetFileLength()
	case msg.GetAudioMessage() != nil:
		m := msg.GetAudioMessage()
		kind, sub, mt, size = "audio", m, m.GetMimetype(), m.GetFileLength()
	case msg.GetDocumentMessage() != nil:
		m := msg.GetDocumentMessage()
		kind, sub, mt, size, name = "document", m, m.GetMimetype(), m.GetFileLength(), firstNonEmpty(m.GetFileName(), m.GetTitle())
	case msg.GetStickerMessage() != nil:
		m := msg.GetStickerMessage()
		kind, sub, mt, size = "sticker", m, m.GetMimetype(), m.GetFileLength()
	default:
		return nil
	}
	raw, err := goproto.Marshal(sub)
	if err != nil {
		return nil
	}
	return &mediaInfo{Type: kind, Mime: mt, Name: name, Size: int64(size), Proto: raw}
}

// decodeMedia rebuilds the stored sub-message so whatsmeow can download it.
func decodeMedia(kind string, raw []byte) (whatsmeow.DownloadableMessage, error) {
	var m interface {
		goproto.Message
		whatsmeow.DownloadableMessage
	}
	switch kind {
	case "image":
		m = &waProto.ImageMessage{}
	case "video":
		m = &waProto.VideoMessage{}
	case "audio":
		m = &waProto.AudioMessage{}
	case "document":
		m = &waProto.DocumentMessage{}
	case "sticker":
		m = &waProto.StickerMessage{}
	default:
		return nil, errNoMedia
	}
	if len(raw) == 0 {
		return nil, errNoMedia
	}
	if err := goproto.Unmarshal(raw, m); err != nil {
		return nil, err
	}
	return m, nil
}

// thumbnailOf returns the small JPEG preview WhatsApp embeds in the message.
func thumbnailOf(kind string, raw []byte) []byte {
	m, err := decodeMedia(kind, raw)
	if err != nil {
		return nil
	}
	if t, ok := m.(interface{ GetJPEGThumbnail() []byte }); ok {
		return t.GetJPEGThumbnail()
	}
	return nil
}

// mediaPlaceholder is the body stored for an attachment without caption.
func mediaPlaceholder(body string, mi *mediaInfo) bool {
	if mi == nil {
		return false
	}
	switch body {
	case "", "[" + mi.Type + "]", "[document]":
		return true
	}
	return mi.Name != "" && body == "["+mi.Name+"]"
}

func (a *App) mediaCachePath(pid, messageID string) string {
	if a.ctx == nil || a.ctx.DataDir() == "" || messageID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(pid + "/" + messageID))
	return filepath.Join(a.ctx.DataDir(), "media", hex.EncodeToString(sum[:]))
}

func (a *App) cacheMedia(pid, messageID string, data []byte) {
	p := a.mediaCachePath(pid, messageID)
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err == nil {
		_ = os.Rename(tmp, p)
	}
}

type mediaRecord struct {
	ID                                       int64
	MessageID, ChatJID, SenderJID, Direction string
	Info                                     mediaInfo
}

// mediaRecord loads a message's attachment by row id, or by WhatsApp message
// id when id is 0. Rows of other projects are not visible.
func (a *App) mediaRecord(id int64, messageID string) (*mediaRecord, error) {
	db := a.db()
	if db == nil {
		return nil, errors.New("database not ready")
	}
	q := `SELECT id, message_id, chat_jid, sender_jid, direction, media_type, media_mime, media_name, media_size, media_proto
	        FROM messages WHERE project_id = ? AND `
	arg := any(id)
	if id > 0 {
		q += "id = ?"
	} else {
		q += "message_id = ?"
		arg = messageID
	}
	var r mediaRecord
	var proto []byte
	err := db.QueryRow(q, a.projectID(), arg).Scan(&r.ID, &r.MessageID, &r.ChatJID, &r.SenderJID, &r.Direction,
		&r.Info.Type, &r.Info.Mime, &r.Info.Name, &r.Info.Size, &proto)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("message not found")
	}
	if err != nil {
		return nil, err
	}
	if r.Info.Type == "" {
		return nil, errNoMedia
	}
	r.Info.Proto = proto
	return &r, nil
}

// mediaBytes returns an attachment, from the local cache or downloaded from
// WhatsApp. When WhatsApp has expired the file, the phone is asked to upload
// it again (what WhatsApp Web does for old media) and the download retried.
func (a *App) mediaBytes(r *mediaRecord) ([]byte, error) {
	pid := a.projectID()
	cache := a.mediaCachePath(pid, r.MessageID)
	if cache != "" {
		if b, err := os.ReadFile(cache); err == nil {
			return b, nil
		}
	}
	a.mu.Lock()
	client := a.client
	a.mu.Unlock()
	if client == nil || !client.IsConnected() {
		return nil, errors.New("WhatsApp Web is not connected")
	}
	if err := recentMediaFailure(r.MessageID); err != nil {
		return nil, err
	}
	msg, err := decodeMedia(r.Info.Type, r.Info.Proto)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), mediaDownloadLimit)
	defer cancel()
	data, err := client.Download(ctx, msg)
	if errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith404) || errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith410) ||
		errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith403) || errors.Is(err, whatsmeow.ErrNoURLPresent) {
		data, err = a.retryExpiredMedia(ctx, client, r, msg)
	}
	if err != nil {
		rememberMediaFailure(r.MessageID, err)
		return nil, err
	}
	a.cacheMedia(pid, r.MessageID, data)
	return data, nil
}

// A file that could not be fetched is not asked for again for a while: the
// panel loads it from <img>, then fetches once more to show the reason.
var (
	mediaFailMu sync.Mutex
	mediaFails  = map[string]mediaFailure{}
)

type mediaFailure struct {
	err error
	at  time.Time
}

const mediaFailureTTL = 10 * time.Minute

func recentMediaFailure(id string) error {
	mediaFailMu.Lock()
	defer mediaFailMu.Unlock()
	if f, ok := mediaFails[id]; ok && time.Since(f.at) < mediaFailureTTL {
		return f.err
	}
	return nil
}

func rememberMediaFailure(id string, err error) {
	mediaFailMu.Lock()
	defer mediaFailMu.Unlock()
	for k, f := range mediaFails {
		if time.Since(f.at) >= mediaFailureTTL {
			delete(mediaFails, k)
		}
	}
	mediaFails[id] = mediaFailure{err: err, at: time.Now()}
}

// Media retry: the phone answers a retry receipt with an events.MediaRetry.
var (
	mediaRetryMu      sync.Mutex
	mediaRetryWaiters = map[string]chan *events.MediaRetry{}
)

func (a *App) handleMediaRetry(evt *events.MediaRetry) {
	mediaRetryMu.Lock()
	ch := mediaRetryWaiters[string(evt.MessageID)]
	mediaRetryMu.Unlock()
	if ch != nil {
		select {
		case ch <- evt:
		default:
		}
	}
}

func (a *App) retryExpiredMedia(ctx context.Context, client *whatsmeow.Client, r *mediaRecord, msg whatsmeow.DownloadableMessage) ([]byte, error) {
	chat, err := types.ParseJID(r.ChatJID)
	if err != nil {
		return nil, errors.New("file expired on WhatsApp")
	}
	sender, _ := types.ParseJID(r.SenderJID)
	info := &types.MessageInfo{
		ID: types.MessageID(r.MessageID),
		MessageSource: types.MessageSource{
			Chat: chat, Sender: sender, IsFromMe: r.Direction == "out", IsGroup: chat.Server == types.GroupServer,
		},
	}
	ch := make(chan *events.MediaRetry, 1)
	mediaRetryMu.Lock()
	mediaRetryWaiters[r.MessageID] = ch
	mediaRetryMu.Unlock()
	defer func() {
		mediaRetryMu.Lock()
		delete(mediaRetryWaiters, r.MessageID)
		mediaRetryMu.Unlock()
	}()
	if err := client.SendMediaRetryReceipt(ctx, info, msg.GetMediaKey()); err != nil {
		return nil, fmt.Errorf("file expired on WhatsApp and the phone could not be asked for it: %w", err)
	}
	var evt *events.MediaRetry
	select {
	case evt = <-ch:
	case <-time.After(mediaRetryWait):
		return nil, errors.New("file expired on WhatsApp and the phone did not send it again (is the phone online?)")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	res, err := whatsmeow.DecryptMediaRetryNotification(evt, msg.GetMediaKey())
	if err != nil {
		if errors.Is(err, whatsmeow.ErrMediaNotAvailableOnPhone) {
			return nil, errors.New("file is no longer on WhatsApp or on the phone")
		}
		return nil, err
	}
	if res.GetDirectPath() == "" {
		return nil, errors.New("file is no longer on WhatsApp or on the phone")
	}
	// Point the stored message at the new upload and keep it for next time.
	dp := goproto.String(res.GetDirectPath())
	switch m := msg.(type) {
	case *waProto.ImageMessage:
		m.DirectPath, m.URL = dp, nil
	case *waProto.VideoMessage:
		m.DirectPath, m.URL = dp, nil
	case *waProto.AudioMessage:
		m.DirectPath, m.URL = dp, nil
	case *waProto.DocumentMessage:
		m.DirectPath, m.URL = dp, nil
	case *waProto.StickerMessage:
		m.DirectPath, m.URL = dp, nil
	}
	if pm, ok := msg.(goproto.Message); ok {
		if raw, err := goproto.Marshal(pm); err == nil {
			if db := a.db(); db != nil {
				_, _ = db.Exec(`UPDATE messages SET media_proto = ? WHERE id = ?`, raw, r.ID)
			}
		}
	}
	return client.Download(ctx, msg)
}

// ─── Sending ───────────────────────────────────────────────────────────

// outgoingMedia uploads a file and returns the message carrying it.
func outgoingMedia(ctx context.Context, client *whatsmeow.Client, data []byte, mimeType, name, caption string) (*waProto.Message, error) {
	if len(data) == 0 {
		return nil, errors.New("file is empty")
	}
	if len(data) > maxMediaBytes {
		return nil, fmt.Errorf("file is %d MB, the limit is %d MB", len(data)>>20, maxMediaBytes>>20)
	}
	mimeType = detectMime(data, mimeType, name)
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(mimeType, ";", 2)[0]))
	kind, appInfo := "document", whatsmeow.MediaDocument
	switch base {
	case "image/jpeg", "image/png":
		kind, appInfo = "image", whatsmeow.MediaImage
	case "video/mp4", "video/3gpp":
		kind, appInfo = "video", whatsmeow.MediaVideo
	case "audio/ogg", "audio/mpeg", "audio/mp4", "audio/aac", "audio/amr":
		kind, appInfo = "audio", whatsmeow.MediaAudio
	}
	up, err := client.Upload(ctx, data, appInfo)
	if err != nil {
		return nil, fmt.Errorf("upload to WhatsApp: %w", err)
	}
	var cap *string
	if strings.TrimSpace(caption) != "" {
		cap = goproto.String(caption)
	}
	size := goproto.Uint64(uint64(len(data)))
	switch kind {
	case "image":
		return &waProto.Message{ImageMessage: &waProto.ImageMessage{
			URL: goproto.String(up.URL), DirectPath: goproto.String(up.DirectPath), MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size,
			Mimetype: goproto.String(base), Caption: cap,
		}}, nil
	case "video":
		return &waProto.Message{VideoMessage: &waProto.VideoMessage{
			URL: goproto.String(up.URL), DirectPath: goproto.String(up.DirectPath), MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size,
			Mimetype: goproto.String(base), Caption: cap,
		}}, nil
	case "audio":
		return &waProto.Message{AudioMessage: &waProto.AudioMessage{
			URL: goproto.String(up.URL), DirectPath: goproto.String(up.DirectPath), MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size,
			Mimetype: goproto.String(mimeType),
		}}, nil
	}
	if name == "" {
		name = "file"
		if exts, _ := mime.ExtensionsByType(base); len(exts) > 0 {
			name += exts[0]
		}
	}
	return &waProto.Message{DocumentMessage: &waProto.DocumentMessage{
		URL: goproto.String(up.URL), DirectPath: goproto.String(up.DirectPath), MediaKey: up.MediaKey,
		FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size,
		Mimetype: goproto.String(base), FileName: goproto.String(name), Title: goproto.String(name), Caption: cap,
	}}, nil
}

func detectMime(data []byte, given, name string) string {
	given = strings.TrimSpace(given)
	if given != "" && given != "application/octet-stream" {
		return given
	}
	if ext := strings.ToLower(path.Ext(name)); ext != "" {
		if t := mime.TypeByExtension(ext); t != "" {
			return t
		}
	}
	return http.DetectContentType(data)
}

// mediaFromArgs reads an attachment given to send_whatsapp: MediaUrl
// (Twilio-style, string or list) or media_base64 with filename/mime_type.
func mediaFromArgs(args map[string]any) (data []byte, mimeType, name string, err error) {
	if b, ok := args["_media_data"].([]byte); ok {
		return b, strArg(args, "_media_mime"), strArg(args, "_media_name"), nil
	}
	name = firstNonEmpty(strArg(args, "filename"), strArg(args, "Filename"))
	mimeType = firstNonEmpty(strArg(args, "mime_type"), strArg(args, "MimeType"))
	if b64 := firstNonEmpty(strArg(args, "media_base64"), strArg(args, "MediaBase64")); b64 != "" {
		if i := strings.Index(b64, ";base64,"); strings.HasPrefix(b64, "data:") && i > 0 {
			if mimeType == "" {
				mimeType = strings.TrimPrefix(b64[:i], "data:")
			}
			b64 = b64[i+len(";base64,"):]
		}
		data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			return nil, "", "", errors.New("media_base64 is not valid base64")
		}
		return data, mimeType, name, nil
	}
	raw := ""
	for _, k := range []string{"MediaUrl", "media_url"} {
		switch v := args[k].(type) {
		case string:
			raw = firstNonEmpty(raw, strings.TrimSpace(v))
		case []any:
			if len(v) > 0 {
				s, _ := v[0].(string)
				raw = firstNonEmpty(raw, strings.TrimSpace(s))
			}
		case []string:
			if len(v) > 0 {
				raw = firstNonEmpty(raw, strings.TrimSpace(v[0]))
			}
		}
	}
	if raw == "" {
		return nil, "", "", nil
	}
	return fetchMedia(raw, mimeType, name)
}

func fetchMedia(raw, mimeType, name string) ([]byte, string, string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, "", "", fmt.Errorf("MediaUrl must be an http(s) URL")
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Get(u.String())
	if err != nil {
		return nil, "", "", fmt.Errorf("fetch MediaUrl: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", "", fmt.Errorf("fetch MediaUrl: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMediaBytes+1))
	if err != nil {
		return nil, "", "", fmt.Errorf("fetch MediaUrl: %w", err)
	}
	if len(data) > maxMediaBytes {
		return nil, "", "", fmt.Errorf("MediaUrl file is over %d MB", maxMediaBytes>>20)
	}
	if mimeType == "" {
		mimeType = resp.Header.Get("Content-Type")
	}
	if name == "" {
		if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil {
			name = params["filename"]
		}
	}
	if name == "" {
		if base := path.Base(u.Path); base != "." && base != "/" {
			name = base
		}
	}
	return data, mimeType, name, nil
}

// ─── Stored rows ───────────────────────────────────────────────────────

// fillMedia adds the attachment to a row stored before media was kept
// (history re-sent after a relink, or a live message seen again).
func fillMedia(x execer, pid string, m *storedMessage) {
	if m.Media == nil || m.MessageID == "" {
		return
	}
	_, _ = x.Exec(`UPDATE messages SET media_type = ?, media_mime = ?, media_name = ?, media_size = ?, media_proto = ?
	                WHERE project_id = ? AND message_id = ? AND media_type = ''`,
		m.Media.Type, m.Media.Mime, m.Media.Name, m.Media.Size, m.Media.Proto, pid, m.MessageID)
}

// backfillMediaFromRaw recovers attachments of live messages stored before
// 0.5.0: their raw_json still holds the message, keys included.
func (a *App) backfillMediaFromRaw() {
	db := a.db()
	if db == nil {
		return
	}
	rows, err := db.Query(`SELECT id, raw_json FROM messages WHERE media_type = '' AND raw_json LIKE '%"mediaKey"%'`)
	if err != nil {
		return
	}
	type fix struct {
		id int64
		mi *mediaInfo
	}
	var fixes []fix
	for rows.Next() {
		var id int64
		var raw string
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		var msg waProto.Message
		if json.Unmarshal([]byte(raw), &msg) != nil {
			continue
		}
		evt := (&events.Message{RawMessage: &msg}).UnwrapRaw()
		if mi := mediaOf(evt.Message); mi != nil {
			fixes = append(fixes, fix{id, mi})
		}
	}
	rows.Close()
	for _, f := range fixes {
		_, _ = db.Exec(`UPDATE messages SET media_type = ?, media_mime = ?, media_name = ?, media_size = ?, media_proto = ? WHERE id = ?`,
			f.mi.Type, f.mi.Mime, f.mi.Name, f.mi.Size, f.mi.Proto, f.id)
	}
}

// mediaRow is the attachment as the panel and tools see it.
type mediaRow struct {
	Type    string `json:"type"`
	Mime    string `json:"mime,omitempty"`
	Name    string `json:"name,omitempty"`
	Size    int64  `json:"size,omitempty"`
	Caption string `json:"caption,omitempty"`
	URL     string `json:"url"` // app route; append &download=1 to save
	Thumb   bool   `json:"thumb,omitempty"`
}

// ─── HTTP ──────────────────────────────────────────────────────────────

// inlineSafe lists types the dashboard may render in place. Anything else
// (HTML, SVG, scripts) is only offered as a download.
func inlineSafe(m string) bool {
	switch strings.ToLower(strings.SplitN(m, ";", 2)[0]) {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "application/pdf":
		return true
	}
	return strings.HasPrefix(m, "video/") || strings.HasPrefix(m, "audio/")
}

func (a *App) handleMedia(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, _ := strconv.ParseInt(q.Get("id"), 10, 64)
	rec, err := a.mediaRecord(id, q.Get("message_id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'; sandbox")
	if q.Get("thumb") == "1" {
		t := thumbnailOf(rec.Info.Type, rec.Info.Proto)
		if len(t) == 0 {
			writeError(w, http.StatusNotFound, "no preview")
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		_, _ = w.Write(t)
		return
	}
	data, err := a.mediaBytes(rec)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	ct := rec.Info.Mime
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	name := rec.Info.Name
	if name == "" {
		name = rec.Info.Type
		if exts, _ := mime.ExtensionsByType(strings.SplitN(ct, ";", 2)[0]); len(exts) > 0 {
			name += exts[0]
		}
	}
	disp := "attachment"
	if q.Get("download") != "1" && inlineSafe(ct) {
		disp = "inline"
	} else if !inlineSafe(ct) {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// handleSendMedia is the panel's attach button: multipart to, caption, file.
func (a *App) handleSendMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMediaBytes+(1<<20))
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("upload too large or invalid (limit %d MB)", maxMediaBytes>>20))
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file required")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := a.sendText(a.ctx, map[string]any{
		"to": r.FormValue("to"), "body": r.FormValue("caption"),
		"_media_data": data, "_media_mime": hdr.Header.Get("Content-Type"), "_media_name": filepath.Base(hdr.Filename),
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ─── Tool ──────────────────────────────────────────────────────────────

func (a *App) toolMedia(_ *sdk.AppCtx, args map[string]any) (any, error) {
	id := int64(intArg(args, "id", 0))
	rec, err := a.mediaRecord(id, strArg(args, "message_id"))
	if err != nil {
		return nil, err
	}
	out := map[string]any{"type": rec.Info.Type, "mime": rec.Info.Mime, "name": rec.Info.Name, "size": rec.Info.Size, "id": rec.ID, "message_id": rec.MessageID}
	if rec.Info.Size > maxToolMediaBytes {
		return nil, fmt.Errorf("attachment is %d MB; whatsapp_web_media returns files up to %d MB", rec.Info.Size>>20, maxToolMediaBytes>>20)
	}
	data, err := a.mediaBytes(rec)
	if err != nil {
		return nil, err
	}
	if len(data) > maxToolMediaBytes {
		return nil, fmt.Errorf("attachment is %d MB; whatsapp_web_media returns files up to %d MB", len(data)>>20, maxToolMediaBytes>>20)
	}
	out["size"] = len(data)
	out["data_base64"] = base64.StdEncoding.EncodeToString(data)
	return out, nil
}
