package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func reviewAction(t *testing.T, action, token, payload string) {
	w := httptest.NewRecorder()
	(&App{}).handleWorkerRoot(w, httptest.NewRequest("POST", "/worker/"+token+"/"+action, strings.NewReader(payload)))
	if w.Code != 200 {
		t.Fatalf("%s %s: %d %s", token, action, w.Code, w.Body.String())
	}
}

func TestReviewFirstComeReopen(t *testing.T) {
	c, gid, aid := auditWorker(t, &auditStorage{})
	if _, e := c.AppDB().Exec("UPDATE gig_assignments SET mode='first-come' WHERE id=?", aid); e != nil {
		t.Fatal(e)
	}
	seedAssignment(t, c, gid, seedWorker(t, c, "project-a", 2), "offered", "first-come", "second")
	reviewAction(t, "submit", "audit-token", `{"payload":{}}`)
	if _, e := (&App{}).toolGigsReject(c, map[string]any{"id": gid, "reason": "redo", "reopen": true}); e != nil {
		t.Fatal(e)
	}
	reviewAction(t, "accept", "second", "{}")
	reviewAction(t, "submit", "second", `{"payload":{}}`)
}

func TestReviewBroadcastDecline(t *testing.T) {
	c, gid, aid := auditWorker(t, &auditStorage{})
	if _, e := c.AppDB().Exec("UPDATE gig_assignments SET mode='broadcast' WHERE id=?", aid); e != nil {
		t.Fatal(e)
	}
	seedAssignment(t, c, gid, seedWorker(t, c, "project-a", 2), "offered", "broadcast", "second")
	reviewAction(t, "submit", "audit-token", `{"payload":{}}`)
	reviewAction(t, "decline", "second", "{}")
	g, e := loadGig(c, "project-a", gid)
	if e != nil {
		t.Fatal(e)
	}
	if g.Status != "submitted" {
		t.Errorf("status=%s with %d submission(s)", g.Status, len(g.Submissions))
	}
	if _, e := (&App{}).toolGigsAccept(c, map[string]any{"id": gid}); e != nil {
		t.Error(e)
	}
}

func TestReviewOlderRevision(t *testing.T) {
	c, gid, _ := auditWorker(t, &auditStorage{})
	if _, e := c.AppDB().Exec(`UPDATE gigs SET derived_result_schema_json='{"type":"object","properties":{"note":{"type":"string"}}}' WHERE id=?`, gid); e != nil {
		t.Fatal(e)
	}
	reviewAction(t, "submit", "audit-token", `{"payload":{"note":"first"}}`)
	reviewAction(t, "submit", "audit-token", `{"payload":{"note":"second"}}`)
	g, e := loadGig(c, "project-a", gid)
	if e != nil {
		t.Fatal(e)
	}
	want := g.Submissions[1].ID
	if _, e := (&App{}).toolGigsAccept(c, map[string]any{"id": gid, "submission_id": want}); e != nil {
		t.Fatal(e)
	}
	g, e = loadGig(c, "project-a", gid)
	if e != nil {
		t.Fatal(e)
	}
	if g.Submission.ID != want {
		t.Errorf("accepted #%d result=%v returned #%d payload=%v", want, g.Result, g.Submission.ID, g.Submission.Payload)
	}
}

func TestReviewDueClear(t *testing.T) {
	c, gid, aid := auditWorker(t, &auditStorage{})
	a := &App{}
	if _, e := a.toolGigsUpdateSchedule(c, map[string]any{"id": gid, "due_at": "2030-10-10T00:00:00Z", "access_grace_days": 7}); e != nil {
		t.Fatal(e)
	}
	if _, e := a.toolGigsUpdateSchedule(c, map[string]any{"id": gid, "due_at": nil}); e != nil {
		t.Fatal(e)
	}
	g, e := loadGig(c, "project-a", gid)
	if e != nil {
		t.Fatal(e)
	}
	var expiry string
	if e = c.AppDB().QueryRow("SELECT COALESCE(token_expires_at,'') FROM gig_assignments WHERE id=?", aid).Scan(&expiry); e != nil {
		t.Fatal(e)
	}
	if g.AccessExpiresAt != expiry {
		t.Errorf("Gig expiry=%q assignment expiry=%q", g.AccessExpiresAt, expiry)
	}
}

func TestReviewExpiredRevision(t *testing.T) {
	c, gid, aid := auditWorker(t, &auditStorage{})
	reviewAction(t, "submit", "audit-token", `{"payload":{}}`)
	if _, e := c.AppDB().Exec("UPDATE gig_assignments SET token_expires_at=datetime('now','-1 day') WHERE id=?", aid); e != nil {
		t.Fatal(e)
	}
	if e := expireAssignmentAccess(context.Background(), c); e != nil {
		t.Fatal(e)
	}
	if _, e := (&App{}).toolGigsReject(c, map[string]any{"id": gid, "reason": "redo", "reopen": false}); e == nil || !strings.Contains(e.Error(), "worker access ended") {
		t.Fatalf("expected expired access error, got %v", e)
	}
	g, err := loadGig(c, "project-a", gid)
	if err != nil || g.Status != "submitted" || len(g.Assignments) != 1 || g.Assignments[0].WorkerURL != "" {
		t.Fatalf("expected reviewable gig with no active link, got %+v err %v", g, err)
	}
	if _, e := (&App{}).toolGigsReject(c, map[string]any{"id": gid, "reason": "redo", "reopen": true}); e != nil {
		t.Fatal(e)
	}
	g, err = loadGig(c, "project-a", gid)
	if err != nil || g.Status != "open" {
		t.Fatalf("expected reopened gig, got %+v err %v", g, err)
	}
}

func TestReviewDifferentCRMThread(t *testing.T) {
	c, gid, _ := auditWorker(t, &auditStorage{})
	if _, e := c.AppDB().Exec(`UPDATE gigs SET derived_result_schema_json='{"type":"object","properties":{"answer":{"type":"string"}}}' WHERE id=?`, gid); e != nil {
		t.Fatal(e)
	}
	e := (&App{}).handleContactMessageReceived(c, sdk.Event{ProjectID: "project-a", Data: map[string]any{"contact_id": 1, "conversation_id": 998, "activity_id": 77, "body": "When does the office open?"}})
	if e != nil {
		t.Fatal(e)
	}
	g, e := loadGig(c, "project-a", gid)
	if e != nil {
		t.Fatal(e)
	}
	if g.Status == "submitted" {
		t.Errorf("unlinked assignment accepted unrelated message as %v", g.Result)
	}
}

func TestReviewFilesForSamePayload(t *testing.T) {
	c, _, gid := financeTest(t, 0)
	old := globalCtx
	globalCtx = c
	t.Cleanup(func() { globalCtx = old })
	aid := seedAssignment(t, c, gid, seedWorker(t, c, "project-a", 89), "accepted", "direct", "files-token")
	if _, e := c.AppDB().Exec(`UPDATE gigs SET status='accepted' WHERE id=?`, gid); e != nil {
		t.Fatal(e)
	}
	if _, e := c.AppDB().Exec(`INSERT INTO gig_upload_sessions(upload_id,assignment_id,project_id,status,storage_file_id,instruction_key)
 VALUES ('01AUDITFILE1',?,'project-a','completed',51,'clip'),('01AUDITFILE2',?,'project-a','completed',52,'clip')`, aid, aid); e != nil {
		t.Fatal(e)
	}
	reviewAction(t, "submit", "files-token", `{"payload":{},"attachment_file_ids":[51]}`)
	reviewAction(t, "submit", "files-token", `{"payload":{},"attachment_file_ids":[52]}`)
	if _, e := (&App{}).toolGigsAccept(c, map[string]any{"id": gid}); e != nil {
		t.Fatal(e)
	}
	for _, fid := range []int64{51, 52} {
		v := &financialApproval{DeliveredFiles: []financialFile{{FileID: fid, InstallID: 6}}}
		e := validateFinancialReferences(c, "project-a", gid, v)
		if fid == 51 && e == nil {
			t.Error("previous revision file #51 passed delivered-file validation after accepting #52")
		}
		if fid == 52 && e != nil {
			t.Error(e)
		}
	}
}

func TestReviewBroadcastRevision(t *testing.T) {
	c, gid, aid := auditWorker(t, &auditStorage{})
	if _, e := c.AppDB().Exec("UPDATE gig_assignments SET mode='broadcast' WHERE id=?", aid); e != nil {
		t.Fatal(e)
	}
	seedAssignment(t, c, gid, seedWorker(t, c, "project-a", 2), "offered", "broadcast", "second")
	reviewAction(t, "accept", "second", "{}")
	reviewAction(t, "submit", "audit-token", `{"payload":{}}`)
	reviewAction(t, "submit", "second", `{"payload":{}}`)
	if _, e := (&App{}).toolGigsReject(c, map[string]any{"id": gid, "reason": "redo", "reopen": false}); e != nil {
		t.Fatal(e)
	}
	if _, e := (&App{}).toolGigsAccept(c, map[string]any{"id": gid}); e != nil {
		t.Errorf("other broadcast submission cannot be reviewed: %v", e)
	}
}
