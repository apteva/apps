# Processes 0.32.0

Assignments get their own instructions.

One procedure often serves several assignments (one per brand, client or
team). Until now an assignment could only carry parameters, which workers are
told to treat as data, not instructions. So every brand-specific rule ended up
in the shared procedure, where every other brand read it too. That is how
Content Calendar Planning grew to 54 KB of shared text.

- An assignment has an optional `instructions` field, at most 16 KB. Set it in
  `assignment_create` or `assignment_update` (`{"instructions": "..."}`;
  `null` clears it), or in the dashboard's assignment editor under
  "Assignment instructions".
- Workers receive it as instructions from the operator, on top of the
  procedure: in the single-agent run message, in a step worker's brief, in
  `step_claim` (`assignment_instructions`), and through `step_read`
  `target=shared field=assignment_instructions`. When a claim is too large it
  is deferred by reference like the other shared fields.
- Parameters and earlier step results stay data. The worker contract now says
  so for both.
- Like the rest of the assignment, the text is frozen into each run when it
  starts; later edits apply to later runs.
- The assignment list shows "own instructions" on assignments that have them.

Rules every assignment shares still belong in the procedure. Rules for one
brand (its accounts, voice, calendar) now belong in that brand's assignment.

## Tests

- Go: update, merge and clear; 16 KB limit; frozen per run; delivery in the
  single-agent message, the worker brief, the claim and `step_read`; deferral
  when large.
- UI: the editor field and its byte count.
- Tier 3 (`25-assignment-instructions.yaml`): two brand assignments on one
  procedure; the agent stores each brand's rule as that assignment's
  instructions, and each run's caption follows only its own brand's rule.
