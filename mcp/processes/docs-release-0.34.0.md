# Processes 0.34.0

A tidier project Assignments tab, and clear errors when a procedure is sent in
the wrong shape.

## Assignments tab

- Every row has the same height: one main line and one smaller line per cell.
  Longer text is cut with an ellipsis. The Agent cell shows the main agent and
  "+ N more"; the Starts cell shows the first schedule or trigger and "+N more".
- Assignments of the same SOP are grouped into one row, collapsed by default.
  It shows how many assignments and how many are active, the owners, how many
  start on a schedule or on events, the next run, total runs (with blocked or in
  progress) and the latest run. Click it to show the assignments underneath.
- An SOP with a single assignment stays a plain row. A search that matches
  assignments inside a group opens that group.

## Procedure shape errors

Before, `create` with the procedure fields at the top level (or under an
unknown key such as `process`) decoded an empty definition and failed with
"name must contain 1–160 characters", which hid the real cause.

- `create`, `update` and `validate_definition` now say "definition is required"
  and name the fields that were sent at the top level, with the expected shape.
- A `definition` sent as a JSON-encoded string is refused with its own message.
- Agent calls reject unknown top-level arguments beside `definition`. Keys
  starting with `_` and the documented arguments are still accepted. Dashboard
  calls are unchanged.
- The `create` tool description includes a one-line example of the shape.

## Tests

- `definition_args_test.go`: misplaced fields, an unknown wrapper key, a string
  definition, an empty call and stray fields each give their own error, never
  the name-length one; nothing is created; a wrapped call still works.
- UI: `groupBySop` and `groupSummary`; a grouped SOP is collapsed, expands to
  its assignments, a single search match is a plain row and a group match opens
  the group.
