package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// Core can have a greeting generated before the media bridge connects and
// send it all at once. The burst overflows the link's read-ahead; the call
// must survive it: Telephony reports the overflow, applies Core's clear,
// acknowledges it, and keeps the link up for the next reply.
func TestDirectSIPAIGreetingBurstAtConnectKeepsCall(t *testing.T) {
	for _, slow := range []time.Duration{0, 1200 * time.Millisecond} {
		t.Run(fmt.Sprintf("setup_%dms", slow.Milliseconds()), func(t *testing.T) { greetingBurstAtConnect(t, slow) })
	}
}

// slowSetup delays the bridge's own setup after the Core link is up, as a busy
// production host does, so the bridge starts reading the link late.
func greetingBurstAtConnect(t *testing.T, slowSetup time.Duration) {
	a, appCtx := withTelephonyTestContext(t, &answerPlatform{})
	contract := `{"version":1,"audio_format":"pcm16","sample_rate":24000,"channels":1,"continuous_conversation":true,"local_interruption_required":false,"provider_interruption":true,"scoped_cancellation":true,"receipt_evidence":true,"playback_flow_control":true}`
	type seen struct {
		at   time.Duration
		kind string
	}
	var mu sync.Mutex
	var events []seen
	var closeCode ws.StatusCode
	started := time.Now()
	note := func(kind string) {
		mu.Lock()
		events = append(events, seen{time.Since(started), kind})
		mu.Unlock()
	}
	const item = "continuous-audio-greeting-0"
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := ws.HTTPUpgrader{Header: http.Header{agentAudioHeader: []string{contract}}}
		conn, _, _, err := u.Upgrade(r, w)
		if err != nil {
			return
		}
		defer conn.Close()
		note("core_connected")
		if slowSetup > 0 {
			// Late in its setup, the bridge binds the call's AI policy; hold
			// that lock so the bridge starts reading after the link is up.
			a.aiPolicies.mu.Lock()
			go func() { time.Sleep(slowSetup); a.aiPolicies.mu.Unlock() }()
		}
		var writeMu sync.Mutex
		send := func(op ws.OpCode, data []byte) error {
			writeMu.Lock()
			defer writeMu.Unlock()
			return wsutil.WriteServerMessage(conn, op, data)
		}
		// The greeting staged before the bridge: 1.6 s in 100 ms batches, at once.
		go func() {
			batch := make([]byte, 4800)
			for i := 1; i <= 16; i++ {
				meta, _ := json.Marshal(map[string]any{"type": "audio.frame", "item_id": item, "session_generation": 1, "audio_end_ms": i * 100})
				if send(ws.OpText, meta) != nil || send(ws.OpBinary, batch) != nil {
					return
				}
			}
			note("burst_sent")
		}()
		cleared := false
		for {
			data, op, err := wsutil.ReadClientData(conn)
			if err != nil {
				var closed wsutil.ClosedError
				if errors.As(err, &closed) {
					mu.Lock()
					closeCode = closed.Code
					mu.Unlock()
				}
				note("core_read_end")
				return
			}
			if op != ws.OpText {
				continue
			}
			c, ok := parseRealtimeBridgeControl(data)
			if !ok {
				continue
			}
			note(c.Type)
			if c.Type == "playback.overflow" && !cleared {
				cleared = true
				clear, _ := json.Marshal(map[string]any{"type": "interrupt", "item_id": item, "session_generation": 1, "source": "playback_overflow"})
				_ = send(ws.OpText, clear)
				note("clear_sent")
			}
		}
	}))
	defer core.Close()

	row := testCall("ai-sip-greeting-burst", "in-progress")
	row.ProjectID = appCtx.CurrentProject()
	row.Direction = "inbound"
	row.PeerKind = peerKindRealtime
	row.CarrierSlug = "telnyx"
	row.IngressPath = inboundTransportSIPDirect
	row.AudioBridgeURL = "ws" + strings.TrimPrefix(core.URL, "http")
	if err := a.db().insertCall(row); err != nil {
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
	media := &sipRTPMedia{conn: sender, remote: peer.LocalAddr().(*net.UDPAddr), offer: sipMediaOffer{Codec: "G722", PayloadType: 9, PacketSamples: 320}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ended := ""
	go func() {
		defer close(done)
		a.bridgeSIPMedia(sipBridgeSession{callID: row.ID, ctx: ctx, media: media, finish: func(leg string, err error) { ended = leg }, hangup: func() error { return nil }})
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	for _, e := range events {
		t.Logf("%6.0f ms  %s", float64(e.at)/float64(time.Millisecond), e.kind)
	}
	t.Logf("bridge finish leg=%q core close=%d", ended, closeCode)
	if closeCode == ws.StatusInternalServerError {
		t.Fatalf("the greeting burst ended the Core link with 1011")
	}
	ack := false
	for _, e := range events {
		ack = ack || e.kind == "playback.cleared"
	}
	if !ack {
		t.Fatalf("Core's clear was never acknowledged")
	}
}
