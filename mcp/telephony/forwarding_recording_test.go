package main

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/pion/rtp"
)

// A forwarded call on a direct SIP line is recorded like any other call: one
// recording on the caller's call, the caller on one channel and the person at
// the outside number on the other. The outside call has none of its own.
func TestForwardedDirectSIPCallIsRecorded(t *testing.T) {
	app, db, ctx, _, plan := forwardFixture(t, "sequential")
	insertRingCall(t, db, plan, "recorded")
	// The caller's line records every call and keeps the file here.
	if _, err := db.db.Exec(`UPDATE calls SET recording_mode=?,recording_channels='dual',recording_storage_mode=? WHERE id='recorded'`, recordingModeAlways, recordingStorageProvider); err != nil {
		t.Fatal(err)
	}
	parent, _ := db.findCall("recorded")
	offers, _ := db.activeRingOffers(parent.ID, parent.ProjectID)
	if err := app.startRingLeg(ctx, parent, offers[0]); err != nil {
		t.Fatal(err)
	}
	children, _ := db.listWhere(`ingress_path='ring_group'`)
	if len(children) != 1 {
		t.Fatalf("legs: %d", len(children))
	}
	child := children[0]
	// The outside phone answers; with no accept key it has the caller at once.
	if err := db.updateStatus(child.ID, "in-progress", ""); err != nil {
		t.Fatal(err)
	}
	forwardWait(t, "the caller to be connected", 3*time.Second, func() bool {
		if err := app.runRingLegTick(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		row, _ := db.findCall(parent.ID)
		return row != nil && row.Status == "answered" && row.PeerKind == peerKindExternal
	})
	// CRM consumers track the incoming call, not the outgoing leg.
	var answers int
	if err := db.db.QueryRow(`SELECT count(*) FROM call_events WHERE call_id=? AND topic='call.answered'
		AND json_extract(payload_json,'$.call_id')=? AND json_extract(payload_json,'$.status')='answered'`, parent.ID, parent.ID).Scan(&answers); err != nil || answers != 1 {
		t.Fatalf("incoming answer events = %d, err = %v", answers, err)
	}
	if _, err := db.db.Exec(`UPDATE calls SET ingress_path=? WHERE id=?`, inboundTransportSIPDirect, parent.ID); err != nil {
		t.Fatal(err)
	}

	server := softphoneTestServer(t, app)
	u, _ := url.Parse(server.URL)
	t.Setenv("APTEVA_APP_PORT", u.Port())
	// The outside phone's audio socket.
	callee := dialWS(t, server.URL+"/peer/"+child.ID+"/"+child.CallbackSecret)
	// The caller's SIP media.
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	phone, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer phone.Close()
	media := &sipRTPMedia{conn: sender, remote: phone.LocalAddr().(*net.UDPAddr), offer: sipMediaOffer{Codec: "PCMA", PayloadType: 8, PacketSamples: 160}}
	bridgeCtx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.bridgeSIPMedia(sipBridgeSession{callID: parent.ID, ctx: bridgeCtx, media: media, finish: func(string, error) {}, hangup: func() error { return nil }})
	}()

	// What each side hears from the other.
	calleeHeard, callerHeard := make(chan bool, 1), make(chan bool, 1)
	go func() {
		loud := false
		for {
			data, op, err := wsutil.ReadServerData(callee)
			if err != nil {
				calleeHeard <- loud
				return
			}
			if op != ws.OpBinary {
				continue
			}
			for i := 0; i+1 < len(data); i += 2 {
				if v := int16(binary.LittleEndian.Uint16(data[i:])); v > 1500 || v < -1500 {
					loud = true
				}
			}
		}
	}()
	go func() {
		loud := false
		buf := make([]byte, 2048)
		for {
			_ = phone.SetReadDeadline(time.Now().Add(3 * time.Second))
			n, _, err := phone.ReadFromUDP(buf)
			if err != nil {
				callerHeard <- loud
				return
			}
			var packet rtp.Packet
			if packet.Unmarshal(buf[:n]) != nil || packet.PayloadType != 8 {
				continue
			}
			for _, v := range decodeSIPG711(packet.Payload, "PCMA") {
				if v > 1500 || v < -1500 {
					loud = true
				}
			}
		}
	}()

	// Two seconds of talk both ways: the caller at 440 Hz over RTP, the person
	// at the outside phone at 880 Hz over their socket (PCM16, 24 kHz).
	source := &sipRTPMedia{offer: media.offer}
	callerTone := make([]int16, 160)
	for i := range callerTone {
		callerTone[i] = int16(6000 * math.Sin(2*math.Pi*440*float64(i)/8000))
	}
	calleeFrame := make([]byte, 960)
	for i := 0; i < 480; i++ {
		binary.LittleEndian.PutUint16(calleeFrame[2*i:], uint16(int16(6000*math.Sin(2*math.Pi*880*float64(i)/24000))))
	}
	for seq := range 100 {
		packet := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 8, SequenceNumber: uint16(seq), Timestamp: uint32(seq) * 160, SSRC: 4321}, Payload: source.encodeAudio(callerTone)}
		raw, _ := packet.Marshal()
		if _, err := phone.WriteToUDP(raw, sender.LocalAddr().(*net.UDPAddr)); err != nil {
			t.Fatal(err)
		}
		if err := wsutil.WriteClientBinary(callee, calleeFrame); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("SIP bridge did not stop")
	}
	_ = callee.Close()
	_ = phone.Close()
	if !<-calleeHeard {
		t.Fatal("the outside phone did not hear the caller")
	}
	if !<-callerHeard {
		t.Fatal("the caller did not hear the outside phone")
	}

	recordings, err := db.listRecordings(parent.ProjectID, parent.ID, 10)
	if err != nil || len(recordings) != 1 {
		t.Fatalf("recordings on the caller's call: %d %v", len(recordings), err)
	}
	r := recordings[0]
	if r.ProviderStatus != "completed" || r.Channels != 2 || r.DurationMS < 1000 {
		t.Fatalf("recording = %s, %d channels, %d ms", r.ProviderStatus, r.Channels, r.DurationMS)
	}
	var path string
	if err = db.db.QueryRow(`SELECT path FROM local_recording_files WHERE recording_id=?`, r.ID).Scan(&path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(path) })
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := inspectPCM16WAV(file)
	if err != nil || info.Channels != 2 || info.SampleRate != 24000 {
		t.Fatalf("format=%+v err=%v", info, err)
	}
	if _, err = file.Seek(info.DataOffset, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	pcm := make([]byte, info.DataSize)
	if _, err = io.ReadFull(file, pcm); err != nil {
		t.Fatal(err)
	}
	loud := [2]int{}
	for i := 0; i+3 < len(pcm); i += 4 {
		for ch := 0; ch < 2; ch++ {
			if v := int16(binary.LittleEndian.Uint16(pcm[i+2*ch:])); v > 1500 || v < -1500 {
				loud[ch]++
			}
		}
	}
	// Half a second of sound per side is far more than noise could give.
	if loud[0] < 12000 || loud[1] < 12000 {
		t.Fatalf("recorded sound: caller channel %d samples, outside channel %d samples", loud[0], loud[1])
	}
	if own, _ := db.listRecordings(parent.ProjectID, child.ID, 10); len(own) != 0 {
		t.Fatalf("the outside call has %d recordings of its own", len(own))
	}
}
