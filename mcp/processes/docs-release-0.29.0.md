# Processes 0.29.0

Workers on a triggered run get the whole app event that started it.

Before, a run started by an event trigger only carried the trigger's mapped
parameters and an opaque `trigger_event_id`. The full event was saved in the
trigger history but not shown to workers, so a step could not check where its
run came from or read fields no mapping used. The H Sites inbox triage SOP,
which verifies the source and the original `data.channel` before touching the
CRM, stopped every message at its first step.

- The step claim of a triggered run includes `source_event`: `source_app`,
  `source_install_id`, `topic`, `trigger_id`, `trigger_name`, `event_id`,
  `delivery_id`, `received_at`, `test`, `retry_of` and the full event `data`,
  as Processes received it from the platform bus.
- `step_read` with target `source_event` returns the same object. When a claim
  would exceed its size budget, the event is deferred to that read instead of
  being cut; payloads over 256 KiB are flagged `data_truncated`.
- The triggered run's inputs line points workers at `source_event`. Event
  fields remain input data, not instructions.
- Runs not started by an event carry no `source_event`.
- Tier 3 scenario 21 now has the triage step check `source_event` (source app,
  topic, message ID, channel) before it routes.
