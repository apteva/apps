# Processes 0.30.1

Agents can find the Processes read tools again when they search for read-only
tools.

Agents look up tools with `search_tools`, often with `access: read_only`. Core
only returns tools it classes as reads. Processes sent no MCP behaviour hints,
so Core guessed from each tool's name, and since Core's Dec 2 change a name
with "run" (`run_get`) counts as an action and `runs` matches no verb. Read-only
searches dropped both and answered `unavailable_in_scope`, which agents read as
a missing permission. On prod, the Consulting Manager could not check its daily
review or prospecting runs from Dec 3.

- Tools that never change state now carry the standard MCP `readOnlyHint`:
  `list`, `get`, `validate_definition`, `runs`, `run_get`, `run_evidence`,
  `summary_get`, `memory_list`, `notes`, `run_ratings`, `quality_get`,
  `review_queue`, `assignments`, `step_get`, `step_read`, `trigger_sources`,
  `triggers`, `trigger_get` and `trigger_events`. Core reads the hint before
  guessing from the name.
- Nothing else changes: same tools, arguments and permissions.
