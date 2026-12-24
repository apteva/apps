package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type carrierPlaceRequest struct {
	CallID            string
	CallbackSecret    string
	ProjectID         string
	To                string
	From              string
	TimeoutSec        int
	MaxDurationSec    int
	AudioBridgeURL    string
	RecordingMode     string
	RecordingChannels string
	// MachineDetection is off, detect, or premium; MachineDetectionAction is
	// notify or hangup. Carriers that cannot detect reject non-off modes.
	MachineDetection       string
	MachineDetectionAction string
}

type carrierPlaceResult struct {
	CarrierSID       string
	CarrierRequestID string
	CarrierLegID     string
	CarrierSessionID string
}

type carrierAdapter interface {
	Slug() string
	Place(ctx *sdk.AppCtx, req carrierPlaceRequest) (*carrierPlaceResult, error)
	Hangup(ctx *sdk.AppCtx, row *callRow) error
}

// SIP adapters can defer network signaling until the local call ID and its
// owner are durable. REST carriers do not implement this optional hook.
type carrierPostPlacement interface {
	StartPlacedCall(ctx *sdk.AppCtx, row *callRow) error
}

// Optional carrier contract. Other adapters remain valid but explicitly report
// unsupported controls until they implement this interface.
type carrierCallController interface {
	StartHoldMusic(ctx *sdk.AppCtx, row *callRow, musicURL, commandID string) error
	StopHoldMusic(ctx *sdk.AppCtx, row *callRow, commandID string) error
	PauseRecording(ctx *sdk.AppCtx, row *callRow, commandID string) error
	ResumeRecording(ctx *sdk.AppCtx, row *callRow, commandID string) error
}

// Carrier capabilities describe operations that an adapter can actually
// complete. The public softphone contract stays the same for every carrier;
// unsupported operations are never presented as successful controls.
type carrierControlFeatures struct {
	HoldMusic      bool
	RecordingPause bool
}

type carrierControlCapabilityProvider interface {
	ControlFeatures() carrierControlFeatures
}

func carrierControlFeaturesForSlug(slug string) carrierControlFeatures {
	adapter, err := (&App{}).carrierForSlug(slug, 0, nil)
	if err != nil {
		return carrierControlFeatures{}
	}
	provider, ok := adapter.(carrierControlCapabilityProvider)
	if !ok {
		return carrierControlFeatures{}
	}
	return provider.ControlFeatures()
}

func (a *App) carrierFor(bound *sdk.BoundIntegration, credentialSlug string, fields map[string]string) (carrierAdapter, error) {
	slug := credentialSlug
	if slug == "" && bound != nil {
		slug = bound.AppSlug
	}
	slug = strings.ToLower(strings.TrimSpace(slug))
	connID := int64(0)
	if bound != nil {
		connID = bound.ConnectionID
	}
	return a.carrierForSlug(slug, connID, fields)
}

func (a *App) carrierForRow(ctx *sdk.AppCtx, bound *sdk.BoundIntegration, row *callRow) (carrierAdapter, error) {
	connID := row.CarrierConnectionID
	if connID == 0 && bound != nil {
		connID = bound.ConnectionID
	}
	slug := row.CarrierSlug
	if slug == "" && bound != nil {
		slug = bound.AppSlug
	}
	if rowUsesOutboundSIP(row) && slug != "didww" {
		return &sipOutboundCarrier{app: a, provider: slug}, nil
	}
	return a.carrierForSlug(slug, connID, nil)
}

func (a *App) carrierForSlug(slug string, connID int64, fields map[string]string) (carrierAdapter, error) {
	if fields["outbound_transport"] == inboundTransportSIPDirect && (slug == "telnyx" || slug == "twilio") {
		return &sipOutboundCarrier{app: a, provider: slug, fields: fields}, nil
	}
	switch slug {
	case "twilio":
		return &twilioCarrier{app: a, connID: connID}, nil
	case "signalwire":
		return &signalWireCarrier{app: a, connID: connID}, nil
	case "telnyx":
		return &telnyxCarrier{app: a, connID: connID, fields: fields}, nil
	case "plivo":
		return &plivoCarrier{app: a, connID: connID}, nil
	case "vonage":
		return &vonageCarrier{app: a, connID: connID}, nil
	case "bandwidth":
		return &bandwidthCarrier{app: a, connID: connID, fields: fields}, nil
	case "sinch":
		return &sinchCarrier{app: a, connID: connID, fields: fields}, nil
	case "didww":
		return &didwwCarrier{app: a, connID: connID, fields: fields}, nil
	default:
		return nil, fmt.Errorf("unsupported carrier %q", slug)
	}
}

type bandwidthCarrier struct {
	app    *App
	connID int64
	fields map[string]string
}

func (c *bandwidthCarrier) Slug() string { return "bandwidth" }

func (c *bandwidthCarrier) ControlFeatures() carrierControlFeatures {
	return carrierControlFeatures{RecordingPause: true}
}

func (c *bandwidthCarrier) StartHoldMusic(*sdk.AppCtx, *callRow, string, string) error {
	return errors.New("Bandwidth hold requires a conference-backed call and is not available")
}

func (c *bandwidthCarrier) StopHoldMusic(*sdk.AppCtx, *callRow, string) error {
	return errors.New("Bandwidth hold requires a conference-backed call and is not available")
}

func (c *bandwidthCarrier) PauseRecording(ctx *sdk.AppCtx, row *callRow, _ string) error {
	_, err := executeCarrierTool(ctx, c.connID, "update_call_recording", map[string]any{
		"callId": row.CarrierSID, "state": "paused",
	})
	return err
}

func (c *bandwidthCarrier) ResumeRecording(ctx *sdk.AppCtx, row *callRow, _ string) error {
	_, err := executeCarrierTool(ctx, c.connID, "update_call_recording", map[string]any{
		"callId": row.CarrierSID, "state": "recording",
	})
	return err
}

func (c *bandwidthCarrier) Place(ctx *sdk.AppCtx, req carrierPlaceRequest) (*carrierPlaceResult, error) {
	if req.MachineDetection != "" && req.MachineDetection != machineDetectionOff {
		return nil, errors.New("answering machine detection is not implemented for provider bandwidth")
	}
	applicationID := strings.TrimSpace(c.fields["application_id"])
	if applicationID == "" {
		return nil, errors.New("Bandwidth application_id is required for outbound calls")
	}
	data, err := executeCarrierTool(ctx, c.connID, "create_call", map[string]any{
		"to": req.To, "from": req.From, "applicationId": applicationID,
		"answerUrl":        c.app.bandwidthXMLURL(req.CallID, req.CallbackSecret, req.ProjectID),
		"answerMethod":     "POST",
		"disconnectUrl":    c.app.statusCallbackURL(req.CallID, req.CallbackSecret, req.ProjectID),
		"disconnectMethod": "POST",
		"callTimeout":      req.TimeoutSec,
		"username":         "apteva", "password": req.CallbackSecret,
	})
	if err != nil {
		return nil, fmt.Errorf("bandwidth create_call failed: %w", err)
	}
	var out struct {
		CallID string `json:"callId"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode bandwidth create_call response: %w", err)
	}
	if out.CallID == "" {
		return nil, errors.New("bandwidth create_call returned no call ID")
	}
	return &carrierPlaceResult{CarrierSID: out.CallID}, nil
}

func (c *bandwidthCarrier) Hangup(ctx *sdk.AppCtx, row *callRow) error {
	_, err := executeCarrierTool(ctx, c.connID, "update_call", map[string]any{
		"callId": row.CarrierSID, "state": "completed",
	})
	return err
}

// carrierCallTimeout bounds one command on a live call. Without it a carrier
// that does not respond holds the caller, and the call's lock, for the
// platform's much longer default. A placement cut off this way may still have
// reached the carrier: see endLatePlacement and the ring leg reconciliation.
const carrierCallTimeout = 10 * time.Second

// carrierCallTools are the commands that act on a live call. Reads, purchases
// and provisioning keep the platform's own limit.
var carrierCallTools = map[string]bool{
	"answer_call": true, "cancel_call_request": true, "create_call": true, "create_voice_call": true,
	"dial_call": true, "gather_using_speak": true, "hangup_call": true, "hangup_voice_call": true,
	"make_call": true, "patch_call_by_name": true, "pause_call_recording": true, "play_audio": true,
	"reject_call": true, "resume_call_recording": true, "send_call_dtmf": true, "send_dtmf": true,
	"speak_text": true, "start_streaming": true, "stop_audio": true, "update_call": true,
	"update_call_recording": true,
}

func executeCarrierTool(ctx *sdk.AppCtx, connID int64, tool string, input map[string]any, requests ...context.Context) (json.RawMessage, error) {
	started := time.Now()
	if carrierCallTools[tool] && (len(requests) == 0 || requests[0] == nil) {
		request, cancel := context.WithTimeout(context.Background(), carrierCallTimeout)
		defer cancel()
		requests = []context.Context{request}
	}
	var res *sdk.ExecuteResult
	var err error
	if len(requests) > 0 && requests[0] != nil {
		if err = requests[0].Err(); err != nil {
			return nil, err
		}
		if inventoryRequestsCancelable(ctx) {
			res, err = sdk.ExecuteIntegrationToolContext(requests[0], ctx.PlatformAPI(), connID, tool, input)
		} else {
			res, err = ctx.PlatformAPI().ExecuteIntegrationTool(connID, tool, input)
		}
	} else {
		res, err = ctx.PlatformAPI().ExecuteIntegrationTool(connID, tool, input)
	}
	observeAccountAPI(ctx, connID, tool, started, res, err)
	if res != nil && len(requests) > 0 && requests[0] != nil {
		if obs, ok := requests[0].Value(carrierCommandObservationKey{}).(*carrierCommandObservation); ok {
			obs.Status = res.Status
			obs.RequestID = boundedTransportID(firstNonEmpty(res.Headers["Request-Id"], res.Headers["X-Request-Id"], res.Headers["request-id"], res.Headers["x-request-id"]))
		}
	}
	if res != nil {
		recordCarrierCommand(ctx, connID, tool, input, res.Status, err == nil && res.Success)
	} else {
		recordCarrierCommand(ctx, connID, tool, input, 0, false)
	}
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, fmt.Errorf("%s returned no response", tool)
	}
	if !res.Success {
		return nil, &carrierHTTPError{status: res.Status, message: fmt.Sprintf("%s failed: status=%d body=%s", tool, res.Status, string(res.Data)), retryAfter: parseRetryAfter(res.Headers)}
	}
	return res.Data, nil
}

// sendCarrierDTMF is the provider-neutral call-control entry point used by
// softphones. Provider tool names differ, but callers should never have to
// know which carrier owns the active leg.
func (a *App) sendCarrierDTMF(ctx *sdk.AppCtx, row *callRow, digits string) error {
	if row == nil || strings.TrimSpace(row.CarrierSID) == "" {
		return errors.New("call has no carrier control id")
	}
	digits = strings.TrimSpace(digits)
	if !validDTMFDigits(digits) {
		return errors.New("digits must contain 1-32 DTMF characters (0-9, A-D, *, #, w or W)")
	}
	if a.callUsesDirectSIP(row) || row.Direction == "outbound" && row.CarrierSlug == "didww" {
		controller := &localSIPController{app: a}
		media, err := controller.media(row)
		if err != nil {
			return err
		}
		pacer := media.pacer.Load()
		if pacer == nil {
			return errors.New("SIP media not connected")
		}
		return pacer.queueDTMF(digits)
	}
	if strings.EqualFold(strings.TrimSpace(row.CarrierSlug), "twilio") {
		return a.sendTwilioDTMF(ctx, row, digits)
	}
	input := map[string]any{"digits": digits}
	tool := ""
	switch strings.ToLower(strings.TrimSpace(row.CarrierSlug)) {
	case "telnyx":
		tool = "send_dtmf"
		input["call_control_id"] = row.CarrierSID
		input["duration_millis"] = 250
		// Every keypad press is a distinct command. Reusing a deterministic id
		// for the same digit would make Telnyx correctly de-duplicate a user's
		// second press.
		input["command_id"] = telnyxCommandID(row.ID, "dtmf-"+digits+"-"+newCallID())
	case "plivo":
		tool = "send_call_dtmf"
		input["call_uuid"] = row.CarrierSID
	case "vonage":
		tool = "send_call_dtmf"
		input["uuid"] = row.CarrierSID
	default:
		return fmt.Errorf("carrier %q does not expose live DTMF through this integration", row.CarrierSlug)
	}
	_, err := executeCarrierTool(ctx, row.CarrierConnectionID, tool, input)
	if err != nil {
		return fmt.Errorf("send DTMF through %s: %w", row.CarrierSlug, err)
	}
	return nil
}

func validDTMFDigits(digits string) bool {
	if len(digits) == 0 || len(digits) > 32 {
		return false
	}
	for _, digit := range digits {
		if !strings.ContainsRune("0123456789ABCD*#wW", digit) {
			return false
		}
	}
	return true
}

type twilioCarrier struct {
	app    *App
	connID int64
}

func (c *twilioCarrier) Slug() string { return "twilio" }

func (c *twilioCarrier) Place(ctx *sdk.AppCtx, req carrierPlaceRequest) (*carrierPlaceResult, error) {
	twiml := c.app.twilioStreamTwiML(&callRow{
		ID: req.CallID, CallbackSecret: req.CallbackSecret, ProjectID: req.ProjectID,
		RecordingMode: req.RecordingMode, RecordingChannels: req.RecordingChannels,
	})
	input := map[string]any{
		"To":                   req.To,
		"From":                 req.From,
		"Twiml":                twiml,
		"StatusCallback":       c.app.statusCallbackURL(req.CallID, req.CallbackSecret, req.ProjectID),
		"StatusCallbackMethod": "POST",
		"StatusCallbackEvent":  []string{"initiated", "ringing", "answered", "completed"},
		"Timeout":              req.TimeoutSec,
		"TimeLimit":            callDurationOrDefault(req.MaxDurationSec),
	}
	applyTwilioMachineDetection(input, req, c.app.statusCallbackURL(req.CallID, req.CallbackSecret, req.ProjectID))
	data, err := executeCarrierTool(ctx, c.connID, "make_call", input)
	if err != nil {
		return nil, fmt.Errorf("twilio make_call failed: %w", err)
	}
	var out struct {
		SID string `json:"sid"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode twilio make_call response: %w", err)
	}
	if out.SID == "" {
		return nil, errors.New("twilio make_call returned no call SID")
	}
	return &carrierPlaceResult{CarrierSID: out.SID}, nil
}

func (c *twilioCarrier) Hangup(ctx *sdk.AppCtx, row *callRow) error {
	_, err := executeCarrierTool(ctx, c.connID, "update_call", map[string]any{
		"CallSid": row.CarrierSID,
		"Status":  "completed",
	})
	return err
}

type signalWireCarrier struct {
	app    *App
	connID int64
}

func (c *signalWireCarrier) Slug() string { return "signalwire" }

func (c *signalWireCarrier) Place(ctx *sdk.AppCtx, req carrierPlaceRequest) (*carrierPlaceResult, error) {
	cxml := fmt.Sprintf(`<Response><Connect><Stream url="%s" codec="L16@24000h" realtime="true"/></Connect></Response>`, xmlEscape(c.app.publicWSStreamURL("signalwire", req.CallID, req.CallbackSecret)))
	input := map[string]any{
		"To":                   req.To,
		"From":                 req.From,
		"Twiml":                cxml,
		"StatusCallback":       c.app.statusCallbackURL(req.CallID, req.CallbackSecret, req.ProjectID),
		"StatusCallbackMethod": "POST",
		"StatusCallbackEvent":  []string{"initiated", "ringing", "answered", "completed"},
		"Timeout":              req.TimeoutSec,
	}
	applyTwilioMachineDetection(input, req, c.app.statusCallbackURL(req.CallID, req.CallbackSecret, req.ProjectID))
	data, err := executeCarrierTool(ctx, c.connID, "make_call", input)
	if err != nil {
		return nil, fmt.Errorf("signalwire make_call failed: %w", err)
	}
	var out struct {
		SID string `json:"sid"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode signalwire make_call response: %w", err)
	}
	if out.SID == "" {
		return nil, errors.New("signalwire make_call returned no call SID")
	}
	return &carrierPlaceResult{CarrierSID: out.SID}, nil
}

func (c *signalWireCarrier) Hangup(ctx *sdk.AppCtx, row *callRow) error {
	_, err := executeCarrierTool(ctx, c.connID, "update_call", map[string]any{
		"Sid":    row.CarrierSID,
		"Status": "completed",
	})
	return err
}

type telnyxCarrier struct {
	app    *App
	connID int64
	fields map[string]string
}

func (c *telnyxCarrier) Slug() string { return "telnyx" }

func (c *telnyxCarrier) ControlFeatures() carrierControlFeatures {
	return carrierControlFeatures{HoldMusic: true, RecordingPause: true}
}

func (c *telnyxCarrier) Place(ctx *sdk.AppCtx, req carrierPlaceRequest) (*carrierPlaceResult, error) {
	connectionID := ""
	if c.fields != nil {
		connectionID = c.fields["connection_id"]
	}
	if connectionID == "" {
		return nil, fmt.Errorf("selected Telnyx number has no Call Control connection configured")
	}
	input := map[string]any{
		"connection_id":                          connectionID,
		"to":                                     req.To,
		"from":                                   req.From,
		"stream_url":                             c.app.publicWSStreamURL("telnyx", req.CallID, req.CallbackSecret),
		"stream_track":                           "inbound_track",
		"stream_establish_before_call_originate": true,
		"timeout_secs":                           req.TimeoutSec,
		"time_limit_secs":                        req.MaxDurationSec,
		"command_id":                             telnyxCommandID(req.CallID, "place"),
		"webhook_url":                            c.app.statusCallbackURL(req.CallID, req.CallbackSecret, req.ProjectID),
		"webhook_url_method":                     "POST",
	}
	applyTelnyxMediaProfile(input)
	applyTelnyxMachineDetection(input, req)
	if link := c.fields["link_to"]; link != "" {
		// A forward that shows the caller's own number: Telnyx accepts a
		// number it does not own on a call tied to the inbound call. The
		// audio still goes through Telephony, so Telnyx bridges nothing.
		input["link_to"] = link
		input["bridge_intent"] = true
	}
	if req.RecordingMode == recordingModeAlways {
		input["record"] = "record-from-answer"
		input["record_channels"] = telnyxRecordingChannels(req.RecordingChannels)
		input["record_format"] = "wav"
		input["record_track"] = "both"
	}
	data, err := executeCarrierTool(ctx, c.connID, "dial_call", input)
	if err != nil {
		return nil, fmt.Errorf("telnyx dial_call failed: %w", err)
	}
	var out struct {
		Data struct {
			CallControlID string `json:"call_control_id"`
			CallLegID     string `json:"call_leg_id"`
			CallSessionID string `json:"call_session_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode telnyx dial_call response: %w", err)
	}
	sid := out.Data.CallControlID
	if sid == "" {
		return nil, errors.New("telnyx dial_call returned no call control id")
	}
	return &carrierPlaceResult{CarrierSID: sid, CarrierLegID: out.Data.CallLegID, CarrierSessionID: out.Data.CallSessionID}, nil
}

func (c *telnyxCarrier) Hangup(ctx *sdk.AppCtx, row *callRow) error {
	_, err := executeCarrierTool(ctx, c.connID, "hangup_call", map[string]any{
		"call_control_id": row.CarrierSID,
		"command_id":      telnyxCommandID(row.ID, "hangup"),
	})
	return err
}

func (c *telnyxCarrier) StartHoldMusic(ctx *sdk.AppCtx, row *callRow, musicURL, commandID string) error {
	_, err := executeCarrierTool(ctx, c.connID, "play_audio", map[string]any{
		"call_control_id": row.CarrierSID, "audio_url": musicURL,
		"loop": "infinity", "target_legs": "self", "command_id": commandID,
		"client_state": row.HoldClientState,
	})
	return err
}

func (c *telnyxCarrier) StopHoldMusic(ctx *sdk.AppCtx, row *callRow, commandID string) error {
	_, err := executeCarrierTool(ctx, c.connID, "stop_audio", map[string]any{
		"call_control_id": row.CarrierSID, "stop": "all", "command_id": commandID,
		"client_state": row.HoldClientState,
	})
	return err
}

func (c *telnyxCarrier) PauseRecording(ctx *sdk.AppCtx, row *callRow, commandID string) error {
	data, err := executeCarrierTool(ctx, c.connID, "pause_call_recording", map[string]any{
		"call_control_id": row.CarrierSID, "command_id": commandID,
	})
	if err != nil {
		return err
	}
	return telnyxRecordingControlConfirmed(data)
}

func (c *telnyxCarrier) ResumeRecording(ctx *sdk.AppCtx, row *callRow, commandID string) error {
	data, err := executeCarrierTool(ctx, c.connID, "resume_call_recording", map[string]any{
		"call_control_id": row.CarrierSID, "command_id": commandID,
	})
	if err != nil {
		return err
	}
	return telnyxRecordingControlConfirmed(data)
}

func telnyxRecordingControlConfirmed(data json.RawMessage) error {
	var response struct {
		Data struct {
			Result string `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &response); err != nil || response.Data.Result != "ok" {
		return errors.New("Telnyx did not confirm the recording command")
	}
	return nil
}

type plivoCarrier struct {
	app    *App
	connID int64
}

func (c *plivoCarrier) Slug() string { return "plivo" }

func (c *plivoCarrier) Place(ctx *sdk.AppCtx, req carrierPlaceRequest) (*carrierPlaceResult, error) {
	input := map[string]any{
		"from":          req.From,
		"to":            req.To,
		"answer_url":    plivoReliableCallbackURL(c.app.plivoXMLURL(req.CallID, req.CallbackSecret, req.ProjectID)),
		"answer_method": "POST",
		"ring_url":      plivoReliableCallbackURL(c.app.statusCallbackURL(req.CallID, req.CallbackSecret, req.ProjectID)),
		"ring_method":   "POST",
		"hangup_url":    plivoReliableCallbackURL(c.app.statusCallbackURL(req.CallID, req.CallbackSecret, req.ProjectID)),
		"hangup_method": "POST",
		"ring_timeout":  req.TimeoutSec,
		"time_limit":    req.MaxDurationSec,
	}
	applyPlivoMachineDetection(input, req, plivoReliableCallbackURL(c.app.statusCallbackURL(req.CallID, req.CallbackSecret, req.ProjectID)))
	data, err := executeCarrierTool(ctx, c.connID, "make_call", input)
	if err != nil {
		return nil, fmt.Errorf("plivo make_call failed: %w", err)
	}
	var out struct {
		RequestUUID string `json:"request_uuid"`
		CallUUID    string `json:"call_uuid"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode plivo make_call response: %w", err)
	}
	if out.CallUUID == "" && out.RequestUUID == "" {
		return nil, errors.New("plivo make_call returned no request or call UUID")
	}
	return &carrierPlaceResult{CarrierSID: out.CallUUID, CarrierRequestID: out.RequestUUID}, nil
}

func (c *plivoCarrier) Hangup(ctx *sdk.AppCtx, row *callRow) error {
	_, err := executeCarrierTool(ctx, c.connID, "hangup_call", map[string]any{
		"call_uuid": row.CarrierSID,
	})
	return err
}

func telnyxCommandID(callID, action string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(callID) + "\x00" + strings.TrimSpace(action)))
	return hex.EncodeToString(sum[:16])
}

type vonageCarrier struct {
	app    *App
	connID int64
}

func (c *vonageCarrier) Slug() string { return "vonage" }

func (c *vonageCarrier) Place(ctx *sdk.AppCtx, req carrierPlaceRequest) (*carrierPlaceResult, error) {
	if req.MachineDetection != "" && req.MachineDetection != machineDetectionOff {
		return nil, errors.New("answering machine detection is not supported for provider vonage")
	}
	ncco := []map[string]any{{
		"action": "connect",
		"endpoint": []map[string]any{{
			"type":         "websocket",
			"uri":          c.app.publicWSStreamURL("vonage", req.CallID, req.CallbackSecret),
			"content-type": "audio/l16;rate=16000",
			"headers": map[string]string{
				"call_id": req.CallID,
			},
		}},
	}}
	data, err := executeCarrierTool(ctx, c.connID, "create_voice_call", map[string]any{
		"to": []map[string]string{{
			"type":   "phone",
			"number": vonageNumber(req.To),
		}},
		"from": map[string]string{
			"type":   "phone",
			"number": vonageNumber(req.From),
		},
		"ncco":      ncco,
		"event_url": []string{c.app.statusCallbackURL(req.CallID, req.CallbackSecret, req.ProjectID)},
	})
	if err != nil {
		return nil, fmt.Errorf("vonage create_voice_call failed: %w", err)
	}
	var out struct {
		UUID string `json:"uuid"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode vonage create_voice_call response: %w", err)
	}
	if out.UUID == "" {
		return nil, errors.New("vonage create_voice_call returned no UUID")
	}
	return &carrierPlaceResult{CarrierSID: out.UUID}, nil
}

func (c *vonageCarrier) Hangup(ctx *sdk.AppCtx, row *callRow) error {
	_, err := executeCarrierTool(ctx, c.connID, "hangup_voice_call", map[string]any{
		"uuid":   row.CarrierSID,
		"action": "hangup",
	})
	return err
}

func (a *App) handlePlivoXML(w http.ResponseWriter, r *http.Request) {
	callID := strings.TrimPrefix(r.URL.Path, "/xml/plivo/")
	callID = strings.TrimSuffix(callID, "/")
	if callID == "" {
		http.Error(w, "missing call_id", http.StatusBadRequest)
		return
	}
	row, err := a.db().findCall(callID)
	if err != nil || row == nil || row.CarrierSlug != "plivo" {
		http.Error(w, "unknown call_id", http.StatusNotFound)
		return
	}
	if err := a.authorizeCallRequest(r, row); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if callUUID := firstNonEmpty(r.FormValue("CallUUID"), r.URL.Query().Get("CallUUID")); callUUID != "" {
		// A signed request for another leg must not rebind this call's identity.
		if row.CarrierSID != "" && callUUID != row.CarrierSID {
			http.Error(w, "carrier call ID mismatch", http.StatusForbidden)
			return
		}
		if err := a.db().updateCarrierIdentity(callID, callUUID, row.CarrierRequestID); err != nil {
			http.Error(w, "persist Plivo call id", http.StatusInternalServerError)
			return
		}
	}
	if isTerminalStatus(row.Status) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte("<Response><Hangup/></Response>"))
		return
	}
	if err := a.db().updateStatus(callID, "in-progress", ""); err != nil {
		http.Error(w, "persist answer", 500)
		return
	}
	if row.IngressPath == "ring_group" {
		if err := a.claimAnsweredRingLeg(callID); err != nil {
			http.Error(w, "claim ring leg", 500)
			return
		}
	}
	row.Status = "in-progress"
	a.softphones.updateCallState(callID, row.Direction, row.Status)
	streamURL := xmlEscape(a.publicWSStreamURL("plivo", callID, row.CallbackSecret))
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(a.plivoStreamXML(row, streamURL)))
}

func telnyxRecordingChannels(channels string) string {
	if channels == "dual" {
		return "dual"
	}
	return "single"
}

func (a *App) plivoStreamXML(row *callRow, escapedStreamURL string) string {
	record := ""
	if row != nil && row.RecordingMode == recordingModeAlways {
		channelType := "mono"
		if row.RecordingChannels == "dual" {
			channelType = "stereo"
		}
		record = fmt.Sprintf(`<Record recordSession="true" redirect="false" fileFormat="wav" recordChannelType="%s" callbackUrl="%s" callbackMethod="POST"/>`,
			channelType, xmlEscape(a.plivoRecordingStatusURL(row.ID, row.CallbackSecret, row.ProjectID)))
	}
	return fmt.Sprintf(`<Response>%s<Stream bidirectional="true" keepCallAlive="true" contentType="audio/x-mulaw;rate=8000" audioTrack="inbound" statusCallbackUrl="%s" statusCallbackMethod="POST">%s</Stream></Response>`,
		record, xmlEscape(a.statusCallbackURL(row.ID, row.CallbackSecret, row.ProjectID)), escapedStreamURL)
}

func xmlEscape(s string) string {
	return strings.NewReplacer(
		`&`, `&amp;`,
		`<`, `&lt;`,
		`>`, `&gt;`,
		`"`, `&quot;`,
		`'`, `&apos;`,
	).Replace(s)
}

func vonageNumber(s string) string {
	return strings.TrimPrefix(strings.TrimSpace(s), "+")
}
