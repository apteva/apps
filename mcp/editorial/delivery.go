package main

import (
	"fmt"
	"strings"
)

// Delivery sums up where a post's channels stand. It is computed on read from
// the active releases and never stored, so it cannot disagree with them. An
// item's status says where the work is; this says where the post went.
type Delivery struct {
	State     string `json:"state"`
	Label     string `json:"label"`
	Total     int    `json:"total"`
	Planned   int    `json:"planned"`
	Scheduled int    `json:"scheduled"`
	Published int    `json:"published"`
	Failed    int    `json:"failed"`
}

// deliveryOf returns nil for a post with no active channel. State is failed as
// soon as one channel failed, then published, partial, scheduled or planned.
func deliveryOf(releases []ReleaseData) *Delivery {
	d := Delivery{}
	for _, r := range releases {
		if !activeRelease(r) {
			continue
		}
		d.Total++
		switch r.Status {
		case "scheduled":
			d.Scheduled++
		case "published":
			d.Published++
		case "failed":
			d.Failed++
		default:
			d.Planned++
		}
	}
	if d.Total == 0 {
		return nil
	}
	share := func(n int, verb string) string {
		if n == d.Total {
			return strings.ToUpper(verb[:1]) + verb[1:]
		}
		return fmt.Sprintf("%d of %d %s", n, d.Total, verb)
	}
	switch {
	case d.Failed > 0:
		d.State, d.Label = "failed", share(d.Failed, "failed")
		if d.Published > 0 {
			d.Label += fmt.Sprintf(", %d published", d.Published)
		}
	case d.Published == d.Total:
		d.State, d.Label = "published", "Published"
	case d.Published > 0:
		d.State, d.Label = "partial", share(d.Published, "published")
	case d.Scheduled > 0:
		d.State, d.Label = "scheduled", share(d.Scheduled, "scheduled")
	default:
		d.State, d.Label = "planned", "Planned"
	}
	return &d
}

func unapproved(approval string) bool {
	return approval == "pending" || approval == "changes_requested"
}

// impliedStatus is the item status its releases add up to, or "" when they do
// not agree on one: all published, or all scheduled or published.
func impliedStatus(releases []ReleaseData) string {
	d := deliveryOf(releases)
	switch {
	case d == nil:
		return ""
	case d.Published == d.Total:
		return "published"
	case d.Published+d.Scheduled == d.Total:
		return "scheduled"
	}
	return ""
}

// steppedBack is where an item goes when a release write undoes the state its
// releases gave it: a scheduled channel returns to planned, a delivery fails, or
// a published post gains a channel. It acts only when the releases supported the
// status before the write, so a status a person chose is left alone.
func steppedBack(i ItemData, before, after []ReleaseData, s Settings) string {
	was, is := impliedStatus(before), impliedStatus(after)
	if i.Archived || was == "" || i.Status != was || is == was {
		return ""
	}
	// Archiving or cancelling the last channel does not unpublish a post.
	if was == "published" && deliveryOf(after) == nil {
		return ""
	}
	if is != "" && has(s.Statuses, is) {
		return is
	}
	if has(s.Statuses, "ready") {
		return "ready"
	}
	previous := ""
	for _, v := range s.Statuses {
		if v == "scheduled" || v == "published" {
			break
		}
		previous = v
	}
	return previous
}

// checkApprovalGate stops a person or agent from moving a post to scheduled or
// published by hand while its review is open. Recording what a publisher already
// did is never refused: hiding a live post would be worse than reporting it.
func checkApprovalGate(before string, i ItemData) error {
	if i.Status == before || (i.Status != "scheduled" && i.Status != "published") || !unapproved(i.Approval) {
		return nil
	}
	return invalid(fmt.Sprintf("this post cannot move to %q while approval is %q. Set approval to approved (with a reviewer) or not_required first. To record what a channel already did, use editorial_releases_record", i.Status, i.Approval))
}

func releaseData(list []Release) []ReleaseData {
	out := []ReleaseData{}
	for _, r := range list {
		out = append(out, r.ReleaseData)
	}
	return out
}

// releasesOf reads an item's releases as they stand before a write. A failed
// read only means the item cannot step back; the write itself reports errors.
func releasesOf(db queryer, pid string, itemID int64) []Release {
	_, releases, e := loadPost(db, pid, itemID)
	if e != nil {
		return nil
	}
	return releases
}
