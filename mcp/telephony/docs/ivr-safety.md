# Country IVR safety

Use one enabled direct SIP route per country number. Each route has its own persistent pause and optional fallback. The route ID identifies the country line. There is no country inference from the caller's prefix.

## Configure a line

1. Use `telephony_routes_list` to confirm the project's route ID, local number and direct SIP transport. Assign the normal published IVR. Set a time zone and days on its schedule, and connect the closed branch to a staffed destination or a terminal message and hangup.
2. Connect partner destinations to a bounded no-answer path. For a transfer that requires human acceptance, enable the [accept key](outside-number-forwarding.md). Route failed decisions through their fallback branch. End the last branch safely if nobody can take the call.
3. For optional emergency cover, publish a separate flow containing just one enabled browser destination with no agent. Use that flow's `published_version_id` as `fallback_version_id`. The ID pins a specific version. Republishing the flow does not change the pinned fallback.
4. Call the platform-only MCP tool `telephony_ivr_safety`. The examples below use placeholders. Check the returned phone number before changing a line. Each write returns the resulting settings. Omitted fields keep their values.

| Operation | Arguments |
|---|---|
| Inspect | `{"route_id":"ROUTE_GB"}` |
| Set cover | `{"route_id":"ROUTE_GB","fallback_version_id":"VERSION_DESK"}` |
| Pause partner routing | `{"route_id":"ROUTE_GB","paused":true}` |
| Resume | `{"route_id":"ROUTE_GB","paused":false}` |
| Remove cover | `{"route_id":"ROUTE_GB","fallback_version_id":""}` |

Pause affects new calls. Existing calls keep their routing snapshot. The route's carrier admission switch must remain enabled for calls to reach the fallback. Clear both settings before switching away from direct SIP.

When paused or unable to resolve the primary flow at admission, Telephony tries the pinned browser destination. If absent or unusable, it declines the INVITE with SIP 603 before answering. The destination must be staffed operationally. Ordinary ringing timeouts still apply. The fallback bypasses normal hours and menus, so only configure a desk that can take these calls whenever needed. With no fallback, a paused route declines. A legacy line with no flow or safety settings retains its previous pickup behavior.

An unreachable SIP gateway cannot run this logic. Configure carrier outage handling independently. Keep invalid credentials, unknown numbers and unauthorized requests out of the fallback. Check that the carrier will not retry a deliberate decline against a partner.

## Local verification and payout exclusion

Run from the Telephony directory with an isolated test database and loopback fixtures.

```sh
GOMAXPROCS=2 go test -p 1 -parallel 1 -count=1 -run '^Test(IVR|CarrierSimulation|Schedule|Forward|Transfer|Decision)' .
GOMAXPROCS=2 go test -p 1 -parallel 1 -count=1 -tags integration -run '^TestTier2RoutingDecision$' .
```

The US and UK fixture numbers are examples. For each additional country, repeat the pause and resume test with a second route open. Verify the matched number, local opening and closing times, partner acceptance, no answer, decision timeout, missing primary and disabled fallback.

New calls in an Apteva Environment use a durable `test_` ID. Callers cannot opt into this using caller ID or SIP headers. Test calls cannot initiate external carrier placement or partner forwarding. Test partner behavior with the local mock carrier fixtures. Simulated calls stay out of the callback pool and normal call-event publisher. The local call history, event records and reconciliation output carry `is_test=true`, `payable=false` and `payout_eligible=false`. Ordinary calls receive no payout approval from Telephony.

Use a separate Environment for tests. Keep test IDs and excluded records out of any downstream import. Historical calls are unchanged. A real call to an ordinary live number has no simulation protection.
