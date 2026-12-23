package main

import (
	"context"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/pion/rtp"
)

func recordedTestCall(id string) callRow {
	call := testCall(id, "in-progress")
	call.Direction = "inbound"
	call.CarrierSlug = "telnyx"
	call.IngressPath = inboundTransportSIPDirect
	call.RecordingMode = recordingModeAlways
	call.RecordingChannels = "dual"
	call.RecordingStorageMode = recordingStorageCopy
	return call
}

func startTestRecorder(t *testing.T, a *App, id, channels string) *localCallRecorder {
	t.Helper()
	call := recordedTestCall(id)
	call.RecordingChannels = channels
	if err := a.db().insertCall(call); err != nil {
		t.Fatal(err)
	}
	r, err := a.newLocalRecording(&call, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

// recordTestAudio puts ms of two-way audio on disk.
func recordTestAudio(t *testing.T, r *localCallRecorder, ms int) {
	t.Helper()
	pcm := make([]int16, 480)
	for i := range pcm {
		pcm[i] = 1000
	}
	for i := range ms / 20 {
		at := r.started.Add(time.Duration(i*20) * time.Millisecond)
		r.queue <- localRecordingFrame{0, pcm, at}
		r.queue <- localRecordingFrame{1, pcm, at}
	}
	want := int64(44 + ms*96)
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if info, err := os.Stat(r.file.Name()); err == nil && info.Size() == want {
			return
		} else if time.Now().After(deadline) {
			t.Fatalf("recorded file=%v err=%v, want %d bytes", info, err, want)
		}
	}
}

func useRecordingTemporaryRoot(t *testing.T, root string) {
	recordingTemps.Lock()
	previous := recordingTemps.root
	recordingTemps.root = root
	recordingTemps.Unlock()
	t.Cleanup(func() { recordingTemps.Lock(); recordingTemps.root = previous; recordingTemps.Unlock() })
}

func testRecording(t *testing.T, a *App, id string) *recordingRow {
	t.Helper()
	row, err := a.db().findRecording(id)
	if err != nil || row == nil {
		t.Fatalf("recording=%v err=%v", row, err)
	}
	return row
}

func testRecordedWAV(t *testing.T, path string) wavPCMInfo {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := inspectPCM16WAV(f)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestLocalRecordingKeepsAudioAfterWriteFailure(t *testing.T) {
	for _, channels := range []string{"dual", "mono"} {
		t.Run(channels, func(t *testing.T) {
			a, app := withTelephonyTestContext(t, &answerPlatform{})
			r := startTestRecorder(t, a, "write-failure", channels)
			path := r.file.Name()
			recordTestAudio(t, r, 2000)
			r.file.Close() // every later write fails, as on a full disk
			r.queue <- localRecordingFrame{0, make([]int16, 480), r.started.Add(2 * time.Second)}
			r.Close()
			row := testRecording(t, a, r.row.ID)
			if row.ProviderStatus != "completed" || row.StorageStatus != "pending" || row.DurationMS != 2000 {
				t.Fatalf("recording=%+v", row)
			}
			info := testRecordedWAV(t, path)
			if stat, err := os.Stat(path); err != nil || stat.Size() != row.SizeBytes || info.Channels != row.Channels {
				t.Fatalf("file=%v wav=%+v row=%+v err=%v", stat, info, row, err)
			}
			// The mark outlives the import, which clears last_error.
			if _, err := a.db().claimRecordingImport(app.CurrentProject()); err != nil {
				t.Fatal(err)
			}
			public := recordingPublic(*testRecording(t, a, r.row.ID))
			if public["incomplete_reason"] != "recording stopped early: disk write failed" {
				t.Fatalf("public=%v", public)
			}
		})
	}
}

func TestLocalRecordingKeepsBothChannelsWhenMonoCopyFails(t *testing.T) {
	a, _ := withTelephonyTestContext(t, &answerPlatform{})
	r := startTestRecorder(t, a, "mono-copy", "mono")
	recordTestAudio(t, r, 1000)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	useRecordingTemporaryRoot(t, filepath.Join(blocker, "tmp"))
	r.Close()
	row := testRecording(t, a, r.row.ID)
	if row.ProviderStatus != "completed" || row.Channels != 2 || row.DurationMS != 1000 || row.IncompleteReason != "" {
		t.Fatalf("recording=%+v", row)
	}
	testRecordedWAV(t, r.file.Name())
}

func TestLocalRecordingFinalStateSurvivesDatabaseErrors(t *testing.T) {
	a, app := withTelephonyTestContext(t, &answerPlatform{})
	r := startTestRecorder(t, a, "database-error", "dual")
	recordTestAudio(t, r, 1000)
	if _, err := app.AppDB().Exec(`CREATE TRIGGER refuse_recording_update BEFORE UPDATE OF provider_status ON recordings BEGIN SELECT RAISE(ABORT,'database is locked'); END`); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(400*time.Millisecond, func() { _, _ = app.AppDB().Exec(`DROP TRIGGER refuse_recording_update`) })
	r.Close()
	if row := testRecording(t, a, r.row.ID); row.ProviderStatus != "completed" || row.DurationMS != 1000 {
		t.Fatalf("recording=%+v", row)
	}
}

// interruptTestRecorder leaves the file and row as a killed process does.
func interruptTestRecorder(t *testing.T, a *App, id string, ms int) (string, string) {
	t.Helper()
	r := startTestRecorder(t, a, id, "dual")
	if ms > 0 {
		recordTestAudio(t, r, ms)
	}
	raw, err := os.ReadFile(r.file.Name())
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	if err = os.WriteFile(r.file.Name(), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = a.db().db.Exec(`UPDATE recordings SET provider_status='in-progress',storage_status='pending',duration_ms=0,size_bytes=0,source_size_bytes=0,completed_at='',last_error='' WHERE id=?`, r.row.ID); err != nil {
		t.Fatal(err)
	}
	return r.row.ID, r.file.Name()
}

func TestInterruptedRecordingsAreRecoveredAtStart(t *testing.T) {
	a, app := withTelephonyTestContext(t, &answerPlatform{})
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := a.db().db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	audio, audioPath := interruptTestRecorder(t, a, "audio", 3000)
	// The last write was cut short.
	raw, err := os.ReadFile(audioPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(audioPath, append(raw, 1, 2, 3), 0600); err != nil {
		t.Fatal(err)
	}
	finished, finishedPath := interruptTestRecorder(t, a, "finished", 1000)
	if err = finishLocalWAV(finishedPath, 96000, false); err != nil {
		t.Fatal(err)
	}
	empty, _ := interruptTestRecorder(t, a, "empty", 0)
	missing, missingPath := interruptTestRecorder(t, a, "missing", 1000)
	if err = os.Remove(missingPath); err != nil {
		t.Fatal(err)
	}
	odd, oddPath := interruptTestRecorder(t, a, "odd", 1000)
	if err = os.WriteFile(oddPath, []byte(strings.Repeat("not a recording ", 100)), 0600); err != nil {
		t.Fatal(err)
	}
	link, linkPath := interruptTestRecorder(t, a, "link", 1000)
	if err = os.Rename(linkPath, linkPath+".target"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(linkPath+".target", linkPath); err != nil {
		t.Fatal(err)
	}
	expired, expiredPath := interruptTestRecorder(t, a, "expired", 1000)
	exec(`UPDATE recordings SET retention_expires_at='2020-01-01T00:00:00Z' WHERE id=?`, expired)
	deleted, deletedPath := interruptTestRecorder(t, a, "deleted", 1000)
	exec(`UPDATE recordings SET deleted_at='2020-01-01T00:00:00Z',storage_status='deleted' WHERE id=?`, deleted)

	useRecordingTemporaryRoot(t, "") // start-up replaces the shared directory
	started := time.Now()
	if err = a.initializeActiveRuntime(app); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.OnUnmount(app) })
	t.Logf("start-up with 8 interrupted recordings took %v", time.Since(started))

	row := testRecording(t, a, audio)
	if row.ProviderStatus != "completed" || row.StorageStatus != "pending" || row.DurationMS != 3000 || row.Channels != 2 || row.IncompleteReason != interruptedRecordingReason {
		t.Fatalf("recovered=%+v", row)
	}
	if info, err := os.Stat(audioPath); err != nil || info.Size() != row.SourceSizeBytes || info.Size() != 44+3000*96 {
		t.Fatalf("recovered file=%v err=%v", info, err)
	}
	if info := testRecordedWAV(t, audioPath); info.Channels != 2 || info.DataSize != 3000*96 {
		t.Fatalf("recovered wav=%+v", info)
	}
	if label := recordingStorageLabel(*row); label != "Recorded locally (incomplete audio)" {
		t.Fatalf("label=%q", label)
	}
	if row = testRecording(t, a, finished); row.ProviderStatus != "completed" || row.DurationMS != 1000 || row.IncompleteReason != "" {
		t.Fatalf("finished=%+v", row)
	}
	for _, id := range []string{empty, missing, odd, link, expired} {
		if row = testRecording(t, a, id); row.ProviderStatus != "failed" || row.StorageStatus != "failed" {
			t.Errorf("unusable recording=%+v", row)
		}
	}
	if row = testRecording(t, a, deleted); row.ProviderStatus != "failed" || row.StorageStatus != "deleted" || row.DeletedAt == "" {
		t.Errorf("deleted=%+v", row)
	}
	for _, path := range []string{linkPath + ".target", expiredPath, deletedPath} {
		if raw, err = os.ReadFile(path); err != nil || string(raw[:4]) != "\x00\x00\x00\x00" {
			t.Errorf("%s was changed: %v", path, err)
		}
	}
	// Nothing is left in progress, which would hold up a drain.
	var pending int
	if err = a.db().db.QueryRow(`SELECT COUNT(*) FROM recordings WHERE provider_status='in-progress'`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("in progress=%d err=%v", pending, err)
	}
}

// Storage returns the existing file for identical bytes, so a retried import can
// store the recording in the file an earlier attempt queued for deletion.
func TestOrphanCleanupKeepsReferencedStorageFile(t *testing.T) {
	platform := &answerPlatform{appResponses: map[string]any{"storage/files_delete": map[string]any{"ok": true}}}
	a, app := withTelephonyTestContext(t, platform)
	r := startTestRecorder(t, a, "orphan", "dual")
	r.Close()
	if _, err := app.AppDB().Exec(`UPDATE recordings SET provider_status='completed',storage_status='stored',storage_file_id=71,balanced_file_id=72 WHERE id=?`, r.row.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{71, 72, 73} {
		a.queueOrphanRecordingFile(app, id)
	}
	for range 3 {
		if err := a.cleanupRecordingJobs(app); err != nil {
			t.Fatal(err)
		}
	}
	var deleted []any
	for _, call := range platform.appCalls {
		if call.Tool == "storage/files_delete" {
			deleted = append(deleted, call.Input["id"])
		}
	}
	if len(deleted) != 1 || deleted[0] != int64(73) {
		t.Fatalf("deleted Storage files=%v", deleted)
	}
	var queued int
	if err := app.AppDB().QueryRow(`SELECT COUNT(*) FROM recording_orphan_files`).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("queued=%d err=%v", queued, err)
	}
}

// An AI call is transferred, but the bridge to the adviser never starts.
func TestSIPHandoverWithoutSecondBridgeFinishesRecording(t *testing.T) {
	for _, mode := range []string{"caller hangs up", "adviser refused"} {
		t.Run(mode, func(t *testing.T) { sipHandoverRecording(t, mode == "adviser refused") })
	}
}

func sipHandoverRecording(t *testing.T, refuse bool) {
	a, app := withTelephonyTestContext(t, &answerPlatform{})
	contract := `{"version":1,"continuous_conversation":true,"local_interruption_required":true,"scoped_cancellation":true,"receipt_evidence":true}`
	dials := 0
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if dials++; dials > 1 && refuse {
			http.Error(w, "call has ended", http.StatusGone)
			return
		}
		conn, _, _, err := ws.HTTPUpgrader{Header: http.Header{agentAudioHeader: []string{contract}}}.Upgrade(r, w)
		if err != nil {
			return
		}
		defer conn.Close()
		for err == nil {
			_, _, err = wsutil.ReadClientData(conn)
		}
	}))
	defer core.Close()
	call := recordedTestCall("handover-recording")
	call.PeerKind = peerKindRealtime
	call.AudioBridgeURL = "ws" + strings.TrimPrefix(core.URL, "http")
	if err := a.db().insertCall(call); err != nil {
		t.Fatal(err)
	}
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	media := &sipRTPMedia{conn: sender, remote: peer.LocalAddr().(*net.UDPAddr), offer: sipMediaOffer{Codec: "PCMA", PayloadType: 8, PacketSamples: 160}}
	session := &sipSession{call: &call, media: media, gateway: &sipGateway{app: a, appCtx: app}, diagnostics: &sipLiveDiagnostics{}}
	session.ctx, session.cancel = context.WithCancel(t.Context())
	defer session.cancel()
	session.ended.Store(true) // the test ends the call; there is no SIP dialog
	done := make(chan struct{})
	go func() { defer close(done); a.bridgeDirectSIPMedia(session) }()
	tone := make([]int16, 160)
	for i := range tone {
		tone[i] = int16(6000 * math.Sin(2*math.Pi*440*float64(i)/8000))
	}
	payload := (&sipRTPMedia{offer: media.offer}).encodeAudio(tone)
	for seq := range 50 {
		packet := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 8, SequenceNumber: uint16(seq), Timestamp: uint32(seq) * 160, SSRC: 1234}, Payload: payload}
		raw, _ := packet.Marshal()
		if _, err := peer.WriteToUDP(raw, sender.LocalAddr().(*net.UDPAddr)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !a.requestSIPBridgeHandover(call.ID) {
		t.Fatal("no bridge to hand over")
	}
	if !refuse {
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Microsecond) {
			if _, ok := a.sipBridgeHandovers.Load(call.ID); !ok {
				break
			}
		}
		session.cancel()
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("SIP media did not stop")
	}
	recordings, err := a.db().listRecordings(call.ProjectID, call.ID, 10)
	if err != nil || len(recordings) != 1 || recordings[0].ProviderStatus != "completed" || recordings[0].DurationMS < 500 {
		t.Fatalf("recordings=%+v err=%v", recordings, err)
	}
	if n := a.recordingWriters.Load(); n != 0 {
		t.Fatalf("open recorders=%d", n)
	}
}

// Start-up drops the file reference of a failed recording without audio. The
// recording itself must still be deletable, by hand or by retention.
func TestLocalRecordingWithoutFileReferenceIsDeleted(t *testing.T) {
	a, app := withTelephonyTestContext(t, &answerPlatform{})
	r := startTestRecorder(t, a, "no-reference", "dual")
	r.Close()
	if _, err := app.AppDB().Exec(`DELETE FROM local_recording_files WHERE recording_id=?`, r.row.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.deleteRecording(app, testRecording(t, a, r.row.ID)); err != nil {
		t.Fatal(err)
	}
	if row := testRecording(t, a, r.row.ID); row.DeletedAt == "" || row.ProviderDeletedAt == "" {
		t.Fatalf("recording=%+v", row)
	}
}
