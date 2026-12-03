package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// Editorial 0.8.0 lets posts and channels carry media. A media entry is a
// reference, never bytes: either a file in the project's Storage (by id) or a
// plain link. Media is optional everywhere; a post with none is complete.

type MediaEntry struct {
	StorageFileID int64  `json:"storage_file_id,omitempty"`
	URL           string `json:"url,omitempty"`
	Role          string `json:"role,omitempty"`
	Kind          string `json:"kind,omitempty"`
	Variant       string `json:"variant,omitempty"`
	Alt           string `json:"alt,omitempty"`
	// Snapshot of the Storage record, refreshed by media_refresh.
	Name    string `json:"name,omitempty"`
	Mime    string `json:"mime,omitempty"`
	Size    int64  `json:"size,omitempty"`
	Missing bool   `json:"missing,omitempty"`
	// FromAttachments marks an entry presented from a legacy attachments link.
	// It is never stored.
	FromAttachments bool `json:"from_attachments,omitempty"`
}

const (
	maxItemMedia    = 20
	maxReleaseMedia = 10
)

var mediaKinds = []string{"image", "video", "audio", "document", "link"}

var (
	imageExt    = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".avif": true, ".svg": true}
	videoExt    = map[string]bool{".mp4": true, ".mov": true, ".webm": true, ".m4v": true}
	audioExt    = map[string]bool{".mp3": true, ".wav": true, ".m4a": true, ".ogg": true, ".aac": true}
	documentExt = map[string]bool{".pdf": true, ".doc": true, ".docx": true, ".ppt": true, ".pptx": true, ".xls": true, ".xlsx": true, ".txt": true, ".md": true}
	videoHosts  = []string{"iframe.mediadelivery.net", "youtube.com", "www.youtube.com", "youtu.be", "vimeo.com", "player.vimeo.com"}
)

// kindFor guesses a kind from a MIME type or a link.
func kindFor(mime, link, name string) string {
	switch {
	case strings.HasPrefix(mime, "image/"):
		return "image"
	case strings.HasPrefix(mime, "video/"):
		return "video"
	case strings.HasPrefix(mime, "audio/"):
		return "audio"
	case mime != "":
		return "document"
	}
	target := name
	if link != "" {
		if u, e := url.Parse(link); e == nil {
			for _, h := range videoHosts {
				if strings.EqualFold(u.Host, h) {
					return "video"
				}
			}
			target = u.Path
		}
	}
	ext := strings.ToLower(path.Ext(target))
	switch {
	case imageExt[ext]:
		return "image"
	case videoExt[ext]:
		return "video"
	case audioExt[ext]:
		return "audio"
	case documentExt[ext]:
		return "document"
	}
	if link != "" {
		return "link"
	}
	return "document"
}

// normalizeMedia validates a stored media list in place.
func normalizeMedia(list []MediaEntry, max int) ([]MediaEntry, error) {
	covers := 0
	seen := map[string]bool{}
	out := make([]MediaEntry, 0, len(list))
	for _, m := range list {
		// Entries presented from attachments already live there; a client that
		// writes back what it read must not store them twice.
		if m.FromAttachments {
			continue
		}
		m.URL = strings.TrimSpace(m.URL)
		if (m.StorageFileID > 0) == (m.URL != "") || m.StorageFileID < 0 {
			return nil, invalid("each media entry needs exactly one of storage_file_id or url")
		}
		if m.URL != "" {
			if e := validateURL(m.URL); e != nil {
				return nil, e
			}
		}
		key := m.URL
		if m.StorageFileID > 0 {
			key = "storage:" + strconv.FormatInt(m.StorageFileID, 10)
		}
		if seen[key] {
			return nil, invalid("the same file or link is attached twice")
		}
		seen[key] = true
		switch m.Role {
		case "":
			m.Role = "asset"
		case "asset":
		case "cover":
			covers++
		default:
			return nil, invalid("media role must be cover or asset")
		}
		if m.Kind == "" {
			m.Kind = kindFor(m.Mime, m.URL, m.Name)
		} else if !has(mediaKinds, m.Kind) {
			return nil, invalid("media kind must be one of " + strings.Join(mediaKinds, ", "))
		}
		m.Variant, m.Alt = strings.TrimSpace(m.Variant), strings.TrimSpace(m.Alt)
		if len(m.Variant) > 40 || len(m.Alt) > 500 || len(m.Name) > 500 {
			return nil, invalid("media variant is at most 40 characters and alt text at most 500")
		}
		out = append(out, m)
	}
	if covers > 1 {
		return nil, invalid("at most one media entry can be the cover")
	}
	if len(out) > max {
		return nil, invalid(fmt.Sprintf("at most %d media entries here", max))
	}
	return out, nil
}

// mediaRefs is what approval cares about: which files, in which role. A
// metadata refresh changes snapshots, not content, and must not reset approval.
func mediaRefs(list []MediaEntry) []string {
	out := []string{}
	for _, m := range list {
		out = append(out, fmt.Sprintf("%d|%s|%s|%s|%s", m.StorageFileID, m.URL, m.Role, m.Variant, m.Alt))
	}
	return out
}

func storageIDs(list []MediaEntry) []int64 {
	out := []int64{}
	for _, m := range list {
		if m.StorageFileID > 0 {
			out = append(out, m.StorageFileID)
		}
	}
	return out
}

// Storage serves a file at a private route (session or key, ?project_id=) and,
// when the file is public, at /public/files/<id>/content/<name>.
var storageContentPath = regexp.MustCompile(`/api/apps/storage/(?:public/)?files/(\d+)/content`)

// storageIDFromURL reads a Storage content link, private or public. Prod agents
// pasted these into attachments before media existed. A private link naming
// another project is not this project's file.
func storageIDFromURL(link, pid string) int64 {
	u, e := url.Parse(link)
	if e != nil {
		return 0
	}
	m := storageContentPath.FindStringSubmatch(u.Path)
	if m == nil {
		return 0
	}
	if p := u.Query().Get("project_id"); p != "" && p != pid {
		return 0
	}
	id, _ := strconv.ParseInt(m[1], 10, 64)
	return id
}

// presentedMedia adds legacy attachments to an item's media for reading:
// Storage links of this project become id entries, other links url entries.
func presentedMedia(i ItemData, pid string) []MediaEntry {
	out := append([]MediaEntry{}, i.Media...)
	have := map[string]bool{}
	for _, m := range out {
		have[m.URL] = true
		if m.StorageFileID > 0 {
			have["storage:"+strconv.FormatInt(m.StorageFileID, 10)] = true
		}
	}
	for _, link := range i.Attachments {
		entry := MediaEntry{URL: link, Role: "asset", FromAttachments: true}
		if id := storageIDFromURL(link, pid); id > 0 {
			entry = MediaEntry{StorageFileID: id, Role: "asset", FromAttachments: true, Name: path.Base(strings.SplitN(link, "?", 2)[0])}
			if strings.HasSuffix(entry.Name, "content") {
				entry.Name = ""
			}
		}
		key := entry.URL
		if entry.StorageFileID > 0 {
			key = "storage:" + strconv.FormatInt(entry.StorageFileID, 10)
		}
		if have[key] || have[link] {
			continue
		}
		have[key] = true
		entry.Kind = kindFor("", entry.URL, entry.Name)
		// The original link travels with a Storage entry presented from
		// attachments, so a client removing it knows which link to drop.
		entry.URL = link
		out = append(out, entry)
	}
	return out
}

// coverOf is the entry a surface shows for a post or channel: the declared
// cover, else the first image.
func coverOf(list []MediaEntry) *MediaEntry {
	for n := range list {
		if list[n].Role == "cover" && !list[n].Missing {
			c := list[n]
			return &c
		}
	}
	for n := range list {
		if list[n].Kind == "image" && !list[n].Missing {
			c := list[n]
			return &c
		}
	}
	return nil
}

var visualFormats = map[string]bool{"video": true, "social_post": true}

func mediaHints(i ItemData, media []MediaEntry) []string {
	if len(media) > 0 || !visualFormats[i.Format] || i.Archived {
		return nil
	}
	return []string{"No media attached. Attach any image or video you have (media: [{storage_file_id} or {url}], role cover for the main one); text-only posts are fine."}
}

// storageFile is the part of Storage's file record Editorial snapshots.
type storageFile struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
}

func storageBound(ctx *sdk.AppCtx) bool {
	b := ctx.IntegrationFor("storage")
	return b != nil && b.Kind == "app"
}

func lookupStorageFile(ctx *sdk.AppCtx, pid string, id int64) (storageFile, bool, error) {
	var out struct {
		Found bool        `json:"found"`
		File  storageFile `json:"file"`
	}
	e := ctx.WithProject(pid).PlatformAPI().CallAppResult("storage", "files_get", map[string]any{"id": id, "_project_id": pid}, &out)
	if e != nil {
		return storageFile{}, false, fmt.Errorf("storage: %w", e)
	}
	return out.File, out.Found, nil
}

// prepareMediaPatch checks every Storage id a write attaches and fills its
// snapshot. It runs before the write so a bad id leaves nothing behind.
func prepareMediaPatch(ctx *sdk.AppCtx, pid string, patch map[string]any, max int) error {
	raw, ok := patch["media"]
	if !ok {
		return nil
	}
	if raw == nil {
		patch["media"] = []any{}
		return nil
	}
	encoded, e := json.Marshal(raw)
	if e != nil {
		return invalid("media must be a list of objects")
	}
	var list []MediaEntry
	if e = json.Unmarshal(encoded, &list); e != nil {
		return invalid("media must be a list of {storage_file_id or url, role?, kind?, variant?, alt?}")
	}
	if list, e = normalizeMedia(list, max); e != nil {
		return e
	}
	if ids := storageIDs(list); len(ids) > 0 && !storageBound(ctx) {
		return invalid("bind Storage to attach files by id; links (url) work without it")
	}
	for n := range list {
		if list[n].StorageFileID == 0 {
			continue
		}
		f, found, e := lookupStorageFile(ctx, pid, list[n].StorageFileID)
		if e != nil {
			return e
		}
		if !found {
			return invalid(fmt.Sprintf("storage file %d not found in this project", list[n].StorageFileID))
		}
		list[n].Name, list[n].Mime, list[n].Size, list[n].Missing = f.Name, f.ContentType, f.SizeBytes, false
		list[n].Kind = kindFor(f.ContentType, "", f.Name)
	}
	patch["media"] = list
	return nil
}

func prepareBrandLogos(ctx *sdk.AppCtx, pid string, args map[string]any) error {
	brands, ok := args["brands"].([]any)
	if !ok {
		return nil
	}
	for _, v := range brands {
		b, ok := v.(map[string]any)
		if !ok {
			continue
		}
		id := number(b, "logo_storage_file_id")
		if _, present := b["logo_storage_file_id"]; !present || id == 0 {
			continue
		}
		if id < 0 {
			return invalid("logo_storage_file_id must be a positive Storage file id")
		}
		if !storageBound(ctx) {
			return invalid("bind Storage to use a Storage file as a brand logo")
		}
		if _, found, e := lookupStorageFile(ctx, pid, id); e != nil {
			return e
		} else if !found {
			return invalid(fmt.Sprintf("storage file %d not found in this project", id))
		}
	}
	return nil
}

// ResolvedMedia is one file a publisher should use, with a link it can fetch.
type ResolvedMedia struct {
	MediaEntry
	ResolvedURL string `json:"resolved_url,omitempty"`
	ExpiresAt   int64  `json:"expires_at,omitempty"`
	Error       string `json:"error,omitempty"`
}

func (a *App) mediaResolve(ctx *sdk.AppCtx, pid string, itemID, releaseID int64) (any, error) {
	i, releases, e := loadPost(ctx.AppDB(), pid, itemID)
	if e != nil {
		return nil, e
	}
	source, list := "item", i.Media
	if releaseID > 0 {
		found := false
		for _, r := range releases {
			if r.ID == releaseID {
				found = true
				if len(r.Media) > 0 {
					source, list = "release", r.Media
				}
			}
		}
		if !found {
			return nil, notFoundError{fmt.Sprintf("release %d not found on item %d", releaseID, itemID), sql.ErrNoRows}
		}
	}
	if len(list) == 0 {
		source = "none"
	}
	out := []ResolvedMedia{}
	for _, m := range list {
		r := ResolvedMedia{MediaEntry: m}
		if m.StorageFileID == 0 {
			r.ResolvedURL = m.URL
			out = append(out, r)
			continue
		}
		if !storageBound(ctx) {
			r.Error = "Storage is not bound"
			out = append(out, r)
			continue
		}
		var signed struct {
			URL       string `json:"url"`
			ExpiresAt int64  `json:"expires_at"`
		}
		args := map[string]any{"id": m.StorageFileID, "ttl_seconds": 3600, "_project_id": pid}
		if e := ctx.WithProject(pid).PlatformAPI().CallAppResult("storage", "files_get_url", args, &signed); e != nil {
			r.Error = e.Error()
		} else {
			r.ResolvedURL, r.ExpiresAt = signed.URL, signed.ExpiresAt
		}
		out = append(out, r)
	}
	ids := []int64{}
	for _, m := range list {
		if m.StorageFileID > 0 && !m.Missing {
			ids = append(ids, m.StorageFileID)
		}
	}
	return map[string]any{"item_id": itemID, "release_id": releaseID, "source": source, "media": out, "storage_file_ids": ids}, nil
}

// mediaRefresh re-reads the Storage snapshot of every id on a post and its
// channels. Callers hold a.writes.
func (a *App) mediaRefresh(ctx *sdk.AppCtx, pid string, itemID int64) (any, error) {
	if !storageBound(ctx) {
		return nil, invalid("bind Storage to refresh media")
	}
	db := ctx.AppDB()
	_, releases, e := loadPost(db, pid, itemID)
	if e != nil {
		return nil, e
	}
	// The stored item, not the presented one: attachment links stay where they are.
	i, e := readItem(db, pid, itemID)
	if e != nil {
		return nil, e
	}
	checked, missing, updated := 0, 0, 0
	refresh := func(list []MediaEntry) ([]MediaEntry, bool, error) {
		changed := false
		out := append([]MediaEntry{}, list...)
		for n := range out {
			if out[n].StorageFileID == 0 {
				continue
			}
			checked++
			f, found, e := lookupStorageFile(ctx, pid, out[n].StorageFileID)
			if e != nil {
				return nil, false, e
			}
			next := out[n]
			next.Missing = !found
			if found {
				next.Name, next.Mime, next.Size = f.Name, f.ContentType, f.SizeBytes
				next.Kind = kindFor(f.ContentType, "", f.Name)
			} else {
				missing++
			}
			if next != out[n] {
				out[n], changed = next, true
			}
		}
		return out, changed, nil
	}
	list, changed, e := refresh(i.Media)
	if e != nil {
		return nil, e
	}
	if changed {
		saved, e := saveItemWith(db, pid, i.ID, i.Revision, map[string]any{"media": list}, true)
		if e != nil {
			return nil, e
		}
		updated++
		a.emitItem(ctx, pid, "content.updated", saved)
	}
	for _, r := range releases {
		list, changed, e := refresh(r.Media)
		if e != nil {
			return nil, e
		}
		if !changed {
			continue
		}
		saved, e := saveRelease(db, pid, r.ID, 0, r.Revision, map[string]any{"media": list}, true)
		if e != nil {
			return nil, e
		}
		updated++
		a.emitRelease(ctx, pid, "release.refreshed", saved)
	}
	return map[string]any{"item_id": itemID, "checked": checked, "missing": missing, "updated": updated}, nil
}

// storageAttachments lists the attachments that are Storage links of this
// project, by file id.
func storageAttachments(i ItemData, pid string) map[string]int64 {
	out := map[string]int64{}
	for _, link := range i.Attachments {
		if id := storageIDFromURL(link, pid); id > 0 {
			out[link] = id
		}
	}
	return out
}

// convertibleLinks counts the Storage links cleanup would move into media.
// With Storage bound it asks Storage, so a link to another project's file is
// not reported again after every pass; unbound, every Storage link counts.
func convertibleLinks(ctx *sdk.AppCtx, i ItemData, pid string) (int, error) {
	links := storageAttachments(i, pid)
	if len(links) == 0 || !storageBound(ctx) {
		return len(links), nil
	}
	n := 0
	seen := map[int64]bool{}
	for _, m := range i.Media {
		seen[m.StorageFileID] = true
	}
	for _, id := range links {
		if seen[id] {
			n++ // already in media: the link is only dropped
			continue
		}
		_, found, e := lookupStorageFile(ctx, pid, id)
		if e != nil {
			return 0, e
		}
		if found {
			n++
		}
	}
	return n, nil
}

// convertAttachments moves an item's Storage links from attachments into
// media. No reviewed content changes, so approval stays. Callers hold a.writes.
func (a *App) convertAttachments(ctx *sdk.AppCtx, pid string, itemID int64) error {
	db := ctx.AppDB()
	i, e := readItem(db, pid, itemID)
	if e != nil {
		return e
	}
	links := storageAttachments(i.ItemData, pid)
	if len(links) == 0 {
		return nil
	}
	media := append([]MediaEntry{}, i.Media...)
	have := map[int64]bool{}
	for _, m := range media {
		have[m.StorageFileID] = true
	}
	if !storageBound(ctx) {
		return nil
	}
	kept := []string{}
	for _, link := range i.Attachments {
		id, ok := links[link]
		if !ok || len(media) >= maxItemMedia {
			kept = append(kept, link)
			continue
		}
		if have[id] {
			continue
		}
		f, found, e := lookupStorageFile(ctx, pid, id)
		if e != nil {
			return e
		}
		// A public link can point at another project's file; it stays a link.
		if !found {
			kept = append(kept, link)
			continue
		}
		have[id] = true
		entry := MediaEntry{StorageFileID: id, Role: "asset", Name: f.Name, Mime: f.ContentType, Size: f.SizeBytes}
		entry.Kind = kindFor(entry.Mime, "", entry.Name)
		media = append(media, entry)
	}
	saved, e := saveItemWith(db, pid, i.ID, i.Revision, map[string]any{"media": media, "attachments": kept}, true)
	if e != nil {
		return e
	}
	a.emitItem(ctx, pid, "content.updated", saved)
	return nil
}
