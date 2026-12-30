# Telephony 0.43.0

## Country IVR controls

Platform operators can use `telephony_ivr_safety` to pause and resume each direct SIP number independently. New callers can reach a pinned browser destination while a line is paused or its primary IVR cannot be resolved. If no usable fallback exists, the gateway declines with SIP 603. Active calls retain their admitted plan.

Migration 090 adds two settings to inbound routes. Both default to off. Clear the pause and fallback before switching a protected line away from direct SIP. See [Country IVR safety](ivr-safety.md) for setup and carrier outage handling.

## Test calls

New Apteva Environment calls have persistent test IDs and explicit payout exclusions. They remain available for local inspection and reconciliation. Telephony excludes them from normal call-event publishing and callback opportunities, and blocks external dialing and partner forwarding. Existing call records are unchanged.

## Verification

Local loopback SIP tests cover two independent country lines, office hours, fallback, rejection and payout exclusions. Local carrier doubles cover ring groups, routing decisions, transfers and failed handoffs. No live carrier or production installation was used.
