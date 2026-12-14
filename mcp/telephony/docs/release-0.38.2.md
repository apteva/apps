# Telephony 0.38.2

## External forwarding for Telnyx SIP numbers

In **Numbers**, choose **Configure external forwarding** on an enabled Telnyx direct SIP line. Review the outbound voice profile and choose **Enable forwarding**. If the line already has a saved application, use **Check external forwarding** to verify it. This prepares the line to place an outside call. The destination and when to forward are still controlled by the routing flow.

Setup verifies the number on its bound carrier account. It reuses a working Call Control application or creates a separate one with a signed webhook and an enabled outbound voice profile. Incoming number assignments and SIP connections stay in place. Configuring a line requires no restart. Calls already running a flow retain their routing snapshots.

## API and compatibility

Platform operators can preview setup with `telephony_routes_external_forwarding` or `POST /numbers/external-forwarding` using `{"route_id":"<id>"}`. Add `"apply":true` to provision. Choose `profile_id` if multiple profiles are enabled. After an uncertain carrier response, retry with the same profile to reconcile the named application. Telephony blocks duplicate creation while the result remains uncertain.

Migration 082 adds `outbound_application_id` and a table for pending setup requests. It leaves existing carrier settings unchanged. Forwarding, validation and outbound readiness prefer the dedicated application, then the saved Call Control application, then the previous connection. The live SIP trunk is excluded. No manual database edits are required for existing working routes.

## Verification

Simulated carrier tests cover concurrent setup, lost responses, account and project isolation, existing configurations and active routing snapshots. Browser tests cover profile selection and confirmation. A local forwarding test checks the original call's answer event and two-channel recording. No live carrier provisioning or production calls are required for these checks.
