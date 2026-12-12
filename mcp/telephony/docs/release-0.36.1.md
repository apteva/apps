# Telephony 0.36.1

- The Calls panel uses the live feed for active calls and offers, even after 100 newer calls. Recent history loads separately. Refresh retrieves both.
- Recording playback and actions stay with the selected call, including during delayed responses. Delete confirms the call and recording IDs. Missed calls and blocked imports stop unnecessary polling.
- Outside transfers and ring groups skip stable connected legs during reconciliation. New work can progress behind 100 existing legs. A transient lookup failure gets two brief retries before the media socket closes.
- Saving a destination, group or queue preserves the current routing draft. Call diagnostics refresh on status changes.

Existing published flows and database schemas are unchanged.
