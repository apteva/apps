# Computer

Browser and phone sessions for Apteva agents. See `apteva.yaml` for the tools
and `skills/how-to-use-computer.md` for agent guidance.

## Global installs

Computer can be installed per project or globally (`scopes: [project, global]`).

**Kept per project (since 0.21.0).** Saved contexts, browser and phone
sessions, session history, recordings, final screenshots, downloads and the
panel's session views belong to the project that created them. A call sees
only its own project's rows; a call made without a project sees only rows
without one. Another project's context or session id answers "not found".
Context names are unique per project. Uploads are staged per session and are
reached only through that session.

**Shared across the install on purpose.**

- Settings: `default_backend`, `lock_backend`.
- Proxy profiles.
- Workflow constraints (the context they name must belong to the operator's
  project).
- The single Browserbase and Steel connection, so provider context ids are
  unique across the install.
- The per-phone waiting list: callers from every project wait in one line for
  a shared phone. A caller sees only its own place and a count of waiters,
  never who they are.
- The browser-test slot used by the Tests app (its sessions keep their
  project).

**Moving an install to global.** Rows created before 0.21.0 by a
project-scoped install have no project. On startup a project-scoped install
gives those rows to its project, so upgrade it to 0.21.0 and restart it once
before changing its scope. A global install never claims rows.
