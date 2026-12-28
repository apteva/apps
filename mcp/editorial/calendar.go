package main

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// CalendarEvent is one dated thing on the planning calendar: a content item on
// its chosen date field, or a channel release on its planned date. The shape is
// flat and pre-merged because the dashboard widget renders it directly and has
// no room to page through items and stitch their releases back together.
type CalendarEvent struct {
	Kind string `json:"kind"`
	// Date is the server-side bucket used for windowing; At is the value as
	// stored. A client that renders in the viewer's timezone buckets on At and
	// pads its window by a day, which is what the panel already does.
	Date         string   `json:"date"`
	At           string   `json:"at"`
	ItemID       int64    `json:"item_id"`
	ReleaseID    int64    `json:"release_id,omitempty"`
	Title        string   `json:"title"`
	BrandID      string   `json:"brand_id"`
	Format       string   `json:"format"`
	Status       string   `json:"status"`
	Approval     string   `json:"approval"`
	Owner        string   `json:"owner"`
	Channel      string   `json:"channel,omitempty"`
	Destinations []string `json:"destinations,omitempty"`
	URL          string   `json:"url,omitempty"`
	// FollowsItem marks a release with no date of its own, shown on its item's.
	FollowsItem bool `json:"follows_item,omitempty"`
	// Channels is set on collapsed "post" entries: every release of the post
	// landing that day, so a post on three networks is one row, not four.
	Channels []CalendarChannel `json:"channels,omitempty"`
	// PartOf marks a collapsed entry that carries only releases: the post's own
	// date is another day (or the deadline view hides it).
	PartOf bool `json:"part_of,omitempty"`
	// PostAt is the post's own effective date on a part_of entry, so a client
	// can say which post these channels follow up.
	PostAt string `json:"post_at,omitempty"`
	// Cover is the visual to show: a release's own cover, else its post's.
	// HasMedia says the entry has any media at all, cover or not.
	Cover    *MediaEntry `json:"cover,omitempty"`
	HasMedia bool        `json:"has_media,omitempty"`
	postAt   string
	// itemCover and itemHasMedia are the post's own, for collapsing.
	itemCover    *MediaEntry
	itemHasMedia bool
}

// CalendarChannel is one release inside a collapsed post entry.
type CalendarChannel struct {
	ReleaseID   int64  `json:"release_id"`
	Channel     string `json:"channel"`
	Status      string `json:"status"`
	At          string `json:"at"`
	URL         string `json:"url,omitempty"`
	FollowsItem bool   `json:"follows_item,omitempty"`
}

// A window wider than this is a client bug, not a calendar. Bounding it keeps a
// widget render from walking the whole table.
const calendarMaxDays = 400

// Stored dates are YYYY-MM-DD or RFC3339; both share a sortable date prefix, so
// windowing compares that prefix rather than parsing every row. The prefix of an
// RFC3339 value is its date in the stored offset, which can differ by a day from
// the viewer's local date — callers that care pad the window and re-bucket
// locally, as the panel already does when rendering.
func dayPart(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

func calendarWindow(args map[string]any) (string, string, error) {
	from, to := dayPart(strings.TrimSpace(str(args, "from"))), dayPart(strings.TrimSpace(str(args, "to")))
	if from == "" {
		from = time.Now().UTC().Format("2006-01-02")
	}
	start, e := time.Parse("2006-01-02", from)
	if e != nil {
		return "", "", invalid("from must be YYYY-MM-DD or RFC3339")
	}
	if to == "" {
		to = start.AddDate(0, 0, 30).Format("2006-01-02")
	}
	end, e := time.Parse("2006-01-02", to)
	if e != nil {
		return "", "", invalid("to must be YYYY-MM-DD or RFC3339")
	}
	if end.Before(start) {
		return "", "", invalid("to cannot be before from")
	}
	if end.Sub(start) > calendarMaxDays*24*time.Hour {
		return "", "", invalid("the calendar window cannot exceed 400 days")
	}
	return from, to, nil
}

func boolArg(args map[string]any, k string, fallback bool) bool {
	switch v := args[k].(type) {
	case bool:
		return v
	case string:
		if v == "" {
			return fallback
		}
		return v == "true" || v == "1"
	}
	return fallback
}

// calendarEvents answers "what lands between these two dates" in one query pair.
// Releases are matched on their own planned date and joined back to their parent,
// so a release inside the window still appears when its item's own date sits
// outside it — the reason this cannot be expressed as a filter on /items.
func calendarEvents(db *sql.DB, pid string, args map[string]any) (any, error) {
	from, to, e := calendarWindow(args)
	if e != nil {
		return nil, e
	}
	field := strings.TrimSpace(str(args, "date_field"))
	if field == "" {
		field = "planned_at"
	}
	if field != "planned_at" && field != "deadline" {
		return nil, invalid("date_field must be planned_at or deadline")
	}
	limit := number(args, "limit")
	if limit <= 0 {
		limit = 500
	}
	if limit > 2000 {
		limit = 2000
	}

	brandWhere, brandParams := "", []any{}
	if brand := str(args, "brand_id"); brand != "" {
		if brand == "unassigned" {
			brand = ""
		}
		brandWhere = " AND COALESCE(json_extract(%s,'$.brand_id'),'')=?"
		brandParams = append(brandParams, brand)
	}

	// Each query keeps its earliest rows. When one overflows, days at or past its
	// cut are incomplete, so the merged stream stops before the earliest cut.
	horizon := ""
	overflow := func(count int64, last string) {
		if count > limit && (horizon == "" || last < horizon) {
			horizon = last
		}
	}
	events := []CalendarEvent{}
	itemStatus := map[int64]string{}
	itemDate := "COALESCE(json_extract(i.data,'$." + field + "'),'')"
	if field == "planned_at" {
		itemDate = itemEffSQL("i")
	}
	itemSQL := `SELECT i.id,i.data,` + itemDate + `,(
			SELECT json_group_array(DISTINCT trim(json_extract(r.data,'$.channel')))
			FROM editorial_releases r
			WHERE r.project_id=i.project_id AND r.item_id=i.id
				AND COALESCE(json_extract(r.data,'$.archived'),0)=0
				AND trim(json_extract(r.data,'$.channel'))<>''
		) FROM editorial_items i WHERE i.project_id=? AND json_extract(i.data,'$.archived')=?` +
		" AND substr(" + itemDate + ",1,10) BETWEEN ? AND ?"
	params := []any{pid, false, from, to}
	if brandWhere != "" {
		itemSQL += strings.Replace(brandWhere, "%s", "i.data", 1)
		params = append(params, brandParams...)
	}
	rows, e := db.Query(itemSQL+" ORDER BY substr("+itemDate+",1,10),i.id LIMIT ?", append(params, limit+1)...)
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		var id int64
		var raw, date, rawDestinations string
		if e = rows.Scan(&id, &raw, &date, &rawDestinations); e != nil {
			rows.Close()
			return nil, e
		}
		var d ItemData
		if e = json.Unmarshal([]byte(raw), &d); e != nil {
			rows.Close()
			return nil, e
		}
		var destinations []string
		if e = json.Unmarshal([]byte(rawDestinations), &destinations); e != nil {
			rows.Close()
			return nil, e
		}
		sort.Strings(destinations)
		itemStatus[id] = d.Status
		media := presentedMedia(d, pid)
		cover := coverOf(media)
		events = append(events, CalendarEvent{Kind: "item", Date: dayPart(date), At: date, ItemID: id, Title: d.Title,
			BrandID: d.BrandID, Format: d.Format, Status: d.Status, Approval: d.Approval, Owner: d.Owner, Destinations: destinations,
			Cover: cover, HasMedia: len(media) > 0, itemCover: cover, itemHasMedia: len(media) > 0})
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	if n := len(events); n > 0 {
		overflow(int64(n), events[n-1].Date)
	}
	itemRows := len(events)

	// Releases carry publication dates, so they belong to a publication calendar
	// and not to a deadline one. The panel draws them under the same rule.
	if field == "planned_at" && boolArg(args, "include_releases", true) {
		releaseDate := releaseEffSQL("r", "i")
		releaseSQL := "SELECT r.id,r.item_id,r.data,i.data," + releaseDate + "," + itemEffSQL("i") + " FROM editorial_releases r" +
			" JOIN editorial_items i ON i.project_id=r.project_id AND i.id=r.item_id" +
			" WHERE r.project_id=? AND json_extract(r.data,'$.archived')=? AND json_extract(i.data,'$.archived')=?" +
			" AND substr(" + releaseDate + ",1,10) BETWEEN ? AND ?"
		params = []any{pid, false, false, from, to}
		if brandWhere != "" {
			releaseSQL += strings.Replace(brandWhere, "%s", "i.data", 1)
			params = append(params, brandParams...)
		}
		rows, e = db.Query(releaseSQL+" ORDER BY substr("+releaseDate+",1,10),r.id LIMIT ?", append(params, limit+1)...)
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			var id, itemID int64
			var rawRelease, rawItem, at, postAt string
			if e = rows.Scan(&id, &itemID, &rawRelease, &rawItem, &at, &postAt); e != nil {
				rows.Close()
				return nil, e
			}
			var rd ReleaseData
			var id2 ItemData
			if e = json.Unmarshal([]byte(rawRelease), &rd); e != nil {
				rows.Close()
				return nil, e
			}
			if e = json.Unmarshal([]byte(rawItem), &id2); e != nil {
				rows.Close()
				return nil, e
			}
			itemStatus[itemID] = id2.Status
			itemMedia := presentedMedia(id2, pid)
			itemCover := coverOf(itemMedia)
			cover := coverOf(rd.Media)
			if cover == nil {
				cover = itemCover
			}
			events = append(events, CalendarEvent{Kind: "release", Date: dayPart(at), At: at, ItemID: itemID,
				ReleaseID: id, Title: id2.Title, BrandID: id2.BrandID, Format: id2.Format, Status: rd.Status,
				Approval: id2.Approval, Owner: id2.Owner, Channel: rd.Channel, URL: rd.URL, FollowsItem: rd.PlannedAt == "", postAt: postAt,
				Cover: cover, HasMedia: len(rd.Media) > 0 || len(itemMedia) > 0, itemCover: itemCover, itemHasMedia: len(itemMedia) > 0})
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
		if n := len(events); n > itemRows {
			overflow(int64(n-itemRows), events[n-1].Date)
		}
	}

	sort.SliceStable(events, func(x, y int) bool {
		if events[x].Date != events[y].Date {
			return events[x].Date < events[y].Date
		}
		if events[x].Kind != events[y].Kind {
			return events[x].Kind < events[y].Kind
		}
		if events[x].ItemID != events[y].ItemID {
			return events[x].ItemID < events[y].ItemID
		}
		return events[x].ReleaseID < events[y].ReleaseID
	})
	if horizon != "" {
		cut := sort.Search(len(events), func(n int) bool { return events[n].Date >= horizon })
		// One day alone can overflow; showing part of it beats showing nothing.
		if cut > 0 {
			events = events[:cut]
		}
	}
	if boolArg(args, "collapse", false) {
		events = collapseEvents(events, itemStatus)
	}
	truncated := horizon != "" || int64(len(events)) > limit
	if int64(len(events)) > limit {
		events = events[:limit]
	}
	return map[string]any{"events": events, "from": from, "to": to, "date_field": field, "truncated": truncated}, nil
}

// collapseEvents folds an item and its releases landing on the same day into
// one "post" entry. Release order inside a post follows the sorted stream.
func collapseEvents(events []CalendarEvent, itemStatus map[int64]string) []CalendarEvent {
	type key struct {
		item int64
		date string
	}
	index := map[key]int{}
	out := []CalendarEvent{}
	for _, ev := range events {
		k := key{ev.ItemID, ev.Date}
		n, seen := index[k]
		if !seen {
			post := ev
			post.Kind, post.ReleaseID, post.Channel, post.URL, post.FollowsItem, post.Channels = "post", 0, "", "", false, []CalendarChannel{}
			post.Status = itemStatus[ev.ItemID]
			post.PartOf = ev.Kind != "item"
			if post.PartOf {
				post.PostAt = ev.postAt
			} else {
				post.Cover, post.HasMedia = ev.itemCover, ev.itemHasMedia
			}
			n = len(out)
			index[k] = n
			out = append(out, post)
		}
		if ev.Kind == "item" {
			// An item row carries the post's own time; a release-first post keeps
			// the earliest release time until the item row arrives.
			out[n].At = ev.At
			out[n].Destinations = ev.Destinations
			out[n].PartOf = false
			out[n].PostAt = ""
			// The post's own visual wins once its item row is in the day.
			out[n].Cover, out[n].HasMedia = ev.itemCover, ev.itemHasMedia
			continue
		}
		out[n].Channels = append(out[n].Channels, CalendarChannel{ReleaseID: ev.ReleaseID, Channel: ev.Channel, Status: ev.Status, At: ev.At, URL: ev.URL, FollowsItem: ev.FollowsItem})
		if out[n].PartOf && ev.At < out[n].At {
			out[n].At = ev.At
		}
	}
	for n := range out {
		if len(out[n].Channels) == 0 {
			out[n].Channels = nil
		}
	}
	return out
}
