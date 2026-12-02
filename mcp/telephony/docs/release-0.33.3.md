# Telephony 0.33.3

## A greeting sent at connect no longer ends AI calls

- Core can send its greeting the moment the AI audio link is up. On a
  direct SIP call the bridge opens that link and then finishes its own setup
  before it reads. Telephony started delivering Core's audio at once, and a
  delivery that waited more than 720 ms ended the call with 1011
  (`local_renderer_write_error`). On a busy host this cut most AI calls
  about 0.7 s after Core connected.
- Delivery now waits until the bridge says it is reading (`playback.ready`),
  for sessions whose bridge sends it (receipt evidence), up to 5 s. Core's
  audio waits in the bounded read-ahead meanwhile. An overflow there is
  reported, Core's clear is applied and acknowledged, and the call stays up.
- A bridge that never announces itself within 5 s gets its audio anyway, as
  before, and the link logs a `bridge_ready_wait_exhausted` event.
- The greeting is still dropped when it overflows the read-ahead before the
  bridge reads, as on calls that survived before. The caller hears nothing
  until they speak.
