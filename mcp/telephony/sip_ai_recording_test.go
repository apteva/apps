package main

import (
	"context"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/pion/rtp"
)

// A direct SIP call answered by an AI agent with recording "always" writes one
// local recording, like an adviser call on the same line; "off" writes none.
func TestDirectSIPAICallRecordingFollowsMode(t *testing.T) {
	for _, mode := range []string{recordingModeAlways, recordingModeOff} {
		t.Run(mode, func(t *testing.T) { directSIPAICallRecording(t, mode) })
	}
}

func directSIPAICallRecording(t *testing.T, mode string) {
	a, appCtx := withTelephonyTestContext(t, &answerPlatform{})
	contract := `{"version":1,"continuous_conversation":true,"local_interruption_required":true,"scoped_cancellation":true,"receipt_evidence":true}`
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := ws.HTTPUpgrader{Header: http.Header{agentAudioHeader: []string{contract}}}
		conn, _, _, err := u.Upgrade(r, w)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			if _, _, err := wsutil.ReadClientData(conn); err != nil {
				return
			}
		}
	}))
	defer core.Close()

	row := testCall("ai-sip-recorded", "in-progress")
	row.ProjectID = appCtx.CurrentProject()
	row.Direction = "inbound"
	row.PeerKind = peerKindRealtime
	row.CarrierSlug = "telnyx"
	row.IngressPath = inboundTransportSIPDirect
	row.AudioBridgeURL = "ws" + strings.TrimPrefix(core.URL, "http")
	row.RecordingMode = mode
	row.RecordingChannels = "dual"
	row.RecordingStorageMode = recordingStorageCopy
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
	media := &sipRTPMedia{conn: sender, remote: peer.LocalAddr().(*net.UDPAddr), offer: sipMediaOffer{Codec: "PCMA", PayloadType: 8, PacketSamples: 160}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.bridgeSIPMedia(sipBridgeSession{callID: row.ID, ctx: ctx, media: media, finish: func(string, error) {}, hangup: func() error { return nil }})
	}()
	// One second of caller speech.
	source := &sipRTPMedia{offer: media.offer}
	tone := make([]int16, 160)
	for i := range tone {
		tone[i] = int16(6000 * math.Sin(2*math.Pi*440*float64(i)/8000))
	}
	for seq := range 50 {
		packet := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 8, SequenceNumber: uint16(seq), Timestamp: uint32(seq) * 160, SSRC: 1234}, Payload: source.encodeAudio(tone)}
		raw, _ := packet.Marshal()
		if _, err := peer.WriteToUDP(raw, sender.LocalAddr().(*net.UDPAddr)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("SIP bridge did not stop")
	}
	recordings, err := a.db().listRecordings(row.ProjectID, row.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if mode == recordingModeOff {
		if len(recordings) != 0 {
			t.Fatalf("AI call with recording off has %d recordings", len(recordings))
		}
		return
	}
	if len(recordings) != 1 {
		t.Fatalf("AI call has %d recordings, want 1", len(recordings))
	}
	if r := recordings[0]; r.ProviderStatus != "completed" || r.DurationMS <= 0 || r.Channels != 2 {
		t.Fatalf("AI call recording = %s, %d ms, %d channels", r.ProviderStatus, r.DurationMS, r.Channels)
	}
}
