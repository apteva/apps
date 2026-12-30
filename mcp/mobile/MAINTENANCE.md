# Maintenance and recovery

Upgrade the runner and app together. Follow the [managed upgrade steps](LIFECYCLE.md)
between rentals. The signed Android helper is now 1.3. The public lifecycle API
continues to advertise only the actions available on the current provider.
The new drills and test data currently require prepared Android ADB devices.

## Operator access

Start the standalone runner with its usual options and `--maintenance` on a
trusted, isolated operator account. The startup log gives a fresh Unix socket
path in a private directory under the runner data directory. Keep the path
short enough for Unix sockets. Do not expose this socket through a proxy.
Both local filesystem access and the existing runner bearer credential are
required. Do not put credentials in the request body.

Use HTTP POST to `/v1/call` over that socket. The public runner port and the
app reject test and drill requests. Use the same project that prepared the
device. Open a new maintenance session with the exact device ID.

```json
{"protocol":"apteva.mobile/v1","project_id":"PROJECT","tool":"mobile_session","args":{"action":"open","device_id":"android:TEST_SERIAL","ttl_seconds":900}}
```

Use the returned session ID for every subsequent call on that same socket.
A customer session cannot be upgraded by an operator header, project grant,
caller reference or argument. Ask `mobile_device` for `capabilities` first.

## Exercise cleanup

Use a dedicated spare phone under operator control with a recovery procedure.
Start with a prepared baseline, no accounts and no credential. Use the same
request envelope with `tool` set to `mobile_device` and the following arguments
in order. Substitute the actual session and seed IDs.

```json
{"action":"test_seed","session_id":"SESSION","confirm":true}
{"action":"clean","session_id":"SESSION","confirm":true}
{"action":"verify_clean","session_id":"SESSION","seed_id":"SEED"}
```

The seed response lists confirmed items in `added` and per-item failures in
`failed`. It installs a code-free fixture package, writes a unique Downloads
file, saves a randomly protected test network and asks the helper to generate
a temporary PIN locally. The PIN never leaves the phone. The test does not
create a Google account. Always clean after partial or interrupted setup.

Require `complete=true`, both clean results and `seed_verified=true`. Inspect
`checks` for app, file, network and lock state. Unreadable state fails
verification. A partial seed can be cleaned and released but cannot pass
the complete exercise. The runner database blocks ordinary checkout and
baseline replacement until a maintenance verification finds all items absent
after a successful clean. If interrupted, open another private lease and repeat
clean and verification. Omitting the seed ID checks the outstanding seed.
Use one authoritative runner database per phone. Verification consumes the
pending record. This exercise checks selective cleanup, not factory erasure.

## Exercise recovery

Use `mobile_device` with integer durations of 1–60 seconds. Leave at least
six extra seconds on the lease. A scheduled response acknowledges the request.
Observe recovery before closing the session or starting another drill.

```json
{"action":"drill","kind":"wifi_off","seconds":15,"session_id":"SESSION"}
```

- `wifi_off` requires Wi-Fi on and permission for exact alarms. If needed, allow
  Alarms & reminders for Mobile Device Management on the test device. The owner
  arms a phone-local wakeup alarm before disabling Wi-Fi. An elapsed-time
  deadline suppresses early recovery. Boot also restores Wi-Fi. Confirm both
  radio recovery and network association. Android can delay alarms.
- `disconnect` temporarily hides the device from presence checks and rejects
  ADB actions. It exercises pause and resume without unplugging hardware.
  The offline grace period must exceed the drill by more than a second.
- `runner_restart` requires an external supervisor and no other leases. A real
  restart ends the session as interrupted. Reconnect to the new socket and
  open a new session. Without a supervisor the runner refuses the request.

### Supervisor protocol

Only set `--restart-supervisor` to a trusted local Unix socket controlled by
the service manager. The runner sends one JSON line with `action=restart`,
its `pid`, requested downtime in `seconds` and a random `nonce`. The supervisor
must verify the process, commit to stopping and relaunching it, and reply
within two seconds with a JSON object whose `accepted` value equals that nonce.
Let the call finish before stopping the runner. The supervisor owns the
restart. The runner blocks new leases after acknowledgement until it restarts.
If the supervisor fails after acknowledging, an operator must restart the runner.

## Wi-Fi and video

The first known Wi-Fi reading initializes state. Observed changes emit
`mobile.device.wifi_lost` and `mobile.device.wifi_restored` once per transition.
Unknown readings preserve state. Only confirmed association counts as restored.
Polling can miss brief changes. Prepared devices request radio recovery locally
and through the runner. The phone still needs an available network.

Call `mobile_stream` with `mode=stats` and the current session ID, including
during a pause. The Mobile panel reports `first_frame_ms` from connection
setup to first canvas draw. Other viewers can report a single
`{"type":"first_picture","ms":123}` message. This value is advisory and null
until reported. `runner_first_frame_ms` starts with the first viewer. `fps`
counts video data packets in the last second, excluding configuration and
metadata. `reconnect_count` counts new encoder connections delivering frames.
`last_frame_at` is UTC and `last_error` is a sanitized code.
