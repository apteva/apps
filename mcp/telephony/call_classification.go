package main

// One stable key across carrier retries lets projections upsert a single
// callback opportunity for an unhandled call.
func callbackOpportunityID(call callRow) string {
	if !callbackEligible(call) {
		return ""
	}
	return "callback:" + call.ID
}

func callbackEligible(call callRow) bool {
	if isTestPhoneCall(call.ID) {
		return false
	}
	if call.HandlingReason == "voicemail" {
		return false
	}
	if call.Direction != "inbound" || !isTerminalStatus(call.Status) || call.HandlingReason != "" {
		return false
	}
	if call.MediaConnectedAt == "" {
		return true
	}
	return call.PeerKind == peerKindRealtime && call.CallbackOnAI
}

func callClassification(call callRow) string {
	if call.HandlingReason == "voicemail" {
		return "voicemail"
	}
	if call.HandlingReason != "" {
		return call.HandlingReason
	}
	if call.MediaConnectedAt != "" {
		if call.PeerKind == peerKindHuman {
			return "human_connected"
		}
		if call.PeerKind == peerKindRealtime {
			return "ai_handled"
		}
		// An outside number answered: a person, but nobody in the project.
		if call.PeerKind == peerKindExternal && call.Direction == "inbound" {
			return "forwarded"
		}
		return "connected"
	}
	if !isTerminalStatus(call.Status) {
		return "routing"
	}
	// A direct SIP carrier's BYE on an inbound call is the caller's side
	// hanging up, as carriers report "caller".
	if call.TerminationInitiator == "caller" || (call.TerminationInitiator == terminationByCarrier && call.Direction == "inbound") {
		return "caller_abandoned"
	}
	if call.RoutingResolution != "" {
		return call.RoutingResolution
	}
	if call.Status == "canceled" {
		return "caller_abandoned"
	}
	return "unhandled"
}
