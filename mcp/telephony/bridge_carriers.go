package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gobwas/ws"
)

const (
	carrierCodecPCMU8  = "pcmu8"
	carrierCodecL16_16 = "l16_16"
	carrierCodecL16_24 = "l16_24"
)

type jsonMediaBridgeConfig struct {
	ContinuousInput  bool
	Provider         string
	PathPrefix       string
	InputCodec       string
	OutputCodec      string
	RequireStreamSID bool
	OutboundShape    string
	PlaybackMarks    bool
}

type carrierMediaFrame struct {
	Event     string          `json:"event"`
	EventType string          `json:"eventType,omitempty"`
	Track     string          `json:"track,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Metadata  *struct {
		CallID   string `json:"callId"`
		StreamID string `json:"streamId"`
		Tracks   []struct {
			Name        string `json:"name"`
			MediaFormat struct {
				Encoding   string `json:"encoding"`
				SampleRate int    `json:"sampleRate"`
			} `json:"mediaFormat"`
		} `json:"tracks"`
	} `json:"metadata,omitempty"`
	StreamSID           string `json:"streamSid,omitempty"`
	StreamID            string `json:"stream_id,omitempty"`
	SequenceNumber      any    `json:"sequenceNumber,omitempty"`
	SequenceNumberSnake any    `json:"sequence_number,omitempty"`
	Start               *struct {
		CallSID       string `json:"callSid,omitempty"`
		CallID        string `json:"callId,omitempty"`
		CallUUID      string `json:"callUuid,omitempty"`
		CallControlID string `json:"call_control_id,omitempty"`
		StreamSID     string `json:"streamSid,omitempty"`
		StreamID      string `json:"streamId,omitempty"`
		MediaFormat   struct {
			Encoding   string `json:"encoding,omitempty"`
			SampleRate int    `json:"sample_rate,omitempty"`
			Channels   int    `json:"channels,omitempty"`
		} `json:"media_format,omitempty"`
	} `json:"start,omitempty"`
	Media *struct {
		Payload   string `json:"payload"`
		Timestamp any    `json:"timestamp,omitempty"`
		Chunk     any    `json:"chunk,omitempty"`
	} `json:"media,omitempty"`
	DTMF *struct {
		Digit string `json:"digit"`
	} `json:"dtmf,omitempty"`
	Mark *struct {
		Name string `json:"name"`
	} `json:"mark,omitempty"`
	Error any `json:"error,omitempty"`
}

func (a *App) handleSignalWireMediaStream(w http.ResponseWriter, r *http.Request) {
	a.handleJSONMediaStream(w, r, jsonMediaBridgeConfig{
		Provider:         "signalwire",
		PathPrefix:       "/media/signalwire/",
		InputCodec:       carrierCodecL16_24,
		OutputCodec:      carrierCodecL16_24,
		RequireStreamSID: true,
		OutboundShape:    "signalwire",
	})
}

func (a *App) handleTelnyxMediaStream(w http.ResponseWriter, r *http.Request) {
	profile := mediaProfileForCarrier("telnyx")
	a.handleJSONMediaStream(w, r, jsonMediaBridgeConfig{
		ContinuousInput: true, Provider: "telnyx", PathPrefix: "/media/telnyx/", InputCodec: profile.Codec, OutputCodec: profile.Codec,
		RequireStreamSID: true, OutboundShape: "telnyx", PlaybackMarks: true,
	})
}

func (a *App) handlePlivoMediaStream(w http.ResponseWriter, r *http.Request) {
	a.handleJSONMediaStream(w, r, jsonMediaBridgeConfig{
		Provider: "plivo", PathPrefix: "/media/plivo/", InputCodec: carrierCodecPCMU8, OutputCodec: carrierCodecPCMU8,
		RequireStreamSID: true, OutboundShape: "plivo",
	})
}

func (a *App) handleBandwidthMediaStream(w http.ResponseWriter, r *http.Request) {
	a.handleJSONMediaStream(w, r, jsonMediaBridgeConfig{
		Provider: "bandwidth", PathPrefix: "/media/bandwidth/",
		InputCodec: carrierCodecPCMU8, OutputCodec: carrierCodecPCMU8,
		RequireStreamSID: true, OutboundShape: "bandwidth",
	})
}

func (a *App) handleJSONMediaStream(w http.ResponseWriter, r *http.Request, cfg jsonMediaBridgeConfig) {
	callID := callIDFromMediaPath(r.URL.Path, cfg.PathPrefix)
	if callID == "" {
		http.Error(w, "missing call_id", http.StatusBadRequest)
		return
	}
	row, err := a.db().findCall(callID)
	if err != nil || row == nil {
		http.Error(w, "unknown call_id", http.StatusNotFound)
		return
	}
	if err := a.authorizeCallRequest(r, row); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	proxyID := authenticatedCarrierHeaders(w, r, row)
	if row.CarrierSlug != cfg.Provider || row.AudioBridgeURL == "" || row.AudioBridgeURL == "pending" || isTerminalStatus(row.Status) {
		a.recordCarrierHandshakeRejection(row, proxyID, http.StatusGone, "bridge_unavailable")
		http.Error(w, "no audio bridge for this call", http.StatusGone)
		return
	}
	bridge, carrier, carrierReadConn, err := a.claimJSONCarrierStream(w, r, row, cfg, proxyID)
	if carrier != nil && bridge == nil {
		return
	} // Candidate was upgraded and rejected safely.
	claimed := bridge != nil
	if err != nil && !errors.Is(err, errCarrierBridgeBusy) {
		a.recordCarrierHandshakeRejection(row, proxyID, 500, "claim_database_error")
		http.Error(w, "claim media", http.StatusInternalServerError)
		return
	}
	if !claimed {
		a.recordCarrierHandshakeRejection(row, proxyID, http.StatusConflict, "duplicate_connection")
		http.Error(w, "media bridge already active", http.StatusConflict)
		return
	}
	defer bridge.finish()
	bridgeURL, err := a.mediaBridgeURL(row)
	if err != nil {
		bridge.fail(carrierBridgeEvidence{Kind: "bridge_setup_error", Leg: string(mediaCloseLegLocalError), Detail: transportEvidenceError(err)})
		http.Error(w, "audio bridge unavailable", http.StatusBadGateway)
		return
	}

	if carrier == nil {
		carrier, carrierReadConn, err = upgradeBuffered(w, r)
	}
	if err != nil {
		bridge.fail(carrierBridgeEvidence{Kind: "bridge_setup_error", Leg: string(mediaCloseLegCarrier), Detail: transportEvidenceError(err)})
		globalCtx.Logger().Warn("carrier ws upgrade", "provider", cfg.Provider, "err", err, "call", callID)
		return
	}
	if !bridge.bind(carrier) {
		return
	}
	bridge.continuousInput.Store(cfg.ContinuousInput)
	closeState := bridge.closeState
	carrierWriter := newWebSocketWriterPump(carrier, ws.StateServerSide)
	bridge.watch(carrierWriter)
	carrierCloser := newGracefulWebSocket(carrier, carrierWriter)
	defer func() {
		code, reason := closeState.Details()
		carrierCloser.Close(code, reason)
	}()

	coreURL, err := url.Parse(bridgeURL)
	if err != nil {
		closeState.SetLeg(mediaCloseLegLocalError, ws.StatusInternalServerError, "invalid realtime bridge URL")
		bridge.fail(carrierBridgeEvidence{Kind: "bridge_setup_error", Leg: string(mediaCloseLegLocalError), Detail: transportEvidenceError(err)})
		globalCtx.Logger().Warn("parse audio bridge url", "provider", cfg.Provider, "err", err, "url", redactURL(row.AudioBridgeURL))
		return
	}
	dialer, response := a.agentBridgeDialer(row)
	core, buffered, _, err := dialer.Dial(bridge.ctx, coreURL.String())
	if err != nil {
		closeState.SetLeg(mediaCloseLegCore, ws.StatusInternalServerError, "realtime bridge rejected")
		bridge.fail(carrierBridgeEvidence{Kind: "bridge_setup_error", Leg: string(mediaCloseLegCore), Detail: transportEvidenceError(err)})
		globalCtx.Logger().Warn("dial core audio bridge", "provider", cfg.Provider, "err", err, "url", redactURL(coreURL.String()))
		return
	}
	if buffered != nil {
		core = hijackedConn{Conn: core, reader: buffered}
	}
	if !bridge.bind(core) {
		return
	}
	agentSession, err := a.newAgentAudioSession(row, response)
	if err != nil {
		_ = core.Close()
		return
	}
	core = a.resilientAgentBridge(bridge.ctx, row, core, response, agentSession)
	if _, ok := core.(*agentCoreLink); ok {
		bridge.coreManaged.Store(true)
	}
	if !bridge.bind(core) {
		return
	}
	coreWriter := newWebSocketWriterPump(core, ws.StateClientSide)
	agentSession.configureWriter(coreWriter)
	coreWriter.audioRate.Store(int64(agentSession.byteRate()))
	agentSession.configureWriter(carrierWriter)
	bridge.trackWriter(mediaCloseLegCore, coreWriter)
	coreCloser := newGracefulWebSocket(core, coreWriter)
	defer func() {
		code, reason := closeState.Details()
		coreCloser.Close(code, reason)
	}()

	globalCtx.Logger().Info("bridge up", "provider", cfg.Provider, "call", callID, "thread", row.ThreadID)

	ctx, cancel := bridge.ctx, bridge.cancel
	defer cancel()
	go func() {
		select {
		case <-r.Context().Done():
			closeState.SetLeg(mediaCloseLegRequest, ws.StatusGoingAway, "media request context canceled")
			bridge.cancelWithCause("request_context_canceled", mediaCloseLegRequest, 1001, "media request context canceled", "")
		case <-ctx.Done():
		}
	}()
	go func() {
		<-ctx.Done()
		code, reason := closeState.Details()
		carrierCloser.Close(code, reason)
		coreCloser.Close(code, reason)
	}()

	streamSidCh := make(chan string, 1)
	inputResampler := carrierInputResampler(cfg.InputCodec)
	agentInput := newAgentMediaConverter(agentSession, carrierCodecSampleRate(cfg.InputCodec), true)
	agentOutput := newAgentMediaConverter(agentSession, carrierCodecSampleRate(cfg.OutputCodec), false)
	var outputKey agentPlaybackKey
	playback := newTwilioPlaybackTracker()
	tap := a.listeners.openBridge(callID)
	defer a.listeners.closeBridge(callID, tap)
	audioFrontend := newCarrierAudioFrontend(carrierCodecSampleRate(cfg.InputCodec))
	defer a.trackAgentAudio(row.ID, agentSession)()
	agentSession.configureFrontend(audioFrontend)
	inputSequences := &audioSequenceTracker{}
	var humanHub *softphoneHub
	if row.PeerKind == peerKindHuman {
		humanHub = a.softphones.hubFor(callID)
		humanHub.setCarrierForward(coreWriter)
		humanHub.reception.begin(cfg.ContinuousInput)
		bridge.reception.Store(&humanHub.reception)
		defer humanHub.finishCarrierForward(coreWriter)
	}

	readerDone := make(chan struct{})
	defer func() { cancel(); <-readerDone }()
	go func() {
		defer close(readerDone)
		defer cancel()
		bandwidthStarted := false
		for {
			data, op, err := readWebSocketData(carrierReadConn, ws.StateServerSide, carrierWriter, bridge.received)
			if err != nil {
				bridge.socketError(mediaCloseLegCarrier, "read", err)
				code, reason := websocketCloseDetails(err)
				closeState.SetLeg(mediaCloseLegCarrier, code, reason)
				return
			}
			if ctx.Err() != nil {
				return
			}
			if len(data) > maxCarrierFrameBytes {
				bridge.recordLocalCancellation("protocol_rejection", mediaCloseLegCarrier, 1009, "media frame too large", "")
				closeState.SetLeg(mediaCloseLegCarrier, ws.StatusMessageTooBig, cfg.Provider+" media frame too large")
				return
			}
			if op != ws.OpText || len(data) == 0 {
				continue
			}
			readAt, receiptClock := time.Now(), mediaClockMS()
			if humanHub != nil {
				humanHub.timeline.observe("carrier_socket_read", len(data), time.Time{}, "", "", bridge.generation)
			}
			var f carrierMediaFrame
			if err := json.Unmarshal(data, &f); err != nil {
				bridge.recordDecodeError(err)
				continue
			}
			if humanHub != nil {
				humanHub.timeline.observe("carrier_json_decoded", len(data), readAt, "", "", bridge.generation)
			}
			if cfg.Provider == "bandwidth" {
				f.Event = f.EventType
				if f.Event == "media" {
					var payload string
					if f.Track != "inbound" || json.Unmarshal(f.Payload, &payload) != nil || payload == "" {
						continue
					}
					f.Media = &struct {
						Payload   string `json:"payload"`
						Timestamp any    `json:"timestamp,omitempty"`
						Chunk     any    `json:"chunk,omitempty"`
					}{Payload: payload}
				}
			}
			if sequence, ok := frameSequenceNumber(f); ok {
				inputSequences.observe(sequence, "carrier_to_operator")
			}
			switch f.Event {
			case "start":
				if err := validateCarrierStartFormat(cfg, f); err != nil {
					bridge.recordLocalCancellation("format_rejection", mediaCloseLegCarrier, 1003, err.Error(), "")
					closeState.SetLeg(mediaCloseLegCarrier, ws.StatusUnsupportedData, err.Error())
					return
				}
				if providerCallID := frameCallID(f); providerCallID != "" {
					if row.CarrierSID != "" && row.CarrierSID != providerCallID {
						bridge.recordLocalCancellation("protocol_rejection", mediaCloseLegCarrier, 1008, "call ID mismatch", "")
						closeState.SetLeg(mediaCloseLegCarrier, ws.StatusPolicyViolation, cfg.Provider+" call ID mismatch")
						return
					}
					if row.CarrierSID == "" {
						_ = a.db().updateCarrierIdentity(callID, providerCallID, row.CarrierRequestID)
					}
				}
				if sid := frameStreamID(f); sid != "" {
					bridge.setStream(sid)
					if cfg.Provider == "bandwidth" {
						bandwidthStarted = true
					}
					select {
					case streamSidCh <- sid:
					default:
					}
				}
			case "media":
				decodeStarted := time.Now()
				if humanHub != nil {
					humanHub.timeline.observe("carrier_media_read", len(data), time.Time{}, "", "", bridge.generation)
				}
				if cfg.Provider == "bandwidth" && !bandwidthStarted {
					bridge.recordLocalCancellation("protocol_rejection", mediaCloseLegCarrier, 1008, "media_before_verified_start", "")
					closeState.SetLeg(mediaCloseLegCarrier, ws.StatusPolicyViolation, "Bandwidth media arrived before a verified start frame")
					return
				}
				if f.Media == nil || f.Media.Payload == "" {
					continue
				}
				pcm, err := decodeCarrierPCM(f.Media.Payload, cfg.InputCodec)
				if err != nil {
					bridge.arrival.decodeErrors.Add(1)
					continue
				}
				if len(pcm) == 0 {
					continue
				}
				if ctx.Err() != nil {
					return
				}
				bridge.media()
				src := carrierSource{}
				mapped, receipt := 0.0, receiptClock
				if humanHub != nil {
					// These JSON protocols use stream-relative millisecond timestamps.
					// Bandwidth's binary/un-timed protocol retains receipt timing only.
					src = sourceMedia(frameStreamID(f), f.Media.Timestamp, f.Media.Chunk)
					var drop bool
					mapped, drop = humanHub.reception.observe(src, float64(len(pcm))*1000/float64(carrierCodecSampleRate(cfg.InputCodec)), receipt)
					if drop {
						inputResampler = carrierInputResampler(cfg.InputCodec)
						continue
					}
				}
				processed := processCarrierInput(row, audioFrontend, pcm)
				// While a transfer rings the AI hears silence and cannot be barged in on.
				parked := agentSession.isParked()
				observedAt := time.Now()
				agentSession.observeCaller(processed.SpeechActive && !parked, observedAt)
				a.observeAICaller(row, processed.SpeechActive, observedAt.UTC(), bridge.generation)
				localSpeechStarted := !parked && processed.SpeechStarted && playback.hasPendingSpeech()
				if localSpeechStarted {
					audioFrontend.markLocalSignal()
				}
				pcm24 := processed.PCM
				if inputResampler != nil {
					pcm24 = inputResampler.Process(processed.PCM)
				}
				if len(pcm24) == 0 {
					continue
				}
				tap.publishPCM(0, pcm24)
				if humanHub != nil {
					humanHub.timeline.observe("carrier_decoded", len(pcm24)*2, decodeStarted, fmt.Sprint(f.Media.Timestamp), fmt.Sprint(f.Media.Chunk), bridge.generation)
					coreWriter.queueAudio(encodeSourceAudio(pcm16ToBytes(pcm24), src, mapped, receipt, humanHub.reception.snapshot(receipt, false).Epoch), sourceAudioHeaderBytes)
				} else if parked {
					err = coreWriter.Write(ws.OpBinary, agentInput.inputWithPCM24(make([]int16, len(processed.PCM)), make([]int16, len(pcm24)), nil, ""))
				} else {
					err = coreWriter.Write(ws.OpBinary, agentInput.inputWithPCM24(processed.PCM, pcm24, nil, ""))
				}
				if err == nil && localSpeechStarted {
					control, _ := json.Marshal(realtimeBridgeControl{Type: "input.speech_started"})
					err = coreWriter.Write(ws.OpText, control)
				}
				if err != nil {
					bridge.socketError(mediaCloseLegCore, "write", err)
					closeState.SetLeg(mediaCloseLegCore, ws.StatusInternalServerError, "write caller audio to realtime bridge")
					return
				}
				if localSpeechStarted {
					logLocalBargeIn(globalCtx.Logger(), cfg.Provider, callID, processed)
				}
			case "dtmf":
				if f.DTMF != nil && validDTMFDigits(f.DTMF.Digit) {
					a.observeAICaller(row, true, time.Now().UTC(), bridge.generation)
					a.noteLegDigit(callID, f.DTMF.Digit)
				}
			case "mark":
				if f.Mark == nil {
					continue
				}
				progress, ok := playback.acknowledge(f.Mark.Name)
				if !ok {
					continue
				}
				err := agentSession.progress(coreWriter, progress, "carrier_mark")
				if err != nil {
					bridge.socketError(mediaCloseLegCore, "write", err)
					closeState.SetLeg(mediaCloseLegCore, ws.StatusInternalServerError, "write playback progress to realtime bridge")
					return
				}
			case "stop":
				bridge.recordLocalCancellation("provider_stop", mediaCloseLegCarrier, 1000, "provider media stopped", "")
				closeState.SetLeg(mediaCloseLegCarrier, ws.StatusNormalClosure, cfg.Provider+" call media ended normally")
				return
			case "error":
				e := carrierFrameError(cfg.Provider, f)
				bridge.fail(e)
				return
			}
		}
	}()

	streamSID := ""
	if cfg.RequireStreamSID {
		select {
		case streamSID = <-streamSidCh:
		case <-ctx.Done():
			return
		}
	}
	sampleRate := carrierCodecSampleRate(cfg.OutputCodec)
	packetizer := newCarrierAudioPacketizer(sampleRate)
	maxQueuedMS := 0
	droppedStaleMS := 0
	pacerPolicy := agentSession.policy()
	pacerPolicy.onSent = func(silent bool) {
		if !silent {
			a.observeAIOutput(row, time.Now().UTC(), bridge.generation)
		}
	}
	pacerMode := "buffered"
	if row.PeerKind == peerKindHuman || row.PeerKind == peerKindExternal {
		pacerPolicy = liveHumanCarrierPacerPolicy()
		pacerMode = "live_human"
	}
	// Outside continuous mode the packetizer keeps a sub-packet remainder for
	// the next frame; share it so the pacer commits it once input goes idle.
	var packetTail *carrierPacketizerTail
	if !agentSession.continuous() {
		packetTail = &carrierPacketizerTail{packetizer: packetizer}
		pacerPolicy.tail = packetTail
	}
	observeSent := tap.jsonOutputObserver(cfg.OutputCodec)
	pacer := newJSONCarrierAudioPacer(ctx, sampleRate, cfg.OutputCodec, cfg.OutboundShape, streamSID, cfg.PlaybackMarks,
		playback, pacerPolicy,
		func(payload []byte) error {
			started := time.Now()
			err := carrierWriter.write(ws.OpText, payload, carrierMediaWriteTimeout(row))
			if err == nil {
				observeSent(payload)
			}
			if humanHub != nil {
				stage := "carrier_send"
				if err != nil {
					stage = "carrier_send_error"
				}
				humanHub.timeline.observe(stage, len(payload), started, "", "", bridge.generation)
			}
			return err
		},
		func(progress twilioPlaybackProgress) error {
			evidence := "estimated"
			if cfg.PlaybackMarks {
				evidence = "carrier_mark"
			}
			return agentSession.progress(coreWriter, progress, evidence)
		},
		func(err error) {
			globalCtx.Logger().Warn("carrier media writer failed", "provider", cfg.Provider, "call", callID, "err", err)
			bridge.socketError(mediaCloseLegCarrier, "write", err)
			closeState.SetLeg(mediaCloseLegCarrier, ws.StatusInternalServerError, cfg.Provider+" media writer failed")
			cancel()
		},
	)
	speechPending := func() bool { return pacer.pendingSpeechSamples.Load() > 0 || playback.hasPendingSpeech() }
	a.bindAIPlayback(row, bridge.generation, speechPending)
	agentSession.setSpeechPending(speechPending)
	if humanHub != nil {
		humanHub.setPacerStats(&pacer.diagnostics)
	}
	defer func() {
		logAudioFrontendDiagnostics(globalCtx.Logger(), audioFrontend, row, cfg.Provider, cfg.InputCodec, maxQueuedMS, droppedStaleMS)
		var preAnswerDroppedMS int64
		sequenceGaps, dropEvents := inputSequences.snapshot()
		carrierGaps := sequenceGaps
		captureGapCount := 0
		dropEvents = append(dropEvents, pacer.dropEvents()...)
		if hub := a.softphones.lookup(callID); hub != nil {
			preAnswerDroppedMS = hub.preAnswerDroppedMS()
			captureGaps, captureDrops := hub.captureDiagnostics()
			sequenceGaps += captureGaps
			captureGapCount = captureGaps
			dropEvents = append(dropEvents, captureDrops...)
		}
		if err := a.db().updateCarrierAudioDiagnostics(callID, carrierAudioDiagnostics{
			AgentAudio: agentSession.snapshot(), OperatorInterrupts: audioFrontend.snapshot().OperatorInterrupts, LocalInterrupts: audioFrontend.snapshot().LocalInterrupts, ProviderCoreInterrupts: audioFrontend.snapshot().ProviderCoreInterrupts,
			InputAudio: audioFrontend.transportSnapshot(),
			Provider:   cfg.Provider, Codec: cfg.OutputCodec, SampleRate: sampleRate,
			SendAheadMS: pacerPolicy.bufferMS, PacerMode: pacerMode, MaxQueuedMS: maxQueuedMS, DroppedStaleMS: max(droppedStaleMS, int(pacer.diagnostics.snapshot().DroppedMS)),
			PreAnswerMicrophoneDroppedMS: preAnswerDroppedMS,
			CarrierSequenceGaps:          carrierGaps, CaptureSequenceGaps: captureGapCount,
			SequenceGaps: sequenceGaps, DropEvents: dropEvents,
		}, bridge.generation); err != nil {
			globalCtx.Logger().Warn("persist carrier audio diagnostics", "provider", cfg.Provider, "call", callID, "err", err)
		}
	}()

	evidence := "estimated"
	if cfg.PlaybackMarks {
		evidence = "carrier_mark"
	}
	if err := agentSession.ready(coreWriter, evidence); err != nil {
		return
	}
	var nextFrame realtimeBridgeControl
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		data, op, err := readWebSocketData(core, ws.StateClientSide, coreWriter, bridge.receivedFor(mediaCloseLegCore))
		if err != nil {
			if a.handleAgentCompletionClose(row, err) {
				closeState.SetLeg(mediaCloseLegCore, ws.StatusNormalClosure, "agent conversation completed")
				return
			}
			bridge.socketError(mediaCloseLegCore, "read", err)
			code, reason := websocketCloseDetails(err)
			closeState.SetLeg(mediaCloseLegCore, code, reason)
			return
		}
		if op == ws.OpText {
			control, ok := parseRealtimeBridgeControl(data)
			if !ok {
				continue
			}
			switch control.Type {
			case "audio.frame":
				nextFrame = control
			case "interrupt":
				a.observeAICaller(row, true, time.Now().UTC(), bridge.generation)
				if matchesAgentPlayback(nextFrame.ItemID, nextFrame.Generation, control) {
					nextFrame = realtimeBridgeControl{}
				}
				interruptSource := audioFrontend.markInterrupt(control.Source)
				agentSession.cancel(control.ItemID, control.Generation)
				if packetTail != nil {
					packetTail.mu.Lock()
				}
				packetizer.cancelPlayback(control)
				if packetTail != nil {
					packetTail.mu.Unlock()
				}
				receipt, err := pacer.cancelPlayback(ctx, control)
				clearedMS := receipt.LocalMS
				if err == nil {
					err = agentSession.cleared(coreWriter, control, receipt)
				}
				if err != nil {
					closeState.SetLeg(mediaCloseLegLocalError, ws.StatusInternalServerError, "clear carrier playback")
					return
				}
				globalCtx.Logger().Info("carrier playback cleared", "provider", cfg.Provider, "call", callID, "source", interruptSource, "queued_ms", clearedMS)
			}
			continue
		}
		if op != ws.OpBinary || len(data) == 0 || agentSession.mediaFormat() == "pcm16" && len(data)%2 != 0 {
			continue
		}
		nextFrame.receivedAt = time.Now()
		if !agentSession.accept(nextFrame) {
			nextFrame = realtimeBridgeControl{}
			continue
		}
		if key := (agentPlaybackKey{nextFrame.Generation, nextFrame.ItemID}); key.Item != "" && key != outputKey {
			agentOutput.reset()
			outputKey = key
		}
		data, sourceAt := carrierMicrophoneSource(row, data)
		if agentSession.continuous() && sourceAt.IsZero() {
			sourceAt = time.Now()
		}
		pcmCarrier := agentOutput.output(data)
		if len(pcmCarrier) == 0 {
			continue
		}
		if packetTail != nil {
			packetTail.mu.Lock()
			packetTail.lastInputAt = time.Now()
		}
		packets := packetizer.addAt(pcmCarrier, agentSession.pcm24Samples(len(data)), nextFrame, sourceAt)
		if agentSession.continuous() {
			packets = append(packets, packetizer.flushPartial()...)
		}
		for i := range packets {
			packets[i].receivedAt = nextFrame.receivedAt
		}
		frame := nextFrame
		nextFrame = realtimeBridgeControl{}
		var queuedMS, droppedMS int
		err = agentSession.withPlaybackPressure(ctx, frame, func() error { var e error; queuedMS, droppedMS, e = pacer.enqueue(ctx, packets); return e })
		if packetTail != nil {
			packetTail.mu.Unlock()
		}
		if errors.Is(err, errCarrierPacerOverflow) {
			err = agentSession.overflow(coreWriter, frame.ItemID, frame.Generation, "carrier_queue_overflow")
			if err != nil {
				bridge.socketError(mediaCloseLegCore, "write", err)
				closeState.SetLeg(mediaCloseLegCore, ws.StatusInternalServerError, "report playback overflow to realtime bridge")
				return
			}
			continue
		}
		if err != nil {
			closeState.SetLeg(mediaCloseLegLocalError, ws.StatusInternalServerError, "queue carrier playback")
			return
		}
		if queuedMS > maxQueuedMS {
			maxQueuedMS = queuedMS
		}
		if droppedMS > droppedStaleMS {
			droppedStaleMS = droppedMS
		}
	}
}

func frameSequenceNumber(frame carrierMediaFrame) (uint64, bool) {
	value := frame.SequenceNumberSnake
	if value == nil {
		value = frame.SequenceNumber
	}
	switch typed := value.(type) {
	case float64:
		if typed >= 0 {
			return uint64(typed), true
		}
	case string:
		value, err := strconv.ParseUint(typed, 10, 64)
		return value, err == nil
	}
	return 0, false
}

func validateCarrierStartFormat(cfg jsonMediaBridgeConfig, frame carrierMediaFrame) error {
	if cfg.Provider == "bandwidth" {
		if frame.Metadata == nil || frame.Metadata.CallID == "" || frame.Metadata.StreamID == "" {
			return errors.New("Bandwidth stream start is missing call or stream identity")
		}
		for _, track := range frame.Metadata.Tracks {
			if track.Name != "inbound" {
				continue
			}
			if !strings.EqualFold(track.MediaFormat.Encoding, "PCMU") || track.MediaFormat.SampleRate != 8000 {
				return errors.New("Bandwidth negotiated unsupported inbound media format")
			}
			return nil
		}
		return errors.New("Bandwidth stream has no inbound track")
	}
	if cfg.Provider != "telnyx" || frame.Start == nil {
		return nil
	}
	format := frame.Start.MediaFormat
	if format.Encoding != "" && !strings.EqualFold(format.Encoding, "L16") {
		return fmt.Errorf("Telnyx negotiated unsupported media encoding %s", format.Encoding)
	}
	if format.SampleRate != 0 && format.SampleRate != carrierCodecSampleRate(cfg.InputCodec) {
		return fmt.Errorf("Telnyx negotiated %d Hz, expected %d Hz", format.SampleRate, carrierCodecSampleRate(cfg.InputCodec))
	}
	if format.Channels > 1 {
		return fmt.Errorf("Telnyx negotiated %d channels, expected mono", format.Channels)
	}
	return nil
}

// Human softphone calls must preserve the caller waveform. The adaptive voice
// frontend exists for realtime agents (VAD/barge-in/noise gating); applying it
// to a person-to-person call can suppress quiet syllables and make the browser
// leg sound substantially worse than the carrier recording.
func processCarrierInput(row *callRow, frontend *carrierAudioFrontend, pcm []int16) audioFrontendResult {
	frontend.observeInput(len(pcm), time.Now())
	if row != nil && (row.PeerKind == peerKindHuman || row.PeerKind == peerKindExternal) {
		return audioFrontendResult{PCM: pcm}
	}
	return frontend.process(pcm)
}

func carrierCodecSampleRate(codec string) int {
	switch codec {
	case carrierCodecPCMU8:
		return 8000
	case carrierCodecL16_16:
		return 16000
	case carrierCodecL16_24:
		return 24000
	default:
		return 8000
	}
}

func (a *App) handleVonageMediaStream(w http.ResponseWriter, r *http.Request) {
	a.handleBinaryMediaStream(w, r, "vonage")
}

func (a *App) handleSinchMediaStream(w http.ResponseWriter, r *http.Request) {
	a.handleBinaryMediaStream(w, r, "sinch")
}

func (a *App) handleBinaryMediaStream(w http.ResponseWriter, r *http.Request, provider string) {
	callID := callIDFromMediaPath(r.URL.Path, "/media/"+provider+"/")
	if callID == "" {
		http.Error(w, "missing call_id", http.StatusBadRequest)
		return
	}
	row, err := a.db().findCall(callID)
	if err != nil || row == nil {
		http.Error(w, "unknown call_id", http.StatusNotFound)
		return
	}
	if err := a.authorizeCallRequest(r, row); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	proxyID := authenticatedCarrierHeaders(w, r, row)
	if row.CarrierSlug != provider || row.AudioBridgeURL == "" || row.AudioBridgeURL == "pending" || isTerminalStatus(row.Status) {
		a.recordCarrierHandshakeRejection(row, proxyID, http.StatusGone, "bridge_unavailable")
		http.Error(w, "no audio bridge for this call", http.StatusGone)
		return
	}
	bridge, err := a.claimCarrierBridge(row, r.Context(), proxyID)
	claimed := bridge != nil
	if err != nil && !errors.Is(err, errCarrierBridgeBusy) {
		a.recordCarrierHandshakeRejection(row, proxyID, 500, "claim_database_error")
		http.Error(w, "claim media", http.StatusInternalServerError)
		return
	}
	if !claimed {
		a.recordCarrierHandshakeRejection(row, proxyID, http.StatusConflict, "duplicate_connection")
		http.Error(w, "media bridge already active", http.StatusConflict)
		return
	}
	defer bridge.finish()
	bridgeURL, err := a.mediaBridgeURL(row)
	if err != nil {
		bridge.fail(carrierBridgeEvidence{Kind: "bridge_setup_error", Leg: string(mediaCloseLegLocalError), Detail: transportEvidenceError(err)})
		http.Error(w, "audio bridge unavailable", http.StatusBadGateway)
		return
	}

	vonage, vonageReadConn, err := upgradeBuffered(w, r)
	if err != nil {
		bridge.fail(carrierBridgeEvidence{Kind: "bridge_setup_error", Leg: string(mediaCloseLegCarrier), Detail: transportEvidenceError(err)})
		globalCtx.Logger().Warn("carrier ws upgrade", "provider", provider, "err", err, "call", callID)
		return
	}
	if !bridge.bind(vonage) {
		return
	}
	closeState := bridge.closeState
	vonageWriter := newWebSocketWriterPump(vonage, ws.StateServerSide)
	bridge.watch(vonageWriter)
	vonageCloser := newGracefulWebSocket(vonage, vonageWriter)
	defer func() {
		code, reason := closeState.Details()
		vonageCloser.Close(code, reason)
	}()

	coreURL, err := url.Parse(bridgeURL)
	if err != nil {
		closeState.SetLeg(mediaCloseLegLocalError, ws.StatusInternalServerError, "invalid realtime bridge URL")
		bridge.fail(carrierBridgeEvidence{Kind: "bridge_setup_error", Leg: string(mediaCloseLegLocalError), Detail: transportEvidenceError(err)})
		globalCtx.Logger().Warn("parse audio bridge url", "provider", provider, "err", err, "url", redactURL(row.AudioBridgeURL))
		return
	}
	dialer, response := a.agentBridgeDialer(row)
	core, buffered, _, err := dialer.Dial(bridge.ctx, coreURL.String())
	if err != nil {
		closeState.SetLeg(mediaCloseLegCore, ws.StatusInternalServerError, "realtime bridge rejected")
		bridge.fail(carrierBridgeEvidence{Kind: "bridge_setup_error", Leg: string(mediaCloseLegCore), Detail: transportEvidenceError(err)})
		globalCtx.Logger().Warn("dial core audio bridge", "provider", provider, "err", err, "url", redactURL(coreURL.String()))
		return
	}
	agentSession, err := a.newAgentAudioSession(row, response)
	if err != nil {
		closeState.SetLeg(mediaCloseLegCore, ws.StatusPolicyViolation, err.Error())
		core.Close()
		return
	}
	defer a.trackAgentAudio(row.ID, agentSession)()
	if buffered != nil {
		core = hijackedConn{Conn: core, reader: buffered}
	}
	if !bridge.bind(core) {
		return
	}
	core = a.resilientAgentBridge(bridge.ctx, row, core, response, agentSession)
	if _, ok := core.(*agentCoreLink); ok {
		bridge.coreManaged.Store(true)
	}
	if !bridge.bind(core) {
		return
	}
	coreWriter := newWebSocketWriterPump(core, ws.StateClientSide)
	agentSession.configureWriter(coreWriter)
	coreWriter.audioRate.Store(int64(agentSession.byteRate()))
	agentSession.configureWriter(vonageWriter)
	bridge.trackWriter(mediaCloseLegCore, coreWriter)
	coreCloser := newGracefulWebSocket(core, coreWriter)
	defer func() {
		code, reason := closeState.Details()
		coreCloser.Close(code, reason)
	}()

	if provider == "sinch" {
		creds, credentialErr := globalCtx.PlatformAPI().GetConnectionCredentials(row.CarrierConnectionID)
		if credentialErr != nil || creds == nil {
			closeState.SetLeg(mediaCloseLegLocalError, ws.StatusInternalServerError, "Sinch service credential unavailable")
			return
		}
		data, op, err := readWebSocketData(vonageReadConn, ws.StateServerSide, vonageWriter, bridge.received)
		if err != nil || op != ws.OpText || len(data) > maxCarrierFrameBytes || validateSinchConnect(data, creds.Fields["service_id"]) != nil {
			bridge.recordLocalCancellation("protocol_rejection", mediaCloseLegCarrier, 1008, "invalid_connect_request", "")
			closeState.SetLeg(mediaCloseLegCarrier, ws.StatusPolicyViolation, "invalid Sinch stream connect request")
			return
		}
		if err := vonageWriter.Write(ws.OpText, []byte(`{"command":"answer"}`)); err != nil {
			closeState.SetLeg(mediaCloseLegCarrier, ws.StatusInternalServerError, "answer Sinch stream")
			return
		}
	}
	globalCtx.Logger().Info("bridge up", "provider", provider, "call", callID, "thread", row.ThreadID)
	// Valid carrier frames confirm media below.
	_ = a.db().clearStateExpiry(callID)

	ctx, cancel := bridge.ctx, bridge.cancel
	defer cancel()
	go func() {
		select {
		case <-r.Context().Done():
			closeState.SetLeg(mediaCloseLegRequest, ws.StatusGoingAway, "media request context canceled")
			bridge.cancelWithCause("request_context_canceled", mediaCloseLegRequest, 1001, "media request context canceled", "")
		case <-ctx.Done():
		}
	}()
	go func() {
		<-ctx.Done()
		code, reason := closeState.Details()
		vonageCloser.Close(code, reason)
		coreCloser.Close(code, reason)
	}()
	if provider == "sinch" {
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := vonageWriter.Write(ws.OpText, []byte(`{"command":"heartbeat"}`)); err != nil {
						bridge.socketError(mediaCloseLegCarrier, "write", err)
						closeState.SetLeg(mediaCloseLegCarrier, ws.StatusInternalServerError, "send Sinch heartbeat")
						cancel()
						return
					}
				}
			}
		}()
	}

	tap := a.listeners.openBridge(callID)
	defer a.listeners.closeBridge(callID, tap)
	audioFrontend := newCarrierAudioFrontend(16000)
	audioFrontend.mode = localBargeInOff
	agentSession.configureFrontend(audioFrontend)
	playback := newTwilioPlaybackTracker()
	defer func() {
		logAudioFrontendDiagnostics(globalCtx.Logger(), audioFrontend, row, provider, carrierCodecL16_16, 0, 0)
		var preAnswerDroppedMS int64
		if hub := a.softphones.lookup(callID); hub != nil {
			preAnswerDroppedMS = hub.preAnswerDroppedMS()
		}
		_ = a.db().updateCarrierAudioDiagnostics(callID, carrierAudioDiagnostics{
			AgentAudio: agentSession.snapshot(), OperatorInterrupts: audioFrontend.snapshot().OperatorInterrupts, LocalInterrupts: audioFrontend.snapshot().LocalInterrupts, ProviderCoreInterrupts: audioFrontend.snapshot().ProviderCoreInterrupts,
			InputAudio: audioFrontend.transportSnapshot(),
			Provider:   provider, Codec: carrierCodecL16_16, SampleRate: 16000,
			PacerMode: "direct_live", PreAnswerMicrophoneDroppedMS: preAnswerDroppedMS,
		}, bridge.generation)
	}()

	go func() {
		defer cancel()
		inputResampler := newPCMResampler(16000, 24000)
		agentInput := newAgentMediaConverter(agentSession, 16000, true)
		for {
			data, op, err := readWebSocketData(vonageReadConn, ws.StateServerSide, vonageWriter, bridge.received)
			if err != nil {
				bridge.socketError(mediaCloseLegCarrier, "read", err)
				code, reason := websocketCloseDetails(err)
				closeState.SetLeg(mediaCloseLegCarrier, code, reason)
				return
			}
			if ctx.Err() != nil {
				return
			}
			if len(data) > maxCarrierFrameBytes {
				bridge.recordLocalCancellation("protocol_rejection", mediaCloseLegCarrier, 1009, "media frame too large", "")
				closeState.SetLeg(mediaCloseLegCarrier, ws.StatusMessageTooBig, provider+" media frame too large")
				return
			}
			if op != ws.OpBinary || len(data) == 0 || len(data)%2 != 0 {
				continue
			}
			bridge.media()
			processed := processCarrierInput(row, audioFrontend, bytesToPCM16(data))
			if processed.SpeechStarted && agentSession.continuous() && playback.hasPendingSpeech() {
				audioFrontend.markLocalSignal()
				control, _ := json.Marshal(realtimeBridgeControl{Type: "input.speech_started"})
				if coreWriter.Write(ws.OpText, control) != nil {
					return
				}
			}
			observedAt := time.Now()
			agentSession.observeCaller(processed.SpeechActive, observedAt)
			a.observeAICaller(row, processed.SpeechActive, observedAt.UTC(), bridge.generation)
			pcm24 := inputResampler.Process(processed.PCM)
			if len(pcm24) == 0 {
				continue
			}
			tap.publishPCM(0, pcm24)
			err = coreWriter.Write(ws.OpBinary, agentInput.inputWithPCM24(processed.PCM, pcm24, nil, ""))
			if err != nil {
				bridge.socketError(mediaCloseLegCore, "write", err)
				closeState.SetLeg(mediaCloseLegCore, ws.StatusInternalServerError, "write caller audio to realtime bridge")
				return
			}
		}
	}()

	if agentSession.continuous() {
		a.bridgeContinuousBinaryAgent(row, bridge, core, coreWriter, vonageWriter, tap, audioFrontend, agentSession, provider, playback)
		return
	}
	a.bindAIPlayback(row, bridge.generation, func() bool { return false })
	agentOutput := newAgentMediaConverter(agentSession, 16000, false)
	listenResampler := newPCMResampler(16000, 24000)
	// Vonage has no clear command, so core audio must not run ahead of real
	// time on the carrier: a bounded local queue lets barge-in drop it.
	var vonagePacer *jsonCarrierAudioPacer
	if provider == "vonage" {
		vonagePacer = newJSONCarrierAudioPacer(ctx, 16000, carrierCodecL16_16, "vonage_binary", "", false, playback, bufferedCarrierPacerPolicy(), func(raw []byte) error {
			var frame struct {
				Media struct {
					Payload string `json:"payload"`
				} `json:"media"`
			}
			if err := json.Unmarshal(raw, &frame); err != nil {
				return err
			}
			pcm, err := base64.StdEncoding.DecodeString(frame.Media.Payload)
			if err != nil {
				return err
			}
			if err = vonageWriter.Write(ws.OpBinary, pcm); err == nil {
				a.observeAIOutput(row, time.Now().UTC(), bridge.generation)
				if tap.hasListeners() {
					tap.publish(1, pcm16ToBytes(listenResampler.Process(bytesToPCM16(pcm))))
				}
			}
			return err
		}, nil, func(err error) { bridge.socketError(mediaCloseLegCarrier, "write", err); bridge.cancel() })
	}
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		data, op, err := readWebSocketData(core, ws.StateClientSide, coreWriter, bridge.receivedFor(mediaCloseLegCore))
		if err != nil {
			if a.handleAgentCompletionClose(row, err) {
				closeState.SetLeg(mediaCloseLegCore, ws.StatusNormalClosure, "agent conversation completed")
				return
			}
			bridge.socketError(mediaCloseLegCore, "read", err)
			code, reason := websocketCloseDetails(err)
			closeState.SetLeg(mediaCloseLegCore, code, reason)
			return
		}
		if op == ws.OpText {
			control, ok := parseRealtimeBridgeControl(data)
			if ok && control.Type == "interrupt" {
				a.observeAICaller(row, true, time.Now().UTC(), bridge.generation)
				audioFrontend.markInterrupt(control.Source)
				// No item identity on this path: an interrupt is the reply boundary.
				agentOutput.reset()
				if vonagePacer != nil {
					if _, err := vonagePacer.clear(ctx); err != nil {
						closeState.SetLeg(mediaCloseLegLocalError, ws.StatusInternalServerError, "clear Vonage playback")
						return
					}
				}
				if provider == "sinch" {
					if err := vonageWriter.Write(ws.OpText, []byte(`{"command":"clear"}`)); err != nil {
						closeState.SetLeg(mediaCloseLegCarrier, ws.StatusInternalServerError, "clear Sinch playback")
						return
					}
				}
			}
			continue
		}
		if op != ws.OpBinary || len(data) == 0 || agentSession.mediaFormat() == "pcm16" && len(data)%2 != 0 {
			continue
		}
		data, sourceAt := carrierMicrophoneSource(row, data)
		if !sourceAt.IsZero() && time.Since(sourceAt) >= liveAudioMaxAge {
			continue
		}
		pcm16 := agentOutput.output(data)
		if vonagePacer != nil {
			packets := make([]carrierPacedPacket, 0, len(pcm16)/320+1)
			for start := 0; start < len(pcm16); start += 320 {
				packets = append(packets, carrierPacedPacket{PCM: pcm16[start:min(len(pcm16), start+320)], EnqueuedAt: sourceAt})
			}
			if _, _, err = vonagePacer.enqueue(ctx, packets); err != nil && !errors.Is(err, errCarrierPacerOverflow) {
				closeState.SetLeg(mediaCloseLegLocalError, ws.StatusInternalServerError, "queue realtime audio for Vonage")
				return
			}
			continue
		}
		err = writeVonageFramesObserved(vonageWriter, pcm16ToBytes(pcm16), func(frame []byte) {
			a.observeAIOutput(row, time.Now().UTC(), bridge.generation)
			if tap.hasListeners() {
				tap.publish(1, pcm16ToBytes(listenResampler.Process(bytesToPCM16(frame))))
			}
		})
		if err != nil {
			closeState.SetLeg(mediaCloseLegCarrier, ws.StatusInternalServerError, "write realtime audio to Vonage")
			return
		}
	}
}

func callIDFromMediaPath(path, prefix string) string {
	if !strings.HasPrefix(path, prefix) {
		return ""
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(path, prefix), "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0]
}

func mediaTokenFromPath(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) != 4 || parts[0] != "media" {
		return ""
	}
	return parts[3]
}

func frameStreamID(f carrierMediaFrame) string {
	if f.Metadata != nil && f.Metadata.StreamID != "" {
		return f.Metadata.StreamID
	}
	if f.StreamSID != "" {
		return f.StreamSID
	}
	if f.StreamID != "" {
		return f.StreamID
	}
	if f.Start != nil {
		if f.Start.StreamSID != "" {
			return f.Start.StreamSID
		}
		return f.Start.StreamID
	}
	return ""
}

func frameCallID(f carrierMediaFrame) string {
	if f.Metadata != nil {
		return f.Metadata.CallID
	}
	if f.Start == nil {
		return ""
	}
	return firstNonEmpty(f.Start.CallSID, f.Start.CallID, f.Start.CallUUID, f.Start.CallControlID)
}

func carrierInputResampler(codec string) *pcmResampler {
	switch codec {
	case carrierCodecPCMU8:
		return newPCMResampler(8000, 24000)
	case carrierCodecL16_16:
		return newPCMResampler(16000, 24000)
	default:
		return nil
	}
}

func carrierOutputResampler(codec string) *pcmResampler {
	switch codec {
	case carrierCodecPCMU8:
		return newPCMResampler(24000, 8000)
	case carrierCodecL16_16:
		return newPCMResampler(24000, 16000)
	default:
		return nil
	}
}

func decodeCarrierPayload(payload, codec string, streaming ...*pcmResampler) ([]byte, error) {
	pcm, err := decodeCarrierPCM(payload, codec)
	if err != nil {
		return nil, err
	}
	switch codec {
	case carrierCodecPCMU8:
		if len(streaming) > 0 && streaming[0] != nil {
			return pcm16ToBytes(streaming[0].Process(pcm)), nil
		}
		return pcm16ToBytes(resamplePCM(pcm, 8000, 24000)), nil
	case carrierCodecL16_16:
		if len(streaming) > 0 && streaming[0] != nil {
			return pcm16ToBytes(streaming[0].Process(pcm)), nil
		}
		return pcm16ToBytes(resamplePCM(pcm, 16000, 24000)), nil
	case carrierCodecL16_24:
		return pcm16ToBytes(pcm), nil
	default:
		return pcm16ToBytes(pcm), nil
	}
}

func decodeCarrierPCM(payload, codec string) ([]int16, error) {
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return nil, err
	}
	if codec == carrierCodecPCMU8 {
		return ulawToPCM16(raw), nil
	}
	return bytesToPCM16(raw), nil
}

func encodeCarrierPayload(pcm24Bytes []byte, codec string, streaming ...*pcmResampler) (string, error) {
	switch codec {
	case carrierCodecPCMU8:
		pcm24 := bytesToPCM16(pcm24Bytes)
		pcm8 := resamplePCM(pcm24, 24000, 8000)
		if len(streaming) > 0 && streaming[0] != nil {
			pcm8 = streaming[0].Process(pcm24)
		}
		raw := pcm16ToUlaw(pcm8)
		return base64.StdEncoding.EncodeToString(raw), nil
	case carrierCodecL16_16:
		pcm24 := bytesToPCM16(pcm24Bytes)
		pcm16 := resamplePCM(pcm24, 24000, 16000)
		if len(streaming) > 0 && streaming[0] != nil {
			pcm16 = streaming[0].Process(pcm24)
		}
		return base64.StdEncoding.EncodeToString(pcm16ToBytes(pcm16)), nil
	case carrierCodecL16_24:
		return base64.StdEncoding.EncodeToString(pcm24Bytes), nil
	default:
		return base64.StdEncoding.EncodeToString(pcm24Bytes), nil
	}
}

func buildCarrierOutbound(shape, streamSID, payload string) any {
	switch shape {
	case "bandwidth":
		return map[string]any{"eventType": "playAudio", "media": map[string]string{
			"contentType": "audio/pcmu", "payload": payload,
		}}
	case "plivo":
		return map[string]any{
			"event": "playAudio",
			"media": map[string]string{
				"contentType": "audio/x-mulaw",
				"sampleRate":  "8000",
				"payload":     payload,
			},
		}
	case "signalwire":
		return map[string]any{
			"event":     "media",
			"streamSid": streamSID,
			"media": map[string]string{
				"payload": payload,
			},
		}
	default:
		return map[string]any{
			"event": "media",
			"media": map[string]string{
				"payload": payload,
			},
		}
	}
}

func buildCarrierClear(shape, streamSID string) any {
	switch shape {
	case "sinch_binary":
		return map[string]string{"command": "clear"}
	case "bandwidth":
		return map[string]string{"eventType": "clear"}
	case "signalwire":
		return map[string]string{"event": "clear", "streamSid": streamSID}
	case "plivo":
		// Plivo's bidirectional stream reference addresses clearAudio (like
		// checkpoint) to the stream it was started on.
		if streamSID == "" {
			return map[string]string{"event": "clearAudio"}
		}
		return map[string]string{"event": "clearAudio", "streamId": streamSID}
	case "telnyx":
		return map[string]string{"event": "clear"}
	default:
		return nil
	}
}

func (a *App) finishMediaBridge(callID string, leg mediaCloseLeg, code ws.StatusCode, reason string) {
	status := "disconnected"
	errMsg := ""
	if code == ws.StatusInternalServerError {
		status = "error"
		errMsg = reason
	}
	_ = a.db().updateMediaStatusWithLeg(callID, status, errMsg, int(code), reason, string(leg))

	globalCtx.Logger().Info("media bridge down", "call", callID, "leg", leg, "code", code, "reason", reason)
}

func upsample16to24(pcm16 []int16) []int16 {
	return resamplePCM(pcm16, 16000, 24000)
}

func downsample24to16(pcm24 []int16) []int16 {
	return resamplePCM(pcm24, 24000, 16000)
}

func writeVonageFrames(writer *websocketWriterPump, data []byte) error {
	return writeVonageFramesObserved(writer, data, nil)
}
func writeVonageFramesObserved(writer *websocketWriterPump, data []byte, observe func([]byte)) error {
	const frameBytes = 640 // 20ms of PCM16 mono at 16kHz.
	for len(data) > 0 {
		n := frameBytes
		if len(data) < n {
			n = len(data)
		}
		if err := writer.Write(ws.OpBinary, data[:n]); err != nil {
			return err
		}
		if observe != nil {
			observe(data[:n])
		}
		data = data[n:]
	}
	return nil
}
