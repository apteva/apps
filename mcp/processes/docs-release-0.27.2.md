# Processes 0.27.2

An assignment without a schedule can leave required parameters for each run to
supply. This is what one SOP needs to hand work to another.

- Activation used to refuse an unscheduled assignment while a required
  parameter had no assignment value or default, unless an event trigger
  mapped it. A specialist SOP started only through `start` (for example by an
  inbox triage worker passing contact, conversation and message IDs) could
  not be activated without a dummy default.
- Now only scheduled assignments need every required value fixed at
  activation, since no caller supplies them. Unscheduled assignments activate,
  and each `start` or triggered run is validated with every required
  parameter. A start that misses one is refused and saves no run.
- Trigger activation still refuses mappings that leave a required parameter
  without a value.
- The agent skill describes the handoff: call `start` on the other assignment
  with the record IDs and a stable key such as `inbox-<message_id>`, so a
  redelivered message returns the same run.
- New tier 3 scenario `21-sop-handoff.yaml`: inbox events start a triage SOP
  whose worker hands each message to a customer or recruiting SOP owned by
  another agent; a redelivered message reuses the same specialist run.
