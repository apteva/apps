package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/pion/rtp"
)

// End-to-end queue audio per carrier: Telnyx through its signed webhooks,
// Twilio through the TwiML it fetches and the IVR callback, direct SIP over a
// loopback call.

var queueCarrierSettings = queueSettings{
	EntryMessage:    queueMessage{Text: "Please hold."},
	PeriodicMessage: queuePeriodicMessage{Text: "Still there.", EverySeconds: 15, AnnouncePosition: true},
	MaxWaitSeconds:  120,
}

// newQueueCarrierFixture is newQueueFixture on a real carrier route, with the
// given platform recording carrier commands.
func newQueueCarrierFixture(t *testing.T, carrier string, platform *answerPlatform, settings queueSettings) *queueTestFixture {
	t.Helper()
	t.Setenv("APTEVA_PUBLIC_URL", "https://example.test")
	f := newQueueFixture(t, settings, nil)
	ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, f.db.db, sdk.Config{}, platform, nil)
	previous := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = previous })
	f.ctx = ctx.WithProject("p1")
	now := ringTime(time.Now())
	f.route = &routeRow{ID: "route", ProjectID: "p1", CarrierSlug: carrier, CarrierConnectionID: 9, PhoneNumber: "+14155550100", Secret: "route-secret",
		AnswerMode: answerModeHumanBrowser, TimeoutSec: 30, Enabled: true, CreatedAt: now, UpdatedAt: now}
	if carrier == "telnyx" {
		f.route.PreviousVoiceURL = `{"application_id":"app-123"}`
	}
	if err := f.db.insertRoute(*f.route); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *queueTestFixture) joinCarrier(t *testing.T, id string) *inboundRoutingPlan {
	t.Helper()
	p := f.plan(t, id)
	call := testCall(id, "pending")
	call.Direction, call.ProjectID, call.AgentID = "inbound", "p1", 0
	call.CarrierSlug, call.CarrierConnectionID, call.CarrierSID = f.route.CarrierSlug, f.route.CarrierConnectionID, "cc-"+id
	call.RouteID, call.ThreadID = f.route.ID, "pending-"+id
	call.ToNumber, call.FromNumber = f.route.PhoneNumber, "+14155550101"
	call.DeadlineAt = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if _, _, err := f.db.insertInboundCallWithEvent(call, "", p); err != nil {
		t.Fatal(err)
	}
	return p
}

// commandsSince returns the carrier commands sent after the first n.
func commandsSince(p *answerPlatform, n int) []integrationCall {
	return append([]integrationCall(nil), p.integrationCalls[n:]...)
}

func commandTools(calls []integrationCall) string {
	tools := []string{}
	for _, c := range calls {
		tools = append(tools, c.Tool)
	}
	return strings.Join(tools, ",")
}

// ─── Telnyx ────────────────────────────────────────────────────────────────

type telnyxQueueHarness struct {
	*queueTestFixture
	platform *answerPlatform
	key      ed25519.PrivateKey
}

func newTelnyxQueueHarness(t *testing.T, settings queueSettings) *telnyxQueueHarness {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	platform := &answerPlatform{credentials: &sdk.ConnectionCredentials{Slug: "telnyx", Fields: map[string]string{"public_key": base64.StdEncoding.EncodeToString(publicKey)}}}
	return &telnyxQueueHarness{queueTestFixture: newQueueCarrierFixture(t, "telnyx", platform, settings), platform: platform, key: privateKey}
}

// send delivers a signed Telnyx webhook for call id.
func (h *telnyxQueueHarness) send(t *testing.T, id, eventType string, payload map[string]any) {
	t.Helper()
	body := map[string]any{"call_control_id": "cc-" + id, "connection_id": "app-123"}
	for k, v := range payload {
		body[k] = v
	}
	raw, _ := json.Marshal(map[string]any{"data": map[string]any{"id": eventType + ":" + strconv.FormatInt(time.Now().UnixNano(), 10), "event_type": eventType, "occurred_at": time.Now().UTC().Format(time.RFC3339), "payload": body}})
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	signature := ed25519.Sign(h.key, append([]byte(timestamp+"|"), raw...))
	request := httptest.NewRequest(http.MethodPost, "/inbound/telnyx/"+h.route.ID+"?secret="+h.route.Secret+"&project_id=p1", strings.NewReader(string(raw)))
	request.Header.Set("Telnyx-Timestamp", timestamp)
	request.Header.Set("Telnyx-Signature-Ed25519", base64.StdEncoding.EncodeToString(signature))
	response := httptest.NewRecorder()
	h.a.handleTelnyxInbound(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("%s returned %d: %s", eventType, response.Code, response.Body.String())
	}
}

func (h *telnyxQueueHarness) ended(t *testing.T, id, eventType string, seq int, status string) {
	t.Helper()
	h.send(t, id, eventType, map[string]any{"client_state": telnyxQueueClientState("qe_"+id+"_q", seq), "status": status})
}

// expectQueueCommand checks a speak_text or play_audio command for the entry.
func expectQueueCommand(t *testing.T, c integrationCall, tool, entry string, seq int, text string) {
	t.Helper()
	if c.Tool != tool {
		t.Fatalf("command %s, want %s: %+v", c.Tool, tool, c.Input)
	}
	gotEntry, gotSeq, ok := parseTelnyxQueueClientState(c.Input["client_state"].(string))
	if !ok || gotEntry != entry || gotSeq != seq || c.Input["command_id"] == "" {
		t.Fatalf("%s tagged %s/%d (%v), want %s/%d", tool, gotEntry, gotSeq, ok, entry, seq)
	}
	switch tool {
	case "speak_text":
		if c.Input["payload"] != text {
			t.Fatalf("spoke %q, want %q", c.Input["payload"], text)
		}
	case "play_audio":
		if c.Input["audio_url"] != text {
			t.Fatalf("played %q, want %q", c.Input["audio_url"], text)
		}
	}
}

func TestQueueTelnyxWaitingAudioFollowsWebhooks(t *testing.T) {
	settings := queueCarrierSettings
	settings.Music = queueMusic{URL: "https://example.com/telnyx-queue.mp3"}
	settings.Voice, settings.Language = "Telnyx.KokoroTTS.af", "en-US"
	h := newTelnyxQueueHarness(t, settings)
	plan := h.joinCarrier(t, "c1")
	entry := "qe_c1_q"

	// Joining answers the call; nothing plays before the carrier confirms.
	if err := h.a.ensureTelnyxQueueAudio(h.ctx, h.callRow(t, "c1"), plan); err != nil {
		t.Fatal(err)
	}
	if got := commandTools(h.platform.integrationCalls); got != "answer_call" {
		t.Fatalf("before answer: %s", got)
	}
	n := len(h.platform.integrationCalls)
	h.send(t, "c1", "call.answered", nil)
	cmds := commandsSince(h.platform, n)
	if len(cmds) != 1 {
		t.Fatalf("after answer: %s", commandTools(cmds))
	}
	expectQueueCommand(t, cmds[0], "speak_text", entry, 1, "Welcome to support.")
	if cmds[0].Input["voice"] != "Telnyx.KokoroTTS.af" || cmds[0].Input["language"] != "en-US" {
		t.Fatalf("speech settings: %+v", cmds[0].Input)
	}
	row := h.callRow(t, "c1")
	if row.Status != "pending" || row.CarrierAnsweredAt == "" {
		t.Fatalf("queued call after the carrier answer: status %s answered %q", row.Status, row.CarrierAnsweredAt)
	}
	// A webhook retry starts nothing twice.
	n = len(h.platform.integrationCalls)
	h.send(t, "c1", "call.answered", nil)
	if cmds = commandsSince(h.platform, n); len(cmds) != 0 {
		t.Fatalf("answer retry: %s", commandTools(cmds))
	}

	h.ended(t, "c1", "call.speak.ended", 1, "completed")
	h.ended(t, "c1", "call.speak.ended", 1, "completed") // stale: already advanced
	cmds = commandsSince(h.platform, n)
	if len(cmds) != 1 {
		t.Fatalf("after the intro: %s", commandTools(cmds))
	}
	expectQueueCommand(t, cmds[0], "speak_text", entry, 2, "Please hold.")
	n = len(h.platform.integrationCalls)
	h.ended(t, "c1", "call.speak.ended", 2, "completed")
	cmds = commandsSince(h.platform, n)
	if len(cmds) != 1 {
		t.Fatalf("after the entry message: %s", commandTools(cmds))
	}
	expectQueueCommand(t, cmds[0], "play_audio", entry, 3, settings.Music.URL)
	if cmds[0].Input["loop"] != "infinity" || cmds[0].Input["target_legs"] != "self" {
		t.Fatalf("music command: %+v", cmds[0].Input)
	}
	e := h.entry(t, "c1")
	if e.AudioState != "music" || e.AudioSeq != 3 || e.AudioNextAt == "" {
		t.Fatalf("music state: %+v", e)
	}

	// The periodic message interrupts the music, then the position follows.
	if _, err := h.db.db.Exec(`UPDATE call_queue_entries SET audio_next_at=? WHERE id=?`, ringTime(time.Now().Add(-time.Second)), entry); err != nil {
		t.Fatal(err)
	}
	n = len(h.platform.integrationCalls)
	if err := h.a.runQueueSweep(context.Background(), h.ctx); err != nil {
		t.Fatal(err)
	}
	cmds = commandsSince(h.platform, n)
	if commandTools(cmds) != "stop_audio,speak_text" {
		t.Fatalf("periodic: %s", commandTools(cmds))
	}
	expectQueueCommand(t, cmds[1], "speak_text", entry, 4, "Still there.")
	n = len(h.platform.integrationCalls)
	h.ended(t, "c1", "call.playback.ended", 3, "completed") // the stopped music
	h.ended(t, "c1", "call.speak.ended", 4, "completed")
	cmds = commandsSince(h.platform, n)
	if len(cmds) != 1 {
		t.Fatalf("after the periodic message: %s", commandTools(cmds))
	}
	expectQueueCommand(t, cmds[0], "speak_text", entry, 5, "You are number 1 in line.")
	n = len(h.platform.integrationCalls)
	h.ended(t, "c1", "call.speak.ended", 5, "completed")
	cmds = commandsSince(h.platform, n)
	if len(cmds) != 1 {
		t.Fatalf("back to music: %s", commandTools(cmds))
	}
	expectQueueCommand(t, cmds[0], "play_audio", entry, 6, settings.Music.URL)
	if next := h.entry(t, "c1").AudioNextAt; next <= ringTime(time.Now()) {
		t.Fatalf("next periodic message not rescheduled: %s", next)
	}
	// A message that failed or was canceled does not advance anything.
	n = len(h.platform.integrationCalls)
	h.ended(t, "c1", "call.speak.ended", 6, "call_hangup")
	if cmds = commandsSince(h.platform, n); len(cmds) != 0 {
		t.Fatalf("after a canceled message: %s", commandTools(cmds))
	}

	// Another key keeps the caller waiting; the callback key leaves the queue.
	h.send(t, "c1", "call.dtmf.received", map[string]any{"digit": "5"})
	if cmds = commandsSince(h.platform, n); len(cmds) != 0 {
		t.Fatalf("after another key: %s", commandTools(cmds))
	}
	h.send(t, "c1", "call.dtmf.received", map[string]any{"digit": "9"})
	cmds = commandsSince(h.platform, n)
	if len(cmds) < 2 || cmds[0].Tool != "stop_audio" || cmds[len(cmds)-1].Tool != "hangup_call" {
		t.Fatalf("callback key: %s", commandTools(cmds))
	}
	e = h.entry(t, "c1")
	if e.Status != "callback" || e.AudioState != "stopped" || h.currentNode(t, "c1") != "cb_end" {
		t.Fatalf("after callback: %+v at %s", e, h.currentNode(t, "c1"))
	}
	_ = plan
}

func TestQueueTelnyxLeavingAndHandOffStopAudio(t *testing.T) {
	settings := queueCarrierSettings
	settings.PeriodicMessage = queuePeriodicMessage{}
	settings.EntryMessage = queueMessage{}
	settings.Music = queueMusic{URL: "https://example.com/telnyx-leave.mp3"}
	h := newTelnyxQueueHarness(t, settings)
	for _, id := range []string{"c1", "c2"} {
		h.joinCarrier(t, id)
		h.send(t, id, "call.answered", nil)
		h.ended(t, id, "call.speak.ended", 1, "completed")
		if e := h.entry(t, id); e.AudioState != "music" {
			t.Fatalf("%s: %+v", id, e)
		}
	}
	// An adviser takes c1: the answer path silences the queue audio first.
	n := len(h.platform.integrationCalls)
	if err := h.a.stopTelnyxQueueAudio(h.ctx, h.callRow(t, "c1")); err != nil {
		t.Fatal(err)
	}
	if err := h.a.stopTelnyxQueueAudio(h.ctx, h.callRow(t, "c1")); err != nil {
		t.Fatal(err)
	}
	cmds := commandsSince(h.platform, n)
	if commandTools(cmds) != "stop_audio" || cmds[0].Input["call_control_id"] != "cc-c1" {
		t.Fatalf("hand-off: %s %+v", commandTools(cmds), cmds)
	}
	if e := h.entry(t, "c1"); e.AudioState != "stopped" {
		t.Fatalf("hand-off state: %+v", e)
	}
	// A late playback end of the stopped music restarts nothing.
	n = len(h.platform.integrationCalls)
	h.ended(t, "c1", "call.playback.ended", 2, "completed")
	if cmds = commandsSince(h.platform, n); len(cmds) != 0 {
		t.Fatalf("late playback end: %s", commandTools(cmds))
	}
	// The routing function gives up on c2: its timeout branch stops the music
	// before hanging up.
	d := h.decision(t, "c2", "pending")
	if err := h.a.completeDecision(d, decisionResponse{DecisionID: d.ID, Action: "fallback"}, ""); err != nil {
		t.Fatal(err)
	}
	d = h.decision(t, "c2", "fallback")
	n = len(h.platform.integrationCalls)
	if err := h.a.deliverDecision(h.ctx, d); err != nil {
		t.Fatal(err)
	}
	cmds = commandsSince(h.platform, n)
	if len(cmds) < 2 || cmds[0].Tool != "stop_audio" || cmds[len(cmds)-1].Tool != "hangup_call" {
		t.Fatalf("leaving: %s", commandTools(cmds))
	}
	if e := h.entry(t, "c2"); e.Status != "left" || e.AudioState != "stopped" {
		t.Fatalf("left: %+v", e)
	}
}

// ─── Twilio ────────────────────────────────────────────────────────────────

func twilioQueueIVR(t *testing.T, f *queueTestFixture, id, digits string) string {
	t.Helper()
	row := f.callRow(t, id)
	action := f.a.twilioIVRActionURL(row, "q")
	path := strings.TrimPrefix(action, f.a.carrierCallbackBase())
	form := url.Values{"Digits": {digits}, "CallSid": {row.CarrierSID}}
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	signTwilioTestRequest(t, f.a, request, form)
	response := httptest.NewRecorder()
	f.a.handleIVRCallback(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("IVR %s returned %d: %s", digits, response.Code, response.Body.String())
	}
	return response.Body.String()
}

func inOrder(body string, parts ...string) bool {
	at := 0
	for _, p := range parts {
		i := strings.Index(body[at:], p)
		if i < 0 {
			return false
		}
		at += i + len(p)
	}
	return true
}

func TestQueueTwilioTwiMLMessagesMusicAndCallback(t *testing.T) {
	platform := &answerPlatform{}
	settings := queueCarrierSettings
	settings.Music = queueMusic{URL: "https://example.com/twilio-queue.mp3"}
	settings.Voice, settings.Language = "Polly.Celine", "fr-FR"
	f := newQueueCarrierFixture(t, "twilio", platform, settings)
	plan := f.joinCarrier(t, "c1")
	row := f.callRow(t, "c1")
	render := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		if err := f.a.writeTwilioRoutingPlan(w, f.callRow(t, "c1"), f.route, plan); err != nil {
			t.Fatal(err)
		}
		return w.Body.String()
	}
	wait := xmlEscape(f.a.twilioWaitURL(*f.route, row.ID))
	action := xmlEscape(f.a.twilioIVRActionURL(row, "q"))
	say := `<Say voice="Polly.Celine" language="fr-FR">`
	first := render()
	if !inOrder(first, `<Response><Gather input="dtmf" numDigits="1" action="`+action+`" method="POST">`, say+`Welcome to support.</Say>`, say+`Please hold.</Say>`, `<Play>https://example.com/twilio-queue.mp3</Play>`, `</Gather><Redirect method="POST">`+wait+`</Redirect></Response>`) {
		t.Fatalf("first TwiML:\n%s", first)
	}
	if e := f.entry(t, "c1"); e.AudioState != "music" || e.AudioNextAt == "" {
		t.Fatalf("state after the greeting: %+v", e)
	}
	second := render()
	if strings.Contains(second, "<Say") || !strings.Contains(second, "<Play>https://example.com/twilio-queue.mp3</Play>") {
		t.Fatalf("second TwiML repeats the greeting:\n%s", second)
	}
	// A due periodic message cuts into the music through a live update.
	if _, err := f.db.db.Exec(`UPDATE call_queue_entries SET audio_next_at=? WHERE call_id='c1'`, ringTime(time.Now().Add(-time.Second))); err != nil {
		t.Fatal(err)
	}
	n := len(platform.integrationCalls)
	if err := f.a.runQueueAudioTick(f.ctx, "p1", time.Now()); err != nil {
		t.Fatal(err)
	}
	cmds := commandsSince(platform, n)
	if len(cmds) != 1 || cmds[0].Tool != "update_call" || cmds[0].Input["CallSid"] != "cc-c1" {
		t.Fatalf("periodic update: %+v", cmds)
	}
	if twiml := cmds[0].Input["Twiml"].(string); !inOrder(twiml, say+`Still there.</Say>`, say+`You are number 1 in line.</Say>`, `<Play>`) {
		t.Fatalf("periodic TwiML:\n%s", twiml)
	}
	if next := f.entry(t, "c1").AudioNextAt; next <= ringTime(time.Now()) {
		t.Fatalf("next periodic message not rescheduled: %s", next)
	}
	// Not due again yet: no update.
	n = len(platform.integrationCalls)
	_ = f.a.runQueueAudioTick(f.ctx, "p1", time.Now())
	if cmds = commandsSince(platform, n); len(cmds) != 0 {
		t.Fatalf("early periodic update: %+v", cmds)
	}

	if body := twilioQueueIVR(t, f, "c1", "5"); !strings.Contains(body, "<Play>https://example.com/twilio-queue.mp3</Play>") || strings.Contains(body, "<Hangup") {
		t.Fatalf("another key:\n%s", body)
	}
	if e := f.entry(t, "c1"); e.Status != "waiting" {
		t.Fatalf("another key left the queue: %+v", e)
	}
	body := twilioQueueIVR(t, f, "c1", "9")
	if !strings.Contains(body, "<Hangup") {
		t.Fatalf("callback key:\n%s", body)
	}
	if e := f.entry(t, "c1"); e.Status != "callback" || f.currentNode(t, "c1") != "cb_end" {
		t.Fatalf("after callback: %+v", e)
	}
}

func TestQueueTwilioLeavingRedirectsCurrentMusic(t *testing.T) {
	platform := &answerPlatform{}
	settings := queueCarrierSettings
	settings.Music = queueMusic{Off: true}
	f := newQueueCarrierFixture(t, "twilio", platform, settings)
	plan := f.joinCarrier(t, "c1")
	w := httptest.NewRecorder()
	if err := f.a.writeTwilioRoutingPlan(w, f.callRow(t, "c1"), f.route, plan); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.Body.String(), `<Pause length="10"/>`) || strings.Contains(w.Body.String(), "<Play>") {
		t.Fatalf("music off:\n%s", w.Body.String())
	}
	d := f.decision(t, "c1", "pending")
	if err := f.a.completeDecision(d, decisionResponse{DecisionID: d.ID, Action: "fallback"}, ""); err != nil {
		t.Fatal(err)
	}
	d = f.decision(t, "c1", "fallback")
	n := len(platform.integrationCalls)
	if err := f.a.deliverDecision(f.ctx, d); err != nil {
		t.Fatal(err)
	}
	cmds := commandsSince(platform, n)
	if len(cmds) == 0 || cmds[0].Tool != "update_call" || !strings.Contains(cmds[0].Input["Twiml"].(string), `<Redirect method="POST">`+xmlEscape(f.a.twilioWaitURL(*f.route, "c1"))) {
		t.Fatalf("leaving: %+v", cmds)
	}
	if e := f.entry(t, "c1"); e.Status != "left" || e.AudioState != "stopped" {
		t.Fatalf("left: %+v", e)
	}
	// Leaving again sends nothing more.
	n = len(platform.integrationCalls)
	if err := f.a.leaveCarrierQueueAudio(f.ctx, f.callRow(t, "c1")); err != nil {
		t.Fatal(err)
	}
	if cmds = commandsSince(platform, n); len(cmds) != 0 {
		t.Fatalf("second leave: %+v", cmds)
	}
}

// ─── Direct SIP ────────────────────────────────────────────────────────────

func sipQueueDefinition() routingDefinition {
	return routingDefinition{Entry: "welcome", Nodes: []routingNode{
		{ID: "welcome", Type: "announcement", Config: map[string]any{"text": "Welcome to support."}, Next: "q"},
		{ID: "q", Type: "queue", Config: map[string]any{"queue_id": "support", "callback_digit": "9", "decision": map[string]any{"function_id": 42, "destination_ids": []string{"alice"}}},
			Branches: map[string]string{"timeout": "timeout_end", "callback": "cb_end"}},
		{ID: "timeout_end", Type: "hangup"}, {ID: "cb_end", Type: "hangup"},
	}}
}

// sipQueueHarness answers a loopback SIP call into the support queue. The
// queue music is a 1 kHz tone the test supplies instead of a download.
func sipQueueHarness(t *testing.T) *sipMediaHarness {
	t.Helper()
	music := make([]int16, 24000)
	for i := range music {
		music[i] = int16(8000 * math.Sin(2*math.Pi*1000*float64(i)/24000))
	}
	previous := loadQueueAudio
	loadQueueAudio = func(context.Context, queueAudioSource, int) ([]int16, error) { return music, nil }
	t.Cleanup(func() { loadQueueAudio = previous })
	return localMediaHarnessWithHooks(t, sipQueueDefinition(), func(*localSpeechPlatform) {
		a := &App{}
		identity := phoneTestIdentity("alice")
		if _, err := a.saveRoutingDestination("project-a", "alice", "Alice", "browser", map[string]any{"capacity": destinationCapacity{Identity: identity, Limit: 1}}, true); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(phonePolicy{Users: []phoneUser{{Identity: identity, Enabled: true, phoneGrant: phoneGrant{Role: "user", Destinations: []string{"alice"}}}}})
		if _, err := globalCtx.AppDB().Exec(`INSERT INTO telephony_access_policies(project_id,revision,policy_json) VALUES('project-a',1,?)`, string(raw)); err != nil {
			t.Fatal(err)
		}
		settings := queueSettings{EntryMessage: queueMessage{Text: "Please hold."}, Music: queueMusic{URL: "https://example.com/" + strings.ReplaceAll(t.Name(), "/", "-") + ".mp3"}, MaxWaitSeconds: 120}
		if _, err := a.saveCallQueue("project-a", "support", "Support", settings, nil); err != nil {
			t.Fatal(err)
		}
	}, nil)
}

// soundFrames reads RTP for d and counts the packets that carry sound.
func (h *sipMediaHarness) soundFrames(t *testing.T, d time.Duration) (sound, total int) {
	t.Helper()
	buf := make([]byte, 2048)
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		_ = h.media.SetReadDeadline(deadline)
		n, _, err := h.media.ReadFromUDP(buf)
		if err != nil {
			break
		}
		var packet rtp.Packet
		if packet.Unmarshal(buf[:n]) != nil || packet.PayloadType == 101 {
			continue
		}
		total++
		for _, v := range decodeSIPG711(packet.Payload, "PCMU") {
			if v > 500 || v < -500 {
				sound++
				break
			}
		}
	}
	return sound, total
}

func (h *sipMediaHarness) pressKey(t *testing.T, digit byte) {
	t.Helper()
	for i := 0; i < 3; i++ {
		packet := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 101, SequenceNumber: uint16(100*int(digit) + i), Timestamp: 1600 * uint32(digit), SSRC: 1}, Payload: []byte{digit, 0x80 | 10, 0x08, 0}}
		raw, _ := packet.Marshal()
		if _, err := h.media.WriteToUDP(raw, h.remote); err != nil {
			t.Fatal(err)
		}
	}
}

func TestQueueDirectSIPPlaysGreetingThenMusicAndTakesCallbackKey(t *testing.T) {
	h := sipQueueHarness(t)
	h.readAudio(t) // the greeting
	// 2 × 100 ms of speech, then the 1 s music loops: sound keeps coming.
	_, _ = h.soundFrames(t, 400*time.Millisecond)
	sound, total := h.soundFrames(t, 600*time.Millisecond)
	if total < 20 || sound < total*8/10 {
		t.Fatalf("music after the greeting: %d of %d packets carry sound", sound, total)
	}
	row, _ := h.app.db().findCall(h.call.ID)
	if row.Status != "pending" || row.CarrierAnsweredAt == "" {
		t.Fatalf("queued SIP call: status %s answered %q", row.Status, row.CarrierAnsweredAt)
	}
	entry, err := h.app.activeQueueEntry(h.call.ID)
	if err != nil || entry == nil || entry.Status != "waiting" || entry.IntroText != "Welcome to support." {
		t.Fatalf("entry: %+v %v", entry, err)
	}
	h.pressKey(t, 5) // not the callback key
	if _, total := h.soundFrames(t, 200*time.Millisecond); total == 0 {
		t.Fatal("another key stopped the queue audio")
	}
	h.pressKey(t, 9)
	select {
	case <-h.bye:
	case <-time.After(3 * time.Second):
		t.Fatal("callback key did not end the call")
	}
	e, _ := h.app.latestQueueEntry(h.call.ID)
	var node string
	_ = h.app.db().db.QueryRow(`SELECT current_node_id FROM call_route_executions WHERE call_id=?`, h.call.ID).Scan(&node)
	if e == nil || e.Status != "callback" || node != "cb_end" {
		t.Fatalf("after callback: %+v at %s", e, node)
	}
}

func TestQueueDirectSIPLeavingStopsThePlayer(t *testing.T) {
	h := sipQueueHarness(t)
	h.readAudio(t)
	ds, err := h.app.listDecisions("project-a", h.call.ID)
	if err != nil || len(ds) != 1 || ds[0].Status != "pending" || ds[0].QueueID != "support" {
		t.Fatalf("round: %+v %v", ds, err)
	}
	// A repeated routing round for the same queue keeps the same player.
	g := h.gateway
	s := g.sessionByCall(h.call.ID)
	s.local.mu.Lock()
	done := s.local.done
	s.local.mu.Unlock()
	row, _ := h.app.db().findCall(h.call.ID)
	_, plan, err := h.app.routingPlanForCall(row, nil)
	if err != nil || plan.QueueID != "support" {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if err := h.app.executeSIPRoutingPlan(h.ctx, row, plan); err != nil {
		t.Fatal(err)
	}
	s.local.mu.Lock()
	same := s.local.done == done && s.local.queue == "support"
	s.local.mu.Unlock()
	if !same {
		t.Fatal("a repeated round restarted the queue player")
	}
	if err := h.app.completeDecision(ds[0], decisionResponse{DecisionID: ds[0].ID, Action: "fallback"}, ""); err != nil {
		t.Fatal(err)
	}
	ds, _ = h.app.listDecisions("project-a", h.call.ID)
	if err := h.app.deliverDecision(h.ctx, ds[0]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("queue player still running after the caller left the queue")
	}
	select {
	case <-h.bye:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout branch did not hang up")
	}
	e, _ := h.app.latestQueueEntry(h.call.ID)
	if e == nil || e.Status != "left" {
		t.Fatalf("entry: %+v", e)
	}
}

// Telnyx answers the line to play the waiting audio. That is not an answered
// call until an adviser has it.
func TestQueueTelnyxWaitingCallerIsNotAnswered(t *testing.T) {
	h := newTelnyxQueueHarness(t, queueCarrierSettings)
	p := h.joinCarrier(t, "c1")
	if _, err := h.db.db.Exec(`UPDATE calls SET peer_kind=? WHERE id='c1'`, inboundPeerKind(p.AnswerMode)); err != nil {
		t.Fatal(err)
	}
	topics := func() (out string) {
		_ = h.db.db.QueryRow(`SELECT COALESCE(group_concat(topic),'') FROM (SELECT topic FROM call_events WHERE call_id='c1' ORDER BY revision)`).Scan(&out)
		return out
	}
	h.send(t, "c1", "call.answered", nil)
	row, _ := h.db.findCall("c1")
	if row.Status != "pending" || row.AnsweredAt != "" || row.CarrierAnsweredAt == "" || !carrierAnswerObserved(row) || strings.Contains(topics(), "call.answered") {
		t.Fatalf("waiting caller: status=%s answered=%q carrier=%q events=%s", row.Status, row.AnsweredAt, row.CarrierAnsweredAt, topics())
	}
	h.send(t, "c1", "call.hangup", map[string]any{"hangup_cause": "normal_clearing", "hangup_source": "caller"})
	row, _ = h.db.findCall("c1")
	if outcome := callOutcome(overviewCall{status: row.Status, direction: row.Direction, peer: row.PeerKind, initiator: row.TerminationInitiator}); row.AnsweredAt != "" || row.TalkDurationSeconds != 0 || outcome != "abandoned" {
		t.Fatalf("caller nobody answered: answered=%q talk=%d outcome=%s", row.AnsweredAt, row.TalkDurationSeconds, outcome)
	}
}

func TestQueueTelnyxAnswerTimeIsTheAdvisers(t *testing.T) {
	h := newTelnyxQueueHarness(t, queueCarrierSettings)
	h.joinCarrier(t, "c1")
	h.send(t, "c1", "call.answered", nil)
	// An adviser claims the call and their media connects.
	if _, err := h.db.db.Exec(`UPDATE calls SET status='answering' WHERE id='c1'`); err != nil {
		t.Fatal(err)
	}
	if err := h.db.updateStatus("c1", "answered", ""); err != nil {
		t.Fatal(err)
	}
	row, _ := h.db.findCall("c1")
	var answered int
	_ = h.db.db.QueryRow(`SELECT COUNT(*) FROM call_events WHERE call_id='c1' AND topic='call.answered'`).Scan(&answered)
	if row.AnsweredAt == "" || row.AnsweredAt == row.CarrierAnsweredAt || answered != 1 {
		t.Fatalf("answered=%q carrier=%q events=%d", row.AnsweredAt, row.CarrierAnsweredAt, answered)
	}
}

// A recording Telnyx cannot play is skipped: the caller hears the next part
// instead of silence for the rest of the wait.
func TestQueueTelnyxFailedPlaybackMovesOn(t *testing.T) {
	h := newTelnyxQueueHarness(t, queueCarrierSettings)
	h.joinCarrier(t, "c1")
	h.send(t, "c1", "call.answered", nil)
	n := len(h.platform.integrationCalls)
	h.ended(t, "c1", "call.playback.ended", 1, "cancelled")
	if got := commandsSince(h.platform, n); len(got) != 0 {
		t.Fatalf("audio stopped by us restarted: %s", commandTools(got))
	}
	h.ended(t, "c1", "call.playback.ended", 1, "failed")
	cmds := commandsSince(h.platform, n)
	if len(cmds) != 1 {
		t.Fatalf("after a failed greeting: %s", commandTools(cmds))
	}
	expectQueueCommand(t, cmds[0], "speak_text", "qe_c1_q", 2, "Please hold.")
	h.ended(t, "c1", "call.speak.ended", 2, "failed")
	var state string
	_ = h.db.db.QueryRow(`SELECT audio_state FROM call_queue_entries WHERE call_id='c1'`).Scan(&state)
	if state != "music" {
		t.Fatalf("audio state %q", state)
	}
	// Failing music is not restarted in a loop.
	n = len(h.platform.integrationCalls)
	h.ended(t, "c1", "call.playback.ended", 3, "failed")
	if got := commandsSince(h.platform, n); len(got) != 0 {
		t.Fatalf("failed music restarted at once: %s", commandTools(got))
	}
}
