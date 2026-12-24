package main

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"testing"
	"time"
)

// A ring step can end while the announcement before it still plays: at once
// when every adviser is at capacity, or after a short ring. The caller must
// still reach the next step once the announcement is over.
func TestSIPNextStepStartsAfterAnnouncement(t *testing.T) {
	for _, tc := range []struct {
		name string
		node routingNode
		busy bool
	}{
		{"voicemail when all advisers are at capacity", routingNode{ID: "next", Type: "voicemail", Config: map[string]any{"prompt": "Leave a message"}}, true},
		{"menu when all advisers are at capacity", routingNode{ID: "next", Type: "dtmf_menu", Config: map[string]any{"prompt": "Press one"}, Branches: map[string]string{"1": "bye", "timeout": "bye", "invalid": "bye"}}, true},
		{"voicemail after nobody answers", routingNode{ID: "next", Type: "voicemail", Config: map[string]any{"prompt": "Leave a message"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			speech := 2
			if !tc.busy {
				speech = 7 // longer than the 5 s ring
			}
			def := routingDefinition{Entry: "hello", Nodes: []routingNode{
				{ID: "hello", Type: "announcement", Config: map[string]any{"text": "Welcome"}, Next: "team"},
				{ID: "team", Type: "ring_group", Config: map[string]any{"ring_group_id": "team"}, Branches: map[string]string{"no_answer": "next"}},
				tc.node,
			}}
			if tc.node.Type == "dtmf_menu" {
				def.Nodes = append(def.Nodes, routingNode{ID: "bye", Type: "hangup"})
			}
			h := localMediaHarnessWithHooks(t, def, func(p *localSpeechPlatform) {
				pcm := make([]int16, 24000*speech)
				for i := range pcm {
					pcm[i] = int16(6000 * math.Sin(float64(i)*2*math.Pi*440/24000))
				}
				raw, _ := json.Marshal(map[string]any{"_binary": true, "base64": base64.StdEncoding.EncodeToString(pcm16ToBytes(pcm)), "mimeType": "audio/pcm"})
				p.integrationResponse["speech"] = raw
				a := &App{installID: 42}
				config := map[string]any{}
				if tc.busy {
					config["capacity"] = map[string]any{"identity": phoneTestIdentity("alice"), "concurrent_call_limit": 1}
				}
				if _, err := a.saveRoutingDestination("project-a", "desk", "Desk", "browser", config, true); err != nil {
					t.Fatal(err)
				}
				if _, err := a.saveRingGroup("project-a", "team", "Team", "simultaneous", 5, []ringGroupMemberRow{{DestinationID: "desk", Enabled: true, TimeoutSec: 5}}); err != nil {
					t.Fatal(err)
				}
				if tc.busy {
					if err := a.db().insertCall(callRow{ID: "other-call", ThreadID: "other", Direction: "inbound", CarrierSID: "other", CarrierSlug: "twilio", ToNumber: "+12025550100", FromNumber: "+33611111111", Directive: "x", AudioBridgeURL: "x", Status: "in-progress", PlacedAt: ringTime(time.Now()), ProjectID: "project-a", PeerKind: peerKindHuman}); err != nil {
						t.Fatal(err)
					}
					if _, err := a.db().db.Exec(`INSERT INTO phone_capacity(call_id,project_id,principal,destination_id) VALUES('other-call','project-a',?,'desk')`, phoneTestIdentity("alice").key()); err != nil {
						t.Fatal(err)
					}
				}
			}, nil)
			h.app.startRoutingDispatcher(h.ctx)
			defer h.app.stopRoutingDispatcher()
			h.app.wakeRouting("project-a")
			s := h.gateway.sessionByCall(h.call.ID)
			started := func() bool {
				s.local.mu.Lock()
				defer s.local.mu.Unlock()
				return s.local.plans["next"]
			}
			if started() {
				t.Fatal("the next step interrupted the announcement")
			}
			forwardWait(t, "the next step to start", time.Duration(speech+10)*time.Second, started)
			if tc.node.Type == "dtmf_menu" {
				forwardWait(t, "its durable effect to finish", 12*time.Second, func() bool {
					var status string
					_ = h.app.db().db.QueryRow(`SELECT status FROM routing_effects WHERE call_id=? AND node_id='next'`, h.call.ID).Scan(&status)
					return status == "done"
				})
			}
		})
	}
}
