package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// storageStub answers Storage's files_get and files_get_url from a fixed set.
type storageStub struct {
	tk.BasePlatformClient
	bindings map[string]any
	files    map[int64]storageFile
	calls    []string
}

func (p *storageStub) WhoAmI() (*sdk.InstallIdentity, error) {
	return &sdk.InstallIdentity{Bindings: p.bindings}, nil
}
func (p *storageStub) CallAppResult(app, tool string, args map[string]any, out any) error {
	p.calls = append(p.calls, app+"/"+tool)
	id := number(args, "id")
	if id == 0 {
		if f, ok := args["id"].(int64); ok {
			id = f
		}
	}
	f, found := p.files[id]
	var result any
	switch tool {
	case "files_get":
		result = map[string]any{"found": found, "file": f}
	case "files_get_url":
		result = map[string]any{"url": "https://signed.example/" + f.Name, "expires_at": 1767225600, "file_id": id}
	}
	raw, _ := json.Marshal(result)
	return json.Unmarshal(raw, out)
}

func mediaApp(t *testing.T) (*App, *sdk.AppCtx, *storageStub) {
	p := &storageStub{bindings: map[string]any{}, files: map[int64]storageFile{
		11: {ID: 11, Name: "cover.png", ContentType: "image/png", SizeBytes: 2048},
		12: {ID: 12, Name: "teaser.mp4", ContentType: "video/mp4", SizeBytes: 9000},
	}}
	a, c := testApp(t, p)
	return a, c, p
}

func TestMediaLinksWorkWithoutStorage(t *testing.T) {
	a, c, p := mediaApp(t)
	post := create(t, a, c, map[string]any{"title": "Teaser", "format": "video", "media": []any{
		map[string]any{"url": "https://iframe.mediadelivery.net/embed/1/abc"},
		map[string]any{"url": "https://cdn.example/still.jpg"},
	}})
	if len(post.Media) != 2 || post.Media[0].Kind != "video" || post.Media[1].Kind != "image" || post.Media[0].Role != "asset" {
		t.Fatalf("unexpected media %+v", post.Media)
	}
	if post.Cover == nil || post.Cover.URL != "https://cdn.example/still.jpg" {
		t.Fatalf("the first image should be the cover, got %+v", post.Cover)
	}
	if len(post.Hints) != 0 {
		t.Fatalf("a post with media needs no hint: %v", post.Hints)
	}
	bare := create(t, a, c, map[string]any{"title": "Text", "format": "video"})
	if len(bare.Hints) != 1 || !strings.Contains(bare.Hints[0], "text-only posts are fine") {
		t.Fatalf("expected the gentle media hint, got %v", bare.Hints)
	}
	if article := create(t, a, c, map[string]any{"title": "Essay", "format": "article"}); len(article.Hints) != 0 {
		t.Fatalf("articles get no media hint: %v", article.Hints)
	}
	if _, e := a.dispatch(c, "items_create", map[string]any{"title": "Bad", "media": []any{map[string]any{"storage_file_id": 11}}}); e == nil || !strings.Contains(e.Error(), "bind Storage") {
		t.Fatalf("a Storage id without Storage bound must fail clearly, got %v", e)
	}
	for _, bad := range [][]any{
		{map[string]any{"url": "ftp://x"}},
		{map[string]any{"url": "https://a.example/1.png", "storage_file_id": 3}},
		{map[string]any{"url": "https://a.example/1.png", "role": "cover"}, map[string]any{"url": "https://a.example/2.png", "role": "cover"}},
		{map[string]any{"url": "https://a.example/1.png", "role": "hero"}},
	} {
		if _, e := a.dispatch(c, "items_create", map[string]any{"title": "Bad", "media": bad}); e == nil {
			t.Fatalf("accepted invalid media %v", bad)
		}
	}
	if len(p.calls) != 0 {
		t.Fatalf("links must not call Storage: %v", p.calls)
	}
}

func TestMediaStorageSnapshotApprovalAndRefresh(t *testing.T) {
	a, c, p := mediaApp(t)
	p.bindings["storage"] = float64(9)
	if _, e := a.dispatch(c, "items_create", map[string]any{"title": "Gone", "media": []any{map[string]any{"storage_file_id": 99}}}); e == nil || !strings.Contains(e.Error(), "storage file 99 not found") {
		t.Fatalf("unknown Storage id must fail, got %v", e)
	}
	post := create(t, a, c, map[string]any{"title": "Launch", "planned_at": "2026-12-05", "approval": "approved", "reviewer": "Ana",
		"media": []any{map[string]any{"storage_file_id": 12}, map[string]any{"storage_file_id": 11, "role": "cover", "alt": "Product shot"}}})
	if post.Media[1].Name != "cover.png" || post.Media[1].Mime != "image/png" || post.Media[1].Kind != "image" || post.Cover.StorageFileID != 11 {
		t.Fatalf("Storage snapshot not filled: %+v", post.Media)
	}
	if post.Approval != "approved" {
		t.Fatalf("approval at create should hold, got %q", post.Approval)
	}
	// Removing a file from Storage shows up on refresh, without touching approval.
	delete(p.files, 12)
	v, e := a.dispatch(c, "media_refresh", map[string]any{"item_id": post.ID})
	if e != nil {
		t.Fatal(e)
	}
	if got := v.(map[string]any); got["missing"] != 1 || got["updated"] != 1 {
		t.Fatalf("unexpected refresh %v", got)
	}
	refreshed := item(t, a, c, post.ID)
	if refreshed.Approval != "approved" || !refreshed.Media[0].Missing {
		t.Fatalf("refresh must mark missing and keep approval: %+v", refreshed)
	}
	att, _ := attention(c.AppDB(), "alpha", map[string]any{}, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	entries := att.(map[string]any)["entries"].([]AttentionEntry)
	found := false
	for _, en := range entries {
		if en.Kind == "broken_media" && en.ItemID == post.ID && en.Label == "Broken media" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected broken media in attention: %+v", entries)
	}
	// Changing which files are attached is a content change.
	v, e = a.dispatch(c, "items_update", map[string]any{"id": refreshed.ID, "revision": refreshed.Revision, "patch": map[string]any{"media": []any{map[string]any{"storage_file_id": 11, "role": "cover"}}}})
	if e != nil {
		t.Fatal(e)
	}
	if v.(Item).Approval != "pending" {
		t.Fatalf("new media must reset approval, got %q", v.(Item).Approval)
	}
	v, e = a.dispatch(c, "media_resolve", map[string]any{"item_id": post.ID})
	if e != nil {
		t.Fatal(e)
	}
	resolved := v.(map[string]any)
	list := resolved["media"].([]ResolvedMedia)
	if resolved["source"] != "item" || len(list) != 1 || list[0].ResolvedURL != "https://signed.example/cover.png" {
		t.Fatalf("unexpected resolve %+v", resolved)
	}
}

func TestReleaseMediaAndCalendarCovers(t *testing.T) {
	a, c, p := mediaApp(t)
	p.bindings["storage"] = float64(9)
	v, e := a.dispatch(c, "items_create", map[string]any{"title": "Promo", "planned_at": "2026-12-05",
		"media": []any{map[string]any{"storage_file_id": 11, "role": "cover"}},
		"releases": []any{
			map[string]any{"channel": "Facebook"},
			map[string]any{"channel": "TikTok", "planned_at": "2026-12-06", "media": []any{map[string]any{"url": "https://cdn.example/vertical.jpg", "variant": "9:16"}}},
		}})
	if e != nil {
		t.Fatal(e)
	}
	post := v.(Item)
	tiktok := post.Releases[1]
	events := calendar(t, a, c, map[string]any{"from": "2026-12-01", "to": "2026-12-31"})
	covers := map[string]string{}
	for _, ev := range events {
		key := ev.Kind + ":" + ev.Channel
		if ev.Cover == nil {
			t.Fatalf("every entry of this post should carry a cover: %+v", ev)
		}
		covers[key] = ev.Cover.URL + ev.Cover.Name
	}
	if covers["item:"] != "cover.png" || covers["release:Facebook"] != "cover.png" || covers["release:TikTok"] != "https://cdn.example/vertical.jpg" {
		t.Fatalf("unexpected covers %v", covers)
	}
	collapsed := calendar(t, a, c, map[string]any{"from": "2026-12-01", "to": "2026-12-31", "collapse": true})
	if len(collapsed) != 2 || collapsed[0].Cover.Name != "cover.png" || !collapsed[1].PartOf || collapsed[1].Cover.URL != "https://cdn.example/vertical.jpg" {
		t.Fatalf("unexpected collapsed covers %+v", collapsed)
	}
	v, e = a.dispatch(c, "media_resolve", map[string]any{"item_id": post.ID, "release_id": tiktok.ID})
	if e != nil {
		t.Fatal(e)
	}
	if v.(map[string]any)["source"] != "release" {
		t.Fatalf("a channel with its own media resolves to it: %v", v)
	}
	if _, e = a.dispatch(c, "releases_create", map[string]any{"item_id": post.ID, "channel": "X", "media": []any{map[string]any{"storage_file_id": 77}}}); e == nil {
		t.Fatal("an unknown Storage id on a release must fail")
	}
}

func TestAttachmentsPresentAsMediaAndCleanupConverts(t *testing.T) {
	a, c, p := mediaApp(t)
	post := create(t, a, c, map[string]any{"title": "Legacy", "approval": "approved", "reviewer": "Ana", "attachments": []string{
		"https://agents.example/api/apps/storage/files/11/content?project_id=alpha",
		"https://agents.example/api/apps/storage/files/40/content?project_id=other",
		"https://example.com/brief.pdf",
		"https://agents.example/api/apps/storage/public/files/12/content/teaser.mp4",
		"https://agents.example/api/apps/storage/public/files/41/content/elsewhere.png",
	}})
	if len(post.Media) != 5 || post.Media[0].StorageFileID != 11 || !post.Media[0].FromAttachments || post.Media[1].StorageFileID != 0 || post.Media[2].Kind != "document" ||
		post.Media[3].StorageFileID != 12 || post.Media[3].Kind != "video" || post.Media[4].Kind != "image" || post.Media[4].URL == "" {
		t.Fatalf("attachments not presented as media: %+v", post.Media)
	}
	// Writing back what was read must not store attachment entries twice.
	v, e := a.dispatch(c, "items_update", map[string]any{"id": post.ID, "revision": post.Revision, "patch": map[string]any{"media": post.Media, "title": "Legacy post"}})
	if e != nil {
		t.Fatal(e)
	}
	stored, _ := readItem(c.AppDB(), "alpha", post.ID)
	if len(stored.Media) != 0 {
		t.Fatalf("presented attachment entries were stored: %+v", stored.Media)
	}
	_ = v
	report, e := a.cleanup(c, "alpha", false)
	if e != nil {
		t.Fatal(e)
	}
	if len(report.MediaConverted) != 1 || report.MediaLinks != 3 || !report.MediaNeedsStorage {
		t.Fatalf("unexpected media report %+v", report)
	}
	p.bindings["storage"] = float64(9)
	current := item(t, a, c, post.ID)
	if _, e = a.dispatch(c, "items_update", map[string]any{"id": post.ID, "revision": current.Revision, "patch": map[string]any{"approval": "approved", "reviewer": "Ana"}}); e != nil {
		t.Fatal(e)
	}
	if _, e = a.cleanup(c, "alpha", true); e != nil {
		t.Fatal(e)
	}
	stored, _ = readItem(c.AppDB(), "alpha", post.ID)
	// Files Storage finds here become media; the other project's public file stays a link.
	if len(stored.Media) != 2 || stored.Media[0].Name != "cover.png" || stored.Media[1].Name != "teaser.mp4" || len(stored.Attachments) != 3 || stored.Approval != "approved" {
		t.Fatalf("cleanup did not convert cleanly: %+v", stored.ItemData)
	}
	if report, _ = a.cleanup(c, "alpha", false); len(report.MediaConverted) != 0 {
		t.Fatalf("a second pass should find nothing: %+v", report)
	}
}

func TestBrandLogoStorageID(t *testing.T) {
	a, c, p := mediaApp(t)
	s, _ := getSettings(c.AppDB(), "alpha")
	args := func(rev int64, id int64) map[string]any {
		return map[string]any{"revision": rev, "statuses": s.Statuses, "formats": s.Formats, "channels": s.Channels,
			"brands": []any{map[string]any{"id": "north", "name": "Northwind", "color": "#123456", "logo_storage_file_id": id}}}
	}
	if _, e := a.dispatch(c, "settings_update", args(s.Revision, 11)); e == nil || !strings.Contains(e.Error(), "bind Storage") {
		t.Fatalf("logo by id needs Storage, got %v", e)
	}
	p.bindings["storage"] = float64(9)
	if _, e := a.dispatch(c, "settings_update", args(s.Revision, 99)); e == nil {
		t.Fatal("unknown logo file accepted")
	}
	v, e := a.dispatch(c, "settings_update", args(s.Revision, 11))
	if e != nil {
		t.Fatal(e)
	}
	if v.(Settings).Brands[0].LogoStorageFileID != 11 {
		t.Fatalf("logo id not saved: %+v", v)
	}
}
