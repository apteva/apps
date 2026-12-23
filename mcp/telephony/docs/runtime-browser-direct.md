
## Gateway control and direct media (0.12.47)

Automatic mode keeps ordinary HTTP requests, call actions and notification SSE
on the authenticated Apteva proxy, independent of media discovery. Media session
creation discovers the execution endpoint before placing/answering/attaching,
but the action itself still uses the gateway. WebRTC and PCM media remain direct.
Network-check signaling also uses the gateway; its UDP probe stays direct.
Explicit `direct` connections retain the existing scoped credential contract.

The browser keeps a scoped credential for the lifetime the server states in
`expires_in` (seconds, optional), counted from receipt. Without that field the
lifetime comes from `expires_at`, at most five minutes, and one minute when it
makes no sense on this computer's clock. A wrong computer clock therefore never
presents an expired credential. When a media lease renewal is refused (HTTP 403)
with a credential kept from earlier, the browser fetches a new credential and
asks once more. A second refusal is a revocation and stops the audio.

The updated Apteva Server derives dashboard connection origins from active
managed deployments. Telephony no longer registers origins or requires
`platform.dashboard.connect` for its deployment. External hosts own their CSP.
