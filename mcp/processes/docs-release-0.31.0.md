# Processes 0.31.0

Agents can change one rule of a long, active procedure without pausing it and
without resending the rest of it.

On prod, an agent refused to add one line to Content Calendar Planning: editing
needed the process paused or in draft, which stops new runs for every brand,
and its 54 KB of shared instructions had to be sent back whole for a one-line
change.

## Edit an active procedure live

- `patch` and `update` on an active process save the new version and keep the
  process active. No pause, no draft, no reactivation.
- Assignment schedules keep their next run time.
- Assignments that follow the latest version use the new version from their
  next run. Pinned assignments stay on their version. Runs already started keep
  the version they started with.
- The edit is refused, and nothing is saved, if an active assignment that
  follows the latest version could not run it (for example a new required
  parameter it has no value for). Fix the assignment first, or pass
  `save_as_draft: true` to stage the version in draft as before.
- Draft and paused processes behave as before: a save moves them to draft.

## Read and edit instructions block by block

Long instructions are split into named blocks: a line holding only
`[block_key]` starts a block; text before the first block is `preamble`.
Procedures that already use this layout need no change.

- `get` with `view: outline` returns block keys, step keys and their sizes
  without the full text. `instruction_block` returns one block; `step_key`
  returns one step. Both work with `version` for older versions.
- `patch` takes `changes.instruction_blocks` with `add` (optionally `after` an
  existing key), `update` and `remove` by key. Untouched blocks keep their
  exact text. A block's text can't contain a `[key]` line, and
  `instruction_blocks` can't be sent together with `instructions`.

Tested by tier 3 scenario 24: an agent activates a 24 KB procedure with an
hourly assignment, then updates one block and adds another while it stays
active.
