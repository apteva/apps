package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/gorilla/websocket"
)

type carrierRouteResult struct {
	InboundURL string `json:"inbound_url"`
	Route      struct {
		ID          string `json:"id"`
		PhoneNumber string `json:"phone_number"`
	} `json:"route"`
}

type carrierActiveCalls struct {
	Calls []struct {
		CallID   string `json:"call_id"`
		To       string `json:"to"`
		ThreadID string `json:"thread_id"`
		Status   string `json:"status"`
	} `json:"calls"`
}

type carrierTwiML struct {
	Connect struct {
		Stream struct {
			URL            string `xml:"url,attr"`
			StatusCallback string `xml:"statusCallback,attr"`
		} `xml:"Stream"`
	} `xml:"Connect"`
}

type carrierMediaSocket struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (s *carrierMediaSocket) writeJSON(value any) error {
	raw, _ := json.Marshal(value)
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return s.conn.WriteMessage(websocket.TextMessage, raw)
}

func (s *carrierMediaSocket) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "simulation_finished"), time.Now().Add(time.Second))
	_ = s.conn.Close()
}

func (s *service) runCarrierVoiceCall(ctx context.Context, run *Run, spec VoiceFixtureSpec) (call *VoiceCall, err error) {
	fixture, err := s.db.getProtocolFixture(run.ID, spec.ProtocolFixture)
	if err != nil || fixture == nil {
		if err == nil {
			err = errors.New("protocol fixture not found")
		}
		return nil, err
	}
	if fixture.Pack != protocolPackTelephonyCarrier || fixture.Protocol != protocolTwilio {
		return nil, fmt.Errorf("protocol fixture %q does not support carrier voice", fixture.ID)
	}
	call = &VoiceCall{
		ID: "voice_" + token(12), RunID: run.ID, Status: "running", Spec: spec,
		CallerThreadID: "caller-" + token(6), CallerAgentAlias: "voice-caller-" + token(5),
		StartedAt: time.Now().UTC(), Transcript: []VoiceTranscriptTurn{},
		Validity: VoiceCallValidity{Status: "pending"},
	}
	if err := s.db.saveVoiceCall(call); err != nil {
		return nil, err
	}
	s.ctx.Emit("environment.voice_call.started", voiceCallEvent(call))
	defer func() {
		s.abortedVoiceCleanup(ctx, run.RuntimeID, call)
		finished := time.Now().UTC()
		call.FinishedAt = &finished
		call.Metrics.DurationMS = finished.Sub(call.StartedAt).Milliseconds()
		call.ProtocolEvents, _ = s.db.listProtocolEvents(run.ID, fixture.ID, call.ID)
		if err != nil {
			call.Status = "failed"
			call.Error = err.Error()
		} else if call.Validity.Status == "invalid" {
			call.Status = "invalid_simulation"
		} else if call.Status == "running" {
			call.Status = "completed"
		}
		cancelVoiceResult(ctx, call)
		_ = s.db.saveVoiceCall(call)
		topic := "environment.voice_call.completed"
		if call.Status == "cancelled" {
			topic = "environment.voice_call.cancelled"
		} else if call.Status == "failed" {
			topic = "environment.voice_call.failed"
		} else if call.Status == "invalid_simulation" {
			topic = "environment.voice_call.invalid"
		}
		s.ctx.Emit(topic, voiceCallEvent(call))
	}()

	history := newTelemetryHistory(s.runtime())
	callerDirective := voiceCallerDirective(spec)
	if _, err = s.runtime().SpawnRuntimeAgent(run.RuntimeID, sdk.RuntimeAgentSpawnRequest{
		Draft: &sdk.RuntimeAgentDraft{Name: firstNonEmpty(spec.CallerName, "Evaluation caller"), Directive: callerDirective, Mode: "autonomous"},
		Alias: call.CallerAgentAlias, StartPaused: false,
	}); err != nil {
		return call, fmt.Errorf("spawn caller agent: %w", err)
	}
	defer s.runtime().StopRuntimeAgent(run.RuntimeID, call.CallerAgentAlias)

	caller, err := s.runtime().SpawnRuntimeRealtimeThread(run.RuntimeID, call.CallerAgentAlias, sdk.RuntimeRealtimeSpawnRequest{
		ThreadID: call.CallerThreadID, Directive: callerDirective,
		Provider: firstNonEmpty(spec.CallerProvider, spec.Provider), Voice: spec.CallerVoice,
		Tools: []string{"done"}, Ephemeral: true, BridgeDisconnectTTLSeconds: 15,
	})
	if err != nil {
		return call, fmt.Errorf("spawn caller voice: %w", err)
	}
	if call.startedThreads == nil {
		call.startedThreads = map[string]string{}
	}
	call.startedThreads[call.CallerAgentAlias] = call.CallerThreadID
	callerThreadStopped := false
	defer func() {
		if !callerThreadStopped {
			recordVoiceCleanupError(call, s.runtime().StopRuntimeRealtimeThread(run.RuntimeID, call.CallerAgentAlias, call.CallerThreadID))
		}
	}()
	if ctx.Err() != nil {
		return call, ctx.Err()
	}
	if caller.AudioBridgeURL == "" {
		return call, errors.New("caller realtime thread returned no audio bridge")
	}

	var route carrierRouteResult
	endpoint, err := s.runtime().GetRuntimeAppEndpoint(run.RuntimeID, fixture.TargetApp)
	if err != nil {
		return call, fmt.Errorf("load runtime app endpoint: %w", err)
	}
	virtualNumber := carrierVirtualNumber(call.ID)
	routeInput := voiceCarrierRouteInput(spec, virtualNumber)
	if err = s.runtime().CallRuntimeAppAsAgentResult(run.RuntimeID, fixture.TargetApp, spec.TargetAgent, "telephony_routes_create", routeInput, &route); err != nil {
		return call, fmt.Errorf("create simulated inbound route: %w", err)
	}
	if route.InboundURL == "" {
		return call, errors.New("telephony returned no inbound URL")
	}
	s.addProtocolEvent(run.ID, fixture.ID, call.ID, "route.created", "fixture_to_app", map[string]any{"route_id": route.Route.ID, "phone_number": route.Route.PhoneNumber})

	callSID := "CA" + token(32)
	from := stringConfig(fixture.Config, "caller_number", "+15550100002")
	to := firstNonEmpty(route.Route.PhoneNumber, virtualNumber)
	inboundForm := url.Values{"CallSid": {callSID}, "From": {from}, "To": {to}, "CallStatus": {"ringing"}}
	inboundGatewayURL, err := carrierGatewayURL(route.InboundURL, endpoint)
	if err != nil {
		return call, err
	}
	twimlRaw, status, postErr := carrierPOST(ctx, inboundGatewayURL, route.InboundURL, inboundForm, stringConfig(fixture.Config, "auth_token", ""))
	var response carrierTwiML
	callbacksFinished, mediaStarted := false, false
	if status >= 200 && status < 300 {
		defer func() {
			if callbacksFinished {
				return
			}
			cleanupCtx, cancelCleanup := voiceCleanupContext(ctx, call)
			defer cancelCleanup()
			if mediaStarted && response.Connect.Stream.StatusCallback != "" {
				recordVoiceCleanupError(call, s.deliverCarrierCallback(cleanupCtx, run.ID, fixture.ID, call.ID, "callback.stream_stopped", response.Connect.Stream.StatusCallback, endpoint, url.Values{"CallSid": {callSID}, "StreamEvent": {"stream-stopped"}}, stringConfig(fixture.Config, "auth_token", "")))
			}
			recordVoiceCleanupError(call, s.deliverCarrierCallback(cleanupCtx, run.ID, fixture.ID, call.ID, "callback.call_completed", carrierInboundStatusURL(route.InboundURL), endpoint, url.Values{"CallSid": {callSID}, "From": {from}, "To": {to}, "CallStatus": {"completed"}}, stringConfig(fixture.Config, "auth_token", "")))
		}()
	}
	s.addProtocolEvent(run.ID, fixture.ID, call.ID, "webhook.inbound", "fixture_to_app", map[string]any{"status": status, "call_sid": callSID, "from": from, "to": to})
	if postErr != nil {
		return call, fmt.Errorf("deliver inbound carrier webhook: %w", postErr)
	}
	if status < 200 || status >= 300 {
		return call, fmt.Errorf("inbound carrier webhook returned %d: %s", status, strings.TrimSpace(string(twimlRaw)))
	}
	if err := xml.Unmarshal(twimlRaw, &response); err != nil {
		return call, fmt.Errorf("parse Telephony response: %w", err)
	}
	if response.Connect.Stream.URL == "" {
		return call, errors.New("Telephony did not answer with a media stream")
	}

	var active carrierActiveCalls
	if err := s.runtime().CallRuntimeAppAsAgentResult(run.RuntimeID, fixture.TargetApp, spec.TargetAgent, "telephony_active_calls", map[string]any{}, &active); err != nil {
		return call, fmt.Errorf("inspect inbound call: %w", err)
	}
	call.TargetThreadID, err = carrierTargetThread(active, to)
	if err != nil {
		return call, err
	}
	if call.startedThreads == nil {
		call.startedThreads = map[string]string{}
	}
	call.startedThreads[spec.TargetAgent] = call.TargetThreadID
	targetThreadStopped := false
	defer func() {
		if !targetThreadStopped {
			recordVoiceCleanupError(call, s.runtime().StopRuntimeRealtimeThread(run.RuntimeID, spec.TargetAgent, call.TargetThreadID))
		}
	}()

	callerSocket, err := dialVoiceSocket(ctx, caller.AudioBridgeURL)
	if err != nil {
		return call, fmt.Errorf("connect caller audio: %w", err)
	}
	defer callerSocket.close()

	headers := http.Header{}
	headers.Set("X-Twilio-Signature", twilioFixtureSignature(response.Connect.Stream.URL, url.Values{}, stringConfig(fixture.Config, "auth_token", "")))
	mediaGatewayURL, err := carrierGatewayURL(response.Connect.Stream.URL, endpoint)
	if err != nil {
		return call, err
	}
	mediaConn, _, err := websocket.DefaultDialer.DialContext(ctx, mediaGatewayURL, headers)
	if err != nil {
		return call, fmt.Errorf("connect simulated carrier media: %w", err)
	}
	media := &carrierMediaSocket{conn: mediaConn}
	defer media.close()
	streamSID := "MZ" + token(32)
	if err := media.writeJSON(map[string]any{"event": "connected", "protocol": "Call", "version": "1.0.0"}); err != nil {
		return call, err
	}
	if err := media.writeJSON(map[string]any{"event": "start", "streamSid": streamSID, "start": map[string]any{"callSid": callSID, "accountSid": stringConfig(fixture.Config, "account_sid", ""), "tracks": []string{"inbound"}, "mediaFormat": map[string]any{"encoding": "audio/x-mulaw", "sampleRate": 8000, "channels": 1}}}); err != nil {
		return call, err
	}
	mediaStarted = true
	s.addProtocolEvent(run.ID, fixture.ID, call.ID, "media.connected", "bidirectional", map[string]any{"stream_sid": streamSID, "codec": "PCMU", "sample_rate": 8000})

	call.StartedAt = time.Now().UTC()
	bridgeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var receptionistAudio, callerAudio, deliveredCallerAudio cappedAudio
	bridgeExits := make(chan voiceBridgeExit, 2)
	mediaActivity := newVoiceMediaActivity(call.StartedAt)
	mediaActivity.microphoneMode = spec.MicrophoneMode
	audioPipeline := newVoiceAudioPipeline(spec.AudioConditions, false)
	var deliveredCapture *cappedAudio
	if audioPipeline != nil {
		deliveredCapture = &deliveredCallerAudio
	}
	go relayCallerToCarrier(bridgeCtx, callerSocket, media, streamSID, mediaActivity, &callerAudio, deliveredCapture, audioPipeline, bridgeExits)
	go relayCarrierToCaller(bridgeCtx, media, callerSocket, mediaActivity, &receptionistAudio, bridgeExits)

	// Media is ready before a possibly slow backend status callback. Keep its
	// continuously paced microphone running while that callback is in flight.
	var startCallbackErr error
	if response.Connect.Stream.StatusCallback != "" {
		startCallbackErr = s.deliverCarrierCallback(ctx, run.ID, fixture.ID, call.ID, "callback.stream_started", response.Connect.Stream.StatusCallback, endpoint, url.Values{"CallSid": {callSID}, "StreamSid": {streamSID}, "StreamEvent": {"stream-started"}}, stringConfig(fixture.Config, "auth_token", ""))
	}
	endedBy, monitorErr := "carrier_start_callback_failed", startCallbackErr
	if startCallbackErr == nil {
		endedBy, monitorErr = s.monitorVoiceExchange(ctx, history, run.RuntimeID, call, mediaActivity, bridgeExits)
	}
	cleanupCtx, finishCleanup := voiceCleanupContext(ctx, call)
	defer finishCleanup()
	_ = media.writeJSON(map[string]any{"event": "stop", "streamSid": streamSID, "stop": map[string]any{"accountSid": stringConfig(fixture.Config, "account_sid", ""), "callSid": callSID}})
	media.close()
	callerSocket.close()
	cancel()
	s.collectVoiceBridgeExits(call, bridgeExits, 2)

	var callbackErr error
	if response.Connect.Stream.StatusCallback != "" {
		callbackErr = s.deliverCarrierCallback(cleanupCtx, run.ID, fixture.ID, call.ID, "callback.stream_stopped", response.Connect.Stream.StatusCallback, endpoint, url.Values{"CallSid": {callSID}, "StreamSid": {streamSID}, "StreamEvent": {"stream-stopped"}}, stringConfig(fixture.Config, "auth_token", ""))
	}
	statusURL := carrierInboundStatusURL(route.InboundURL)
	if e := s.deliverCarrierCallback(cleanupCtx, run.ID, fixture.ID, call.ID, "callback.call_completed", statusURL, endpoint, url.Values{"CallSid": {callSID}, "From": {from}, "To": {to}, "CallStatus": {"completed"}}, stringConfig(fixture.Config, "auth_token", "")); e != nil {
		callbackErr = errors.Join(callbackErr, e)
	}

	callbacksFinished = true
	call.Execution, _ = s.runtime().WaitRuntimeAgent(run.RuntimeID, spec.TargetAgent, sdk.RuntimeAgentWaitRequest{
		ThreadID: call.TargetThreadID, TimeoutSeconds: 5, IdleSeconds: 1, PostToolIdleSeconds: 1, RequireActivity: true,
	})
	// Stop only after the finishing period, then poll stored terminal evidence.
	targetStopErr := s.runtime().StopRuntimeRealtimeThread(run.RuntimeID, spec.TargetAgent, call.TargetThreadID)
	targetThreadStopped = true
	callerStopErr := s.runtime().StopRuntimeRealtimeThread(run.RuntimeID, call.CallerAgentAlias, call.CallerThreadID)
	callerThreadStopped = true
	finalizationErr := s.finalizeVoiceTelemetry(cleanupCtx, history, run.RuntimeID, call, mediaActivity, endedBy)
	targetEvents, callerEvents := call.TargetTelemetry, call.CallerTelemetry

	receptionistPCM, callerPCM, deliveredPCM := receptionistAudio.bytes(), callerAudio.bytes(), deliveredCallerAudio.bytes()
	call.Metrics = voiceMetrics(targetEvents, callerEvents, call.TargetThreadID, call.CallerThreadID, call.StartedAt, receptionistPCM, callerPCM, endedBy)
	if call.FinalExchange != nil {
		call.Metrics.CallerResponseUndelivered = call.FinalExchange.CallerAudio.UnforwardedBytes > 0
	}
	finalizeVoiceBridgeExits(call)
	if audioPipeline != nil {
		call.Metrics.DeliveredCallerAudioS = float64(len(deliveredPCM)) / voiceBytesPerSecond
		call.Metrics.AudioConditions = audioPipeline.metrics()
	}
	setVoiceCleanup(call, callbackErr, finalizationErr, targetStopErr, callerStopErr)
	call.Validity = assessVoiceCall(call)
	cancelVoiceResult(ctx, call)
	if err := s.writeVoiceRecording(call.ID, "receptionist", receptionistPCM); err != nil {
		return call, err
	}
	if err := s.writeVoiceRecording(call.ID, "caller", callerPCM); err != nil {
		return call, err
	}
	if audioPipeline != nil {
		if err := s.writeVoiceRecording(call.ID, "caller-delivered", deliveredPCM); err != nil {
			return call, err
		}
		call.DeliveredCallerRecording = "caller-delivered"
	}
	call.TargetRecording = "receptionist"
	call.CallerRecording = "caller"
	if ctx.Err() != nil {
		return call, nil
	}
	return call, monitorErr
}

func voiceCarrierRouteInput(spec VoiceFixtureSpec, virtualNumber string) map[string]any {
	directive := strings.TrimSpace(spec.TargetDirective)
	if directive == "" {
		directive = "Help the caller using the tools available to you."
	}
	return map[string]any{
		"phone_number":   virtualNumber,
		"answer_mode":    "realtime_immediate",
		"directive":      directive,
		"voice":          spec.Voice,
		"greeting":       voiceOpeningCue(),
		"timeout_sec":    spec.TimeoutSeconds,
		"recording_mode": "off",
	}
}

func (s *service) addProtocolEvent(runID, fixtureID, callID, eventType, direction string, data map[string]any) {
	_ = s.db.addProtocolEvent(&ProtocolFixtureEvent{RunID: runID, FixtureID: fixtureID, CallID: callID, Type: eventType, Direction: direction, Data: data, CreatedAt: time.Now().UTC()})
}

func carrierPOST(ctx context.Context, endpoint, signedEndpoint string, form url.Values, authToken string) ([]byte, int, error) {
	body := form.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Twilio-Signature", twilioFixtureSignature(signedEndpoint, form, authToken))
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return raw, resp.StatusCode, err
}

func carrierGatewayURL(external string, endpoint *sdk.RuntimeAppEndpoint) (string, error) {
	if endpoint == nil || endpoint.PlatformURL == "" || endpoint.GatewayURL == "" {
		return "", errors.New("runtime app endpoint is incomplete")
	}
	externalURL, err := url.Parse(external)
	if err != nil {
		return "", fmt.Errorf("parse carrier URL: %w", err)
	}
	publicBase, err := url.Parse(endpoint.PlatformURL)
	if err != nil {
		return "", fmt.Errorf("parse runtime public URL: %w", err)
	}
	gatewayBase, err := url.Parse(endpoint.GatewayURL)
	if err != nil {
		return "", fmt.Errorf("parse runtime gateway URL: %w", err)
	}
	publicPath := strings.TrimRight(publicBase.Path, "/")
	if externalURL.Host != publicBase.Host || !strings.HasPrefix(externalURL.Path, publicPath+"/") {
		return "", fmt.Errorf("carrier URL escaped runtime origin")
	}
	gatewayBase.Path = strings.TrimRight(gatewayBase.Path, "/") + strings.TrimPrefix(externalURL.Path, publicPath)
	gatewayBase.RawQuery = externalURL.RawQuery
	if externalURL.Scheme == "wss" {
		gatewayBase.Scheme = "ws"
	}
	return gatewayBase.String(), nil
}

func twilioFixtureSignature(endpoint string, form url.Values, authToken string) string {
	keys := make([]string, 0, len(form))
	for key := range form {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var signed strings.Builder
	signed.WriteString(endpoint)
	for _, key := range keys {
		if values := form[key]; len(values) > 0 {
			signed.WriteString(key)
			signed.WriteString(values[0])
		}
	}
	mac := hmac.New(sha1.New, []byte(authToken))
	_, _ = mac.Write([]byte(signed.String()))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func carrierInboundStatusURL(inbound string) string {
	parsed, err := url.Parse(inbound)
	if err != nil {
		return inbound
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/status"
	return parsed.String()
}

func carrierVirtualNumber(callID string) string {
	var digits strings.Builder
	for _, value := range callID {
		if value >= '0' && value <= '9' {
			digits.WriteRune(value)
		}
	}
	suffix := digits.String()
	if len(suffix) < 6 {
		for _, value := range []byte(callID) {
			suffix += fmt.Sprintf("%d", value%10)
			if len(suffix) >= 6 {
				break
			}
		}
	}
	if len(suffix) > 6 {
		suffix = suffix[len(suffix)-6:]
	}
	return "+1555" + suffix
}

func relayCallerToCarrier(ctx context.Context, caller *voiceSocket, media *carrierMediaSocket, streamSID string, activity *voiceMediaActivity, capture, delivered *cappedAudio, pipeline *voiceAudioPipeline, result chan<- voiceBridgeExit) {
	defer activity.update("caller", false, time.Time{})
	activity.inputConnected(voiceBridgeLegCallerToCarrier, "pcmu", 8000, continuousVoiceInput(activity.microphoneMode, voiceAudioCapabilities{}, true))
	stopClose := context.AfterFunc(ctx, func() { caller.conn.Close(); media.conn.Close() })
	defer stopClose()
	incoming := make(chan voiceRelayEvent, 128)

	ticker := time.NewTicker(voiceFrameDuration)
	defer ticker.Stop()
	relay := newVoiceMediaRelay(pipeline != nil && pipeline.hasAmbientNoise())
	var sourceExit *voiceBridgeExit
	reporter := newVoiceBridgeExitReporter(ctx, result, voiceBridgeLegCallerToCarrier)
	defer func() { reporter.finish(sourceExit, voiceBridgeCaller) }()
	resampler := newCarrierResampler(24000, 8000)
	// Prime the filter delay once, yielding 160 samples per input frame.
	resampler.Process(make([]int16, resampler.half))
	if err := caller.playbackReady(); err != nil {
		reporter.report(voiceBridgeExit{Endpoint: voiceBridgeCaller, Operation: "playback_ready", Err: err})
		return
	}
	// The WebSocket reader can answer a close frame, which prevents
	// further writes. Announce readiness before reading queued audio.
	go readVoiceAudio(ctx, caller, capture, incoming)

	for {
		input := (<-chan voiceRelayEvent)(incoming)
		if sourceExit != nil || relay.queue.bytes >= maxVoiceRelayBuffer {
			input = nil
		}
		select {
		case <-ctx.Done():
			return
		case event := <-input:
			switch {
			case event.err != nil:
				exit := voiceBridgeExit{
					Endpoint: voiceBridgeCaller, Operation: "read", Err: event.err,
					TerminalReason: event.terminalReason, CloseCode: event.closeCode,
					ObservedAt: time.Now().UTC(),
				}
				sourceExit = &exit
				if !relay.hasPendingPlayback() {
					activity.update("caller", false, time.Now())
					reporter.report(exit)
					return
				}
			case event.interrupt:
				discarded := relay.interruptPlayback(event.interruptItem, event.interruptGeneration)
				if caller.audioCapabilities().Version != 0 {
					_ = caller.write(websocket.TextMessage, voiceClearReceipt(event, discarded))
				}
				activity.update("caller", false, time.Now())
			case event.chunk != nil:
				if !activity.accept("caller", *event.chunk) {
					continue
				}
				relay.append(*event.chunk)
				activity.update("caller", true, time.Now())
			}
		case scheduled := <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			continuous := sourceExit == nil && continuousVoiceInput(activity.microphoneMode, voiceAudioCapabilities{}, true)
			frame, _, acks, applyConditions, ok := relay.nextInputFrame(continuous)
			if !ok {
				activity.update("caller", false, time.Time{})
				if sourceExit != nil {
					reporter.report(*sourceExit)
					return
				}
				continue
			}
			activity.frameActivity("caller", &relay)
			if applyConditions {
				frame = pipeline.process(frame)
			}
			pcm8 := resampler.Process(carrierBytesToPCM(frame))
			if len(pcm8) != 160 {
				reporter.report(voiceBridgeExit{Endpoint: voiceBridgeCarrier, Operation: "encode_audio", Err: fmt.Errorf("carrier frame has %d samples, expected 160", len(pcm8))})
				return
			}
			for len(pcm8) > 0 {
				count := 160
				if len(pcm8) < count {
					count = len(pcm8)
				}
				payload := base64.StdEncoding.EncodeToString(carrierPCMToUlaw(pcm8[:count]))
				if err := media.writeJSON(map[string]any{"event": "media", "streamSid": streamSID, "media": map[string]string{"track": "inbound", "payload": payload}}); err != nil {
					activity.update("caller", false, time.Now())
					reporter.report(voiceBridgeExit{
						Endpoint: voiceBridgeCarrier, Operation: "write_audio", Err: err,
					})
					return
				}
				pcm8 = pcm8[count:]
			}
			sent := time.Now()
			ticker.Reset(voiceFrameDuration)
			activity.inputFrame(voiceBridgeLegCallerToCarrier, "pcmu", 8000, 160, relay.lastSpeechBytes, continuous, scheduled, sent)
			activity.forwarded("caller", relay.lastSpeechBytes)
			if delivered != nil && (relay.lastSpeechBytes > 0 || applyConditions) {
				delivered.append(frame)
			}
			for _, playback := range acks {
				if sourceExit != nil {
					continue
				}
				ack := voicePlaybackReceipt(playback)
				if err := caller.write(websocket.TextMessage, ack); err != nil {
					reporter.report(voiceBridgeExit{
						Endpoint: voiceBridgeCaller, Operation: "write_playback_ack", Err: err,
					})
					activity.stopCaller(true)
					continue
				}
				activity.acknowledged("caller", playback)
			}
		}
	}
}

func relayCarrierToCaller(ctx context.Context, media *carrierMediaSocket, caller *voiceSocket, activity *voiceMediaActivity, capture *cappedAudio, result chan<- voiceBridgeExit) {
	defer activity.update("receptionist", false, time.Time{})
	activity.inputConnected(voiceBridgeLegCarrierToCaller, "pcm16", voiceSampleRate, continuousVoiceInput(activity.microphoneMode, caller.audioCapabilities(), false))
	stopClose := context.AfterFunc(ctx, func() { caller.conn.Close(); media.conn.Close() })
	defer stopClose()
	incoming := make(chan voiceRelayEvent, 128)
	go readCarrierAudio(ctx, media, capture, incoming)

	ticker := time.NewTicker(voiceFrameDuration)
	defer ticker.Stop()
	var relay voiceMediaRelay
	var sourceExit *voiceBridgeExit
	var marks []voiceRelayEvent
	var drainedBytes int64
	reporter := newVoiceBridgeExitReporter(ctx, result, voiceBridgeLegCarrierToCaller)
	defer func() { reporter.finish(sourceExit, voiceBridgeCarrier) }()
	for {
		input := (<-chan voiceRelayEvent)(incoming)
		if sourceExit != nil || relay.queue.bytes >= maxVoiceRelayBuffer {
			input = nil
		}
		select {
		case <-ctx.Done():
			return
		case event := <-input:
			if event.err != nil {
				exit := voiceBridgeExit{
					Endpoint: voiceBridgeCarrier, Operation: "read", Err: event.err,
					TerminalReason: event.terminalReason, CloseCode: event.closeCode,
					ObservedAt: time.Now().UTC(),
				}
				sourceExit = &exit
				if !relay.hasPendingPlayback() && len(marks) == 0 {
					activity.update("receptionist", false, time.Now())
					reporter.report(exit)
					return
				}
				continue
			}
			if event.markName != "" {
				marks = append(marks, event)
				continue
			}
			if event.chunk != nil {
				activity.accept("receptionist", *event.chunk)
				relay.append(*event.chunk)
				activity.update("receptionist", true, time.Now())
			}
		case scheduled := <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			// Marks acknowledge only media already paced to the caller. A closed
			// caller remains a capture sink and receives no fabricated receipt.
			for len(marks) > 0 && marks[0].markAfterBytes <= drainedBytes {
				mark := marks[0]
				marks = marks[1:]
				if activity.callerDisconnected() {
					continue
				}
				if err := media.writeJSON(map[string]any{"event": "mark", "streamSid": mark.chunk.itemID, "mark": map[string]string{"name": mark.markName}}); err != nil {
					reporter.report(voiceBridgeExit{Endpoint: voiceBridgeCarrier, Operation: "write_playback_ack", Err: err})
					return
				}
				activity.carrierAcknowledged(mark.markAfterBytes)
			}
			continuous := sourceExit == nil && continuousVoiceInput(activity.microphoneMode, caller.audioCapabilities(), false)
			frame, speechStarted, _, _, ok := relay.nextInputFrame(continuous)
			if !ok {
				activity.update("receptionist", false, time.Time{})
				if sourceExit != nil {
					reporter.report(*sourceExit)
					return
				}
				continue
			}
			activity.frameActivity("receptionist", &relay)
			drainedBytes += int64(relay.lastSpeechBytes)
			if activity.callerDisconnected() {
				continue
			}
			if speechStarted && caller.signalSpeechStarted() {
				if err := caller.write(websocket.TextMessage, []byte(`{"type":"input.speech_started"}`)); err != nil {
					reporter.report(voiceBridgeExit{
						Endpoint: voiceBridgeCaller, Operation: "write_speech_started", Err: err,
					})
					activity.stopCaller(true)
					continue
				}
			}
			if err := caller.write(websocket.BinaryMessage, frame); err != nil {
				reporter.report(voiceBridgeExit{
					Endpoint: voiceBridgeCaller, Operation: "write_audio", Err: err,
				})
				activity.stopCaller(true)
				continue
			}
			sent := time.Now()
			ticker.Reset(voiceFrameDuration)
			activity.inputFrame(voiceBridgeLegCarrierToCaller, "pcm16", voiceSampleRate, len(frame), relay.lastSpeechBytes, continuous, scheduled, sent)
			activity.forwarded("receptionist", relay.lastSpeechBytes)
		}
	}
}

func readCarrierAudio(ctx context.Context, media *carrierMediaSocket, capture *cappedAudio, incoming chan<- voiceRelayEvent) {
	resampler := newCarrierResampler(8000, 24000)
	var generatedBytes int64
	for {
		messageType, raw, err := media.conn.ReadMessage()
		if err != nil {
			reason, closeCode := voiceAudioTerminalDetails(err, sdk.RealtimeAudioTerminalMessage{})
			sendVoiceRelayEvent(ctx, incoming, voiceRelayEvent{
				err: err, terminalReason: reason, closeCode: closeCode,
			})
			return
		}
		if messageType != websocket.TextMessage {
			continue
		}
		var frame struct {
			Event     string `json:"event"`
			StreamSID string `json:"streamSid"`
			Media     *struct {
				Payload string `json:"payload"`
			} `json:"media"`
			Mark *struct {
				Name string `json:"name"`
			} `json:"mark"`
		}
		if json.Unmarshal(raw, &frame) != nil {
			continue
		}
		if frame.Event == "mark" && frame.Mark != nil {
			if !sendVoiceRelayEvent(ctx, incoming, voiceRelayEvent{markName: frame.Mark.Name, markAfterBytes: generatedBytes, chunk: &voiceAudioChunk{itemID: frame.StreamSID}}) {
				return
			}
			continue
		}
		if frame.Event == "stop" {
			sendVoiceRelayEvent(ctx, incoming, voiceRelayEvent{
				err: io.EOF, terminalReason: sdk.RealtimeTerminalCallerDone,
				closeCode: websocket.CloseNormalClosure,
			})
			return
		}
		if frame.Event != "media" || frame.Media == nil {
			continue
		}
		mu, decodeErr := base64.StdEncoding.DecodeString(frame.Media.Payload)
		if decodeErr != nil {
			continue
		}
		pcm24 := resampler.Process(carrierUlawToPCM(mu))
		data := carrierPCMToBytes(pcm24)
		generatedBytes += int64(len(data))
		if len(data) == 0 {
			continue
		}
		capture.append(data)
		if !sendVoiceRelayEvent(ctx, incoming, voiceRelayEvent{chunk: &voiceAudioChunk{audio: data}}) {
			return
		}
	}
}

type carrierResampler struct {
	inRate, outRate float64
	step, cutoff    float64
	half            int
	base            int64
	next            float64
	samples         []float64
}

func newCarrierResampler(inRate, outRate int) *carrierResampler {
	const half = 16
	cutoff := 0.94
	if outRate < inRate {
		cutoff *= float64(outRate) / float64(inRate)
	}
	return &carrierResampler{inRate: float64(inRate), outRate: float64(outRate), step: float64(inRate) / float64(outRate), cutoff: cutoff, half: half, base: -half, samples: make([]float64, half)}
}

func (r *carrierResampler) Process(input []int16) []int16 {
	for _, sample := range input {
		r.samples = append(r.samples, float64(sample))
	}
	last := r.base + int64(len(r.samples)) - 1
	out := make([]int16, 0, int(math.Ceil(float64(len(input))*r.outRate/r.inRate))+2)
	for r.next+float64(r.half) <= float64(last) {
		center := int64(math.Floor(r.next))
		var sum, weights float64
		for n := center - int64(r.half) + 1; n <= center+int64(r.half); n++ {
			index := n - r.base
			if index < 0 || index >= int64(len(r.samples)) {
				continue
			}
			distance := r.next - float64(n)
			weight := r.cutoff * carrierSinc(r.cutoff*distance) * carrierBlackman(distance/float64(r.half))
			sum += r.samples[index] * weight
			weights += weight
		}
		if math.Abs(weights) > 1e-12 {
			sum /= weights
		}
		out = append(out, carrierClamp(sum))
		r.next += r.step
	}
	keepFrom := int64(math.Floor(r.next)) - int64(r.half) - 1
	if drop := keepFrom - r.base; drop > 0 {
		if drop > int64(len(r.samples)) {
			drop = int64(len(r.samples))
		}
		r.samples = append(r.samples[:0], r.samples[drop:]...)
		r.base += drop
	}
	return out
}

func carrierSinc(value float64) float64 {
	if math.Abs(value) < 1e-12 {
		return 1
	}
	value *= math.Pi
	return math.Sin(value) / value
}

func carrierBlackman(position float64) float64 {
	if position <= -1 || position >= 1 {
		return 0
	}
	return 0.42 + 0.5*math.Cos(math.Pi*position) + 0.08*math.Cos(2*math.Pi*position)
}

func carrierClamp(value float64) int16 {
	if value > 32767 {
		return 32767
	}
	if value < -32768 {
		return -32768
	}
	return int16(math.Round(value))
}

func carrierBytesToPCM(data []byte) []int16 {
	out := make([]int16, len(data)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(data[i*2:]))
	}
	return out
}

func carrierPCMToBytes(pcm []int16) []byte {
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, pcm)
	return out.Bytes()
}

func carrierUlawToPCM(mu []byte) []int16 {
	out := make([]int16, len(mu))
	for i, value := range mu {
		value = ^value
		sign := int16(value & 0x80)
		exponent := int16((value >> 4) & 0x07)
		mantissa := int16(value & 0x0f)
		sample := ((mantissa << 3) + 0x84) << exponent
		sample -= 0x84
		if sign != 0 {
			sample = -sample
		}
		out[i] = sample
	}
	return out
}

func carrierPCMToUlaw(pcm []int16) []byte {
	out := make([]byte, len(pcm))
	for i, sample := range pcm {
		const bias = 0x84
		const clip = 32635
		sign := byte(0)
		value := int(sample)
		if value < 0 {
			value = -value
			sign = 0x80
		}
		if value > clip {
			value = clip
		}
		value += bias
		exponent := 7
		for mask := 0x4000; exponent > 0 && value&mask == 0; exponent-- {
			mask >>= 1
		}
		mantissa := (value >> (exponent + 3)) & 0x0f
		out[i] = ^(sign | byte(exponent<<4) | byte(mantissa))
	}
	return out
}

func carrierRMS(pcm []int16) float64 {
	if len(pcm) == 0 {
		return 0
	}
	var sum float64
	for _, sample := range pcm {
		value := float64(sample)
		sum += value * value
	}
	return math.Sqrt(sum / float64(len(pcm)))
}

func carrierTargetThread(active carrierActiveCalls, destination string) (string, error) {
	thread := ""
	for _, item := range active.Calls {
		if item.To != destination || item.ThreadID == "" {
			continue
		}
		if thread != "" {
			return "", errors.New("multiple active calls match simulated destination")
		}
		thread = item.ThreadID
	}
	if thread == "" {
		return "", errors.New("no realtime thread matches simulated inbound call")
	}
	return thread, nil
}
func (s *service) deliverCarrierCallback(ctx context.Context, runID, fixtureID, callID, eventType, external string, endpoint *sdk.RuntimeAppEndpoint, form url.Values, token string) error {
	gateway, err := carrierGatewayURL(external, endpoint)
	status := 0
	if err == nil {
		_, status, err = carrierPOST(ctx, gateway, external, form, token)
	}
	if err == nil && (status < 200 || status >= 300) {
		err = fmt.Errorf("callback returned HTTP %d", status)
	}
	data := map[string]any{"status": status, "call_sid": form.Get("CallSid"), "stream_sid": form.Get("StreamSid"), "delivered": err == nil}
	if err != nil {
		data["error"] = err.Error()
		eventType += ".failed"
	}
	saveErr := s.db.addProtocolEvent(&ProtocolFixtureEvent{RunID: runID, FixtureID: fixtureID, CallID: callID, Type: eventType, Direction: "fixture_to_app", Data: data})
	return errors.Join(err, saveErr)
}
