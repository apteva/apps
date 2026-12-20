# Telephony 0.41.0

## Add advisers without republishing a flow

An operator can now publish an adviser selection or queue decision with `destination_prefixes` before any matching lines exist. Configure the flow through MCP or the advanced flow editor. A delegated app can then provision browser lines and answer grants through MCP. Its routing Function returns a specific destination ID as usual.

Exact IDs keep their published owners and take precedence over a prefix in the same step. Prefix offers require a live, enabled browser line, individual capacity and an authorized owner in this project. Telephony rechecks access during reservation and stores the accepted line on that call. Existing published flows require no changes.

## Delegate listening and coaching

The operator can explicitly authorize an app to grant listening and optional coaching on one line or a prefix within its delegation. Grants are scoped to the Auth authority and organization. They also cover future matching lines. Removing access disconnects affected listeners. Apps cannot use these grants to take over calls, change flows, edit queues or change access policy.

Use `telephony_supervision_upsert` and `telephony_supervision_delete` with revisions and idempotency keys. Read grants through the existing scoped MCP tools. See docs/resource-administration.md for the setup and examples.

## Performance and compatibility

Automatic adviser notifications wake matching pending queue rounds using their pinned flow versions. Capacity lookups use an indexed subject and verify the full identity. Reservation checks query only that user's grants. The hidden Calls panel skips scheduled network probes while the softphone continues handling calls.

The app applies migration 084 on upgrade. Existing installations have no delegated supervision rights by default. No CRM update is required for existing flows. To adopt the new behavior, an operator publishes the chosen prefixes once and explicitly authorizes the provisioning app.
