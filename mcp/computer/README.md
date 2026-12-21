# Computer

Browser and phone sessions for Apteva agents. See `apteva.yaml` for the tools
and `skills/how-to-use-computer.md` for agent guidance.

## Choose the local browser executable

In the Computer installation settings, set **Local browser executable**
(`chrome_path`) to the full executable path on the machine running Computer.
For Google Chrome, common paths are

- macOS — `/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`
- Linux — `/usr/bin/google-chrome`
- Windows — `C:\Program Files\Google\Chrome\Application\chrome.exe`

Enter the path without quotes or launch arguments. Use a trusted executable
installed on that host. Computer launches that exact path. It does not check
the vendor of the file. An invalid setting fails the local open, even when
another browser is installed.

With the field blank, Computer honors `CHROME_BIN` if set. With both unset,
automatic discovery can pick Chromium first. The choice applies to new local
sessions, their profile and proxy relaunches, and isolated browser tests.
Agents cannot override the executable. Saved contexts keep their existing
profile directories. The private Remote Chrome worker has its own independent
`chrome_path` setting.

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

## Remote Chrome

Computer v0.24.0 can keep its tools, settings, history and UI on Server while
one optional private `browser` component runs headless Chrome on a selected
machine. Installing or upgrading Computer leaves the worker undeployed.
Agents can choose `backend="remote"` or use the operator's default. They
cannot supply a worker address, CDP URL, or private session handle.

### Operator setup

Use a Server with owned component support. Choose an Instances native
target that can reach the Server's HTTPS gateway. As a platform admin,
send a request like this one, substituting the Computer install ID in the
path, the Instances install ID in both references, and the target resource ID.

```http
POST /api/apps/installs/<computer-install-id>/components/browser
Idempotency-Key: computer-browser-1
Content-Type: application/json

{
  "placement": {
    "type": "backend",
    "backend": {"app_install_id": 42, "backend_id": "native"},
    "target": {"app_install_id": 42, "resource_type": "instances.instance", "resource_id": "123"}
  },
  "config": {"max_sessions": "2"},
  "approved_permissions": ["net.egress"]
}
```

Server uses its configured public gateway address. If target inspection
requires installing browser libraries and fonts, review that change and
include `"host_setup":{"approved_profiles":["chrome-headless"]}` inside
`placement` when approving it. For development on the same host, use
`"placement":{"type":"local"}`. Follow the returned deployment operation and
check `GET /api/apps/installs/<computer-install-id>/components` for an active
worker before selecting Remote Chrome. Use a new idempotency key for each
new deployment. The worker accepts 1–16 concurrent sessions, default 2.

Set `config.chrome_path` to require a specific Chrome executable. Otherwise
the worker looks for installed Google Chrome, Chromium or Chrome Headless
Shell. Linux amd64 and arm64 also support a checksum-pinned Chrome for
Testing headless shell download. Startup probes the browser before activation.
The sandbox must work. Linux root services require a private mount namespace,
`/mnt` and permission to drop to UID/GID 65534. The worker binds its own
data directory inside that namespace. Keep the target and its network access
appropriate for the sites agents will visit. CDP stays on loopback.

### Session behavior

Use `browser_session` with `{"action":"open","backend":"remote","url":"https://example.com"}`
and pass the returned session ID to `computer_use`. Saved profiles live on
that worker and are isolated by project. Close sessions to release profiles.
Moving to another machine requires planning for profile data. There is no
pool selection or automatic fallback to local Chrome.

After a parent restart, `{"action":"reconnect","session_id":"br_..."}`
rejoins an eligible session on the same live worker. Inspect the tab with
a fresh screenshot. A worker restart loses live tabs. A session with an
uncertain input or blocked navigation cannot reconnect. A crash during a
write can leave the profile busy until the worker reaps it after 35 idle
minutes. Computer never resends the input.

### Packaging the worker

Run `scripts/worker-source.sh <source-commit>` from this directory. It emits
a Git tree containing the worker, Go module and browser drivers in the
worker entry directory so Server can build it from a sparse checkout.
Create a commit with `git commit-tree`, tag it as `computer-browser/v<version>`
and pin its full commit ID in the parent declaration. The tree from the
released Computer tag should match the worker commit's root tree.
