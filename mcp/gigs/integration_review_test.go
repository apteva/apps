package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

type reviewPlatform struct {
	tk.BasePlatformClient
	media        int64
	indexed      []string
	stale        bool
	unmapped     bool
	probeStatus  string
	reindexReply map[string]any
}

func (p *reviewPlatform) WhoAmI() (*sdk.InstallIdentity, error) {
	return &sdk.InstallIdentity{InstallID: 1, Bindings: map[string]any{"contacts": 3, "media": p.media, "storage": 6}}, nil
}
func (p *reviewPlatform) CallAppResult(app, tool string, args map[string]any, out any) error {
	var v any
	hash := strings.Repeat("a", 64)
	switch app + "/" + tool {
	case "crm/contacts_get_conversation":
		v = map[string]any{"activities": []any{map[string]any{"id": 42, "contact_id": 1, "conversation_id": 73, "kind": "sms_received", "body": "yes"}}}
	case "storage/files_get":
		v = map[string]any{"found": true, "file": map[string]any{"id": args["id"], "sha256": hash, "name": "result.mp4", "content_type": "video/mp4", "source": "gigs-worker", "folder": "/.gigs/submissions/1/"}}
	case "media/media_get":
		if p.probeStatus == "missing" {
			v = map[string]any{"found": false}
			break
		}
		if p.stale {
			hash = strings.Repeat("b", 64)
		}
		v = map[string]any{"found": true, "media": map[string]any{"file_id": args["file_id"], "project_id": "project-a", "source_sha256": hash, "probe_status": p.probeStatus, "url": "sensitiveURL", "description": "An interview", "duration_ms": 9000, "derivations": []any{map[string]any{"kind": "thumbnail", "storage_file_id": "88", "status": "ok"}}}}
	case "media/media_get_transcript":
		basis := "source"
		if p.unmapped {
			if args["timebase"] == "source" {
				return errors.New("transcript timestamp mapping unavailable")
			}
			basis = "transcript_audio"
		}
		v = map[string]any{"found": true, "transcript": map[string]any{"file_id": args["file_id"], "project_id": "project-a", "source_sha256": hash, "text": "Hello", "timebase": basis, "segments": []map[string]any{{"start_ms": 2100, "text": "Hello", "words": []string{"Hello"}}}, "status": "ok", "language": "en"}}
	case "media/media_reindex":
		fid, ok := args["file_id"].(string)
		if !ok || fid == "" || args["_project_id"] != "project-a" || len(args) != 2 {
			return errors.New("expected only the project and one string file ID")
		}
		p.indexed = append(p.indexed, fid)
		v = map[string]any{"queued": 1, "file_id": fid, "force": false}
		if p.reindexReply != nil {
			v = p.reindexReply
		}
	default:
		v = map[string]any{}
	}
	b, _ := json.Marshal(v)
	return json.Unmarshal(b, out)
}

func TestCRMReplyMatchesActivityAndDeduplicates(t *testing.T) {
	c, gid, aid := auditWorker(t, &reviewPlatform{})
	if _, err := c.AppDB().Exec(`UPDATE gigs SET derived_result_schema_json='{"type":"object","properties":{"answer":{"type":"boolean"}}}' WHERE id=?`, gid); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AppDB().Exec(`UPDATE gig_assignments SET crm_conversation_id=73 WHERE id=?`, aid); err != nil {
		t.Fatal(err)
	}
	event := sdk.Event{ProjectID: "project-a", SourceApp: "crm", SourceInstallID: 3, Data: map[string]any{"contact_id": 1, "conversation_id": 73, "activity_id": 42}}
	for range 2 {
		if err := (&App{}).handleContactMessageReceived(c, event); err != nil {
			t.Fatal(err)
		}
	}
	g, err := loadGig(c, "project-a", gid)
	if err != nil || len(g.Submissions) != 1 || g.Result["answer"] != true {
		t.Fatalf("expected one reply: %+v %v", g, err)
	}
}

func TestMediaPreviewAndDelivery(t *testing.T) {
	p := &reviewPlatform{}
	c, gid, aid := auditWorker(t, p)
	app := &App{}
	get := func(code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		app.handleMedia(w, httptest.NewRequest("GET", "/media?project_id=project-a&file_id=51", nil))
		if w.Code != code {
			t.Fatalf("media %d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if !strings.Contains(get(200), `"connected":false`) {
		t.Fatal("missing integration")
	}
	p.media = 7
	body := get(200)
	if !strings.Contains(body, `"text":"Hello"`) || !strings.Contains(body, `"thumbnail":88`) || strings.Contains(body, "sensitiveURL") {
		t.Fatal(body)
	}
	if !strings.Contains(body, `"start_ms":2100`) || strings.Contains(body, `"words"`) {
		t.Fatal(body)
	}
	p.unmapped = true
	if plain := get(200); !strings.Contains(plain, `"text":"Hello"`) || strings.Contains(plain, `"start_ms"`) {
		t.Fatal(plain)
	}
	p.unmapped = false
	p.stale = true
	if strings.Contains(get(409), "Hello") {
		t.Fatal("mismatched transcript")
	}
	p.stale = false
	if _, e := c.AppDB().Exec(`INSERT INTO gig_upload_sessions(upload_id,assignment_id,project_id,status,storage_file_id,instruction_key)
 VALUES ('01AUDITFILE1',?,'project-a','completed',51,'clip'),('01AUDITFILE2',?,'project-a','completed',52,'clip')`, aid, aid); e != nil {
		t.Fatal(e)
	}
	reviewAction(t, "submit", "audit-token", `{"payload":{},"attachment_file_ids":[51]}`)
	reviewAction(t, "submit", "audit-token", `{"payload":{},"attachment_file_ids":[52]}`)
	sync := func() {
		t.Helper()
		if err := syncMediaDeliveries(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	if len(p.indexed) > 0 {
		t.Fatal("unreviewed files queued")
	}
	g, err := loadGig(c, "project-a", gid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.toolGigsAccept(c, map[string]any{"id": gid, "submission_id": g.Submissions[1].ID}); err != nil {
		t.Fatal(err)
	}
	p.media = 8
	sync()
	if len(p.indexed) > 0 {
		t.Fatal("switched Media binding")
	}
	p.media = 7
	p.probeStatus = "missing"
	sync()
	sync()
	if strings.Join(p.indexed, ",") != "51" {
		t.Fatalf("indexed files %v", p.indexed)
	}
}

func TestStandardMediaReindex(t *testing.T) {
	for _, tc := range []struct {
		name, status        string
		stale               bool
		reply               map[string]any
		wantCall, wantRetry bool
	}{
		{"already indexed", "ok", false, nil, false, false},
		{"different checksum", "ok", true, nil, false, true},
		{"in flight", "pending", false, map[string]any{"queued": 0, "in_flight": true, "file_id": "51"}, true, false},
		{"not queued", "missing", false, map[string]any{"queued": 0, "file_id": "51"}, true, true},
		{"different file", "missing", false, map[string]any{"queued": 1, "file_id": "52"}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &reviewPlatform{media: 7, probeStatus: tc.status, stale: tc.stale, reindexReply: tc.reply}
			c, gid, _ := auditWorker(t, p)
			err := sendMediaDelivery(c, mediaDelivery{pid: "project-a", gid: gid, fid: 51})
			if (err != nil) != tc.wantRetry || (len(p.indexed) > 0) != tc.wantCall {
				t.Fatalf("reindex calls %v, error %v", p.indexed, err)
			}
		})
	}
}

func TestQueueFiltersAndCounts(t *testing.T) {
	c := testCtx(t)
	for i := 0; i < 55; i++ {
		seedGig(t, c, "project-a", "submitted", "{}")
	}
	seedGig(t, c, "project-b", "submitted", "{}")
	page, e := queryGigPage(c.AppDB(), "project-a", "submitted", 0, 0, 10, 50, "test", "newest")
	if e != nil || page.Total != 55 || len(page.Gigs) != 5 || page.Gigs[0].ID != 5 {
		t.Fatalf("%+v %v", page, e)
	}
}

func TestReviewUpgradePreservesOnlyUnambiguousDecisions(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	paths, err := filepath.Glob("migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if filepath.Base(path) == "010_review.sql" {
			_, err = db.Exec(`INSERT INTO workers(id,project_id,contact_id,status) VALUES (1,'project-a',1,'active');
   INSERT INTO gigs(id,project_id,created_by,title,derived_result_schema_json,status,result_json)
    VALUES(1,'project-a','test','one','{}','reviewed','{}'),(2,'project-a','test','two','{}','reviewed','{}'),(3,'project-a','test','three','{}','open',NULL);
   INSERT INTO gig_assignments(id,gig_id,worker_id,status,magic_token,mode)
    VALUES(1,1,1,'reviewed','first','direct'),(2,2,1,'reviewed','second','direct'),(3,3,1,'submitted','third','broadcast');
   UPDATE gig_assignments SET token_expires_at='2030-10-10',access_expiry_source='due' WHERE id=3;
   INSERT INTO gig_submissions(id,assignment_id,payload_json,channel) VALUES
    (11,1,'{}','web'),(12,1,'{"revision":2}','web'),(21,2,'{}','web'),(22,2,'{}','web'),(31,3,'{}','web');`)
			if err != nil {
				t.Fatal(err)
			}
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(b)); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	var ok bool
	if err = db.QueryRow(`SELECT (SELECT accepted_submission_id FROM gigs WHERE id=1)=11
 AND (SELECT accepted_submission_id FROM gigs WHERE id=2) IS NULL
 AND (SELECT status FROM gigs WHERE id=3)='submitted'
 AND (SELECT token_expires_at FROM gig_assignments WHERE id=3) IS NULL`).Scan(&ok); err != nil || !ok {
		t.Fatalf("migration result %v %v", ok, err)
	}
}

func TestFeedbackOnlyVisibleToAssignedWorker(t *testing.T) {
	c, gid, aid := auditWorker(t, &auditStorage{})
	if _, err := c.AppDB().Exec("UPDATE gig_assignments SET mode='broadcast' WHERE id=?", aid); err != nil {
		t.Fatal(err)
	}
	seedAssignment(t, c, gid, seedWorker(t, c, "project-a", 2), "offered", "broadcast", "second")
	reviewAction(t, "accept", "second", "{}")
	reviewAction(t, "submit", "audit-token", `{"payload":{}}`)
	app := &App{}
	if _, err := app.toolGigsReject(c, map[string]any{"id": gid, "reason": "Please shorten", "reopen": false}); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"audit-token", "second"} {
		w := httptest.NewRecorder()
		app.handleWorkerGigJSON(w, httptest.NewRequest("GET", "/worker/"+token+"/api/gig", nil), token)
		if w.Code != 200 || strings.Contains(w.Body.String(), "Please shorten") != (token == "audit-token") {
			t.Fatal(w.Body.String())
		}
	}
}
