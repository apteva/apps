# Telephony 0.42.0

This release follows a review of the whole app: call audio, recordings, call handling, dialing rules, speed and the panel. It includes the adviser voice fix prepared as 0.41.1, which was never released on its own.

## Check before upgrading

- **Upgrade at a quiet time.** Migration 085 adds indexes to the call tables. It took 7 to 9 seconds on 200,000 calls, and calls cannot be handled during that time.
- **Opening hours across midnight now work.** A published flow open from, say, 22:00 to 06:00 was always closed. It now opens at those hours. Check what such flows do before upgrading.
- **Connected apps can no longer change numbers or operator settings.** An app that does this with its own access is refused. People and administrators keep their access.
- **Premium-rate and satellite numbers are refused on ordinary calls**, as they already were on forwarded calls, unless the project has turned that rule off.
- **Limits on placed calls are higher and shared fairly.** A project can place 30 calls a minute (10 before), with 10 for each person or AI agent. If `TELEPHONY_MAX_CALLS_PER_MINUTE` is set, one AI agent can use all of it and one person up to a third.
- **Only carriers can open a SIP connection.** Other connections are closed without a reply (they received 403). Keep the SIP port limited to your carriers in the firewall too.

## Voice and calls

- **The adviser's voice no longer disappears mid-call.** Short pauses in the browser's microphone capture could leave the adviser's audio permanently late, and Telephony discarded it until hang-up. It now restarts its timing, also when the browser sends audio in groups of packets. The caller misses a moment instead of the rest of the call. Diagnostics show a `resynchronized` event with the reason `standing_delay`.
- SIP callers reach the voicemail or menu that follows an announcement.
- Hold music stops when a colleague answers a transfer, and advisers can decline a transfer (`POST /softphone/offer/decline/{call_id}` with `offer_id`).
- A call the carrier places after the request has timed out is hung up instead of ringing on unseen.
- One slow carrier request no longer delays other calls.
- An AI agent can no longer hang up a call it has handed to an outside number.
- A queue message that cannot be played is skipped.
- One refused SIP session refresh no longer ends a call.
- A Twilio hang-up at the wrong moment, or an unexpected start message, no longer crashes the app.
- Very loud phone audio no longer has dropouts.

## Browser phone

- Hold, recording and transfer buttons keep working after the audio reconnects.
- If the chosen microphone or speaker is unplugged, the call uses the default one and says so.
- New calls still appear when the live update stream keeps failing.
- A wrong clock on the computer no longer prevents a direct connection.
- Audio starts within about two seconds when one STUN or TURN address does not answer (seven before).
- Live listening recovers when the network delay changes for good.

## Recordings

- A recording cut short by a disk error, size limit or restart is kept, marked "(incomplete audio)" and given a reason in `incomplete_reason`.
- A failed transfer no longer loses the recording.
- Users without the `call.recording.control` permission cannot turn recording off for a call they place. The request is ignored.

## Rules and access

- Projects can limit the countries ordinary calls may reach (`dial_country_codes`; empty means any country).
- AI agents can tighten the dialing and forwarding rules but not loosen them, and cannot change them during a call.
- Each user can hold 16 event streams, so one user cannot use them all.
- When Auth is unavailable, requests get 503 instead of 401, and call updates continue through a short outage.
- The SIP listener restarts itself after a failure.

## Panel and speed

- The call list can be searched, filtered and paged through all calls, and shows who handled each one (`handled_by`).
- Settings are in one place. Hanging up someone else's call, deleting a recording, stopping recordings and disabling numbers ask first.
- An incoming call shows on every tab, call sounds stay on after a reload, and the panel works on a phone.
- The guided routing page no longer overwrites a flow edited by hand.
- Call lists, statistics and audio health load faster on large projects. Statistics speed up once older reports have been copied, at about 1,000 a minute after the upgrade. Audio health totals can be up to five seconds old.
- Calls answered on an outside number are counted on their own (`answered_outside_number`), not as AI calls. Callers who hang up in a Telnyx queue or menu are no longer counted as answered.
- Publishing a flow checks its opening hours, days and time zone.

## Database

Migrations 085 to 089 run on start. They add indexes, a table for statistics, and columns for dialing rules, declined transfers and incomplete recordings. No call or recording is removed.

## Verification

Simulated one-minute calls, through the receive path and a model of the carrier queue:

| Capture pauses | Unheard before the fix | Unheard in 0.42.0 |
| --- | --- | --- |
| Three, packets sent one at a time | 34.8 s | 0.4 s or less |
| Three, packets sent in groups of two to four | up to 48.5 s | 0.4 s or less |

The voice fix was also checked with natural speech over a real local WebRTC connection. No carrier call has been placed with this version. On staging, check a call from a busy computer, a transfer between advisers, a call that reaches voicemail and the recording of each.
