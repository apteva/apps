# Processes 0.26.1

`assignment_update` takes only the fields to change.

- Before, it replaced the whole assignment, so an agent that sent only the
  changed fields was refused ("assignment name is required"). The H Sites
  Manager hit this on 2026-11-30 and had to resend the full assignment.
- Now the sent fields are applied to the saved assignment. Omitted fields
  keep their values; `null` clears one (for example `schedule: null`). A sent
  object such as `parameters` or `roles` replaces that whole field.
- The update still needs a paused assignment and `expected_revision`. A full
  assignment, as the dashboard sends, behaves as before.
