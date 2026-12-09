package main

// streamer.go — ephemeral streaming bubbles, ported from channel-chat's
// stream.go (the donor is unmodified; see DESIGN.md).
//
// Two feeds produce frames:
//
//   - Telemetry (token-level, "same UI experience" parity): the
//     platform's llm.tool_chunk / tool.call / tool.result events for
//     chat-* threads, subscribed through the SDK's optional
//     TelemetryClient behind platform.telemetry.read. The LLM streams
//     its conversations_send arguments token by token; we extract the
//     partial `text` field and republish whenever it grows.
//
//   - Stage-1 phase frames (automatic fallback): when the telemetry
//     bridge is unavailable (permission not granted, pre-bridge
//     server), the app still emits an acknowledgement frame when a
//     user message is forwarded and a Done frame when the agent's
//     durable reply lands — same bubble lifecycle, no token text.
//
// Frames are ephemeral: the hub fan-outs them on a separate SSE event
// channel ("stream"), nothing persists, and the durable message row is
// always what finally replaces the bubble.

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	sdk "github.com/apteva/app-sdk"
)

// StreamFrame mirrors channel-chat's wire shape so the dashboard's
// existing streaming-bubble machinery ports to the panel unchanged.
type StreamFrame struct {
	Snapshot        bool                `json:"snapshot,omitempty"`
	Frames          []StreamFrame       `json:"frames,omitempty"`
	Progress        *ResponseProgress   `json:"response_progress,omitempty"`
	Activity        *ToolActivity       `json:"tool_activity,omitempty"`
	ActivityHeading *ActivityHeading    `json:"activity_heading,omitempty"`
	Worker          *ConversationWorker `json:"worker,omitempty"`
	Receipt         *MessageReceipt     `json:"receipt,omitempty"`
	AfterMessageID  int64               `json:"after_message_id,omitempty"`
	Type            string              `json:"type"` // always "stream"
	ConversationID  string              `json:"chat_id"`
	AgentID         int64               `json:"agent_id,omitempty"`
	ThreadID        string              `json:"thread_id"`
	CallID          string              `json:"call_id"`
	RunID           string              `json:"run_id,omitempty"`
	Text            string              `json:"text"`
	Phase           string              `json:"phase,omitempty"`
	Done            bool                `json:"done"`
	CreatedAt       time.Time           `json:"created_at"`
}

type streamState struct {
	agentID        int64
	afterMessageID int64
	runID          string
	buf            strings.Builder
	parser         flatStringParser
	lastPublished  time.Time
	conversationID string
	threadID       string
	callID         string
	tool           string
	createdAt      time.Time
}

type streamer struct {
	responses          map[string]*responseProgressState
	completedTurns     map[string]completedResponseTurn
	progressSeq        uint64
	telemetryConnected bool
	// mainTelemetryConnected tracks the separate feed for agents' main
	// threads, which answer one operator conversation each. Without it,
	// main's responses settle on durable replies instead of Core receipts.
	mainTelemetryConnected bool
	// telemetrySeen holds the agents whose Core telemetry the feeds have
	// delivered. The server shows an install only its own project's
	// telemetry, so a project-scoped install never sees an agent without a
	// project (such as the Apteva Helper). Such an agent's responses must not
	// wait for a receipt that cannot arrive.
	telemetrySeen map[int64]bool
	// models holds the provider/model each agent thread used last.
	models   map[string]ModelUse
	hub      *hub
	resolve  func(int64, string) string
	throttle time.Duration
	mu       sync.Mutex
	buffers  map[string]*streamState
	lastEmit map[string]string
	touched  map[string]time.Time
	ackTimes map[string]time.Time
	// helperChat returns the conversation a helper works for when thread
	// started it there, or "".
	helperChat func(agent int64, thread, helper string) string
	// pendingAcks maps conversation → the outstanding ack frame's call
	// id. Ack ids are unique per emission (ackSeq): providers like
	// Gemini reuse call ids across responses, and the panel tombstones
	// settled ids — a constant id would suppress every bubble after
	// the first reply.
	pendingAcks      map[string]string
	ackSeq           uint64
	onFrame          func(StreamFrame)
	onActivityChange func(string)
	// onResponseDone receives a finished response's work (see TurnWork).
	onResponseDone func(chat string, agent, messageID, afterMessageID int64, work TurnWork)
	// waitingGrace: see the constant. Tests set 0 to show waits at once.
	waitingGrace time.Duration
}

// responseActive reports whether the mapped agent currently owns a live
// response. It is intentionally a snapshot: the durable queue remains the
// source of truth if a response settles between this check and the insert.
func (s *streamer) responseActive(chat string, agent int64) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.responses[responseProgressKey(chat, agent)]
	// A waiting response's thread is asleep: messages go straight to it.
	return p != nil && p.Phase != "idle" && !p.waiting()
}

func (s *streamer) publish(frame StreamFrame) {
	s.hub.publishStream(frame)
	if s.onFrame != nil {
		s.onFrame(frame)
	}
}

func newStreamer(h *hub) *streamer {
	return &streamer{
		hub:            h,
		responses:      map[string]*responseProgressState{},
		completedTurns: map[string]completedResponseTurn{},
		buffers:        map[string]*streamState{},
		lastEmit:       map[string]string{},
		touched:        map[string]time.Time{}, ackTimes: map[string]time.Time{},
		pendingAcks: map[string]string{}, telemetrySeen: map[int64]bool{}, models: map[string]ModelUse{},
		waitingGrace: waitingGrace,
	}
}

// All ephemeral maps have a time and size bound, including final-only calls.
func (s *streamer) pruneLocked() {
	now := time.Now()
	for key, turn := range s.completedTurns {
		if now.Sub(turn.settledAt) > 24*time.Hour || len(s.completedTurns) > 1024 {
			delete(s.completedTurns, key)
		}
	}
	for key, p := range s.responses {
		last := p.touched
		if p.waiting() && p.WakeAt.After(last) {
			// Kept until the thread's timer, then as long as any response.
			last = p.WakeAt
		}
		if now.Sub(last) > 5*time.Minute || len(s.responses) > 1024 {
			delete(s.responses, key)
		}
	}
	for key, at := range s.touched {
		if now.Sub(at) > 5*time.Minute || len(s.touched) > 1024 {
			delete(s.touched, key)
			delete(s.buffers, key)
			delete(s.lastEmit, key)
		}
	}
	for key, at := range s.ackTimes {
		if now.Sub(at) > 5*time.Minute || len(s.ackTimes) > 1024 {
			delete(s.ackTimes, key)
			delete(s.pendingAcks, key)
		}
	}
}
func (s *streamer) runLocked(key string) *streamState {
	s.pruneLocked()
	s.touched[key] = time.Now()
	if state := s.buffers[key]; state != nil {
		return state
	}
	s.ackSeq++
	state := &streamState{runID: strconv.FormatUint(s.ackSeq, 10), createdAt: time.Now()}
	s.buffers[key] = state
	return state
}

// visibleConversationTool: which tool calls stream into a bubble.
// conversations_send is this app's own surface; the channels_* names
// keep the streamer correct once the server relay (migration phase 1)
// forwards legacy-shaped calls. Matched by suffix because the MCP
// gateway prefixes tool names with the app name — telemetry reports
// "conversations_conversations_send", not the bare name.
func visibleConversationTool(name string) bool {
	for _, base := range []string{"conversations_send", "channels_send", "channels_respond"} {
		if name == base || strings.HasSuffix(name, "_"+base) {
			return true
		}
	}
	return false
}

func hiddenTerminalTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "pace", "done":
		return true
	default:
		return false
	}
}

// conversationForThread maps "chat-conv-<hex>" → "conv-<hex>". Empty
// means the thread is not a conversation thread and the event is
// ignored — main and worker threads must never leak partial text into
// a chat.
func conversationForThread(threadID string) string {
	if rest, ok := strings.CutPrefix(threadID, "chat-"); ok && rest != "" {
		return rest
	}
	return ""
}

func streamCallKey(agentID int64, threadID, callID string) string {
	// Provider call IDs are only unique within one model response —
	// scope by agent and thread so two cores reusing an id cannot
	// clobber each other's bubbles.
	return strconv.FormatInt(agentID, 10) + "\x00" + threadID + "\x00" + callID
}

// Ingest consumes one telemetry event. Irrelevant events are no-ops so
// the feed loop needs no per-event gating.
func (s *streamer) Ingest(eventType string, agentID int64, threadID, dataJSON string, ts time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.telemetrySeen[agentID] = true
	s.mu.Unlock()
	s.observeModel(eventType, agentID, threadID, dataJSON)
	if eventType == "event.settled" {
		s.settleTrackedEvent(agentID, threadID, dataJSON)
		return
	}
	if eventType == "event.received" {
		s.endWaitsOnInput(agentID, threadID, ts)
		s.startHelperReportResponse(agentID, threadID, dataJSON, ts)
	}
	var conversationID string
	if threadID == mainThreadID {
		// Main also runs the agent's background work. Only the open response
		// to a message in the conversation main answers receives main's
		// events; webhook, timer and other background turns never claim it.
		// Resolved in memory: main's feed carries every agent's main thread.
		if conversationID, _ = s.mainResponseChat(agentID); conversationID == "" {
			return
		}
	} else {
		conversationID = conversationForThread(threadID)
		if s.resolve != nil {
			conversationID = s.resolve(agentID, threadID)
		}
		if conversationID == "" {
			return
		}
	}
	if eventType == "llm.done" {
		// Counted into the open response's usage; responses advance on the
		// events below.
		s.addResponseTokens(conversationID, agentID, threadID, dataJSON)
		return
	}
	s.observeResponseWake(eventType, agentID, threadID, dataJSON, ts)
	// Proactive turns (subscription, webhook, timer, or an agent-created
	// conversation) have no inbound user message to seed response progress.
	// llm.start is their first reliable signal, so create the same response
	// owner that an inbound acknowledgement would have created. Without this
	// state the first model pass is invisible until a tool call or durable
	// conversations_send row arrives.
	if eventType == "llm.start" && s.resolve != nil {
		if s.startProactiveResponse(conversationID, threadID, agentID, ts) {
			return
		}
	}
	s.mu.Lock()
	p := s.responses[responseProgressKey(conversationID, agentID)]
	queued := p != nil && p.inboundPreview != "" && !p.inboundReceived
	s.mu.Unlock()
	if queued && eventType != "event.received" {
		return
	}
	s.ingestProgress(eventType, agentID, threadID, conversationID, dataJSON, ts)
	switch eventType {
	case "llm.tool_chunk":
		s.onChunk(agentID, threadID, conversationID, dataJSON, ts)
	case "tool.call":
		s.onFinalArgs(agentID, threadID, conversationID, dataJSON, ts)
	case "tool.result":
		s.onToolEnd(agentID, threadID, conversationID, dataJSON, ts)
	}
}

// hasActiveResponse reports whether a response (inbound or proactive) is
// currently open for the agent in the conversation.
func (s *streamer) hasActiveResponse(chat string, agent int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.responses[responseProgressKey(chat, agent)]
	return p != nil && p.Phase != "idle"
}

// startProactiveResponse claims a response for a turn that did not originate
// from an inbound Conversations message. It returns true when it created the
// state, allowing the caller to avoid emitting a duplicate llm.start frame.
func (s *streamer) startProactiveResponse(chat, thread string, agent int64, ts time.Time) bool {
	s.mu.Lock()
	s.pruneLocked()
	key := responseProgressKey(chat, agent)
	if p := s.responses[key]; p != nil && p.Phase != "idle" {
		s.mu.Unlock()
		return false
	}
	if turn, ok := s.completedTurns[streamCallKey(agent, thread, "")]; ok &&
		(!turn.wakeAt.After(turn.settledAt) || ts.Before(turn.wakeAt)) {
		// A final reply/approval already completed the user-facing response.
		// Another model iteration deciding to pace is not a new proactive turn.
		s.mu.Unlock()
		return false
	}
	s.ackSeq++
	id := "ack-" + chat + "-" + strconv.FormatUint(s.ackSeq, 10)
	p := &responseProgressState{
		ResponseProgress: ResponseProgress{Phase: "thinking", RunID: id, StartedAt: ts},
		agentID:          agent, threadID: thread, chatID: chat,
		modelStarted: true, touched: ts, lastEvent: ts,
	}
	s.responses[key] = p
	s.pendingAcks[chat+":"+strconv.FormatInt(agent, 10)] = id
	s.ackTimes[chat+":"+strconv.FormatInt(agent, 10)] = ts
	s.progressSeq++
	p.Revision = s.progressSeq
	frame := s.progressFrame(p)
	s.mu.Unlock()
	s.publish(frame)
	if s.onActivityChange != nil {
		s.onActivityChange(chat)
	}
	return true
}

// helperReportThread returns the helper a message delivered to a thread comes
// from: a helper's result ("[thread:<id> done] ...") or a message it sent
// ("[from:<id>] ..."), as Core's event.received telemetry previews them.
func helperReportThread(dataJSON string) string {
	var d struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(dataJSON), &d) != nil {
		return ""
	}
	if rest, ok := strings.CutPrefix(d.Message, "[thread:"); ok {
		if id, _, found := strings.Cut(rest, " done]"); found && !strings.ContainsAny(id, " ]") {
			return id
		}
		return ""
	}
	if rest, ok := strings.CutPrefix(d.Message, "[from:"); ok {
		if id, _, found := strings.Cut(rest, "]"); found && id != mainThreadID && !conversationThread(id) {
			return id
		}
	}
	return ""
}

// startHelperReportResponse shows Thinking in a conversation when the thread
// answering it (main or its conversation thread) reads a report from a helper
// it started there: the turn that follows works on the person's request,
// though no new message started it. Without this the helpers' rows end and
// nothing shows until the reply lands. A response already open keeps its
// owner; a turn that only paces settles this one.
func (s *streamer) startHelperReportResponse(agent int64, thread, dataJSON string, ts time.Time) {
	if s.helperChat == nil || (thread != mainThreadID && conversationForThread(thread) == "") {
		return
	}
	helper := helperReportThread(dataJSON)
	if helper == "" {
		return
	}
	chat := s.helperChat(agent, thread, helper)
	if chat == "" {
		return
	}
	s.mu.Lock()
	s.pruneLocked()
	key := responseProgressKey(chat, agent)
	if p := s.responses[key]; p != nil && p.Phase != "idle" {
		s.mu.Unlock()
		return
	}
	if thread == mainThreadID {
		for _, p := range s.responses {
			if p.threadID == mainThreadID && p.agentID == agent && p.Phase != "idle" {
				s.mu.Unlock()
				return
			}
		}
	}
	s.ackSeq++
	id := "helpers-" + chat + "-" + strconv.FormatUint(s.ackSeq, 10)
	p := &responseProgressState{
		ResponseProgress: ResponseProgress{Phase: "thinking", RunID: id, StartedAt: ts},
		agentID:          agent, threadID: thread, chatID: chat,
		inboundReceived: true, helperReport: true, touched: ts, lastEvent: ts,
	}
	s.responses[key] = p
	s.progressSeq++
	p.Revision = s.progressSeq
	frame := s.progressFrame(p)
	s.mu.Unlock()
	s.publish(frame)
	if s.onActivityChange != nil {
		s.onActivityChange(chat)
	}
}

func (s *streamer) onChunk(agentID int64, threadID, conversationID, dataJSON string, ts time.Time) {
	var d struct {
		Tool       string `json:"tool"`
		Name       string `json:"name"`
		ID         string `json:"id"`
		CallID     string `json:"call_id"`
		ToolCallID string `json:"tool_call_id"`
		Chunk      string `json:"chunk"`
		Delta      string `json:"delta"`
		Text       string `json:"text"`
	}
	if err := json.Unmarshal([]byte(dataJSON), &d); err != nil {
		return
	}
	tool := firstNonEmptyString(d.Tool, d.Name)
	callID := firstNonEmptyString(d.ID, d.CallID, d.ToolCallID)
	chunk := firstNonEmptyString(d.Chunk, d.Delta, d.Text)
	if !visibleConversationTool(tool) || callID == "" {
		return
	}
	key := streamCallKey(agentID, threadID, callID)
	s.mu.Lock()
	s.pruneLocked()
	if s.buffers[key] == nil && len(s.buffers) >= 32 {
		s.mu.Unlock()
		return
	}
	st := s.runLocked(key)
	s.identifyStream(st, agentID, threadID, conversationID, callID, ts)
	if st.buf.Len()+len(chunk) > maxMessageBytes {
		delete(s.buffers, key)
		delete(s.lastEmit, key)
		s.mu.Unlock()
		return
	}
	st.buf.WriteString(chunk)
	st.parser.consume(st.buf.String())
	if (s.resolve != nil && !st.parser.destinationSeen) || (st.parser.destinationSeen && st.parser.destination != conversationID) || st.parser.card() {
		s.mu.Unlock()
		return
	}
	text := st.parser.text.String()
	changed := text != "" && text != s.lastEmit[key] && (st.parser.textComplete || time.Since(st.lastPublished) >= s.throttle)
	if changed {
		st.lastPublished = time.Now()
		s.lastEmit[key] = text
	}
	s.mu.Unlock()
	if !changed {
		return
	}
	s.publish(StreamFrame{
		Type: "stream", ConversationID: conversationID, AgentID: agentID, ThreadID: threadID,
		CallID: callID, RunID: st.runID, Text: text, CreatedAt: st.createdAt, AfterMessageID: st.afterMessageID,
	})
}

// onFinalArgs fires on tool.call — the args are complete, so this is
// the guaranteed-clean extraction moment before the DB row lands.
func (s *streamer) onFinalArgs(agentID int64, threadID, conversationID, dataJSON string, ts time.Time) {
	var d struct {
		Name       string          `json:"name"`
		Tool       string          `json:"tool"`
		ID         string          `json:"id"`
		CallID     string          `json:"call_id"`
		ToolCallID string          `json:"tool_call_id"`
		Args       json.RawMessage `json:"args"`
		Arguments  json.RawMessage `json:"arguments"`
		Input      json.RawMessage `json:"input"`
		Params     json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal([]byte(dataJSON), &d); err != nil {
		return
	}
	name := firstNonEmptyString(d.Name, d.Tool)
	callID := firstNonEmptyString(d.ID, d.CallID, d.ToolCallID)
	if !visibleConversationTool(name) || callID == "" {
		return
	}
	text, ok := decodeSendArgs(firstRawJSON(d.Args, d.Arguments, d.Input, d.Params), conversationID)
	if !ok || text == "" || len(text) > maxMessageBytes {
		return
	}
	key := streamCallKey(agentID, threadID, callID)
	s.mu.Lock()
	s.pruneLocked()
	if s.buffers[key] == nil && len(s.buffers) >= 32 {
		s.mu.Unlock()
		return
	}
	st := s.runLocked(key)
	s.identifyStream(st, agentID, threadID, conversationID, callID, ts)
	changed := text != s.lastEmit[key]
	if changed {
		s.lastEmit[key] = text
	}
	s.mu.Unlock()
	if !changed {
		return
	}
	s.publish(StreamFrame{
		Type: "stream", ConversationID: conversationID, AgentID: agentID, ThreadID: threadID,
		CallID: callID, RunID: st.runID, Text: text, CreatedAt: st.createdAt, AfterMessageID: st.afterMessageID,
	})
}

// onToolEnd clears state and tells the UI to drop the bubble — the
// durable row is the authoritative replacement.
func (s *streamer) onToolEnd(agentID int64, threadID, conversationID, dataJSON string, ts time.Time) {
	var d struct {
		Name       string `json:"name"`
		Tool       string `json:"tool"`
		ID         string `json:"id"`
		CallID     string `json:"call_id"`
		ToolCallID string `json:"tool_call_id"`
	}
	if err := json.Unmarshal([]byte(dataJSON), &d); err != nil {
		return
	}
	name := firstNonEmptyString(d.Name, d.Tool)
	callID := firstNonEmptyString(d.ID, d.CallID, d.ToolCallID)
	if callID == "" {
		return
	}
	// Terminal hidden tools such as pace do not render a tool card, but their
	// result still ends the model pass represented by the Thinking
	// acknowledgement. Internal lookups (for example search_tools) also have
	// hidden results, but the model continues immediately after them and must
	// keep its visible progress.
	if hiddenTerminalTool(name) {
		s.settleAck(conversationID, agentID)
		return
	}
	if !visibleConversationTool(name) {
		return
	}
	key := streamCallKey(agentID, threadID, callID)
	s.mu.Lock()
	runID := ""
	if st := s.buffers[key]; st != nil {
		runID = st.runID
	}
	delete(s.touched, key)
	delete(s.buffers, key)
	delete(s.lastEmit, key)
	s.mu.Unlock()
	s.publish(StreamFrame{
		Type: "stream", ConversationID: conversationID, AgentID: agentID, ThreadID: threadID,
		CallID: callID, RunID: runID, Done: true, CreatedAt: ts,
	})
}

// completeStream ends the live text of the tool call whose durable message
// just landed in chat. The saved text is final: the bubble shows it and
// closes even when the call's own telemetry (last chunks, tool.call,
// tool.result) arrives after the send settled main's response, which drops
// it, or never arrives. Without this the cut-off text stayed beside the
// saved reply and every snapshot re-sent it until the buffer was pruned.
func (s *streamer) completeStream(chat string, agentID int64, threadID, callID, text string) {
	if s == nil || callID == "" {
		return
	}
	key := streamCallKey(agentID, threadID, callID)
	s.mu.Lock()
	st := s.buffers[key]
	if st == nil || st.conversationID != chat {
		s.mu.Unlock()
		return
	}
	last := s.lastEmit[key]
	runID, createdAt, after := st.runID, st.createdAt, st.afterMessageID
	delete(s.touched, key)
	delete(s.buffers, key)
	delete(s.lastEmit, key)
	s.mu.Unlock()
	if last != "" && text != "" && last != text {
		s.publish(StreamFrame{
			Type: "stream", ConversationID: chat, AgentID: agentID, ThreadID: threadID,
			CallID: callID, RunID: runID, Text: text, CreatedAt: createdAt, AfterMessageID: after,
		})
	}
	s.publish(StreamFrame{
		Type: "stream", ConversationID: chat, AgentID: agentID, ThreadID: threadID,
		CallID: callID, RunID: runID, Done: true, CreatedAt: time.Now(),
	})
}

// ─── Stage-1 phase frames (fallback + instant feedback) ──────────────

// emitAck publishes the acknowledgement bubble shown between "user
// message forwarded" and "agent reply landed". Each emission mints a
// fresh call id and records it as the conversation's pending ack.
func (s *streamer) emitAck(conversationID, threadID string, agentID int64, afterMessageIDs ...int64) {
	afterID := int64(0)
	if len(afterMessageIDs) > 0 {
		afterID = afterMessageIDs[0]
	}
	s.emitResponseAck(conversationID, threadID, agentID, afterID, "")
}

func (s *streamer) emitInboundAck(chat, thread string, agent int64, msg *Message) {
	s.emitEventAck(chat, thread, agent, msg.ID, inboundEventText(msg))
}

// emitEventAck opens the response to an event the agent answers in chat,
// gated on Core's receipt of that event. Once received, the thread's
// telemetry (main's included) belongs to this response, so Thinking and tool
// rows show while the agent works. Used for chat messages and answered
// components; text is the event message as sent to Core.
func (s *streamer) emitEventAck(chat, thread string, agent, afterID int64, text string) {
	preview := eventReceivedPreview(text)
	s.mu.Lock()
	connected := s.feedConnectedLocked(thread)
	s.mu.Unlock()
	if !connected {
		preview = "" // Keep durable-reply settlement without this thread's telemetry.
	}
	s.emitResponseAck(chat, thread, agent, afterID, preview)
}

// eventReceivedPreview is the start of an event message as Core reports it in
// event.received: at most the first 100 bytes.
func eventReceivedPreview(text string) string {
	if len(text) > 100 {
		text = text[:100]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
	}
	return text
}

func (s *streamer) emitResponseAck(conversationID, threadID string, agentID, afterID int64, preview string) {
	s.mu.Lock()
	s.pruneLocked()
	s.ackSeq++
	id := "ack-" + conversationID + "-" + strconv.FormatUint(s.ackSeq, 10)
	now := time.Now()
	s.responses[responseProgressKey(conversationID, agentID)] = &responseProgressState{ResponseProgress: ResponseProgress{Phase: "thinking", RunID: id, AfterMessageID: afterID, StartedAt: now}, agentID: agentID, threadID: threadID, chatID: conversationID, touched: now, lastEvent: now, inboundPreview: preview}
	s.progressSeq++
	s.responses[responseProgressKey(conversationID, agentID)].Revision = s.progressSeq
	progress := s.progressFrame(s.responses[responseProgressKey(conversationID, agentID)])
	s.pendingAcks[conversationID+":"+strconv.FormatInt(agentID, 10)] = id
	s.ackTimes[conversationID+":"+strconv.FormatInt(agentID, 10)] = time.Now()
	s.mu.Unlock()
	s.publish(StreamFrame{
		Type: "stream", ConversationID: conversationID, AgentID: agentID, ThreadID: threadID,
		CallID: id, Phase: "acknowledgement", AfterMessageID: afterID,
		Progress:  progress.Progress,
		CreatedAt: time.Now(),
	})
	if s.onActivityChange != nil {
		s.onActivityChange(conversationID)
	}
}

// Called with mu held. The first source timestamp anchors text in the same
// timeline as durable messages and tools, including after reconnect.
func (s *streamer) identifyStream(st *streamState, agent int64, thread, chat, call string, ts time.Time) {
	if st.conversationID != "" {
		return
	}
	st.agentID, st.threadID, st.conversationID, st.callID = agent, thread, chat, call
	st.createdAt = ts
	if p := s.responses[responseProgressKey(chat, agent)]; p != nil {
		st.afterMessageID = p.AfterMessageID
	}
}

// Subscribe before taking this snapshot so events racing the snapshot are
// queued. Stream snapshots never participate in the durable change cursor.
func (s *streamer) snapshot(chat string) StreamFrame {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	// Older clients ignore this as an unrelated done frame rather than
	// accidentally rendering the snapshot envelope as an empty text bubble.
	frame := StreamFrame{Type: "stream", ConversationID: chat, Snapshot: true, Done: true, CallID: "snapshot", CreatedAt: time.Now()}
	for _, p := range s.responses {
		if p.chatID == chat {
			frame.Frames = append(frame.Frames, s.progressFrame(p))
		}
	}
	for key, st := range s.buffers {
		if st.conversationID == chat && s.lastEmit[key] != "" {
			frame.Frames = append(frame.Frames, StreamFrame{Type: "stream", ConversationID: chat, AgentID: st.agentID, ThreadID: st.threadID, CallID: st.callID, RunID: st.runID, Text: s.lastEmit[key], CreatedAt: st.createdAt, AfterMessageID: st.afterMessageID})
		}
	}
	return frame
}

// activeConversationIDs is a compact, ephemeral projection for conversation
// lists. The HTTP handler applies the requesting user's visibility and agent
// filters before returning any IDs; this method never exposes stream content.
func (s *streamer) activeConversationIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	active := make(map[string]bool)
	for _, progress := range s.responses {
		// A waiting thread is asleep, not working.
		if progress.Phase != "idle" && !progress.waiting() && progress.chatID != "" {
			active[progress.chatID] = true
		}
	}
	ids := make([]string, 0, len(active))
	for id := range active {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// settleAck settles the conversation's outstanding ack, if any. A
// no-op when nothing is pending — durable rows land for many reasons.
func (s *streamer) settleAck(conversationID string, agents ...int64) {
	s.mu.Lock()
	var frames []StreamFrame
	for key, id := range s.pendingAcks {
		if !strings.HasPrefix(key, conversationID+":") {
			continue
		}
		agent, _ := strconv.ParseInt(strings.TrimPrefix(key, conversationID+":"), 10, 64)
		if len(agents) > 0 && agent != agents[0] {
			continue
		}
		delete(s.pendingAcks, key)
		delete(s.ackTimes, key)
		frames = append(frames, StreamFrame{Type: "stream", ConversationID: conversationID, AgentID: agent, CallID: id, Done: true, CreatedAt: time.Now()})
	}
	s.mu.Unlock()
	for _, f := range frames {
		s.publish(f)
	}
}

// ─── telemetry feed ──────────────────────────────────────────────────

// runTelemetryFeed subscribes to the platform's telemetry bridge and
// pipes events into the streamer. The platform can briefly return 401 while
// an app install is being registered after a sidecar restart. Keep retrying
// those transient startup failures instead of permanently falling back to
// phase frames for the lifetime of the process.
func (a *App) runTelemetryFeed(ctx *sdk.AppCtx) bool {
	tc, ok := ctx.PlatformAPI().(sdk.TelemetryClient)
	if !ok {
		return false
	}
	feedCtx, cancel := context.WithCancel(context.Background())
	a.telemetryStop = cancel
	responseEvents := append([]string{"event.received", "event.settled", "llm.start", "llm.done", "llm.provider_error", "llm.tool_chunk", "llm.tool_ready", "tool.call", "tool.result", "llm.error", "llm.err", "thread.done"}, compactionEvents...)
	go a.connectTelemetryFeed(ctx, tc, feedCtx, sdk.TelemetrySubscription{
		Events: responseEvents, ThreadPrefix: "chat-",
	}, chatFeed)
	// Main answers one operator conversation per agent. Its events reach that
	// conversation only while main owns its open response.
	go a.connectTelemetryFeed(ctx, tc, feedCtx, sdk.TelemetrySubscription{
		Events: responseEvents, ThreadPrefix: mainThreadID,
	}, mainFeed)
	go a.connectTelemetryFeed(ctx, tc, feedCtx, sdk.TelemetrySubscription{
		Events:       []string{"realtime.user", "realtime.assistant", "tool.call", "tool.result", "thread.done"},
		ThreadPrefix: "voice-",
	}, voiceFeed)
	return true
}

type telemetryFeed int

const (
	chatFeed telemetryFeed = iota
	mainFeed
	voiceFeed
)

func (a *App) setFeedConnected(feed telemetryFeed, connected bool) {
	a.streamer.mu.Lock()
	defer a.streamer.mu.Unlock()
	switch feed {
	case chatFeed:
		a.streamer.telemetryConnected = connected
	case mainFeed:
		a.streamer.mainTelemetryConnected = connected
	}
}

const (
	telemetryRetryInitial = 250 * time.Millisecond
	telemetryRetryMax     = 30 * time.Second
)

type telemetrySubscriber interface {
	SubscribeTelemetry(context.Context, sdk.TelemetrySubscription) (<-chan sdk.TelemetryStreamEvent, error)
}

// connectTelemetryFeed owns one filtered subscription. 403/404/405 mean the
// permission or bridge is genuinely unavailable; other startup failures,
// including 401 while registration settles, are retried with backoff.
func (a *App) connectTelemetryFeed(ctx *sdk.AppCtx, tc telemetrySubscriber, feedCtx context.Context, sub sdk.TelemetrySubscription, feed telemetryFeed) {
	voice := feed == voiceFeed
	backoff := telemetryRetryInitial
	for {
		if feedCtx.Err() != nil {
			return
		}
		ch, err := tc.SubscribeTelemetry(feedCtx, sub)
		if err == nil {
			a.setFeedConnected(feed, true)
			ctx.Logger().Info("telemetry bridge connected", "thread_prefix", sub.ThreadPrefix)
			if voice {
				a.consumeVoiceTelemetry(ctx, ch)
			} else {
				a.consumeChatTelemetry(ctx, ch, feed)
			}
			return
		}
		if feedCtx.Err() != nil {
			return
		}
		if !retryTelemetrySubscription(err) {
			if voice {
				ctx.Logger().Warn("voice telemetry unavailable; voice transcript is not captured", "err", err)
			} else {
				ctx.Logger().Info("chat telemetry unavailable — streaming falls back to phase frames", "err", err)
			}
			return
		}
		ctx.Logger().Info("telemetry bridge not ready — retrying", "err", err, "backoff", backoff.String())
		timer := time.NewTimer(backoff)
		select {
		case <-feedCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < telemetryRetryMax {
			backoff *= 2
			if backoff > telemetryRetryMax {
				backoff = telemetryRetryMax
			}
		}
	}
}

func retryTelemetrySubscription(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	for _, code := range []string{"HTTP 403", "HTTP 404", "HTTP 405"} {
		if strings.Contains(text, code) {
			return false
		}
	}
	return true
}

func (a *App) consumeChatTelemetry(ctx *sdk.AppCtx, ch <-chan sdk.TelemetryStreamEvent, feed telemetryFeed) {
	for ev := range ch {
		// The main feed filters by prefix; other threads (say "maintenance")
		// belong to neither feed.
		if feed == mainFeed && ev.ThreadID != mainThreadID {
			continue
		}
		if err := a.ingestToolActivity(ev.Type, ev.AgentID, ev.ThreadID, string(ev.Data), ev.Time); err != nil {
			ctx.Logger().Error("tool activity persistence failed", "err", err)
		}
		// Before the streamer: a retried model call (llm.start) closes the
		// compaction row before the response moves back to Thinking.
		if err := a.ingestCompaction(ev.Type, ev.AgentID, ev.ThreadID, string(ev.Data), ev.Time); err != nil {
			ctx.Logger().Error("compaction activity persistence failed", "err", err)
		}
		a.streamer.Ingest(ev.Type, ev.AgentID, ev.ThreadID, string(ev.Data), ev.Time)
	}
	a.setFeedConnected(feed, false)
	if feed == mainFeed {
		_ = a.store.interruptMainToolActivities()
	} else {
		_ = a.store.interruptToolActivities()
	}
	ctx.Logger().Info("telemetry feed ended", "main", feed == mainFeed)
}

func (a *App) consumeVoiceTelemetry(ctx *sdk.AppCtx, ch <-chan sdk.TelemetryStreamEvent) {
	for ev := range ch {
		if err := a.ingestVoiceEvent(ev); err != nil {
			ctx.Logger().Error("voice transcript persistence failed", "err", err)
		}
		if err := a.ingestToolActivity(ev.Type, ev.AgentID, ev.ThreadID, string(ev.Data), ev.Time); err != nil {
			ctx.Logger().Error("voice tool activity persistence failed", "err", err)
		}
		a.streamer.Ingest(ev.Type, ev.AgentID, ev.ThreadID, string(ev.Data), ev.Time)
	}
	ctx.Logger().Warn("voice telemetry ended; future voice transcript may be incomplete")
}

// ─── helpers ─────────────────────────────────────────────────────────

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstRawJSON(values ...json.RawMessage) json.RawMessage {
	for _, v := range values {
		trimmed := strings.TrimSpace(string(v))
		if trimmed != "" && trimmed != "null" {
			return v
		}
	}
	return nil
}

// decodeSendArgs handles conversations_send's {conversation_id, text}
// and the legacy channels shapes. A call addressed to a DIFFERENT
// conversation is not ours to render.
func decodeSendArgs(raw json.RawMessage, conversationID string) (string, bool) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return "", false
	}
	var args struct {
		ConversationID string `json:"conversation_id"`
		Channel        string `json:"channel"`
		Kind           string `json:"kind"`
		Text           string `json:"text"`
	}
	decode := func(data []byte) bool { return json.Unmarshal(data, &args) == nil }
	if !decode(raw) {
		// Double-encoded args (a string containing JSON) appear on some
		// provider paths.
		var encoded string
		if json.Unmarshal(raw, &encoded) != nil || encoded == "" || !decode([]byte(encoded)) {
			return "", false
		}
	}
	if args.ConversationID != "" && args.ConversationID != conversationID {
		return "", false
	}
	if args.Channel != "" && args.Channel != "apteva" && args.Channel != "chat" && args.Channel != "current" {
		return "", false
	}
	if kind := strings.ToLower(strings.TrimSpace(args.Kind)); kind != "" && kind != sendKindMessage {
		return "", false // alert and report sends file a card, not a reply
	}
	return args.Text, args.Text != ""
}

// extractTextField pulls `text` out of possibly-truncated streaming
// JSON — ported verbatim from channel-chat (flat scanner; the send
// schema has no nested objects).
func extractTextField(buf string) (string, bool) {
	i := 0
	for i < len(buf) {
		switch buf[i] {
		case ' ', '\t', '\n', '\r', '{', ',':
			i++
			continue
		case '"':
			i++
			keyStart := i
			for i < len(buf) && buf[i] != '"' {
				if buf[i] == '\\' && i+1 < len(buf) {
					i += 2
					continue
				}
				i++
			}
			if i >= len(buf) {
				return "", false
			}
			key := buf[keyStart:i]
			i++
			for i < len(buf) && (buf[i] == ' ' || buf[i] == '\t' || buf[i] == '\n' || buf[i] == ':') {
				i++
			}
			if i >= len(buf) {
				return "", false
			}
			if key == "text" {
				if buf[i] != '"' {
					return "", false
				}
				return readStringContent(buf, i+1)
			}
			if buf[i] == '"' {
				i++
				for i < len(buf) && buf[i] != '"' {
					if buf[i] == '\\' && i+1 < len(buf) {
						i += 2
						continue
					}
					i++
				}
				if i >= len(buf) {
					return "", false
				}
				i++
			} else {
				for i < len(buf) && buf[i] != ',' && buf[i] != '}' {
					i++
				}
			}
		default:
			i++
		}
	}
	return "", false
}

func readStringContent(buf string, i int) (string, bool) {
	var sb strings.Builder
	for i < len(buf) {
		c := buf[i]
		if c == '\\' {
			if i+1 >= len(buf) {
				return sb.String(), true
			}
			next := buf[i+1]
			switch next {
			case '"', '\\', '/':
				sb.WriteByte(next)
			case 'n':
				sb.WriteByte('\n')
			case 't':
				sb.WriteByte('\t')
			case 'r':
				sb.WriteByte('\r')
			case 'b':
				sb.WriteByte('\b')
			case 'f':
				sb.WriteByte('\f')
			case 'u':
				if i+6 > len(buf) {
					return sb.String(), true
				}
				if r, err := strconv.ParseUint(buf[i+2:i+6], 16, 32); err == nil {
					sb.WriteRune(rune(r))
				}
				i += 6
				continue
			default:
				sb.WriteByte(next)
			}
			i += 2
		} else if c == '"' {
			return sb.String(), true
		} else {
			sb.WriteByte(c)
			i++
		}
	}
	return sb.String(), true
}
