package main

// Browser softphone.
//
// Every carrier bridge in this app (bridge_twilio.go, bridge_carriers.go,
// sip_rtp.go) resolves its far side through a.mediaBridgeURL(row), dials that
// WebSocket, and speaks one small symmetric protocol:
//
//	telephony -> peer   OpBinary  PCM16LE @ 24 kHz mono   (caller audio)
//	                    OpText    input.speech_started | playback.progress |
//	                              playback.overflow
//	peer -> telephony   OpBinary  PCM16LE @ 24 kHz mono   (audio to the caller)
//	                    OpText    audio.frame | interrupt
//
// Nothing in those loops knows the peer is a realtime model. So a human call is
// simply a call whose mediaBridgeURL points back at this app: the bridge dials
// /peer/<call_id>/<secret> here, an operator's browser attaches to
// /softphone/media/<call_id>/<token>, and this file joins the two. No bridge
// loop is modified.
//
// The hub is keyed by call id and created by whichever side arrives first —
// normally the browser, which attaches at dial time so the operator is already
// listening when the callee picks up. The hub deliberately OUTLIVES the browser
// session: a tab reload leaves the carrier leg up (the caller hears silence)
// and re-attaching resumes audio.

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// softphoneHub joins one carrier-facing peer socket to one operator browser
// socket. Both sides are optional at any instant. After answer, a bounded fresh
// microphone reserve covers carrier attachment; other unattached audio is
// dropped to avoid replaying stale speech.
type softphoneHub struct {
	sipMedia                                                 atomic.Pointer[sipRTPMedia]
	sipPickup                                                bool
	sipSender                                                *sipRTPMedia
	readinessBrowser                                         *websocketWriterPump
	readinessReason                                          string
	readinessRevision, readinessGeneration, bridgeGeneration uint64
	telemetry                                                audioCallTelemetry
	pacerStats                                               *livePacerStats
	captureStaleBytes                                        int64
	carrierForward                                           *websocketWriterPump
	completedCarrierForward                                  liveAudioQueueSnapshot
	captureTransitFloor                                      transitFloor
	captureTransitSet                                        bool
	captureTransitExcessMS                                   float64
	callID                                                   string
	timeline                                                 liveAudioTimeline
	playbackSequence                                         uint32
	framedVersion                                            int
	reception                                                carrierReception
	deliveryNotice                                           string
	framedBrowser                                            *websocketWriterPump
	captureTimestampMS                                       float64
	captureWorkerAgeMS                                       float64
	completedBrowser                                         liveAudioQueueSnapshot
	completedPeer                                            liveAudioQueueSnapshot
	completedRTC                                             rtcMediaSnapshot

	mu      sync.Mutex
	peer    *websocketWriterPump
	browser *websocketWriterPump
	// readyBrowser is the browser writer that has received the ready frame;
	// pushed call.status frames only follow that handshake.
	readyBrowser          *websocketWriterPump
	direction             string
	status                string
	preAnswerMicSamples   int64
	startup               microphoneStartup
	attachmentEstablished bool
	pendingMicrophone     []startupPCM
	captureSequenceSet    bool
	captureExpected       uint32
	captureSequenceGaps   int
	captureDropEvents     []audioDropEvent
	captureMutedRanges    []captureMutedRange
	captureMutedEvents    []captureMutedEvent
	captureMutedFrames    uint64
	captureMuteSeen       bool
	captureMuteLast       uint32
	whisperBrowser        *websocketWriterPump
	browserEpoch          string
	coach                 *callListener
	coachEpoch            uint32
	closed                bool
	held                  bool
}

const softphoneAudioFrameMagic uint32 = 0x31545041

func decodeSoftphoneAudioFrame(data []byte) (payload []byte, sequence uint32, framed bool) {
	if len(data) >= 32 && binary.LittleEndian.Uint32(data[:4]) == softphoneAudioFrameV2 {
		return data[32:], binary.LittleEndian.Uint32(data[4:8]), true
	}
	if len(data) < 16 || binary.LittleEndian.Uint32(data[:4]) != softphoneAudioFrameMagic {
		return data, 0, false
	}
	return data[16:], binary.LittleEndian.Uint32(data[4:8]), true
}

func (h *softphoneHub) observeCaptureFrame(sequence uint32, connectionIDs ...string) {
	connectionID := ""
	if len(connectionIDs) > 0 {
		connectionID = connectionIDs[0]
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.captureSequenceSet && sequence > h.captureExpected {
		gap := int(sequence - h.captureExpected)
		muted, firstUnexpected := h.mutedFramesInGap(h.captureExpected, sequence-1)
		gap -= int(muted)
		if gap > 0 {
			h.captureSequenceGaps += gap
			h.captureDropEvents = append(h.captureDropEvents, audioDropEvent{
				Timestamp: time.Now().UTC().Format(time.RFC3339Nano), Direction: "operator_to_carrier",
				Reason: "capture_sequence_gap", ConnectionID: connectionID, DurationMS: gap * 20, Sequence: uint64(firstUnexpected),
			})
			if len(h.captureDropEvents) > 100 {
				h.captureDropEvents = h.captureDropEvents[len(h.captureDropEvents)-100:]
			}
		}
	}
	h.captureExpected = sequence + 1
	h.captureSequenceSet = true
}

func (h *softphoneHub) captureDiagnostics() (int, []audioDropEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.captureSequenceGaps, append([]audioDropEvent(nil), h.captureDropEvents...)
}

func (h *softphoneHub) setCallState(direction, status string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.direction = firstNonEmpty(direction, h.direction)
	if status != "" {
		h.status = status
	}
	if h.status != "answered" && h.status != "in-progress" {
		h.stopCoachLocked(nil, "call_state_changed")
	}
	if h.status == "answered" || h.status == "in-progress" {
		if h.startup.AnsweredAt == "" {
			h.startup.AnsweredAt = ringTime(time.Now())
		}
		h.flushStartupMicrophoneLocked(time.Now())
	} else {
		h.clearStartupMicrophoneLocked("call_not_answered", time.Now())
	}
	h.publishReadinessLocked()
	h.reception.pause(h.held || (h.status != "answered" && h.status != "in-progress"))
}

func (h *softphoneHub) setHeld(held bool) {
	h.mu.Lock()
	h.held = held
	if held {
		h.clearStartupMicrophoneLocked("hold", time.Now())
	}
	if held {
		h.stopCoachLocked(nil, "call_held")
	}
	h.publishReadinessLocked()
	h.reception.pause(held || (h.status != "answered" && h.status != "in-progress"))
	if held && h.browser != nil {
		h.browser.FlushAudio()
	}
	if held && h.peer != nil {
		h.peer.FlushAudio()
	}
	h.mu.Unlock()
}

func (h *softphoneHub) microphoneReady() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	// The outbound carrier stream can exist while the remote phone is still
	// ringing. Do not let those early microphone frames enter a carrier playback
	// queue. Inbound audio is also held until the carrier answer succeeds.
	return h.status == "answered" || h.status == "in-progress"
}

func (h *softphoneHub) dropPreAnswerMicrophone(data []byte) {
	h.mu.Lock()
	h.preAnswerMicSamples += int64(len(data) / 2)
	h.mu.Unlock()
}

func (h *softphoneHub) preAnswerDroppedMS() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.preAnswerMicSamples * 1000 / 24000
}

func (h *softphoneHub) setPeer(w *websocketWriterPump) (replaced *websocketWriterPump) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.peer != nil && h.peer != w {
		h.stopCoachLocked(nil, "carrier_reconnected")
	}
	replaced, h.peer = h.peer, w
	if w != nil && replaced != w {
		h.bridgeGeneration++
	}
	if w != nil {
		if h.startup.PeerAttachedAt == "" {
			h.startup.PeerAttachedAt = ringTime(time.Now())
		}
		h.flushStartupMicrophoneLocked(time.Now())
	}
	h.publishReadinessLocked()
	return replaced
}

func (h *softphoneHub) setBrowser(w *websocketWriterPump) (replaced *websocketWriterPump) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopCoachLocked(nil, "adviser_reconnected")
	h.clearStartupMicrophoneLocked("browser_replaced", time.Now())
	replaced, h.browser = h.browser, w
	h.browserEpoch = newSecret()
	h.whisperBrowser = nil
	h.deliveryNotice = ""
	h.framedVersion = 0
	h.captureSequenceSet = false
	h.captureMutedRanges = nil
	h.captureMuteSeen = false
	h.captureTransitSet = false
	return replaced
}

// clearPeer / clearBrowser only detach the side they own. A stale goroutine
// finishing after a reconnect must not unhook the newer socket, so both compare
// identity before clearing.
func (h *softphoneHub) clearPeer(w *websocketWriterPump) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.completedPeer = mergeLiveAudioSnapshots(h.completedPeer, w.audioSnapshot())
	if h.peer == w {
		h.stopCoachLocked(nil, "carrier_disconnected")
		h.peer = nil
		h.publishReadinessLocked()
		return true
	}
	return false
}

func (h *softphoneHub) clearBrowser(w *websocketWriterPump) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.completedBrowser = mergeLiveAudioSnapshots(h.completedBrowser, w.audioSnapshot())
	if c, ok := w.conn.(*rtcHubConn); ok {
		h.completedRTC = mergeRTCSnapshots(h.completedRTC, c.stats.snapshot())
	}
	if h.browser == w {
		h.stopCoachLocked(nil, "adviser_disconnected")
		h.browserEpoch = newSecret()
		h.clearStartupMicrophoneLocked("browser_disconnected", time.Now())
		h.browser = nil
	}
}

func (h *softphoneHub) peerWriter() *websocketWriterPump {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.peer
}

func (h *softphoneHub) browserWriter() *websocketWriterPump {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.browser
}

func (h *softphoneHub) markReady(w *websocketWriterPump) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.readyBrowser = w
	h.publishReadinessLocked()
}

// readyBrowserWriter returns the browser writer only after it has been sent
// the ready frame, so status pushes never precede the session handshake.
func (h *softphoneHub) readyBrowserWriter() *websocketWriterPump {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.browser != nil && h.browser == h.readyBrowser {
		return h.browser
	}
	return nil
}

// toBrowser forwards caller audio. A missing or wedged browser is not an error
// for the call — the carrier leg stays up regardless.
func (h *softphoneHub) toBrowser(op ws.OpCode, data []byte) {
	if op == ws.OpBinary {
		h.mu.Lock()
		defer h.mu.Unlock()
		if !h.held && h.browser != nil {
			sequence := h.playbackSequence
			h.playbackSequence++
			header := sourceAudioHeader(data)
			if header == sourceAudioHeaderBytes && h.framedBrowser == h.browser && h.framedVersion == 3 {
				frame := append([]byte(nil), data...)
				binary.LittleEndian.PutUint32(frame[4:], sequence)
				h.browser.queueAudio(frame, header)
			} else if h.framedBrowser == h.browser {
				h.browser.queueAudio(encodePlaybackFrame(data[header:], sequence), 32)
			} else {
				h.browser.QueueAudio(data[header:])
			}
		}
		return
	}
	if w := h.browserWriter(); w != nil {
		_ = w.Write(op, data)
	}
}

// toPeer forwards operator audio toward the carrier bridge.
func (h *softphoneHub) toPeer(op ws.OpCode, data []byte) {
	if op == ws.OpBinary {
		h.mu.Lock()
		defer h.mu.Unlock()
		if !h.held && h.peer != nil {
			h.peer.QueueAudio(data)
		}
		return
	}
	if w := h.peerWriter(); w != nil {
		_ = w.Write(op, data)
	}
}

// Source ownership, hold and answer state are checked atomically with enqueue.
// An old browser completing a read after reconnect cannot inject microphone audio.
func (h *softphoneHub) forwardMicrophone(source *websocketWriterPump, data []byte) {
	h.forwardMicrophoneAt(source, data, time.Now(), false)
}

func (h *softphoneHub) forwardMicrophoneAt(source *websocketWriterPump, data []byte, at time.Time, sourced bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.browser != source || h.held {
		return
	}
	now := time.Now()
	if h.startup.FirstCaptureAt == "" {
		h.startup.FirstCaptureAt = ringTime(now)
	}
	if h.status != "answered" && h.status != "in-progress" {
		h.preAnswerMicSamples += int64(len(data) / 2)
		if h.startup.FirstPreAnswerAt == "" {
			h.startup.FirstPreAnswerAt = ringTime(now)
		}
		h.startup.LastPreAnswerAt = ringTime(now)
		return
	}
	h.flushStartupMicrophoneLocked(now)
	if h.peer == nil {
		h.bufferStartupMicrophoneAtLocked(data, at, sourced)
		return
	}
	if h.startup.FirstForwardedAt == "" {
		h.startup.FirstForwardedAt = ringTime(now)
	}
	queueMicrophoneSource(h.peer, data, at, sourced)
}

type softphoneRegistry struct {
	mu     sync.Mutex
	hubs   map[string]*softphoneHub
	claims map[string]*softphoneClaimLock
}

// Serialize claim creation, media activation and release for one call. Locks
// live only while requests use them; an idle/finished call retains no entry.
type softphoneClaimLock struct {
	mu   sync.Mutex
	refs int
}

func (r *softphoneRegistry) lockClaim(callID string) func() {
	r.mu.Lock()
	if r.claims == nil {
		r.claims = make(map[string]*softphoneClaimLock)
	}
	lock := r.claims[callID]
	if lock == nil {
		lock = &softphoneClaimLock{}
		r.claims[callID] = lock
	}
	lock.refs++
	r.mu.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		r.mu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(r.claims, callID)
		}
		r.mu.Unlock()
	}
}

// hubFor is get-or-create: either the browser or the carrier bridge may arrive
// first, and both need the same hub instance.
func (r *softphoneRegistry) hubFor(callID string) *softphoneHub {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hubs == nil {
		r.hubs = map[string]*softphoneHub{}
	}
	if hub, ok := r.hubs[callID]; ok {
		return hub
	}
	hub := &softphoneHub{callID: callID}
	r.hubs[callID] = hub
	return hub
}

// attach get-or-creates the live hub and runs fn (which attaches a socket)
// under the registry lock. dropIfEmpty takes the same lock, so a reconnecting
// socket can never attach to a hub that was concurrently closed and removed
// after hubFor returned it. fn must only use hub methods: lock order is
// registry, then hub.
func (r *softphoneRegistry) attach(callID string, fn func(*softphoneHub)) *softphoneHub {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hubs == nil {
		r.hubs = map[string]*softphoneHub{}
	}
	hub, ok := r.hubs[callID]
	if !ok {
		hub = &softphoneHub{callID: callID}
		r.hubs[callID] = hub
	}
	fn(hub)
	return hub
}

func (r *softphoneRegistry) lookup(callID string) *softphoneHub {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hubs[callID]
}

func (r *softphoneRegistry) updateCallState(callID, direction, status string) {
	r.mu.Lock()
	hub := r.hubs[callID]
	r.mu.Unlock()
	if hub != nil {
		hub.setCallState(direction, status)
	}
}

// dropIfEmpty removes only the hub the caller observed and only after both
// legs detached. Keeping a one-sided hub is what lets either the carrier or the
// browser reconnect after a transient network failure without losing the
// other live socket.
func (r *softphoneRegistry) dropIfEmpty(callID string, target *softphoneHub) {
	r.mu.Lock()
	defer r.mu.Unlock()
	hub, ok := r.hubs[callID]
	if !ok || hub != target {
		return
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.peer != nil || hub.browser != nil {
		return
	}
	hub.closed = true
	delete(r.hubs, callID)
}

// ─── loopback addressing ───────────────────────────────────────────

// softphoneListenPort mirrors app-sdk's own port resolution (run.go): the
// platform-injected APTEVA_APP_PORT wins, otherwise the manifest's runtime.port,
// otherwise the 8080 dev default. Getting this wrong would make the carrier
// bridge dial a closed port, so it reads the same env the SDK binds on rather
// than assuming 8080.
func softphoneListenPort() int {
	if v := strings.TrimSpace(os.Getenv("APTEVA_APP_PORT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 8080
}

// peerLoopbackURL is what mediaBridgeURL hands the carrier bridge for a human
// call. Loopback only: the sidecar binds 127.0.0.1 unless explicitly opted out,
// and the per-call secret guards the route either way.
func (a *App) peerLoopbackURL(row *callRow) string {
	if row == nil {
		return ""
	}
	return fmt.Sprintf("ws://127.0.0.1:%d/peer/%s/%s",
		softphoneListenPort(), row.ID, row.CallbackSecret)
}

// ─── /peer/<call_id>/<secret> — the carrier bridge dials this ──────

func (a *App) handlePeerSocket(w http.ResponseWriter, r *http.Request) {
	callID, token := softphonePathParts(r.URL.Path, "/peer/")
	if callID == "" || token == "" {
		http.Error(w, "missing call_id", http.StatusBadRequest)
		return
	}
	row, err := a.db().findCall(callID)
	if err != nil || row == nil {
		http.Error(w, "unknown call_id", http.StatusNotFound)
		return
	}
	if row.PeerKind == peerKindExternal {
		a.handleRingPeerSocket(w, r, row, token)
		return
	}
	if row.PeerKind != peerKindHuman {
		http.Error(w, "call is not a softphone call", http.StatusConflict)
		return
	}
	if !secureEqual(token, row.CallbackSecret) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if isTerminalStatus(row.Status) {
		http.Error(w, "call has ended", http.StatusGone)
		return
	}

	conn, readConn, err := upgradeBuffered(w, r)
	if err != nil {
		logSoftphone("peer ws upgrade failed", "call", callID, "err", err)
		return
	}
	writer := newWebSocketWriterPump(conn, ws.StateServerSide)
	closer := newGracefulWebSocket(conn, writer)
	// A fresh carrier bridge owns the peer side immediately. Stop a superseded
	// socket so it cannot keep delivering stale audio after a fast reconnect.
	var previous *websocketWriterPump
	hub := a.softphones.attach(callID, func(hub *softphoneHub) {
		hub.setCallState(row.Direction, row.Status)
		hub.setHeld(row.HoldState != "active")
		previous = hub.setPeer(writer)
	})
	if previous != nil {
		previous.Stop()
		_ = previous.conn.Close()
	}
	logSoftphone("softphone peer attached", "call", callID)
	if browser := hub.browserWriter(); browser != nil {
		_ = browser.Write(ws.OpText, softphoneEvent("peer.connected", callID))
	}

	defer func() {
		closer.Close(ws.StatusNormalClosure, "softphone peer closed")
		wasCurrent := hub.clearPeer(writer)
		// A peer socket can disappear because the carrier network blipped or a
		// blue-green app handoff moved the bridge. Keep the browser attached and
		// let the replacement peer rejoin this hub. The durable call status poll
		// remains the authority for whether the call actually ended.
		if wasCurrent {
			if browser := hub.browserWriter(); browser != nil {
				_ = browser.Write(ws.OpText, softphoneEvent("peer.disconnected", callID))
			}
		}
		a.softphones.dropIfEmpty(callID, hub)
		logSoftphone("softphone peer detached", "call", callID)
	}()

	for {
		data, op, err := readWebSocketData(readConn, ws.StateServerSide, writer)
		if err != nil {
			return
		}
		switch op {
		case ws.OpBinary:
			// Caller audio, PCM16LE @ 24 kHz — straight through.
			hub.timeline.observe("caller_hub_receipt", len(data), time.Time{}, "", "")
			hub.toBrowser(ws.OpBinary, data)
		case ws.OpText:
			// input.speech_started / playback.progress / playback.overflow all
			// exist to pace synthesized speech. A human peer has none, so they
			// are consumed here rather than forwarded to the browser.
			continue
		}
	}
}

// ─── /softphone/media/<call_id>/<token> — the browser connects here ─

func (a *App) handleSoftphoneMedia(w http.ResponseWriter, r *http.Request) {
	pickup := pickupMedia{attached: time.Now(), transport: "websocket"}
	callID, token := softphonePathParts(r.URL.Path, "/softphone/media/")
	if callID == "" || token == "" {
		http.Error(w, "missing call_id", http.StatusBadRequest)
		return
	}
	unlock := a.softphones.lockClaim(callID)
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	row, err := a.db().findCall(callID)
	if err != nil || row == nil {
		http.Error(w, "unknown call_id", http.StatusNotFound)
		return
	}
	// A ring-time connection is authorized by its standby until the claim
	// promotes it; it carries nothing until then.
	standby := a.softphoneStandbys.connect(callID, token)
	if standby != nil {
		pickup.standby = true
		defer a.softphoneStandbys.endIfWaiting(standby)
		if row.ProjectID != standby.projectID || row.Status != "pending" || r.URL.Query().Get("transport") != "webrtc" {
			writeJSONStatus(w, http.StatusConflict, map[string]any{"code": "standby_unavailable"})
			return
		}
	} else if row.PeerKind != peerKindHuman {
		http.Error(w, "call is not a softphone call", http.StatusConflict)
		return
	}
	var reason string
	var verifiedExpiry int64
	var identity phoneIdentity
	var sessionCorrelation audioSessionCorrelation
	if standby != nil {
		identity = standby.identity
	} else {
		reason, verifiedExpiry, identity, sessionCorrelation = a.phoneMediaCheckState(row, token, true)
	}
	// A candidate connects on its own grant, here and over WebRTC only.
	handover := false
	if reason == "media_token_replaced" && r.URL.Query().Get("transport") == "webrtc" {
		if pendingReason, expiry, pendingIdentity, pendingSession, pending := a.phoneMediaPendingCheck(row, token); pending {
			handover = true
			reason, verifiedExpiry, identity, sessionCorrelation = pendingReason, expiry, pendingIdentity, pendingSession
		}
	}
	if reason != "" {
		logSoftphone("softphone browser media session rejected", "call", callID, "reason", reason)
		if reason == "media_token_replaced" {
			network := audioNetworkEvent{ProxyConnectionID: boundedTransportID(r.Header.Get(proxyConnectionHeader)), ID: newAudioConnectionID() + ":rejected", CallID: row.ID, ProjectID: row.ProjectID,
				Event: "softphone.browser.attachment_rejected", Action: "rejected", Reason: reason, CurrentSessionID: sessionCorrelation.SessionID,
				Session: audioSessionCorrelation{SessionID: safeAudioDiagnosticID(r.URL.Query().Get("session_generation"))}, Retention: 7 * 24 * time.Hour}
			network.OccurredAt = time.Now().UTC().Format(time.RFC3339Nano)
			network.ExpiresAt = time.Now().Add(network.Retention).UTC().Format(time.RFC3339Nano)
			a.audioNetworks.enqueue(network)
		}
		status := http.StatusForbidden
		if temporaryMediaFailure(reason) {
			status = http.StatusServiceUnavailable
		}
		writeJSONStatus(w, status, map[string]any{"code": reason})
		return
	}
	// Only a validated session may identify a call to the proxy.
	authenticatedCarrierHeaders(w, r, row)
	if isTerminalStatus(row.Status) {
		http.Error(w, "call has ended", http.StatusGone)
		return
	}

	transport := r.URL.Query().Get("transport")
	if transport != "" && transport != "websocket" && transport != "webrtc" {
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"code": "unsupported_media_transport"})
		return
	}
	if transport != "webrtc" {
		policy, e := a.resolvedTURNPolicy(row.ProjectID, identity, r.URL.Query())
		if e != nil {
			http.Error(w, "relay policy unavailable", 503)
			return
		}
		if policy.ICEPolicy == "relay" {
			writeJSONStatus(w, 426, map[string]any{"code": "turn_relay_required", "message": "Select WebRTC for the required relay policy"})
			return
		}
	}
	var rtcConfig softphoneRTCConfig
	if transport == "webrtc" {
		config := map[string]string{}
		if globalCtx != nil {
			config = globalCtx.WithProject(row.ProjectID).Config()
		}
		rtcConfig, err = parseSoftphoneRTCConfig(config)
		attachRTCResourcePolicy(&rtcConfig, globalCtx)
		if err != nil || !rtcConfig.Enabled {
			writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{"code": "webrtc_unavailable"})
			return
		}
		rtcConfig.FEC, err = parseRTCFECPreference(r.URL.Query())
		if err != nil {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"code": "invalid_webrtc_fec"})
			return
		}
		// Handover keeps the install's setting: it holds only a connection whose
		// microphone audio is flowing, which a parked standby has none of.
		rtcConfig.Standby = standby
	}

	if transport == "webrtc" {
		if err = a.configureManagedTURN(&rtcConfig, row, token, identity, false, r.URL.Query()); err != nil {
			writeJSONStatus(w, 400, map[string]any{"code": "invalid_turn_policy", "message": err.Error()})
			return
		}
	}

	networkConfig := map[string]string{}
	if globalCtx != nil {
		networkConfig = globalCtx.WithProject(row.ProjectID).Config()
	}
	networkAddress, metadataErr := resolveAudioNetworkAddress(r, networkConfig["audio_telemetry_local_proxy_cidrs"])
	if metadataErr != nil {
		// SDK error messages are fixed reason strings: never log assertion values,
		// media URLs or credentials. Observational failures do not reject media.
		logSoftphone("browser client IP assertion rejected", "call", callID, "reason", metadataErr.Error())
	}
	networkContext := newAudioNetworkContextWithAddress(row, identity, networkAddress, networkConfig)
	networkContext.ConnectionID = newAudioConnectionID()
	networkContext.Session = sessionCorrelation
	conn, readConn, err := upgradeBuffered(w, r)
	if err != nil {
		class, detail := audioSocketError(err)
		logSoftphone("browser ws upgrade failed", "call", callID, "error_class", class)
		enqueueAudioAttachmentFailure(networkContext, "softphone.browser.attachment_failed", 0, "websocket_upgrade_failed", &audioDisconnectInfo{ErrorClass: class, ErrorDetail: detail, Transport: "websocket"}, a.audioNetworks.enqueue)
		return
	}
	pickup.rtcReady = time.Now()
	if transport == "webrtc" {
		rtcConfig.NetworkContext = networkContext
		rtcConfig.KnownVPNExits = networkConfig["audio_telemetry_known_vpn_exits"]
		rtcConfig.CollectNetwork = a.collectBrowserNetwork
		// Negotiate before replacing the browser or answering the carrier. Failed
		// setup leaves the existing hub/carrier untouched, including auto fallback.
		var stopRTC func()
		unlock()
		unlock = nil
		conn, stopRTC, err = connectSoftphoneRTC(conn, readConn, rtcConfig)
		if err != nil {
			return
		}
		defer stopRTC()
		pickup.rtcReady, pickup.transport = time.Now(), "webrtc"
		if hubConn, ok := conn.(*rtcHubConn); ok {
			networkContext.Setup = hubConn.setup
		}
		if standby != nil {
			// Wait for the claim, then for the browser's microphone.
			promoted, ok := a.parkSoftphoneStandby(standby, conn)
			if !ok {
				return
			}
			token, pickup.rtcReady = promoted, time.Now()
		}
		readConn = conn
		unlock = a.softphones.lockClaim(callID)
		current, findErr := a.db().findCall(callID)
		if findErr != nil || current == nil || isTerminalStatus(current.Status) {
			return
		}
		if standby != nil {
			if current.PeerKind != peerKindHuman {
				return
			}
			if reason, verifiedExpiry, identity, sessionCorrelation = a.phoneMediaCheckState(current, token, true); reason != "" {
				return
			}
			networkContext.Session = sessionCorrelation
		} else if handover {
			if verifiedExpiry, identity, err = a.commitHandover(current, token, networkContext); err != nil {
				return
			}
		} else {
			reason, verifiedExpiry, identity = a.phoneMediaCheckDetails(current, token)
			if reason != "" {
				return
			}
		}
		row = current
	}
	writer := newWebSocketWriterPump(conn, ws.StateServerSide)
	closer := newGracefulWebSocket(conn, writer)
	var previous *websocketWriterPump
	hub := a.softphones.attach(callID, func(hub *softphoneHub) {
		hub.setCallState(row.Direction, row.Status)
		hub.setHeld(row.HoldState != "active")
		previous = hub.setBrowser(writer)
	})
	hub.telemetry.restore(row.BrowserAudioDiagnostics)
	hash, hashEpoch, addressSource := a.audioPeerHasher.hashAddress(networkAddress.Client, networkAddress.Source)
	connectionID := hub.telemetry.openedWithNetwork(writer, hash, hashEpoch, addressSource, networkContext, a.collectBrowserNetwork)
	writer.setDiagnosticID(connectionID)
	defer func() {
		hub.telemetry.closed(writer, "handler_closed", nil)
		closer.Close(ws.StatusNormalClosure, "softphone browser closed")
		hub.clearBrowser(writer)
		if err := a.persistAudioTelemetry(callID, hub); err != nil {
			logSoftphone("persist audio telemetry failed", "call", callID, "err", err)
		}
		a.softphones.dropIfEmpty(callID, hub)
		logSoftphone("softphone browser detached", "call", callID)
	}()
	// A reconnecting tab replaces the previous socket. Close the old one so a
	// stale session cannot keep injecting audio into a live call.
	if previous != nil {
		hub.telemetry.closed(previous, "session_replaced", nil)
		_ = previous.Write(ws.OpText, softphoneEvent("session.replaced", ""))
		previous.Stop()
		_ = previous.conn.Close()
	}
	// A browser can reconnect while the carrier peer remains attached. Mirror
	// handlePeerSocket's notification so the client can safely reopen its
	// microphone gate without waiting for another carrier reconnect.
	if hub.peerWriter() != nil {
		_ = writer.Write(ws.OpText, softphoneEvent("peer.connected", callID))
	}
	logSoftphone("softphone browser attached", "call", callID)
	// The browser opens this socket only after getUserMedia succeeds. For an
	// inbound human call, this is therefore the first safe point to answer the
	// carrier leg: answering in /softphone/answer would connect the caller while
	// the operator was still deciding whether to grant microphone access.
	if row.Direction == "inbound" && row.Status == "answering" {
		if globalCtx == nil {
			_ = a.db().resetAnswerClaim(callID)
			_ = writer.Write(ws.OpText, softphoneEventDetail("call.error", callID, "Telephony is not ready to answer calls."))
			return
		}
		ctx := globalCtx.WithProject(row.ProjectID)
		// Carrier APIs may open their media socket before returning. Reserve under
		// the claim lock, then perform network work with that lock released.
		unlock()
		unlock = nil
		current, activationErr := a.activateHumanCarrier(r.Context(), ctx, row)
		pickup.carrierAnswered = time.Now()
		pickup.mediaStarted = pickup.carrierAnswered
		unlock = a.softphones.lockClaim(callID)
		if activationErr != nil {
			logSoftphone("softphone carrier answer failed", "call", callID, "provider", row.CarrierSlug, "err", activationErr)
			_ = writer.Write(ws.OpText, softphoneEventDetail("call.error", callID, "The carrier could not answer the call."))
			return
		}
		row, err = a.db().findCall(callID)
		if err != nil || row == nil || isTerminalStatus(row.Status) || row.PeerToken != current.PeerToken {
			return
		}
		if reason, _, _ := a.phoneMediaCheckDetails(row, token); reason != "" {
			return
		}
		if a.callUsesDirectSIP(row) {
			gateway := a.directSIPGateway()
			if gateway == nil {
				_ = writer.Write(ws.OpText, softphoneEventDetail("call.error", callID, "SIP gateway stopped"))
				return
			}
			// StartMedia launches the bridge asynchronously. Arm the readiness
			// check before launching it and before marking this browser ready.
			hub.mu.Lock()
			hub.sipPickup = true
			hub.mu.Unlock()
			if err := gateway.StartMedia(row); err != nil {
				_ = gateway.Hangup(row)
				_ = writer.Write(ws.OpText, softphoneEventDetail("call.error", callID, "SIP audio could not start"))
				return
			}
			pickup.mediaStarted = time.Now()
		}
		row.Status = "answered"
		hub.setCallState(row.Direction, row.Status)
	}
	_ = writer.Write(ws.OpText, softphoneEvent("ready", callID))
	hub.markReady(writer)
	if !pickup.carrierAnswered.IsZero() {
		a.logPickupTiming(callID, pickup, time.Now())
	}
	_ = writer.Write(ws.OpText, softphoneStatusEvent(*row))
	unlock()
	unlock = nil

	// Recheck grants even when a revoked browser sends no frames. Renewal uses
	// authenticated HTTP, so expired/revoked login tokens cannot extend a lease.
	done := make(chan struct{})
	watcherDone := make(chan struct{})
	defer func() { close(done); <-watcherDone }()
	go func() {
		defer close(watcherDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		ticks := 0
		lastCheckReason := ""
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				ticks++
				hub.publishReadiness()
				hub.carrierDeliveryNotice()
				a.sampleAudioHealth(row, hub, writer, time.Now())
				if (ticks%5 == 0 || hub.telemetry.pending()) && hub.readyBrowserWriter() == writer {
					if err := a.persistAudioTelemetry(callID, hub); err != nil {
						logSoftphone("persist audio telemetry failed", "call", callID, "err", err)
					}
				}
				reason, expiry := a.phoneMediaCheck(row, token)
				if reason == "" {
					if lastCheckReason != "" {
						hub.telemetry.leaseCheckEvent(writer, "lease_check_recovered", "", expiry)
					}
					lastCheckReason = ""
					verifiedExpiry = expiry
					continue
				}
				reason = establishedMediaLeaseReason(reason, verifiedExpiry, time.Now().Unix())
				if reason != lastCheckReason {
					action := "lease_check_failed"
					if temporaryMediaFailure(reason) {
						action = "lease_check_deferred"
					}
					hub.telemetry.leaseCheckEvent(writer, action, reason, verifiedExpiry)
					lastCheckReason = reason
				}
				if temporaryMediaFailure(reason) && verifiedExpiry > time.Now().Unix() {
					continue
				}
				logSoftphone("softphone browser media session closed", "call", callID, "reason", reason)
				hub.telemetry.closed(writer, reason, wsutil.ClosedError{Code: ws.StatusPolicyViolation})
				closer.Close(ws.StatusPolicyViolation, reason)
				return
			}
		}
	}()
	for {
		data, op, err := readWebSocketData(readConn, ws.StateServerSide, writer)
		if err != nil {
			hub.telemetry.closed(writer, "transport_read_error", err)
			return
		}
		switch op {
		case ws.OpBinary:
			// Operator microphone audio, PCM16LE @ 24 kHz.
			payload, sequence, framed := decodeSoftphoneAudioFrame(data)
			sourceAt, sourced := time.Now(), false
			if _, rtc := writer.conn.(*rtcHubConn); rtc {
				if pcm, at, ok := decodeMicrophoneSource(data); ok {
					payload, sourceAt, sourced = pcm, at, true
				}
			}
			sourceSequence := ""
			if framed {
				hub.observeCaptureFrame(sequence, connectionID)
				sourceSequence = strconv.FormatUint(uint64(sequence), 10)
			}
			hub.timeline.observe("microphone_server_receipt", len(data), time.Time{}, "", sourceSequence, connectionID)
			// Received sequence gaps and our intentional stale-frame drops
			// are separate measurements, so observe arrival before filtering.
			if hub.observeCaptureTiming(data, connectionID) {
				continue
			}
			if len(payload) == 0 {
				continue
			}
			hub.forwardMicrophoneAt(writer, payload, sourceAt, sourced)
		case ws.OpText:
			var control struct {
				Type          string                   `json:"type"`
				Nonce         float64                  `json:"nonce,omitempty"`
				Version       int                      `json:"version,omitempty"`
				Whisper       bool                     `json:"whisper,omitempty"`
				Versions      []int                    `json:"versions,omitempty"`
				Digits        string                   `json:"digits,omitempty"`
				Diagnostics   *browserAudioDiagnostics `json:"diagnostics,omitempty"`
				Reason        string                   `json:"reason,omitempty"`
				FirstSequence uint32                   `json:"first_sequence,omitempty"`
				LastSequence  uint32                   `json:"last_sequence,omitempty"`
				Frames        uint64                   `json:"frames,omitempty"`
			}
			if json.Unmarshal(data, &control) != nil {
				continue
			}
			switch control.Type {
			case "media.shutdown":
				hub.telemetry.shutdown(writer, control.Reason)
			case "capture.omitted":
				if control.Reason == "muted" {
					hub.observeMutedCaptureRange(writer, control.FirstSequence, control.LastSequence, control.Frames, connectionID)
				}
			case "media.capabilities":
				if control.Version == 2 {
					// Old clients negotiate APT2; new clients advertise APT3 as well.
					version := 2
					for _, supported := range control.Versions {
						if supported == 3 {
							version = 3
						}
					}
					ack, _ := json.Marshal(map[string]any{"type": "media.capabilities", "version": version, "whisper": control.Whisper})
					_ = writer.Write(ws.OpText, ack)
					hub.mu.Lock()
					if hub.browser == writer {
						hub.framedBrowser = writer
						hub.framedVersion = version
						if control.Whisper {
							hub.whisperBrowser = writer
						}
					}
					hub.mu.Unlock()
				}
			case "media.clock":
				received := mediaClockMS()
				reply, _ := json.Marshal(map[string]any{"type": "media.clock", "nonce": control.Nonce, "received_ms": received, "sent_ms": mediaClockMS()})
				_ = writer.Write(ws.OpText, reply)
			case "ping":
				activityWriter := writer
				if rtc, ok := writer.conn.(*rtcHubConn); ok && rtc.disconnect != nil {
					activityWriter = rtc.disconnect.writer
				}
				activityWriter.activity.ping.Store(time.Now().UnixNano())
				gaps, _ := hub.captureDiagnostics()
				pong, _ := json.Marshal(map[string]any{"type": "pong", "nonce": control.Nonce, "capture_sequence_gaps": gaps})
				if writer.Write(ws.OpText, pong) == nil {
					activityWriter.activity.pong.Store(time.Now().UnixNano())
				}
			case "interrupt":
				payload, _ := json.Marshal(realtimeBridgeControl{Type: "interrupt", Source: "operator"})
				hub.toPeer(ws.OpText, payload)
			case "dtmf":
				if globalCtx == nil {
					_ = writer.Write(ws.OpText, softphoneEventDetail("dtmf.error", callID, "Telephony is not ready to send keypad input."))
					continue
				}
				current, findErr := a.db().findCall(callID)
				if findErr != nil || current == nil || isTerminalStatus(current.Status) {
					_ = writer.Write(ws.OpText, softphoneEventDetail("dtmf.error", callID, "The call is no longer active."))
					continue
				}
				if sendErr := a.sendCarrierDTMF(globalCtx.WithProject(current.ProjectID), current, control.Digits); sendErr != nil {
					logSoftphone("softphone DTMF failed", "call", callID, "provider", current.CarrierSlug, "err", sendErr)
					_ = writer.Write(ws.OpText, softphoneEventDetail("dtmf.error", callID, sendErr.Error()))
					continue
				}
				_ = writer.Write(ws.OpText, softphoneEvent("dtmf.sent", callID))
			case "transport.samples":
				if control.Diagnostics != nil && hub.readyBrowserWriter() == writer {
					parts := normalizeTransportSamples(control.Diagnostics.TransportSamples, time.Now())
					parts = hub.telemetry.attributeTransportSamples(writer, control.Diagnostics.ClientEpoch, parts)
					a.audioTransports.enqueue(parts, row)
				}
			case "diagnostics":
				if control.Diagnostics != nil && hub.readyBrowserWriter() == writer {
					normalized := normalizeBrowserAudioDiagnostics(*control.Diagnostics)
					samples := hub.telemetry.observeBrowserConnection(writer, normalized)
					a.audioTransports.enqueue(samples, row)
					// Coalesce reports in memory; the watcher persists off the frame path.
				}
			case "diagnostics.events":
				if control.Diagnostics != nil && hub.readyBrowserWriter() == writer {
					hub.telemetry.observeRTCEventsConnection(writer, normalizeBrowserAudioDiagnostics(*control.Diagnostics))
				}
			}
		}
	}
}

// hijackedConn pairs a hijacked connection with the buffered reader the HTTP
// server returns alongside it at upgrade time.
//
// A client that sends WebSocket frames immediately after its handshake can have
// those first bytes already sitting in that buffer by the time UpgradeHTTP
// returns. Reading straight from the raw net.Conn skips them and resumes
// mid-frame, which surfaces as "use of reserved op code" on the next read. The
// browser softphone hits this routinely because the operator's audio starts
// flowing the instant the socket opens.
type hijackedConn struct {
	net.Conn
	reader io.Reader
}

func (c hijackedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// upgradeBuffered performs the WebSocket upgrade and returns a connection whose
// reads start from the buffered data rather than from the socket.
func upgradeBuffered(w http.ResponseWriter, r *http.Request) (net.Conn, net.Conn, error) {
	upgrader := ws.DefaultHTTPUpgrader
	if id := boundedTransportID(w.Header().Get("X-Apteva-Call-ID")); id != "" {
		upgrader.Header = http.Header{"X-Apteva-Call-ID": []string{id}}
	}
	conn, brw, _, err := upgrader.Upgrade(r, w)
	if err != nil {
		return nil, nil, err
	}
	// Writes and Close stay on the raw conn; only reads go through the buffer.
	readConn := net.Conn(conn)
	if brw != nil && brw.Reader != nil {
		readConn = hijackedConn{Conn: conn, reader: brw.Reader}
	}
	return conn, readConn, nil
}

func softphoneEvent(kind, callID string) []byte {
	return softphoneEventDetail(kind, callID, "")
}

func softphoneEventDetail(kind, callID, detail string) []byte {
	payload := map[string]string{"type": kind, "call_id": callID}
	if detail != "" {
		payload["detail"] = detail
	}
	encoded, _ := json.Marshal(payload)
	return encoded
}

// softphonePathParts splits "<prefix><call_id>/<token>" into its two segments.
func softphonePathParts(path, prefix string) (callID, token string) {
	rest := strings.Trim(strings.TrimPrefix(path, prefix), "/")
	if rest == "" {
		return "", ""
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		return "", ""
	}
	return parts[0], parts[1]
}

func logSoftphone(msg string, args ...any) {
	if globalCtx != nil && globalCtx.Logger() != nil {
		globalCtx.Logger().Info(msg, args...)
	}
}

// ─── /softphone/... — panel actions ────────────────────────────────

func (a *App) handleSoftphoneAction(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/softphone/offer-telemetry/") && r.Method == "GET" {
		project, err := a.panelProject(r)
		if err != nil {
			http.Error(w, "project not allowed", 403)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/softphone/offer-telemetry/")
		row, err := a.db().findCall(id)
		if err != nil {
			http.Error(w, "diagnostics unavailable", 503)
			return
		}
		if row == nil || row.ProjectID != project {
			http.NotFound(w, r)
			return
		}
		principal := ""
		if p := phoneUserFrom(r); p != nil {
			if !a.phoneCallAllowed(p, row, true) && !a.phoneCanAccessSettledOffer(p, row, "") {
				http.Error(w, "call not visible", 403)
				return
			}
			principal = p.Identity.key()
		}
		result, err := a.browserOfferTelemetry(project, id, principal)
		if err != nil {
			http.Error(w, "diagnostics unavailable", 503)
			return
		}
		writeJSON(w, result)
		return
	}

	if r.URL.Path == "/softphone/telemetry" {
		project, err := a.panelProject(r)
		if err != nil {
			http.Error(w, "project not allowed", 403)
			return
		}
		a.handleBrowserTelemetry(w, r, project)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/softphone/auto-answer-") {
		project, err := a.panelProject(r)
		if err != nil {
			http.Error(w, "project not allowed", 403)
			return
		}
		a.handleAutoAnswer(w, r, project)
		return
	}
	// /softphone/media/ has its own NoAuth route; a request reaching this
	// authenticated handler with that prefix means the mux matched the shorter
	// pattern, so reject rather than treating it as an action.
	if strings.HasPrefix(r.URL.Path, "/softphone/media/") {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/softphone/network-check" {
		a.handleNetworkCheck(w, r)
		return
	}
	if r.URL.Path == "/softphone/turn-policy" || r.URL.Path == "/softphone/network-policy" {
		if globalCtx == nil {
			http.Error(w, "app context unavailable", 503)
			return
		}
		project, e := a.panelProject(r)
		if e != nil {
			http.Error(w, "project not allowed", 403)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			http.Error(w, "method not allowed", 405)
			return
		}
		if r.URL.Path == "/softphone/network-policy" {
			a.handleSelfNetworkPolicy(w, r, project)
		} else {
			a.handleSelfTURNPolicy(w, r, project)
		}
		return
	}
	if r.URL.Path == "/softphone/transfer-targets" || strings.HasPrefix(r.URL.Path, "/softphone/transfer/") || strings.HasPrefix(r.URL.Path, "/softphone/transfer-cancel/") {
		a.handleSoftphoneTransfer(w, r)
		return
	}
	if r.Method != http.MethodPost && !(r.Method == http.MethodGet && (r.URL.Path == "/softphone/access" || r.URL.Path == "/softphone/numbers" || strings.HasPrefix(r.URL.Path, "/softphone/listen-audit/"))) {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if globalCtx == nil {
		http.Error(w, "app context unavailable", http.StatusServiceUnavailable)
		return
	}
	project, err := a.panelProject(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if r.Method == http.MethodPost && (r.URL.Path == "/softphone/place" || strings.HasPrefix(r.URL.Path, "/softphone/answer/") || strings.HasPrefix(r.URL.Path, "/softphone/standby/") || strings.HasPrefix(r.URL.Path, "/softphone/attach/") || strings.HasPrefix(r.URL.Path, "/softphone/listen/") || strings.HasPrefix(r.URL.Path, "/softphone/coach/")) {
		a.networkChecks.stopOwner(project, networkCheckOwner(r))
	}
	if r.URL.Path == "/softphone/numbers" {
		a.handleSoftphoneNumbers(w, r, project)
		return
	}
	if r.URL.Path == "/softphone/access" {
		p := phoneUserFrom(r)
		if p == nil {
			writeJSON(w, map[string]any{"operator": true})
		} else {
			writeJSON(w, map[string]any{"identity": p.Identity, "destinations": p.Destinations, "outbound_numbers": p.Numbers, "supervisor": p.Supervisor, "transfer_targets": p.TransferTargets})
		}
		return
	}
	action := strings.Trim(strings.TrimPrefix(r.URL.Path, "/softphone/"), "/")
	for _, name := range []string{"listen", "listen-renew", "listen-stop", "listen-audit", "coach", "coach-renew", "coach-stop"} {
		if strings.HasPrefix(action, name+"/") {
			a.handleListenAction(w, r, project, name, strings.TrimPrefix(action, name+"/"))
			return
		}
	}
	if strings.HasPrefix(action, "recovery/") {
		a.handleMediaRecoveryRecord(w, r, project, strings.TrimPrefix(action, "recovery/"))
		return
	}
	for _, name := range []string{"attach", "takeover", "renew"} {
		if strings.HasPrefix(action, name+"/") {
			a.handlePhoneSession(w, r, project, name, strings.TrimPrefix(action, name+"/"))
			return
		}
	}
	switch {
	case action == "place":
		a.softphonePlace(w, r, project)
	case strings.HasPrefix(action, "answer/"):
		a.softphoneAnswer(w, r, project, strings.TrimPrefix(action, "answer/"))
	case strings.HasPrefix(action, "standby/"):
		a.softphoneStandbyRequest(w, r, project, strings.TrimPrefix(action, "standby/"))
	case strings.HasPrefix(action, "offer/ack/"):
		a.softphoneOfferResponse(w, r, project, strings.TrimPrefix(action, "offer/ack/"), false)
	case strings.HasPrefix(action, "offer/decline/"):
		a.softphoneOfferResponse(w, r, project, strings.TrimPrefix(action, "offer/decline/"), true)
	case strings.HasPrefix(action, "release/"):
		a.softphoneReleaseAnswer(w, r, project, strings.TrimPrefix(action, "release/"))
	default:
		http.NotFound(w, r)
	}
}

type softphoneSession struct {
	AttachmentGuardVersion int    `json:"attachment_guard_version,omitempty"`
	HandoverPending        bool   `json:"handover_pending,omitempty"`
	SessionGeneration      string `json:"session_generation,omitempty"`
	CallID                 string `json:"call_id"`
	MediaURL               string `json:"media_url"`
	SessionToken           string `json:"session_token,omitempty"`
	LeaseSeconds           int    `json:"lease_seconds,omitempty"`
	To                     string `json:"to,omitempty"`
	From                   string `json:"from,omitempty"`
	// Standby is "promoted" when the browser's ring-time connection now
	// carries this call, and "unavailable" when the browser must connect.
	Standby string `json:"standby,omitempty"`
}

// browserInstallPath is the install-scoped path an operator's browser uses to
// reach this install. Keep it relative: the panel may be served through a
// local or private Apteva host while PublicURL names the internet-facing
// carrier webhook host. The browser must attach through the same gateway that
// served the panel, not jump to PublicURL (which could be a different
// installation entirely).
//
// Inside an Environment the install is not on the platform's app gateway.
// Browsers driven by a test run reach it through the environment's loopback
// gateway, /api/environment-app-public/<environment>, so the path carries
// that prefix.
func (a *App) browserInstallPath(path string) string {
	if a.installID <= 0 {
		return path
	}
	install := fmt.Sprintf("/api/apps/telephony/_install/%d%s", a.installID, path)
	if environment := sdk.CurrentEnvironmentID(); environment != "" {
		return "/api/environment-app-public/" + url.PathEscape(environment) + install
	}
	return install
}

// softphoneMediaURL is the path the operator's browser dials for call audio.
func (a *App) softphoneMediaURL(callID, token string) string {
	return a.browserInstallPath("/softphone/media/" + callID + "/" + token)
}

func (a *App) softphonePlace(w http.ResponseWriter, r *http.Request, project string) {
	var body struct {
		DestinationID  string `json:"destination_id"`
		To             string `json:"to"`
		From           string `json:"from"`
		Recording      *bool  `json:"recording"`
		TimeoutSec     int    `json:"timeout_sec"`
		IdempotencyKey string `json:"idempotency_key"`
		// Optional answering machine detection, defaulting to the project's
		// outbound settings.
		MachineDetection       string `json:"machine_detection"`
		MachineDetectionAction string `json:"machine_detection_action"`
	}
	err := decodeJSONBody(r, &body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	to := strings.TrimSpace(body.To)
	if !validE164(to) {
		http.Error(w, "to must be a valid E.164 number (+ followed by 8-15 digits)", http.StatusBadRequest)
		return
	}
	p := phoneUserFrom(r)
	destination, permissionErr := p.outboundDestination(body.DestinationID, body.From)
	if permissionErr != nil {
		http.Error(w, permissionErr.Error(), 403)
		return
	}
	if p != nil {
		if !p.Numbers[body.From] {
			http.Error(w, "outbound number not allowed; explicit from required", 403)
			return
		}
		if body.IdempotencyKey == "" || len(body.IdempotencyKey) > 128 {
			http.Error(w, "idempotency_key required (maximum 128 characters)", 400)
			return
		}
		// Someone who may not stop a recording may not avoid it either.
		if body.Recording != nil && !*body.Recording && !p.mayControlRecording(destination) {
			body.Recording = nil
		}
		if body.MachineDetection, err = a.userMachineDetection(project, body.MachineDetection); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		body.IdempotencyKey = "user-" + phoneHash(p.Identity.key()+"\x00"+body.IdempotencyKey)
	}
	unlock := a.softphones.lockClaim("dial:" + project + ":" + body.IdempotencyKey)
	defer unlock()
	ctx := globalCtx.WithProject(project)
	session, err := a.placeHumanCallForUserWithOptions(ctx, p, project, to, strings.TrimSpace(body.From), body.TimeoutSec, body.Recording,
		outboundCallOptions{MachineDetection: body.MachineDetection, MachineDetectionAction: body.MachineDetectionAction}, body.IdempotencyKey)
	if err != nil {
		if errors.Is(err, errOutboundDisabled) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, map[string]any{"code": "outbound_disabled", "message": "Outbound use is disabled"})
			return
		}
		var busy *phoneBusyError
		if errors.As(err, &busy) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			writeJSON(w, map[string]any{"code": "phone_busy", "reason": busy.Reason, "message": busy.Error()})
			return
		}
		var refused *dialRefusal
		if errors.As(err, &refused) {
			http.Error(w, refused.Error(), http.StatusForbidden)
			return
		}
		var rate *outboundRateError
		if errors.As(err, &rate) {
			http.Error(w, rate.Error(), http.StatusTooManyRequests)
			return
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if p != nil {
		row, e := a.db().findCall(session.CallID)
		if e != nil || row == nil {
			http.Error(w, "call unavailable", 500)
			return
		}
		owner, _, e := a.phoneOwner(row.ID)
		if e != nil || (owner != "" && owner != p.Identity.key()) {
			http.Error(w, "call ownership conflict", 409)
			return
		}
		if e = a.setPhoneOwner(row, p, destination); e != nil {
			http.Error(w, "call ownership unavailable", 500)
			return
		}
		session, e = a.issuePhoneSession(row, p, audioSessionCorrelation{InitiatingAction: "dial"})
		if e != nil {
			writePhoneSessionFailure(w, e)
			return
		}
	}
	if p == nil {
		session.AttachmentGuardVersion = 1
	}
	writeJSON(w, session)
}

func (a *App) softphoneAnswer(w http.ResponseWriter, r *http.Request, project, callID string) {
	receivedAt, ok := r.Context().Value(answerRequestArrivalKey{}).(time.Time)
	if !ok {
		receivedAt = time.Now()
	}
	var decidedAt time.Time
	var decision, destination string
	var automatic bool
	defer func() {
		if decision != "" {
			if decision != "claimed" {
				if err := a.recordPickupRefusal(callID, project, decision, automatic); err != nil {
					logSoftphone("answer refusal audit failed", "call", callID, "err", err)
				}
			}
			logSoftphone("softphone answer claim decision",
				"request_id", telemetryRequestID(r), "call_id", callID, "destination_id", destination,
				"received_at", ringTime(receivedAt), "decided_at", ringTime(decidedAt), "outcome", decision)
		}
	}()
	var request struct {
		DestinationID              string `json:"destination_id"`
		Rejoin                     bool   `json:"rejoin"`
		AutoAnswerSession          string `json:"auto_answer_session,omitempty"`
		AutoAnswerWarningCompleted bool   `json:"auto_answer_warning_completed,omitempty"`
		// StandbyID names this browser's ring-time connection for the call.
		StandbyID string `json:"standby_id,omitempty"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSONBody(r, &request); err != nil {
			http.Error(w, "invalid answer request", 400)
			return
		}
	}
	// An automatic pick-up's reservation and policy check must not interleave
	// with policy and reservation changes. A manual pick-up needs no such
	// guard: the per-call lock stops a double claim and capacity is enforced
	// inside the claim's transaction, so pick-ups no longer wait on each other.
	automatic = request.AutoAnswerSession != ""
	if automatic {
		key := autoPickupKey{project, autoAnswerOwner(r), request.AutoAnswerSession}
		if _, loaded := a.autoPickups.LoadOrStore(key, strings.Trim(callID, "/")); loaded {
			writeJSONStatus(w, 409, map[string]any{"code": "auto_answer_in_progress"})
			return
		}
		defer a.autoPickups.Delete(key)
		a.autoAnswerMu.Lock()
		defer a.autoAnswerMu.Unlock()
	}
	callID = strings.Trim(callID, "/")
	if callID == "" || strings.Contains(callID, "/") {
		http.Error(w, "missing call_id", http.StatusBadRequest)
		return
	}
	recordDecision := func(outcome string) {
		if !request.Rejoin {
			decision, destination, decidedAt = outcome, request.DestinationID, time.Now()
		}
	}
	unlock := a.softphones.lockClaim(callID)
	defer unlock()
	row, err := a.db().findCall(callID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if row == nil || row.ProjectID != project {
		http.Error(w, "unknown call_id", http.StatusNotFound)
		return
	}
	p := phoneUserFrom(r)
	if !request.Rejoin && !isTerminalStatus(row.Status) {
		if t := a.transfers.get(callID); t != nil && !t.isFinished() {
			a.softphoneAnswerTransfer(w, r, row, p, t, request.DestinationID, request.AutoAnswerSession, request.AutoAnswerWarningCompleted, recordDecision)
			return
		}
	}
	if p != nil {
		if row.Status == "pending" {
			dest := a.phoneOfferDestination(p, row, request.DestinationID)
			if dest == "" {
				if a.phoneHadOfferedDestination(p, row, request.DestinationID) {
					recordDecision("offer_expired")
					writePhoneOfferExpired(w)
					return
				}
				http.Error(w, "call not offered to user", 404)
				return
			}
			request.DestinationID = dest
		} else if !a.phoneCallAllowed(p, row, false) {
			if isTerminalStatus(row.Status) && a.phoneCanAccessSettledOffer(p, row, request.DestinationID) {
				http.Error(w, "call has ended", http.StatusGone)
				return
			}
			http.Error(w, "call not owned; explicit supervisor takeover required", 403)
			return
		}
	}
	if isTerminalStatus(row.Status) {
		recordDecision("call_ended")
		http.Error(w, "call has ended", http.StatusGone)
		return
	}
	if request.AutoAnswerSession != "" && (request.Rejoin || row.Status != "pending") {
		recordDecision("auto_answer_not_pending")
		writeJSONStatus(w, 409, map[string]any{"code": "auto_answer_not_pending", "message": "automatic pickup requires a pending offer"})
		return
	}
	offers, err := a.db().activeRingOffers(callID, project)
	if err != nil {
		http.Error(w, "load ring offers", 500)
		return
	}
	if row.PeerKind != peerKindHuman && !(row.Status == "pending" && ringHasBrowser(offers)) {
		http.Error(w, "call is routed to an agent, not the softphone", http.StatusConflict)
		return
	}
	// Only an explicit rejoin may replace an existing operator session. A stale
	// Answer click must never silently take over a live call.
	if row.Status == "answering" || row.Status == "answered" || row.Status == "in-progress" || (row.Direction == "outbound" && (row.Status == "initiated" || row.Status == "ringing")) {
		if !request.Rejoin {
			recordDecision("already_claimed")
			http.Error(w, "another operator already claimed this call; use Join audio to reconnect explicitly", http.StatusConflict)
			return
		}
		if row.PeerToken == "" {
			http.Error(w, "call is answered but has no operator session", http.StatusConflict)
			return
		}
		if p != nil {
			session, e := a.issuePhoneSession(row, p, audioSessionCorrelation{InitiatingAction: "answer"})
			if e != nil {
				writePhoneSessionFailure(w, e)
				return
			}
			writeJSON(w, session)
			return
		}
		// Managed calls also require fresh browser grants for trusted operators.
		var managed int
		_ = a.db().db.QueryRow(`SELECT COUNT(*) FROM telephony_media_sessions WHERE call_id=?`, row.ID).Scan(&managed)
		if owner, _, _ := a.phoneOwner(row.ID); owner != "" || managed > 0 {
			session, e := a.issuePhoneSession(row, nil, audioSessionCorrelation{InitiatingAction: "attach"})
			if e != nil {
				http.Error(w, "session unavailable", 500)
				return
			}
			writeJSON(w, session)
			return
		}
		writeJSON(w, softphoneSession{
			AttachmentGuardVersion: 1,
			CallID:                 row.ID,
			MediaURL:               a.softphoneMediaURL(row.ID, row.PeerToken),
			SessionToken:           row.PeerToken,
			To:                     row.ToNumber,
			From:                   row.FromNumber,
		})
		return
	}
	if row.Status != "pending" {
		http.Error(w, "call is not available to answer (status="+row.Status+")", http.StatusConflict)
		return
	}

	if request.AutoAnswerSession != "" {
		if err := a.validateAutoAnswer(r, row, request.AutoAnswerSession, request.DestinationID, request.AutoAnswerWarningCompleted); err != nil {
			refuseAutomaticPickup(w, err, recordDecision)
			return
		}
	}
	// The browser's ring-time connection is held for this claim so it is not
	// ended while the claim runs, and promoted once the claim is committed.
	var standby *softphoneStandby
	if request.StandbyID != "" {
		principal := ""
		if p != nil {
			principal = p.Identity.key()
		}
		standby = a.softphoneStandbys.reserve(callID, request.StandbyID, principal)
	}
	attachWindow := manualAnswerAttachWindow
	if request.AutoAnswerSession != "" {
		attachWindow = automaticAnswerAttachWindow
	}
	claim, claimed, err := a.claimSoftphoneAnswer(row, p, request.DestinationID, audioSessionCorrelation{InitiatingAction: "answer"}, attachWindow)
	if err != nil || !claimed {
		a.softphoneStandbys.release(standby)
	}
	if err != nil {
		recordDecision("claim_error")
		switch {
		case errors.Is(err, errPhoneAccessDenied), errors.Is(err, errClaimSession):
			writePhoneSessionFailure(w, err)
		case errors.Is(err, errClaimOwnership):
			http.Error(w, "ownership unavailable", 500)
		default:
			http.Error(w, "claim pending call: "+err.Error(), http.StatusInternalServerError)
		}
		return
	}
	if !claimed {
		if p != nil && a.phoneHadOfferedDestination(p, row, request.DestinationID) {
			current, reloadErr := a.db().findCall(callID)
			if reloadErr == nil && current != nil {
				if isTerminalStatus(current.Status) {
					recordDecision("call_ended")
					http.Error(w, "call has ended", http.StatusGone)
					return
				}
				if a.phoneOfferDestination(p, current, request.DestinationID) == "" {
					recordDecision("offer_expired")
					writePhoneOfferExpired(w)
					return
				}
			}
		}
		recordDecision("claim_rejected")
		http.Error(w, "call was already answered", http.StatusConflict)
		return
	}
	recordDecision("claimed")
	timing := a.recordPickupClaim(callID, receivedAt, time.Now())
	defer func() { timing.sessionReturned(time.Now()) }()
	session := claim.session
	if session == nil {
		session = &softphoneSession{
			AttachmentGuardVersion: 1,
			CallID:                 callID,
			MediaURL:               a.softphoneMediaURL(callID, claim.peerToken),
			SessionToken:           claim.peerToken,
			To:                     claim.row.ToNumber,
			From:                   claim.row.FromNumber,
		}
	}
	if request.StandbyID != "" {
		session.Standby = "unavailable"
		if a.softphoneStandbys.promote(standby, session.SessionToken) {
			session.Standby = "promoted"
		}
	}
	// Other browsers' ring-time connections for this call are no longer needed.
	a.softphoneStandbys.endCall(callID, standby)
	writeJSON(w, session)
}

func writePhoneOfferExpired(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": "offer_expired", "error": "call offer expired"})
}

// softphoneReleaseAnswer makes a browser-side setup failure retryable. The
// per-session token prevents another tab from releasing an unrelated claim.
// resetAnswerClaim only touches an unanswered, media-inactive call, so a late
// release can never roll an already connected carrier leg back to pending.
func (a *App) softphoneReleaseAnswer(w http.ResponseWriter, r *http.Request, project, callID string) {
	callID = strings.Trim(callID, "/")
	var body struct {
		SessionToken string `json:"session_token"`
	}
	if callID == "" || strings.Contains(callID, "/") || decodeJSONBody(r, &body) != nil {
		http.Error(w, "invalid release request", http.StatusBadRequest)
		return
	}
	unlock := a.softphones.lockClaim(callID)
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	row, err := a.db().findCall(callID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if row == nil || row.ProjectID != project {
		http.Error(w, "unknown call_id", http.StatusNotFound)
		return
	}
	if p := phoneUserFrom(r); p != nil {
		if !a.phoneCallAllowed(p, row, false) || !a.validPhoneMedia(row, body.SessionToken) {
			http.Error(w, "session not owned", 403)
			return
		}
		body.SessionToken = row.PeerToken
	}
	if phoneUserFrom(r) == nil && a.validPhoneMedia(row, body.SessionToken) {
		body.SessionToken = row.PeerToken
	}
	if row.Status == "answering" && secureEqual(body.SessionToken, row.PeerToken) {
		// Wait for the existing command's outcome, with the socket claim lock free.
		unlock()
		unlock = nil
		if err := a.waitCarrierCommand(r.Context(), callID); err != nil {
			http.Error(w, "carrier answer is still pending", http.StatusConflict)
			return
		}
		unlock = a.softphones.lockClaim(callID)
		row, err = a.db().findCall(callID)
		if err != nil || row == nil {
			http.Error(w, "reload answer claim", http.StatusServiceUnavailable)
			return
		}
	}
	if row.Status != "answering" || row.PeerKind != peerKindHuman ||
		row.PeerToken == "" || !secureEqual(body.SessionToken, row.PeerToken) {
		http.Error(w, "answer session is not releasable", http.StatusConflict)
		return
	}
	if err := a.db().resetAnswerClaim(callID, body.SessionToken); err != nil {
		http.Error(w, "release answer: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"status": "pending"})
}

// setRouteAnswerMode lets the panel flip an inbound route between agent
// answering and the browser softphone. Mirrors setRouteTransport's ownership
// checks (sip_routes.go) so the panel cannot retarget another project's route.
func (a *App) setRouteAnswerMode(ctx *sdk.AppCtx, routeID, mode, directive, voice, greeting string) (*routeRow, error) {
	if routeID == "" {
		return nil, errors.New("route_id required")
	}
	route, err := a.db().findRoute(routeID)
	if err != nil {
		return nil, fmt.Errorf("load route: %w", err)
	}
	if route == nil {
		return nil, errors.New("unknown route_id")
	}
	if route.ProjectID != currentProject(ctx) {
		return nil, errors.New("route belongs to another project")
	}
	normalizedMode, normalizedDirective, normalizedVoice, normalizedGreeting, err :=
		normalizeRouteAnswerConfig(mode, directive, voice, greeting)
	if err != nil {
		return nil, err
	}
	if err := requireRouteAgentFor(normalizedMode, route.AgentID); err != nil {
		return nil, err
	}
	if err := a.db().updateRouteAnswerMode(routeID, normalizedMode, normalizedDirective, normalizedVoice, normalizedGreeting); err != nil {
		return nil, fmt.Errorf("persist answer mode: %w", err)
	}
	route.AnswerMode = normalizedMode
	route.AutoDirective = normalizedDirective
	route.AutoVoice = normalizedVoice
	route.AutoGreeting = normalizedGreeting
	return route, nil
}

func decodeJSONBody(r *http.Request, out any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(out); err != nil {
		return errors.New("invalid JSON body: " + err.Error())
	}
	return nil
}

// ─── outbound placement ────────────────────────────────────────────

// placeHumanCall is the softphone twin of toolPlaceCall. It shares the carrier
// placement path (placeOutboundLeg) and differs only in what sits on the far
// side of the bridge: a loopback softphone hub instead of a spawned realtime
// thread. No agent id is involved, because no thread is spawned.
func (a *App) placeHumanCall(ctx *sdk.AppCtx, projectID, to, requestedFrom string, timeoutSec int, recordingOverride *bool, keys ...string) (*softphoneSession, error) {
	return a.placeHumanCallForUser(ctx, nil, projectID, to, requestedFrom, timeoutSec, recordingOverride, keys...)
}

// outboundCallOptions carries optional per-call behaviour for human calls.
type outboundCallOptions struct {
	MachineDetection       string
	MachineDetectionAction string
}

func (a *App) placeHumanCallForUser(ctx *sdk.AppCtx, principal *phonePrincipal, projectID, to, requestedFrom string, timeoutSec int, recordingOverride *bool, keys ...string) (*softphoneSession, error) {
	return a.placeHumanCallForUserWithOptions(ctx, principal, projectID, to, requestedFrom, timeoutSec, recordingOverride, outboundCallOptions{}, keys...)
}

func (a *App) placeHumanCallForUserWithOptions(ctx *sdk.AppCtx, principal *phonePrincipal, projectID, to, requestedFrom string, timeoutSec int, recordingOverride *bool, options outboundCallOptions, keys ...string) (*softphoneSession, error) {
	// Carriers dial this app's public wss:// media endpoint (publicWSStreamURL),
	// so an unreachable public URL must fail here rather than after the callee's
	// phone has already rung. Mirrors the check toolPlaceCall makes.
	if err := a.validatePublicEndpoint(); err != nil {
		return nil, err
	}
	key := ""
	if len(keys) > 0 {
		key = strings.TrimSpace(keys[0])
	}
	if len(key) > 128 {
		return nil, errors.New("idempotency_key must be at most 128 characters")
	}
	if key != "" {
		existing, err := a.db().findOutboundByIdempotency(0, projectID, key)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			if existing.ToNumber != to || (requestedFrom != "" && existing.FromNumber != requestedFrom) {
				return nil, errors.New("idempotency key was used for a different call")
			}
			if busy := phoneBusyFromCall(existing); busy != nil {
				return nil, busy
			}
			return &softphoneSession{CallID: existing.ID, MediaURL: a.softphoneMediaURL(existing.ID, existing.PeerToken), To: existing.ToNumber, From: existing.FromNumber}, nil
		}
	}
	if err := a.checkDialTarget(projectID, to); err != nil {
		return nil, err
	}
	bound, creds, from, err := a.resolveCarrierBinding(ctx, projectID, requestedFrom)
	if err != nil {
		return nil, err
	}
	carrier, err := a.carrierFor(bound, creds.Slug, creds.Fields)
	if err != nil {
		return nil, err
	}
	recordingPolicy, err := a.db().recordingSettings(projectID)
	if err != nil {
		return nil, errors.New("load recording settings: " + err.Error())
	}
	recordingMode := recordingPolicy.DefaultMode
	if recordingOverride != nil {
		recordingMode = recordingModeOff
		if *recordingOverride {
			recordingMode = recordingModeAlways
		}
	}
	machineDetection, machineDetectionAction, err := a.resolveMachineDetection(ctx, projectID, carrier.Slug(), options.MachineDetection, options.MachineDetectionAction)
	if err != nil {
		return nil, err
	}
	if creds.Fields["outbound_transport"] == inboundTransportSIPDirect && machineDetection != machineDetectionOff {
		return nil, errors.New("direct SIP does not support provider answering machine detection")
	}

	if timeoutSec == 0 {
		timeoutSec = a.outboundTimeoutDefault(projectID, 60)
	}
	if timeoutSec < 5 || timeoutSec > 120 {
		return nil, errors.New("timeout_sec must be between 5 and 120 seconds")
	}

	now := time.Now().UTC()
	callID := newPhoneCallID()
	peerToken := newSecret()
	// calls.thread_id is unique even for human calls that never spawn a
	// realtime thread. A stable synthetic id prevents a legacy empty-id row
	// (or any earlier browser call) from blocking every later outbound call.
	row := callRow{
		ID:                  callID,
		ThreadID:            "human-" + callID,
		Direction:           "outbound",
		AgentID:             0,
		CarrierSlug:         carrier.Slug(),
		CarrierConnectionID: bound.ConnectionID,
		CallbackSecret:      newSecret(),
		ToNumber:            to,
		FromNumber:          from,
		IngressPath:         "outbound",
		Directive:           "",
		Voice:               "",
		Status:              "initiated",
		PlacedAt:            now.Format(time.RFC3339),
		ProjectID:           projectID,
		StateExpiresAt:      now.Add(time.Duration(timeoutSec) * time.Second).Format(time.RFC3339),
		IdempotencyKey:      key,

		RecordingMode:          recordingMode,
		RecordingChannels:      recordingPolicy.Channels,
		RecordingStorageMode:   recordingPolicy.StorageMode,
		RecordingRetentionDays: recordingPolicy.RetentionDays,
		PeerKind:               peerKindHuman,
		PeerToken:              peerToken,
		MachineDetection:       machineDetection,
		MachineDetectionAction: machineDetectionAction,
	}
	row.ApplicationUser = principal
	row.AudioBridgeURL = a.peerLoopbackURL(&row)

	if err := a.placeOutboundLeg(ctx, carrier, &row, timeoutSec, 0, nil); err != nil {
		return nil, err
	}
	return &softphoneSession{
		CallID:   callID,
		MediaURL: a.softphoneMediaURL(callID, peerToken),
		To:       to,
		From:     from,
	}, nil
}

// softphoneStatusEvent is the call.status text frame pushed over the media
// socket so a softphone learns progress without polling.
func softphoneStatusEvent(row callRow) []byte {
	payload := map[string]any{
		"type":            "call.status",
		"call_id":         row.ID,
		"direction":       row.Direction,
		"status":          row.Status,
		"hold_state":      row.HoldState,
		"recording_state": effectiveRecordingControlState(row),
		"control_error":   row.ControlError,
		"termination":     terminationPublic(row),
	}
	addOptionalString(payload, "answered_at", row.AnsweredAt)
	addOptionalString(payload, "ended_at", row.EndedAt)
	addOptionalString(payload, "answered_by", row.AnsweredBy)
	encoded, _ := json.Marshal(payload)
	return encoded
}

// pushSoftphoneStatus writes call.status to the browser leg when one is
// attached. A missing or wedged browser is not an error for the call.
func (a *App) pushSoftphoneStatus(row *callRow) {
	if row == nil {
		return
	}
	hub := a.softphones.lookup(row.ID)
	if hub == nil {
		return
	}
	if w := hub.readyBrowserWriter(); w != nil {
		_ = w.Write(ws.OpText, softphoneStatusEvent(*row))
	}
}
