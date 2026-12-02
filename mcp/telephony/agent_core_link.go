package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// A renderer connection is independent of the carrier session. Complete WebSocket
// messages cross this local boundary; a partially written upstream message is
// never replayed onto another connection. Human/external bridges bypass it.
const agentCoreRecoveryLimit = 3
const agentCoreRecoveryExhausted = "Core connection recovery exhausted"
const agentCoreStableWindow = 30 * time.Second
const agentCoreInputMaxAge = 250 * time.Millisecond

// Receipts bound for Core share one ordered queue. Progress for a playback is
// coalesced in place (a later audio_end_ms supersedes an earlier one), so carrier
// mark bursts cannot fill it. Ready, cleared, overflow and speech events are never
// dropped; the link fails only when they cannot be queued within the wait bound.
const agentCoreControlLimit = 16
const agentCoreProgressLimit = 16
const agentCoreControlWait = time.Second

type agentCoreLinkSnapshot struct {
	Reconnects         int                  `json:"reconnects"`
	AmbiguousInputMS   int64                `json:"ambiguous_input_ms"`
	InputDiscardedMS   int64                `json:"input_discarded_ms"`
	LastCause          string               `json:"last_cause,omitempty"`
	OutputOmittedMS    int64                `json:"output_omitted_ms"`
	MaxOutputStagingMS float64              `json:"max_output_staging_ms"`
	MaxRecoveryMS      float64              `json:"max_recovery_ms"`
	Recovering         bool                 `json:"recovering"`
	Events             []agentCoreLinkEvent `json:"events,omitempty"`
}
type agentCoreLinkEvent struct {
	At     string `json:"at"`
	Kind   string `json:"kind"`
	Code   int    `json:"close_code,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func (l *agentCoreLink) event(kind string, code int, reasons ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	reason := ""
	if len(reasons) > 0 {
		reason = limitDiagnosticText(reasons[0], 512)
	}
	l.stats.Events = append(l.stats.Events, agentCoreLinkEvent{At: ringTime(time.Now()), Kind: kind, Code: code, Reason: reason})
	if len(l.stats.Events) > 12 {
		l.stats.Events = append([]agentCoreLinkEvent(nil), l.stats.Events[len(l.stats.Events)-12:]...)
	}
}

type agentLinkMessage struct {
	op          ws.OpCode
	data        []byte
	at          time.Time
	coalesce    bool
	progress    agentPlaybackKey
	progressEnd int
}
type agentCoreLinkOptions struct {
	byteRate      int
	rejects       func(realtimeBridgeControl) bool
	discarded     func(realtimeBridgeControl, int) []byte
	maxBatchBytes int64
	// The bridge sends playback.ready right before it starts reading Core's
	// output (bridges whose session has receipt evidence).
	bridgeSendsReady bool
}
type agentCoreLink struct {
	byteRate       int
	maxOutputBytes int64
	maxBatchBytes  int64
	net.Conn
	ctx            context.Context
	cancel         context.CancelFunc
	peer           net.Conn
	mu             sync.Mutex
	stats          agentCoreLinkSnapshot
	ready          []byte
	speechKnown    bool
	speech         bool
	audio          chan agentLinkMessage
	controlMu      sync.Mutex
	controlQueue   []agentLinkMessage
	controlReady   chan struct{}
	interrupt      func(realtimeBridgeControl)
	recovering     atomic.Bool
	connected      atomic.Bool
	outputFrames   atomic.Uint64
	epoch          atomic.Uint64
	outputBytes    atomic.Int64
	output         chan agentRelayOutput
	outputControl  chan agentRelayOutput
	outputProgress chan struct{}
	rejects        func(realtimeBridgeControl) bool
	discarded      func(realtimeBridgeControl, int) []byte
	// Why the link ends, sent to Core in its Close frame. The bridge's own
	// Close wins; localClosed is closed when it has arrived.
	closeMu        sync.Mutex
	closeSet       bool
	closeCode      ws.StatusCode
	closeReason    string
	localClosed    chan struct{}
	localCloseOnce sync.Once
	parent         context.Context
	// Closed once the bridge reads Core's output (its playback.ready).
	bridgeReading     chan struct{}
	bridgeReadingOnce sync.Once
}

// endWith records why the link ends unless a reason is already known.
func (l *agentCoreLink) endWith(code ws.StatusCode, reason string) {
	l.closeMu.Lock()
	defer l.closeMu.Unlock()
	if !l.closeSet {
		l.closeSet, l.closeCode, l.closeReason = true, code, reason
	}
}

// bridgeClosed records the Close the bridge sent, so Core receives its
// code and reason.
func (l *agentCoreLink) bridgeClosed(code ws.StatusCode, reason string) {
	if code == ws.StatusNoStatusRcvd {
		code = ws.StatusNormalClosure
	}
	l.endWith(code, reason)
	l.localCloseOnce.Do(func() { close(l.localClosed) })
}

// closeStatus is the Close frame Core receives. A call that ended without
// the bridge saying why is a normal end; a link that failed on its own is not.
func (l *agentCoreLink) closeStatus() (ws.StatusCode, string) {
	l.closeMu.Lock()
	defer l.closeMu.Unlock()
	if l.closeSet {
		return l.closeCode, l.closeReason
	}
	if l.parent.Err() != nil {
		return ws.StatusNormalClosure, "call ended"
	}
	return ws.StatusInternalServerError, "telephony Core link failed"
}

// closeRemote ends a Core connection with a Close frame, so Core records why
// the audio stopped instead of a transport error, and waits for Core's reply
// up to the forced close timeout. ended carries the connection's reader result.
func (l *agentCoreLink) closeRemote(writer *agentRelayWriter, ended <-chan error) {
	code, reason := l.closeStatus()
	if writer.writeClose(code, reason, websocketForcedCloseTimeout) != nil {
		return
	}
	timer := time.NewTimer(websocketForcedCloseTimeout)
	defer timer.Stop()
	select {
	case <-ended:
	case <-timer.C:
	}
}

func (l *agentCoreLink) snapshot() agentCoreLinkSnapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	v := l.stats
	v.Recovering = l.recovering.Load()
	v.Events = append([]agentCoreLinkEvent(nil), l.stats.Events...)
	return v
}
func (l *agentCoreLink) Close() error {
	l.endWith(ws.StatusGoingAway, "telephony bridge closed")
	l.cancel()
	_ = l.peer.Close()
	return l.Conn.Close()
}
func (l *agentCoreLink) discard(m agentLinkMessage) {
	if m.op == ws.OpBinary {
		l.mu.Lock()
		l.stats.InputDiscardedMS += int64(len(m.data)) * 1000 / int64(l.mediaRate())
		l.mu.Unlock()
	}
}

// queueControl never blocks. It reports false only when non-coalescible receipts
// already fill the queue.
func (l *agentCoreLink) queueControl(m agentLinkMessage) bool {
	l.controlMu.Lock()
	queued := true
	if m.coalesce {
		progress, oldest := 0, -1
		for i := range l.controlQueue {
			q := &l.controlQueue[i]
			if !q.coalesce {
				continue
			}
			if q.progress == m.progress {
				// Keep the earlier queue position so ordering versus clears holds.
				if m.progressEnd >= q.progressEnd {
					q.data, q.at, q.progressEnd = m.data, m.at, m.progressEnd
				}
				l.controlMu.Unlock()
				return true
			}
			if oldest < 0 {
				oldest = i
			}
			progress++
		}
		if progress >= agentCoreProgressLimit {
			l.controlQueue = append(l.controlQueue[:oldest], l.controlQueue[oldest+1:]...)
		}
		l.controlQueue = append(l.controlQueue, m)
	} else {
		pending := 0
		for i := range l.controlQueue {
			if !l.controlQueue[i].coalesce {
				pending++
			}
		}
		if queued = pending < agentCoreControlLimit; queued {
			l.controlQueue = append(l.controlQueue, m)
		}
	}
	l.controlMu.Unlock()
	if queued {
		select {
		case l.controlReady <- struct{}{}:
		default:
		}
	}
	return queued
}

// sendControl waits a bounded time for queue space; it never drops the message.
func (l *agentCoreLink) sendControl(m agentLinkMessage) error {
	if l.queueControl(m) {
		return nil
	}
	timer := time.NewTimer(agentCoreControlWait)
	defer timer.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return l.ctx.Err()
		case <-timer.C:
			return errors.New("Core control queue exhausted")
		case <-tick.C:
			if l.queueControl(m) {
				return nil
			}
		}
	}
}

// sendReceipt queues a locally generated receipt for Core.
func (l *agentCoreLink) sendReceipt(raw []byte) {
	if l == nil || len(raw) == 0 {
		return
	}
	if err := l.sendControl(agentLinkMessage{op: ws.OpText, data: raw, at: time.Now()}); err != nil && l.ctx.Err() == nil {
		l.event("core_control_exhausted", 0)
		l.endWith(ws.StatusInternalServerError, "telephony control queue exhausted")
		l.cancel()
	}
}

func (l *agentCoreLink) popControl() (agentLinkMessage, bool) {
	l.controlMu.Lock()
	defer l.controlMu.Unlock()
	if len(l.controlQueue) == 0 {
		return agentLinkMessage{}, false
	}
	m := l.controlQueue[0]
	n := copy(l.controlQueue, l.controlQueue[1:])
	l.controlQueue[n] = agentLinkMessage{}
	l.controlQueue = l.controlQueue[:n]
	return m, true
}

type agentLocalRelayError struct{ error }

func retryAgentCore(err error) bool {
	var local agentLocalRelayError
	if errors.As(err, &local) {
		return false
	}
	if err == nil {
		return false
	}
	var closed wsutil.ClosedError
	if errors.As(err, &closed) {
		return closed.Code == 1011 || closed.Code == 1001 || closed.Code == 1006
	}
	var netErr net.Error
	return errors.Is(err, io.ErrClosedPipe) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &netErr)
}

func (a *App) resilientAgentBridge(ctx context.Context, row *callRow, conn net.Conn, response *http.Response, session *agentAudioSession) net.Conn {
	if session == nil || !session.continuous() || !session.capabilities.Continuous || session.capabilities.Version != 1 || row.PeerKind != peerKindRealtime {
		return conn
	}
	dial := func(ctx context.Context) (net.Conn, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		current, err := a.db().findCall(row.ID)
		if err != nil || current == nil || isTerminalStatus(current.Status) || current.ProjectID != row.ProjectID || current.AgentID != row.AgentID || current.ThreadID != row.ThreadID || current.PeerKind != peerKindRealtime {
			return nil, errors.New("call no longer active")
		}
		// Renew only Core's single-use token, never the carrier stream or call.
		if globalCtx == nil || globalCtx.PlatformAPI() == nil {
			return nil, errors.New("app context unavailable")
		}
		renewed, err := globalCtx.WithProject(row.ProjectID).PlatformAPI().RenewRealtimeAudioBridge(current.AgentID, current.ThreadID)
		if err == nil && (renewed == nil || renewed.AudioBridgeURL == "") {
			err = errors.New("Core renewal returned no URL")
		}
		address := ""
		if err == nil {
			address = agentBridgeURL(renewed.AudioBridgeURL, current)
		}
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if fresh, e := a.db().findCall(row.ID); e != nil || fresh == nil || isTerminalStatus(fresh.Status) {
			return nil, errors.New("call ended during Core renewal")
		}
		res, err := a.db().db.Exec(`UPDATE calls SET audio_bridge_url=? WHERE id=? AND project_id=? AND agent_id=? AND thread_id=? AND peer_kind=? AND status NOT IN ('completed','failed','no-answer','busy','canceled')`, renewed.AudioBridgeURL, row.ID, row.ProjectID, row.AgentID, row.ThreadID, peerKindRealtime)
		if err != nil {
			return nil, err
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return nil, errors.New("call ownership changed during Core renewal")
		}
		d, headers := a.agentBridgeDialer(current)
		next, buffered, _, err := d.Dial(ctx, address)
		if err != nil {
			return nil, err
		}
		if headers.Header.Get(agentAudioHeader) == "" {
			_ = next.Close()
			return nil, errors.New("renewed Core renderer contract unavailable")
		}
		var caps agentAudioCapabilities
		if json.Unmarshal([]byte(headers.Header.Get(agentAudioHeader)), &caps) != nil || caps != session.capabilities {
			_ = next.Close()
			return nil, errors.New("renewed Core renderer contract changed")
		}
		if buffered != nil {
			next = hijackedConn{Conn: next, reader: buffered}
		}
		return next, nil
	}
	interrupt := func(c realtimeBridgeControl) {
		if c.Type == "interrupt" {
			session.expectClear(c)
		}
		session.cancel(c.ItemID, c.Generation)
	}
	l := newAgentCoreLink(ctx, conn, dial, interrupt, agentCoreLinkOptions{rejects: func(c realtimeBridgeControl) bool { return session.rejects(c.ItemID, c.Generation) }, discarded: session.linkDiscarded, byteRate: session.byteRate(), maxBatchBytes: int64(session.profile.BacklogMS) * int64(session.byteRate()) / 1000, bridgeSendsReady: session.capabilities.ReceiptEvidence})
	session.mu.Lock()
	session.link = l
	session.mu.Unlock()
	return l
}

func newAgentCoreLink(parent context.Context, initial net.Conn, dial func(context.Context) (net.Conn, error), interrupt func(realtimeBridgeControl), options ...agentCoreLinkOptions) *agentCoreLink {
	client, peer := net.Pipe()
	// The call's end does not cut Core off: the link sends Core a Close frame
	// first (closeRemote), naming the reason the bridge gave when it has one.
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	l := &agentCoreLink{Conn: client, peer: peer, ctx: ctx, cancel: cancel, audio: make(chan agentLinkMessage, 12), controlReady: make(chan struct{}, 1), interrupt: interrupt, localClosed: make(chan struct{}), parent: parent}
	l.output = make(chan agentRelayOutput, 64)
	l.outputControl = make(chan agentRelayOutput, 16)
	l.outputProgress = make(chan struct{}, 1)
	l.bridgeReading = make(chan struct{})
	l.maxBatchBytes = 48000
	if len(options) == 0 || !options[0].bridgeSendsReady {
		l.markBridgeReading()
	}
	if len(options) > 0 {
		l.byteRate = options[0].byteRate
		l.rejects = options[0].rejects
		l.discarded = options[0].discarded
		if options[0].maxBatchBytes > 0 {
			l.maxBatchBytes = options[0].maxBatchBytes
		}
	}
	l.maxOutputBytes = int64(l.mediaRate()/2) + l.maxBatchBytes
	l.epoch.Store(1)
	l.connected.Store(true)
	local := &agentRelayWriter{conn: peer, state: ws.StateServerSide, timeout: agentOutputDeliveryTimeout, onPeerClose: l.bridgeClosed}
	go l.deliverOutput(local)
	go func() {
		select {
		case <-parent.Done():
		case <-ctx.Done():
			return
		}
		// The bridge closes its side as the call ends; wait briefly for that
		// Close, which says why, before ending the link without it.
		timer := time.NewTimer(websocketForcedCloseTimeout)
		defer timer.Stop()
		select {
		case <-l.localClosed:
		case <-ctx.Done():
		case <-timer.C:
		}
		cancel()
	}()
	go func() {
		<-ctx.Done()
		_ = peer.Close()
		// closeRemote ends the connection with a Close frame; this only bounds
		// a Core connection that never answers it.
		time.AfterFunc(2*websocketForcedCloseTimeout, func() { _ = initial.Close() })
	}()
	go func() {
		defer cancel()
		for {
			raw, op, err := readAgentRelayData(peer, ws.StateServerSide, local)
			if err != nil {
				return
			}
			m := agentLinkMessage{op: op, data: raw, at: time.Now()}
			if op == ws.OpText {
				c, ok := parseRealtimeBridgeControl(raw)
				if ok && (c.Type == "input.speech_started" || c.Type == "input.speech_stopped") {
					l.mu.Lock()
					l.speechKnown = true
					l.speech = c.Type == "input.speech_started"
					l.mu.Unlock()
				}
				if ok && c.Type == "playback.ready" {
					l.mu.Lock()
					l.ready = append(l.ready[:0], raw...)
					l.mu.Unlock()
					l.markBridgeReading()
				}

				if !l.connected.Load() && ok && c.Type != "playback.overflow" {
					continue
				}
				if ok && c.Type == "playback.progress" && c.ItemID != "" {
					m.coalesce, m.progress, m.progressEnd = true, agentPlaybackKey{c.Generation, c.ItemID}, c.AudioEndMS
				}
				if err := l.sendControl(m); err != nil {
					if ctx.Err() == nil {
						l.event("core_control_exhausted", 0)
						l.endWith(ws.StatusInternalServerError, "telephony control queue exhausted")
					}
					cancel()
					return
				}
			} else if op == ws.OpBinary {
				// Never allow a catch-up backlog or unbounded memory during recovery.
				if len(raw) > l.mediaRate()*120/1000 || l.mediaRate() == 48000 && len(raw)%2 != 0 {
					l.endWith(ws.StatusInternalServerError, "invalid telephony audio frame")
					cancel()
					return
				}
				for offset := 0; offset < len(raw); offset += l.mediaRate() / 50 {
					part := m
					part.data = raw[offset:min(offset+l.mediaRate()/50, len(raw))]
					select {
					case l.audio <- part:
					default:
						select {
						case old := <-l.audio:
							l.discard(old)
						default:
						}
						select {
						case l.audio <- part:
						case <-ctx.Done():
							return
						}
					}
				}
			}
		}
	}()
	go func() {
		defer cancel()
		defer peer.Close()
		remote := initial
		for attempt := 0; ; {
			connectedAt, outputBefore := time.Now(), l.outputFrames.Load()
			err := l.relay(remote, local)
			if time.Since(connectedAt) >= agentCoreStableWindow && l.outputFrames.Load() > outputBefore {
				attempt = 0
			}
			_ = remote.Close()
			if ctx.Err() != nil {
				return
			}
			if !retryAgentCore(err) || attempt >= agentCoreRecoveryLimit {
				code, reason := websocketCloseDetails(err)
				var closed wsutil.ClosedError
				if errors.As(err, &closed) && closed.Code != 1006 && closed.Code != ws.StatusNoStatusRcvd {
					code, reason = closed.Code, closed.Reason
				}
				if retryAgentCore(err) && attempt >= agentCoreRecoveryLimit {
					code, reason = 1011, agentCoreRecoveryExhausted
				}
				l.drainOutput()
				_ = local.Write(ws.OpClose, ws.NewCloseFrameBody(code, reason))
				return
			}
			var closed wsutil.ClosedError
			code := 0
			if errors.As(err, &closed) {
				code = int(closed.Code)
			}
			l.event("core_transport_lost", code, transportEvidenceError(err))
			started := time.Now()
			l.mu.Lock()
			l.recovering.Store(true)
			l.connected.Store(false)
			l.stats.LastCause = transportEvidenceError(err)
			l.mu.Unlock()
			var next net.Conn
			for attempt < agentCoreRecoveryLimit && ctx.Err() == nil {
				attempt++
				timer := time.NewTimer(time.Duration(attempt) * 100 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				next, err = dial(ctx)
				if err == nil {
					break
				}
			}
			if err != nil || next == nil {
				l.drainOutput()
				_ = local.Write(ws.OpClose, ws.NewCloseFrameBody(1011, agentCoreRecoveryExhausted))
				return
			}
			// Old audio/receipts belong to the disconnected bridge. Explicitly count
			// omitted input instead of bursting it at Core or replaying old receipts.
			for {
				select {
				case m := <-l.audio:
					l.discard(m)
				default:
					goto audioDrained
				}
			}
		audioDrained:

			var pendingOverflow []agentLinkMessage
			l.controlMu.Lock()
			for _, m := range l.controlQueue {
				c, ok := parseRealtimeBridgeControl(m.data)
				if ok && c.Type == "playback.overflow" {
					pendingOverflow = append(pendingOverflow, m)
				}
			}
			clear(l.controlQueue)
			l.controlQueue = l.controlQueue[:0]
			l.controlMu.Unlock()

			l.mu.Lock()
			ready := append([]byte(nil), l.ready...)
			speechKnown, speech := l.speechKnown, l.speech
			l.stats.Reconnects++
			l.stats.MaxRecoveryMS = max(l.stats.MaxRecoveryMS, float64(time.Since(started))/float64(time.Millisecond))
			l.mu.Unlock()
			if len(ready) > 0 {
				w := &agentRelayWriter{conn: next, state: ws.StateClientSide}
				err = w.Write(ws.OpText, ready)

				for _, m := range pendingOverflow {
					if err == nil {
						err = w.Write(m.op, m.data)
					}
				}
				if err == nil && speechKnown {
					kind := "input.speech_stopped"
					if speech {
						kind = "input.speech_started"
					}
					raw, _ := json.Marshal(map[string]string{"type": kind})
					err = w.Write(ws.OpText, raw)
				}
				if err != nil {
					_ = next.Close()
					return
				}
			}
			l.event("core_connection_renewed", 0)
			l.epoch.Add(1)
			l.connected.Store(true)
			remote = next
		}
	}()
	return l
}

func (l *agentCoreLink) relay(remote net.Conn, local *agentRelayWriter) error {
	writer := &agentRelayWriter{conn: remote, state: ws.StateClientSide}
	ended := make(chan error, 1)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		var metadata []byte
		for {
			raw, op, err := readAgentRelayData(remote, ws.StateClientSide, writer)
			if err != nil {
				ended <- err
				return
			}
			if op == ws.OpText {
				c, ok := parseRealtimeBridgeControl(raw)
				if ok && c.Type == "interrupt" && l.interrupt != nil {
					l.interrupt(c)
				}
				if ok && c.Type == "audio.frame" {
					metadata = raw
					continue
				}
			}
			frame := realtimeBridgeControl{}
			if op == ws.OpBinary && len(metadata) > 0 {
				frame, _ = parseRealtimeBridgeControl(metadata)
			}
			output := agentRelayOutput{control: frame, message: agentLinkMessage{op: op, data: raw}, epoch: l.epoch.Load()}
			if op == ws.OpBinary {
				output.metadata = metadata
				metadata = nil
			}
			if err = l.enqueueOutput(output); err != nil {
				ended <- agentLocalRelayError{err}
				return
			}
		}
	}()
	defer func() { _ = remote.Close(); <-readerDone }()
	for {
		select {
		case <-l.ctx.Done():
			l.closeRemote(writer, ended)
			return l.ctx.Err()
		case err := <-ended:
			return err
		default:
		}
		m, ok := l.popControl()
		if !ok {
			select {
			case <-l.ctx.Done():
				l.closeRemote(writer, ended)
				return l.ctx.Err()
			case err := <-ended:
				return err
			case <-l.controlReady:
				continue
			case m = <-l.audio:
			}
		}
		if m.op == ws.OpBinary && time.Since(m.at) > agentCoreInputMaxAge {
			l.discard(m)
			continue
		}
		if err := writer.Write(m.op, m.data); err != nil {
			if m.op == ws.OpBinary {
				l.mu.Lock()
				l.stats.AmbiguousInputMS += int64(len(m.data)) * 1000 / int64(l.mediaRate())
				l.mu.Unlock()
			}

			_ = remote.Close()
			<-readerDone
			select {
			case received := <-ended:
				var closeErr wsutil.ClosedError
				if errors.As(received, &closeErr) {
					return received
				}
			default:
			}
			return err
		}
	}
}
