# Processes 0.33.0

Active assignments can be edited without pausing them.

Since 0.31.0 an active procedure saves live, but changing an active assignment
(its procedure version, parameters, instructions, schedule or roles) still failed
with "pause and synchronize the assignment before editing". Agents had to pause
the assignment, edit it and reactivate it, and some reported that required pause
as their own mistake.

- `assignment_update` (and the dashboard's Edit assignment) now saves an active
  assignment in place. It stays active and its process stays active.
- The next run time is kept unless the schedule itself changes; a schedule
  change recomputes it. Moving to another procedure version keeps it too.
- The change applies from the next run. Runs already started keep the settings
  they started with.
- The edit must pass the same checks as activation (owner, roles, required
  parameters, execution settings). Otherwise it is refused and nothing changes.
- Archived assignments still cannot be edited. While an assignment or its
  process is still synchronizing, the edit waits for it.

## Tests

- `live_assignment_edit_test.go`: a live edit keeps the assignment active and
  its next run, and reaches only later runs; pinning a version keeps the next
  run and the scheduler fires once on that version; a schedule change recomputes
  the next run; an edit the assignment could not run with is refused and changes
  nothing; archived assignments stay read-only.
- UI: the Edit assignment button is enabled on an active assignment of an active
  process.
