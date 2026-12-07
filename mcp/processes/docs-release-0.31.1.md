# Processes 0.31.1

Completing or resuming a blocked step no longer keeps its old blocker.

When a step was blocked or waiting with a reason and later moved to running or
completed, the old reason stayed on it unless the update sent `error: ""`. A
completed step could still show "Catalog asset not approved yet". On prod,
Content Calendar Planning carried a whole instruction block
(`resolved_step_completion`) telling agents to work around it.

- A step or a single-agent run that moves to `running` or `completed` without
  an `error` in the update now has its old reason cleared.
- An update that sends `error` keeps it, as before (for example a note on a
  completed step).
- Updates that stay in the same state (a blocked step updated while still
  blocked) keep their reason. Finished steps and runs are unchanged.

The `resolved_step_completion` block in Content Calendar Planning is no longer
needed and can be removed.
