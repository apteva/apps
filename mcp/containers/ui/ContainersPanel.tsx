import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react";

interface NativePanelProps {
  projectId: string;
  installId: number;
}

interface Workload {
  id: string;
  name: string;
  image: string;
  host_id: number;
  instance_id: number;
  status: string;
  desired_status: string;
  health_status: string;
  public_url: string;
  last_error: string;
  created_at: string;
  updated_at?: string;
  last_health_at?: string;
  health_path?: string;
  network_mode?: string;
  restart_policy?: string;
  owner_app_name?: string;
  command?: string[];
  env_keys?: string[];
  resources?: { memory_mb?: number; cpu?: number };
  ports?: Array<{
    container_port: number;
    host_port: number;
    bind_addr: string;
    protocol: string;
  }>;
  volumes?: Array<{
    name: string;
    docker_volume_name: string;
    mount_path: string;
  }>;
}

interface Execution {
  id: string;
  status: string;
  argv?: string[];
  exit_code?: number;
  error?: string;
  session_key?: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
  output_bytes?: number;
}

interface Session {
  session_key: string;
  active: boolean;
}

interface FormState {
  name: string;
  image: string;
  blueprintSlug: string;
  pullPolicy: string;
  containerPort: string;
  hostPort: string;
  healthPath: string;
  memoryMB: string;
  cpu: string;
  /** Empty means the default host, which the server resolves. */
  hostId: string;
  environment: string;
  volumes: string;
  files: FileDraft[];
}

type Api = <T>(path: string, init?: RequestInit) => Promise<T>;

interface Blueprint {
  slug: string;
  name: string;
  description: string;
  spec?: {
    image?: string;
    ports?: Array<{ container_port: number; host_port?: number }>;
    health_path?: string;
    resources?: { memory_mb?: number; cpu?: number };
  };
}

interface FileDraft {
  path: string;
  content: string;
  mode: string;
  secret: boolean;
}

interface HostOption {
  id: number;
  name: string;
  provider: string;
  status: string;
  public_ipv4?: string;
  label?: string;
  default?: boolean;
}

const TEST_IMAGES = [
  {
    slug: "nginx",
    label: "Nginx",
    image: "nginx:alpine",
    containerPort: "80",
    healthPath: "/",
    memoryMB: "256",
    cpu: "0.5",
  },
  {
    slug: "whoami",
    label: "Whoami",
    image: "traefik/whoami:v1.10",
    containerPort: "80",
    healthPath: "/",
    memoryMB: "128",
    cpu: "0.25",
  },
  {
    slug: "httpd",
    label: "Apache",
    image: "httpd:alpine",
    containerPort: "80",
    healthPath: "/",
    memoryMB: "256",
    cpu: "0.5",
  },
  {
    slug: "adminer",
    label: "Adminer",
    image: "adminer:latest",
    containerPort: "8080",
    healthPath: "/",
    memoryMB: "256",
    cpu: "0.5",
  },
] as const;

export function imageName(image: string): string {
  const withoutTag =
    image.split("@")[0].split("/").pop()!.split(":")[0] || "container";
  const base = withoutTag.split("/").pop() || "container";
  return (
    base
      .toLowerCase()
      .replace(/[^a-z0-9-]+/g, "-")
      .replace(/^-+|-+$/g, "") || "container"
  );
}

function autoName(image: string): string {
  return `test-${imageName(image)}-${crypto.randomUUID().slice(0, 8)}`;
}

const LOCAL_HOST: HostOption = {
  id: 0,
  name: "localhost",
  provider: "local",
  status: "unknown",
  label: "Local Docker host",
};
const PAGE_SIZE = 100;
const DEFAULT_IMAGE = TEST_IMAGES[0];

const COLORS = {
  good: "var(--success, #22c55e)",
  info: "var(--accent, #38bdf8)",
  warn: "var(--warn, #f59e0b)",
  bad: "var(--error, #ef4444)",
  idle: "var(--text-dim, #8a8a8f)",
};

/** One state for status and health together, so a failing check is not hidden
 * behind a green "running". */
export function workloadState(w: Pick<Workload, "status" | "health_status">): {
  label: string;
  color: string;
} {
  if (w.status === "creating") return { label: "Starting", color: COLORS.info };
  if (w.status === "destroying")
    return { label: "Removing", color: COLORS.warn };
  if (w.status === "error") return { label: "Error", color: COLORS.bad };
  if (w.health_status === "unreachable")
    return { label: "Host not answering", color: COLORS.warn };
  if (w.status === "stopped") return { label: "Stopped", color: COLORS.idle };
  if (w.status !== "running")
    return { label: w.status || "Unknown", color: COLORS.idle };
  switch (w.health_status) {
    case "healthy":
      return { label: "Healthy", color: COLORS.good };
    case "unhealthy":
      return { label: "Unhealthy", color: COLORS.bad };
    case "starting":
      return { label: "Starting", color: COLORS.info };
    default:
      return { label: "Running", color: COLORS.good };
  }
}

function runState(e: Execution): { label: string; color: string } {
  switch (e.status) {
    case "succeeded":
      return { label: "Succeeded", color: COLORS.good };
    case "failed":
      return { label: "Failed", color: COLORS.bad };
    case "cancelled":
      return { label: "Cancelled", color: COLORS.idle };
    case "cancelling":
      return { label: "Cancelling", color: COLORS.warn };
    case "queued":
      return { label: "Queued", color: COLORS.info };
    default:
      return { label: "Running", color: COLORS.info };
  }
}
const runActive = (e: Execution) =>
  ["queued", "running", "cancelling"].includes(e.status);

const EXPLANATIONS: Array<[RegExp, string]> = [
  [
    /port is already allocated|address already in use/i,
    "That host port is already in use. Choose another one, or leave it empty.",
  ],
  [
    /manifest unknown|pull access denied|repository does not exist|no such image|manifest for .* not found/i,
    "The image could not be found. Check its name and tag, and that this host may download it.",
  ],
  [
    /cannot connect to the docker daemon|is the docker daemon running|docker daemon is not running|executable file not found/i,
    "Docker is not running on this host.",
  ],
  [/no space left on device/i, "The host's disk is full."],
  [
    /no longer exists|no such container/i,
    "The container no longer exists on this host.",
  ],
  [
    /could not reach docker|connection (refused|reset|timed out)|ssh|i\/o timeout|deadline exceeded/i,
    "The host did not answer. It is tried again automatically.",
  ],
  [
    /active execution|active command/i,
    "A command is still running in this container.",
  ],
];

/** Plain words first; the original text stays available as detail. */
export function explainError(raw: string): { title: string; detail: string } {
  const detail = raw.trim();
  const health = /^Health check failed: ([\s\S]*)/.exec(detail);
  if (health) {
    const code = /HTTP(?:\/[\d.]+)? (\d{3})/.exec(health[1])?.[1];
    const title = code
      ? `The health check got HTTP ${code}.`
      : /refused|did not answer|timed out/i.test(health[1])
        ? "The service does not answer the health check."
        : "The health check failed.";
    return { title, detail: health[1] };
  }
  for (const [pattern, title] of EXPLANATIONS)
    if (pattern.test(detail)) return { title, detail };
  return /^docker\b/i.test(detail) || detail.length > 160
    ? { title: "Docker reported a problem.", detail }
    : { title: detail, detail: "" };
}

export function fmtDuration(from?: string, to?: string): string {
  const ms = Date.parse(to || "") - Date.parse(from || "");
  if (!Number.isFinite(ms) || ms < 0) return "";
  const s = Math.round(ms / 1000);
  if (s < 1) return "under 1 s";
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min ${s % 60} s`;
  return `${Math.floor(s / 3600)} h ${Math.floor((s % 3600) / 60)} min`;
}

export function fmtBytes(n: number): string {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return `${i && n < 10 ? n.toFixed(1) : Math.round(n)} ${units[i]}`;
}

/** The command as someone would type it; `sh -c` wrappers are left out. */
export function commandLabel(argv?: string[]): string {
  if (!argv?.length) return "(no command recorded)";
  if (
    argv.length === 3 &&
    /(^|\/)(ba|da|z)?sh$/.test(argv[0]) &&
    /^-\w*c$/.test(argv[1])
  )
    return argv[2];
  return argv
    .map((a) => (/^[\w@%+=:,./-]+$/.test(a) ? a : JSON.stringify(a)))
    .join(" ");
}

export function cleanLog(text: string): string {
  return text.replace(/\x1b\[[0-9;?]*[ -/]*[@-~]/g, "").replace(/\r\n/g, "\n");
}

function fmtDate(s: string): string {
  if (!s) return "";
  const d = new Date(s);
  if (!Number.isFinite(d.getTime())) return s;
  return d.toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function portLabel(w: Workload): string {
  return (
    w.ports
      ?.map(
        (p) =>
          `${p.bind_addr}:${p.host_port} → ${p.container_port}/${p.protocol}`,
      )
      .join(", ") || "No ports"
  );
}

function parseEnvironment(value: string): Record<string, string> {
  const env: Record<string, string> = {};
  for (const raw of value.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    const split = line.indexOf("=");
    if (split <= 0) throw new Error(`Invalid environment entry: ${line}`);
    const key = line.slice(0, split).trim();
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(key))
      throw new Error(`Invalid environment key: ${key}`);
    env[key] = raw.slice(raw.indexOf("=") + 1);
  }
  return env;
}

function parseVolumes(
  value: string,
): Array<{ name: string; mount_path: string; retained_from?: string }> {
  const volumes: Array<{
    name: string;
    mount_path: string;
    retained_from?: string;
  }> = [];
  for (const raw of value.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    const split = line.indexOf(":");
    if (split <= 0) throw new Error(`Invalid volume entry: ${line}`);
    const [mount, retained] = line
      .slice(split + 1)
      .trim()
      .split("@");
    volumes.push({
      name: line.slice(0, split).trim(),
      mount_path: mount,
      retained_from: retained,
    });
  }
  return volumes;
}

export function apiURL(path: string, props: NativePanelProps): string {
  const [route, query = ""] = path.split("?");
  const params = new URLSearchParams(query);
  if (props.projectId) params.set("project_id", props.projectId);
  return `/api/apps/containers/_install/${props.installId}/api${route}?${params}`;
}
export function numeric(
  value: string,
  label: string,
  min: number,
  max: number,
  integer = true,
): number {
  const n = value.trim() ? Number(value) : 0;
  if (
    !Number.isFinite(n) ||
    n < min ||
    n > max ||
    (integer && !Number.isInteger(n))
  )
    throw new Error(
      `${label} must be ${integer ? "an integer" : "a number"} between ${min} and ${max}`,
    );
  return n;
}
export default function ContainersPanel(props: NativePanelProps) {
  return (
    <ScopedContainersPanel
      key={`${props.installId}:${props.projectId}`}
      {...props}
    />
  );
}

function newForm(hostId = ""): FormState {
  return {
    name: autoName(DEFAULT_IMAGE.image),
    image: DEFAULT_IMAGE.image,
    blueprintSlug: "",
    pullPolicy: "missing",
    containerPort: DEFAULT_IMAGE.containerPort,
    hostPort: "",
    healthPath: DEFAULT_IMAGE.healthPath,
    memoryMB: DEFAULT_IMAGE.memoryMB,
    cpu: DEFAULT_IMAGE.cpu,
    hostId,
    environment: "",
    volumes: "",
    files: [],
  };
}

function ScopedContainersPanel(props: NativePanelProps) {
  const requests = useRef(new Set<AbortController>());
  const api = useCallback(
    async <T,>(path: string, init?: RequestInit): Promise<T> => {
      const controller = new AbortController();
      requests.current.add(controller);
      try {
        const res = await fetch(apiURL(path, props), {
          credentials: "same-origin",
          ...init,
          signal: controller.signal,
          headers: { "Content-Type": "application/json", ...init?.headers },
        });
        if (!res.ok)
          throw new Error(
            (await res.text()).trim() || `Request failed (HTTP ${res.status})`,
          );
        return (await res.json()) as T;
      } finally {
        requests.current.delete(controller);
      }
    },
    [props.installId, props.projectId],
  );
  useEffect(
    () => () => {
      for (const c of requests.current) c.abort();
    },
    [],
  );

  const [loadError, setLoadError] = useState("");
  const [hostWarning, setHostWarning] = useState("");
  const [error, setError] = useState("");
  const [loaded, setLoaded] = useState(false);
  const [page, setPage] = useState(0);
  const [retainedPage, setRetainedPage] = useState(0);
  const [workloads, setWorkloads] = useState<Workload[]>([]);
  const [retained, setRetained] = useState<Workload[]>([]);
  const [blueprints, setBlueprints] = useState<Blueprint[]>([]);
  const [hosts, setHosts] = useState<HostOption[]>([LOCAL_HOST]);
  const [view, setView] = useState<
    { name: "list" } | { name: "new" } | { name: "details"; id: string }
  >({ name: "list" });
  const [form, setForm] = useState<FormState>(() => newForm());
  const [pendingDestroy, setPendingDestroy] = useState<{
    workload: Workload;
    deleteVolumes: boolean;
    retained: boolean;
  } | null>(null);

  const inFlight = useRef(new Set<string>());
  const [busyKeys, setBusyKeys] = useState(new Set<string>());
  const fail = useCallback((e: unknown) => {
    if ((e as Error).name !== "AbortError") setError((e as Error).message);
  }, []);
  /** Runs one operation per key at a time and shows its failure. */
  const perform = useCallback(
    async (key: string, work: () => Promise<void>) => {
      if (inFlight.current.has(key)) return;
      inFlight.current.add(key);
      setBusyKeys(new Set(inFlight.current));
      setError("");
      try {
        await work();
      } catch (e) {
        fail(e);
      } finally {
        inFlight.current.delete(key);
        setBusyKeys(new Set(inFlight.current));
      }
    },
    [fail],
  );

  const loadSeq = useRef(0);
  const loadWorkloads = useCallback(async () => {
    const seq = ++loadSeq.current;
    try {
      const res = await api<{ workloads: Workload[] }>(
        `/workloads?limit=${PAGE_SIZE}&offset=${page * PAGE_SIZE}`,
      );
      if (seq !== loadSeq.current) return;
      setWorkloads(
        (res.workloads || []).filter((row) => row.status !== "destroyed"),
      );
      setLoadError("");
      setLoaded(true);
    } catch (e) {
      if (seq !== loadSeq.current || (e as Error).name === "AbortError") return;
      setLoadError((e as Error).message);
    }
  }, [api, page]);
  const loadRetained = useCallback(async () => {
    try {
      const res = await api<{ workloads: Workload[] }>(
        `/workloads?status=destroyed&retained=1&limit=${PAGE_SIZE}&offset=${retainedPage * PAGE_SIZE}`,
      );
      setRetained((res.workloads || []).filter((row) => row.volumes?.length));
    } catch (e) {
      if ((e as Error).name !== "AbortError")
        setLoadError((e as Error).message);
    }
  }, [api, retainedPage]);
  const loadHosts = useCallback(async () => {
    try {
      const res = await api<{
        hosts: HostOption[];
        default_host_id?: number;
        warning?: string;
      }>("/hosts");
      const rows = res.hosts?.length ? res.hosts : [LOCAL_HOST];
      setHosts(rows);
      setHostWarning(res.warning || "");
      const preferred =
        res.default_host_id ?? rows.find((h) => h.default)?.id ?? 0;
      setForm((f) => ({ ...f, hostId: f.hostId || String(preferred) }));
    } catch (e) {
      if ((e as Error).name !== "AbortError")
        setHostWarning((e as Error).message);
    }
  }, [api]);
  const refresh = useCallback(async () => {
    await Promise.all([loadWorkloads(), loadRetained(), loadHosts()]);
  }, [loadWorkloads, loadRetained, loadHosts]);

  usePolling(loadWorkloads, 5000);
  useEffect(() => {
    loadRetained();
  }, [loadRetained]);
  useEffect(() => {
    loadHosts();
    api<{ blueprints: Blueprint[] }>("/blueprints")
      .then((r) => setBlueprints(r.blueprints || []))
      .catch(fail);
  }, [api, loadHosts, fail]);

  const hostName = useCallback(
    (w: Workload) => {
      const id = w.instance_id || w.host_id || 0;
      const host = hosts.find((h) => h.id === id);
      return (
        host?.label || host?.name || (id ? `Host ${id}` : "Local Docker host")
      );
    },
    [hosts],
  );

  const mainRef = useRef<HTMLElement>(null);
  const show = (next: typeof view) => {
    setView(next);
    if (mainRef.current) mainRef.current.scrollTop = 0;
  };

  const act = useCallback(
    (w: Workload, action: "start" | "stop" | "restart" | "health") =>
      perform(w.id, async () => {
        try {
          await api(`/workloads/${encodeURIComponent(w.id)}/${action}`, {
            method: "POST",
          });
        } finally {
          await loadWorkloads();
        }
      }),
    [api, perform, loadWorkloads],
  );

  const destroy = () => {
    if (!pendingDestroy) return;
    const { workload, deleteVolumes } = pendingDestroy;
    perform(workload.id, async () => {
      try {
        await api(
          `/workloads/${encodeURIComponent(workload.id)}${deleteVolumes ? "?delete_volumes=1" : ""}`,
          { method: "DELETE" },
        );
        setView((v) =>
          v.name === "details" && v.id === workload.id ? { name: "list" } : v,
        );
      } finally {
        setPendingDestroy(null);
        await Promise.all([loadWorkloads(), loadRetained()]);
      }
    });
  };

  const run = () =>
    perform("run", async () => {
      const name = form.name.trim() || autoName(form.image);
      const instanceID = numeric(
        form.hostId,
        "Host",
        0,
        Number.MAX_SAFE_INTEGER,
      );
      await api("/workloads", {
        method: "POST",
        body: JSON.stringify({
          name,
          image: form.image.trim(),
          blueprint_slug: form.blueprintSlug || undefined,
          instance_id: instanceID,
          use_local: form.hostId === "0",
          pull_policy: form.pullPolicy,
          ports: form.containerPort.trim()
            ? [
                {
                  container_port: numeric(
                    form.containerPort,
                    "Container port",
                    1,
                    65535,
                  ),
                  host_port: numeric(form.hostPort, "Host port", 0, 65535),
                  protocol: "tcp",
                },
              ]
            : [],
          env: parseEnvironment(form.environment),
          volumes: parseVolumes(form.volumes),
          files: form.files
            .filter((file) => file.path.trim() || file.content)
            .map((file) => ({
              path: file.path.trim(),
              content: file.content,
              mode: file.mode.trim() || "0600",
              secret: file.secret,
            })),
          health_path: form.healthPath,
          disable_health_check: !form.healthPath.trim(),
          resources: {
            memory_mb: numeric(form.memoryMB, "Memory MB", 0, 1048576),
            cpu: numeric(form.cpu, "CPU", 0, 1024, false),
          },
        }),
      });
      setForm((f) => newForm(f.hostId));
      setPage(0);
      show({ name: "list" });
      await loadWorkloads();
    });

  const selected =
    view.name === "details"
      ? workloads.find((w) => w.id === view.id)
      : undefined;
  const running = workloads.filter((w) => w.status === "running").length;
  const askDestroy = (w: Workload) =>
    setPendingDestroy({ workload: w, deleteVolumes: false, retained: false });

  return (
    <div className="containers-panel" style={styles.root}>
      <style>{responsiveCSS}</style>
      <header className="containers-header" style={styles.header}>
        <div>
          <h1 style={styles.title}>Containers</h1>
          <div style={styles.subtitle}>
            {loaded
              ? `${workloads.length} ${workloads.length === 1 ? "container" : "containers"}, ${running} running`
              : loadError
                ? "Could not load containers"
                : "Loading containers..."}
          </div>
        </div>
        <div style={styles.actions}>
          <button
            type="button"
            style={styles.button}
            disabled={busyKeys.has("refresh")}
            onClick={() => {
              if (inFlight.current.has("refresh")) return;
              inFlight.current.add("refresh");
              setBusyKeys(new Set(inFlight.current));
              refresh().finally(() => {
                inFlight.current.delete("refresh");
                setBusyKeys(new Set(inFlight.current));
              });
            }}
          >
            Refresh
          </button>
          {view.name !== "new" && (
            <button
              type="button"
              style={styles.primaryButton}
              onClick={() => show({ name: "new" })}
            >
              New container
            </button>
          )}
        </div>
      </header>

      {loadError && (
        <Notice role="status" tone="bad" text={loadError}>
          The list may be out of date.
        </Notice>
      )}
      {hostWarning && (
        <Notice role="status" tone="warn" text={hostWarning} plain>
          Some hosts could not be listed.
        </Notice>
      )}
      {error && (
        <Notice
          role="alert"
          tone="bad"
          text={error}
          onDismiss={() => setError("")}
        />
      )}

      <main ref={mainRef} className="containers-main" style={styles.main}>
        {view.name === "new" ? (
          <NewContainer
            form={form}
            setForm={setForm}
            hosts={hosts}
            blueprints={blueprints}
            busy={busyKeys.has("run")}
            onRun={run}
            onCancel={() => show({ name: "list" })}
          />
        ) : selected ? (
          <Details
            key={selected.id}
            api={api}
            workload={selected}
            host={hostName(selected)}
            busy={busyKeys.has(selected.id)}
            onBack={() => show({ name: "list" })}
            onAction={(action) => act(selected, action)}
            onDestroy={() => askDestroy(selected)}
            onError={fail}
            perform={perform}
          />
        ) : (
          <>
            {view.name === "details" && loaded && (
              <p style={styles.muted}>
                That container is no longer in the list.
              </p>
            )}
            {loaded && workloads.length === 0 && page === 0 ? (
              <div style={{ ...styles.card, ...styles.empty }}>
                <strong>No containers yet</strong>
                <span>
                  Run any Docker image on this machine or on a connected host.
                </span>
                <button
                  type="button"
                  style={styles.primaryButton}
                  onClick={() => show({ name: "new" })}
                >
                  Run your first container
                </button>
              </div>
            ) : (
              <ul style={styles.list} aria-label="Containers">
                {workloads.map((w) => (
                  <WorkloadRow
                    key={w.id}
                    workload={w}
                    host={hostName(w)}
                    busy={busyKeys.has(w.id)}
                    onOpen={() => show({ name: "details", id: w.id })}
                    onAction={(action) => act(w, action)}
                  />
                ))}
              </ul>
            )}
            <Pager
              label="Containers"
              page={page}
              full={workloads.length >= PAGE_SIZE}
              onPage={setPage}
            />
            {(retained.length > 0 || retainedPage > 0) && (
              <section style={styles.card}>
                <h2 style={styles.sectionTitle}>Retained volumes</h2>
                <p style={styles.muted}>
                  Data kept from destroyed containers. It uses disk space until
                  you delete it.
                </p>
                {retained.map((w) => (
                  <div
                    key={w.id}
                    className="containers-line"
                    style={styles.line}
                  >
                    <div style={styles.grow}>
                      <strong>{w.name}</strong>
                      <div style={styles.mono}>
                        {w.volumes
                          ?.map((v) => `${v.name}:${v.mount_path}`)
                          .join(", ")}
                      </div>
                    </div>
                    <div style={styles.actions}>
                      <button
                        type="button"
                        style={styles.button}
                        onClick={() => {
                          setForm((f) => ({
                            ...f,
                            hostId: String(w.instance_id || w.host_id || 0),
                            volumes: [
                              f.volumes,
                              ...(w.volumes || []).map(
                                (v) => `${v.name}:${v.mount_path}@${w.id}`,
                              ),
                            ]
                              .filter(Boolean)
                              .join("\n"),
                          }));
                          show({ name: "new" });
                        }}
                      >
                        Reuse in form
                      </button>
                      <button
                        type="button"
                        style={styles.dangerText}
                        disabled={busyKeys.has(w.id)}
                        onClick={() =>
                          setPendingDestroy({
                            workload: w,
                            deleteVolumes: true,
                            retained: true,
                          })
                        }
                      >
                        Delete data
                      </button>
                    </div>
                  </div>
                ))}
                <Pager
                  label="Retained volumes"
                  page={retainedPage}
                  full={retained.length >= PAGE_SIZE}
                  onPage={setRetainedPage}
                />
              </section>
            )}
          </>
        )}
      </main>

      {pendingDestroy && (
        <DestroyDialog
          pending={pendingDestroy}
          busy={busyKeys.has(pendingDestroy.workload.id)}
          onDeleteVolumes={(deleteVolumes) =>
            setPendingDestroy({ ...pendingDestroy, deleteVolumes })
          }
          onCancel={() => setPendingDestroy(null)}
          onConfirm={destroy}
        />
      )}
    </div>
  );
}

/** Calls `fn` now and then `every` ms after it finishes, while the tab is
 * visible. */
function usePolling(fn: () => Promise<unknown>, every: number, on = true) {
  useEffect(() => {
    if (!on) return;
    let stopped = false;
    let running = false;
    let timer = 0;
    const tick = async () => {
      window.clearTimeout(timer);
      if (stopped || running || document.hidden) return;
      running = true;
      await fn();
      running = false;
      if (!stopped) timer = window.setTimeout(tick, every);
    };
    tick();
    document.addEventListener("visibilitychange", tick);
    return () => {
      stopped = true;
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", tick);
    };
  }, [fn, every, on]);
}

function Notice({
  text,
  tone,
  role,
  plain,
  onDismiss,
  children,
}: {
  text: string;
  tone: "bad" | "warn";
  role?: "alert" | "status";
  plain?: boolean;
  onDismiss?: () => void;
  children?: ReactNode;
}) {
  const { title, detail } = plain
    ? { title: "", detail: text }
    : explainError(text);
  return (
    <div
      role={role}
      className="containers-notice"
      style={{
        ...styles.notice,
        border: `1px solid ${tone === "bad" ? COLORS.bad : COLORS.warn}`,
      }}
    >
      <div style={styles.grow}>
        {title} {children}
        {detail && detail !== title && (
          <details>
            <summary style={styles.summary}>Technical details</summary>
            <pre style={styles.detailText}>{detail}</pre>
          </details>
        )}
      </div>
      {onDismiss && (
        <button type="button" style={styles.button} onClick={onDismiss}>
          Dismiss
        </button>
      )}
    </div>
  );
}

function Pager({
  label,
  page,
  full,
  onPage,
}: {
  label: string;
  page: number;
  full: boolean;
  onPage: (page: number) => void;
}) {
  if (page === 0 && !full) return null;
  return (
    <nav aria-label={`${label} pages`} style={styles.actions}>
      <button
        type="button"
        style={styles.button}
        disabled={page === 0}
        onClick={() => onPage(page - 1)}
      >
        Previous
      </button>
      <span style={styles.muted}>Page {page + 1}</span>
      <button
        type="button"
        style={styles.button}
        disabled={!full}
        onClick={() => onPage(page + 1)}
      >
        Next
      </button>
    </nav>
  );
}

function State({ label, color }: { label: string; color: string }) {
  return (
    <span style={{ ...styles.state, color }}>
      <svg width="8" height="8" viewBox="0 0 8 8" aria-hidden="true">
        <circle cx="4" cy="4" r="4" fill="currentColor" />
      </svg>
      {label}
    </span>
  );
}

function StartStop({
  workload,
  busy,
  onAction,
}: {
  workload: Workload;
  busy: boolean;
  onAction: (action: "start" | "stop") => void;
}) {
  if (workload.status === "running")
    return (
      <button
        type="button"
        style={styles.button}
        disabled={busy}
        onClick={() => onAction("stop")}
      >
        Stop
      </button>
    );
  if (workload.status === "stopped")
    return (
      <button
        type="button"
        style={styles.button}
        disabled={busy}
        onClick={() => onAction("start")}
      >
        Start
      </button>
    );
  return null;
}

function WorkloadRow({
  workload: w,
  host,
  busy,
  onOpen,
  onAction,
}: {
  workload: Workload;
  host: string;
  busy: boolean;
  onOpen: () => void;
  onAction: (action: "start" | "stop") => void;
}) {
  const port = w.ports?.[0]?.host_port;
  return (
    <li className="containers-row" style={styles.row}>
      <button
        type="button"
        className="containers-row-main"
        style={styles.rowMain}
        aria-label={`Details of ${w.name}`}
        onClick={onOpen}
      >
        <span className="containers-cell-state">
          <State {...workloadState(w)} />
        </span>
        <span style={styles.rowText}>
          <span style={styles.workloadName}>{w.name}</span>
          <span style={styles.mono}>{w.image}</span>
          {w.last_error && (
            <span style={styles.rowError}>
              {explainError(w.last_error).title}
            </span>
          )}
        </span>
        <span className="containers-cell-extra" style={styles.muted}>
          {host}
          {port ? ` · port ${port}` : ""}
        </span>
      </button>
      <div className="containers-row-actions" style={styles.actions}>
        {w.public_url && w.status === "running" && (
          <a
            style={styles.primaryLink}
            href={w.public_url}
            target="_blank"
            rel="noreferrer"
          >
            Open
          </a>
        )}
        <StartStop workload={w} busy={busy} onAction={onAction} />
      </div>
    </li>
  );
}

const TABS = ["Overview", "Logs", "Runs", "Volumes"] as const;

function Details({
  api,
  workload: w,
  host,
  busy,
  onBack,
  onAction,
  onDestroy,
  onError,
  perform,
}: {
  api: Api;
  workload: Workload;
  host: string;
  busy: boolean;
  onBack: () => void;
  onAction: (action: "start" | "stop" | "restart" | "health") => void;
  onDestroy: () => void;
  onError: (e: unknown) => void;
  perform: (key: string, work: () => Promise<void>) => Promise<void>;
}) {
  const [tab, setTab] = useState<(typeof TABS)[number]>("Overview");
  const settled = !["creating", "destroying"].includes(w.status);
  return (
    <section aria-label={w.name} style={styles.stack}>
      <div>
        <button type="button" style={styles.button} onClick={onBack}>
          All containers
        </button>
      </div>
      <div className="containers-details-top" style={styles.detailsTop}>
        <div style={styles.grow}>
          <div style={styles.nameLine}>
            <h2 style={styles.detailsName}>{w.name}</h2>
            <State {...workloadState(w)} />
          </div>
          <div style={styles.mono}>{w.image}</div>
        </div>
        <div style={styles.actions}>
          {w.public_url && w.status === "running" && (
            <a
              style={styles.primaryLink}
              href={w.public_url}
              target="_blank"
              rel="noreferrer"
            >
              Open
            </a>
          )}
          <StartStop workload={w} busy={busy} onAction={onAction} />
          {w.status === "running" && (
            <button
              type="button"
              style={styles.button}
              disabled={busy}
              onClick={() => onAction("restart")}
            >
              Restart
            </button>
          )}
          {settled && (
            <button
              type="button"
              style={styles.button}
              disabled={busy}
              onClick={() => onAction("health")}
            >
              Check now
            </button>
          )}
          <button
            type="button"
            style={styles.dangerText}
            disabled={busy}
            onClick={onDestroy}
          >
            Destroy
          </button>
        </div>
      </div>
      {w.last_error && (
        <Notice
          tone={workloadState(w).color === COLORS.bad ? "bad" : "warn"}
          text={w.last_error}
        />
      )}
      <div role="tablist" aria-label="Container details" style={styles.tabs}>
        {TABS.map((name) => (
          <button
            key={name}
            type="button"
            role="tab"
            aria-selected={tab === name}
            style={{ ...styles.tab, ...(tab === name ? styles.tabOn : {}) }}
            onClick={() => setTab(name)}
          >
            {name}
          </button>
        ))}
      </div>
      <div role="tabpanel" aria-label={tab} style={styles.stack}>
        {tab === "Overview" && <Overview workload={w} host={host} />}
        {tab === "Logs" && <Logs api={api} workload={w} />}
        {tab === "Runs" && (
          <Runs api={api} workload={w} onError={onError} perform={perform} />
        )}
        {tab === "Volumes" && (
          <Volumes api={api} workload={w} onError={onError} />
        )}
      </div>
    </section>
  );
}

function Overview({ workload: w, host }: { workload: Workload; host: string }) {
  const facts: Array<[string, string]> = [
    ["Address", w.public_url || "Not published"],
    ["Host", host],
    ["Ports", portLabel(w)],
    [
      "Memory",
      w.resources?.memory_mb ? `${w.resources.memory_mb} MB` : "No limit",
    ],
    ["CPU", w.resources?.cpu ? `${w.resources.cpu}` : "No limit"],
    ["Health check", w.health_path || "None"],
    ["Last checked", fmtDate(w.last_health_at || "") || "Not yet"],
    ["Network", w.network_mode || "default"],
    ["Restart policy", w.restart_policy || "-"],
    ["Command", w.command?.length ? commandLabel(w.command) : "Image default"],
    ["Environment", w.env_keys?.join(", ") || "None"],
    ["Created", fmtDate(w.created_at) || "-"],
    ["Created by", w.owner_app_name || "This project"],
    ["ID", w.id],
  ];
  return (
    <dl className="containers-facts" style={styles.facts}>
      {facts.map(([label, value]) => (
        <div key={label} style={styles.fact}>
          <dt style={styles.factLabel}>{label}</dt>
          <dd style={styles.factValue}>{value}</dd>
        </div>
      ))}
    </dl>
  );
}

function Logs({ api, workload: w }: { api: Api; workload: Workload }) {
  const [text, setText] = useState<string | null>(null);
  const [problem, setProblem] = useState("");
  const [tail, setTail] = useState(300);
  const [follow, setFollow] = useState(true);
  const [query, setQuery] = useState("");
  const [copied, setCopied] = useState("");
  const box = useRef<HTMLPreElement>(null);
  const load = useCallback(async () => {
    try {
      const res = await api<{ logs: string }>(
        `/workloads/${encodeURIComponent(w.id)}/logs?tail=${tail}`,
      );
      setText(cleanLog(res.logs || ""));
      setProblem("");
    } catch (e) {
      if ((e as Error).name !== "AbortError") setProblem((e as Error).message);
    }
  }, [api, w.id, tail]);
  // A remote host answers over SSH, so ask it less often.
  usePolling(load, w.instance_id || w.host_id ? 10000 : 3000, follow);

  const lines = useMemo(() => (text || "").split("\n"), [text]);
  const needle = query.trim().toLowerCase();
  const shown = needle
    ? lines.filter((line) => line.toLowerCase().includes(needle))
    : lines;
  const output = shown.join("\n");
  useEffect(() => {
    if (follow && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [output, follow]);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(output);
      setCopied("Copied");
    } catch {
      setCopied("Copy was blocked");
    }
    window.setTimeout(() => setCopied(""), 2000);
  };
  return (
    <>
      <div style={styles.toolbar}>
        <input
          type="search"
          aria-label="Search logs"
          placeholder="Search logs"
          style={{ ...styles.input, ...styles.search }}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <select
          aria-label="Lines to show"
          style={{ ...styles.input, width: "auto" }}
          value={tail}
          onChange={(e) => {
            setTail(Number(e.target.value));
            setFollow(true);
          }}
        >
          {[100, 300, 1000, 2000].map((n) => (
            <option key={n} value={n}>
              Last {n} lines
            </option>
          ))}
        </select>
        <label style={styles.checkboxLabel}>
          <input
            type="checkbox"
            checked={follow}
            onChange={(e) => setFollow(e.target.checked)}
          />
          Follow
        </label>
        {!follow && (
          <button type="button" style={styles.button} onClick={load}>
            Reload
          </button>
        )}
        <button
          type="button"
          style={styles.button}
          disabled={!output}
          onClick={copy}
        >
          {copied || "Copy"}
        </button>
        {needle && (
          <span style={styles.muted}>
            {shown.length} matching {shown.length === 1 ? "line" : "lines"}
          </span>
        )}
      </div>
      {problem && <Notice tone="bad" text={problem} />}
      <pre
        ref={box}
        tabIndex={0}
        aria-label="Log output"
        style={styles.logs}
        onScroll={(e) => {
          const el = e.currentTarget;
          // Scrolling up to read stops the view from jumping back down.
          if (follow && el.scrollHeight - el.scrollTop - el.clientHeight > 60)
            setFollow(false);
        }}
      >
        {text === null
          ? problem
            ? ""
            : "Loading logs..."
          : output.trim()
            ? output
            : needle
              ? "No matching lines"
              : "No log output yet"}
      </pre>
    </>
  );
}

function Runs({
  api,
  workload: w,
  onError,
  perform,
}: {
  api: Api;
  workload: Workload;
  onError: (e: unknown) => void;
  perform: (key: string, work: () => Promise<void>) => Promise<void>;
}) {
  const path = `/workloads/${encodeURIComponent(w.id)}`;
  const [data, setData] = useState<{
    executions: Execution[];
    sessions: Session[];
  } | null>(null);
  const [open, setOpen] = useState("");
  const load = useCallback(async () => {
    try {
      const res = await api<{ executions: Execution[]; sessions: Session[] }>(
        `${path}/executions`,
      );
      setData({
        executions: res.executions || [],
        sessions: res.sessions || [],
      });
    } catch (e) {
      onError(e);
    }
  }, [api, path, onError]);
  usePolling(load, 5000);
  const send = (route: string, method: string) =>
    perform(route, async () => {
      await api(`${path}/${route}`, { method });
      await load();
    });
  if (!data) return <p style={styles.muted}>Loading runs...</p>;
  return (
    <>
      {data.sessions.length > 0 && (
        <div style={styles.card}>
          <h3 style={styles.sectionTitle}>Open shell sessions</h3>
          {data.sessions.map((session) => (
            <div key={session.session_key} style={styles.line}>
              <span style={styles.grow}>
                {session.session_key}{" "}
                <span style={styles.muted}>
                  {session.active ? "running a command" : "idle"}
                </span>
              </span>
              <button
                type="button"
                style={styles.button}
                disabled={session.active}
                onClick={() =>
                  send(
                    `sessions/${encodeURIComponent(session.session_key)}`,
                    "DELETE",
                  )
                }
              >
                Close session
              </button>
            </div>
          ))}
        </div>
      )}
      {data.executions.length === 0 ? (
        <p style={styles.muted}>No commands have been run in this container.</p>
      ) : (
        <ul style={styles.list} aria-label="Runs">
          {data.executions.map((e) => (
            <li key={e.id} style={styles.runRow}>
              <button
                type="button"
                style={styles.runMain}
                aria-expanded={open === e.id}
                onClick={() => setOpen(open === e.id ? "" : e.id)}
              >
                <span style={styles.runCommand}>{commandLabel(e.argv)}</span>
                <span style={styles.runMeta}>
                  <State {...runState(e)} />
                  {e.exit_code !== undefined && (
                    <span>exit code {e.exit_code}</span>
                  )}
                  <span>{fmtDate(e.started_at || e.created_at)}</span>
                  <span>
                    {fmtDuration(
                      e.started_at || e.created_at,
                      runActive(e) ? new Date().toISOString() : e.finished_at,
                    )}
                  </span>
                  {e.session_key && <span>session {e.session_key}</span>}
                </span>
              </button>
              {open === e.id && (
                <div className="containers-run" style={styles.runBody}>
                  {e.error && <Notice tone="bad" text={e.error} />}
                  <RunOutput api={api} path={path} run={e} />
                  <div style={styles.toolbar}>
                    <span style={styles.muted}>{e.id}</span>
                    {runActive(e) && (
                      <button
                        type="button"
                        style={styles.dangerText}
                        disabled={e.status === "cancelling"}
                        onClick={() =>
                          send(
                            `executions/${encodeURIComponent(e.id)}/cancel`,
                            "POST",
                          )
                        }
                      >
                        Cancel run
                      </button>
                    )}
                  </div>
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
      {data.executions.length >= 100 && (
        <p style={styles.muted}>Showing the latest 100 runs.</p>
      )}
    </>
  );
}

function RunOutput({
  api,
  path,
  run,
}: {
  api: Api;
  path: string;
  run: Execution;
}) {
  const [data, setData] = useState<{
    output: string;
    output_truncated: boolean;
  } | null>(null);
  const [problem, setProblem] = useState("");
  const load = useCallback(async () => {
    try {
      setData(await api(`${path}/executions/${encodeURIComponent(run.id)}`));
      setProblem("");
    } catch (e) {
      if ((e as Error).name !== "AbortError") setProblem((e as Error).message);
    }
  }, [api, path, run.id]);
  const active = runActive(run);
  // Load once more when the run ends, to pick up its last lines.
  useEffect(() => {
    if (!active) load();
  }, [active, load]);
  usePolling(load, 5000, active);
  if (problem) return <Notice tone="bad" text={problem} />;
  const expired = !data?.output && !!run.output_bytes && !active;
  return (
    <>
      {data?.output_truncated && data.output && (
        <p style={styles.muted}>Only the end of the output was kept.</p>
      )}
      <pre tabIndex={0} aria-label="Run output" style={styles.logs}>
        {!data
          ? "Loading output..."
          : data.output
            ? cleanLog(data.output)
            : expired
              ? "The output has expired"
              : active
                ? "No output yet"
                : "No output"}
      </pre>
    </>
  );
}

function Volumes({
  api,
  workload: w,
  onError,
}: {
  api: Api;
  workload: Workload;
  onError: (e: unknown) => void;
}) {
  const [sizes, setSizes] = useState<Record<string, number>>({});
  const [measuring, setMeasuring] = useState(false);
  if (!w.volumes?.length)
    return (
      <p style={styles.muted}>
        No volumes. Files written in this container are lost when it is
        destroyed.
      </p>
    );
  const measure = async () => {
    setMeasuring(true);
    try {
      const usage = await api<{
        metrics?: Array<{
          quantity: number;
          dimensions?: Record<string, string>;
        }>;
      }>(`/workloads/${encodeURIComponent(w.id)}/usage`);
      setSizes(
        Object.fromEntries(
          (usage.metrics || [])
            .filter((m) => m.dimensions?.volume)
            .map((m) => [m.dimensions!.volume, m.quantity]),
        ),
      );
    } catch (e) {
      onError(e);
    } finally {
      setMeasuring(false);
    }
  };
  return (
    <div style={styles.card}>
      {w.volumes.map((v) => (
        <div key={v.name} style={styles.line}>
          <div style={styles.grow}>
            <strong>{v.name}</strong>
            <div style={styles.mono}>{v.mount_path}</div>
            <div style={styles.muted}>{v.docker_volume_name}</div>
          </div>
          {v.name in sizes && <span>{fmtBytes(sizes[v.name])}</span>}
        </div>
      ))}
      <button
        type="button"
        style={styles.button}
        disabled={measuring}
        onClick={measure}
      >
        {measuring ? "Measuring..." : "Measure size"}
      </button>
    </div>
  );
}

function DestroyDialog({
  pending,
  busy,
  onDeleteVolumes,
  onCancel,
  onConfirm,
}: {
  pending: { workload: Workload; deleteVolumes: boolean; retained: boolean };
  busy: boolean;
  onDeleteVolumes: (value: boolean) => void;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const { workload: w, deleteVolumes, retained } = pending;
  const names = (w.volumes || []).map((v) => v.name).join(", ");
  const ref = useRef<HTMLDivElement>(null);
  const cancel = useRef(onCancel);
  cancel.current = busy ? () => {} : onCancel;
  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null;
    const nodes = () =>
      Array.from(
        ref.current?.querySelectorAll<HTMLElement>(
          "button:not(:disabled), input:not(:disabled)",
        ) || [],
      );
    nodes()[0]?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") cancel.current();
      if (e.key !== "Tab") return;
      const all = nodes();
      const i = all.indexOf(document.activeElement as HTMLElement);
      e.preventDefault();
      all[(i + (e.shiftKey ? -1 : 1) + all.length) % all.length]?.focus();
    };
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("keydown", onKey);
      previous?.focus();
    };
  }, []);
  return (
    <div style={styles.backdrop} onClick={() => cancel.current()}>
      <div
        ref={ref}
        role="alertdialog"
        aria-modal="true"
        aria-label={retained ? `Delete data of ${w.name}` : `Destroy ${w.name}`}
        style={styles.dialog}
        onClick={(e) => e.stopPropagation()}
      >
        <h2 style={styles.detailsName}>
          {retained ? `Delete the data of ${w.name}?` : `Destroy ${w.name}?`}
        </h2>
        {!retained && (
          <p style={styles.dialogText}>
            The container is stopped and removed, with every file that is not in
            a volume.
            {w.owner_app_name
              ? ` The ${w.owner_app_name} app created it and may stop working.`
              : ""}
          </p>
        )}
        {!retained && names && (
          <label style={styles.checkboxLabel}>
            <input
              type="checkbox"
              checked={deleteVolumes}
              disabled={busy}
              onChange={(e) => onDeleteVolumes(e.target.checked)}
            />
            Also delete its volumes
          </label>
        )}
        {names && (
          <p
            style={{
              ...styles.dialogText,
              ...(deleteVolumes ? { color: COLORS.bad } : {}),
            }}
          >
            {deleteVolumes
              ? `This permanently deletes all data in: ${names}. It cannot be undone.`
              : `The data in ${names} is kept, and can be reused later.`}
          </p>
        )}
        <div style={{ ...styles.actions, justifyContent: "flex-end" }}>
          <button
            type="button"
            style={styles.button}
            disabled={busy}
            onClick={onCancel}
          >
            Cancel
          </button>
          <button
            type="button"
            style={styles.dangerButton}
            disabled={busy}
            onClick={onConfirm}
          >
            {busy
              ? "Working..."
              : retained
                ? "Delete data permanently"
                : deleteVolumes
                  ? "Destroy and delete data"
                  : "Destroy container"}
          </button>
        </div>
      </div>
    </div>
  );
}

function Field({
  label,
  hint,
  children,
}: {
  label: string;
  hint?: string;
  children: ReactNode;
}) {
  return (
    <label style={styles.fieldLabel}>
      {label}
      {children}
      {hint && <span style={styles.muted}>{hint}</span>}
    </label>
  );
}

function NewContainer({
  form,
  setForm,
  hosts,
  blueprints,
  busy,
  onRun,
  onCancel,
}: {
  form: FormState;
  setForm: (update: (form: FormState) => FormState) => void;
  hosts: HostOption[];
  blueprints: Blueprint[];
  busy: boolean;
  onRun: () => void;
  onCancel: () => void;
}) {
  const patch = (values: Partial<FormState>) =>
    setForm((f) => ({ ...f, ...values }));
  const text = (key: keyof FormState) => ({
    style: styles.input,
    value: form[key] as string,
    onChange: (e: { target: { value: string } }) =>
      patch({ [key]: e.target.value }),
  });
  const updateFile = (index: number, values: Partial<FileDraft>) =>
    setForm((f) => ({
      ...f,
      files: f.files.map((file, i) =>
        i === index ? { ...file, ...values } : file,
      ),
    }));
  // Values set by a template or a retained volume must be visible.
  const [advanced, setAdvanced] = useState(!!form.volumes);
  const applyBlueprint = (b: Blueprint) => {
    const spec = b.spec || {};
    const port = spec.ports?.[0];
    setForm((f) => ({
      ...f,
      blueprintSlug: b.slug,
      image: spec.image || f.image,
      containerPort: port?.container_port ? String(port.container_port) : "",
      hostPort: port?.host_port ? String(port.host_port) : "",
      healthPath: spec.health_path || "",
      memoryMB: String(spec.resources?.memory_mb ?? 0),
      cpu: String(spec.resources?.cpu ?? 0),
      name: autoName(spec.image || f.image),
    }));
  };
  const hostListed =
    !form.hostId || hosts.some((h) => String(h.id) === form.hostId);
  return (
    <form
      style={styles.form}
      onSubmit={(e) => {
        e.preventDefault();
        onRun();
      }}
    >
      <h2 style={styles.detailsName}>New container</h2>
      <fieldset style={styles.templates}>
        <legend style={styles.legend}>Start from an example (optional)</legend>
        {TEST_IMAGES.map((preset) => (
          <button
            key={preset.slug}
            type="button"
            style={styles.button}
            onClick={() =>
              patch({
                name: autoName(preset.image),
                image: preset.image,
                blueprintSlug: "",
                containerPort: preset.containerPort,
                hostPort: "",
                healthPath: preset.healthPath,
                memoryMB: preset.memoryMB,
                cpu: preset.cpu,
              })
            }
          >
            {preset.label}
          </button>
        ))}
        {blueprints
          .filter((b) => b.slug !== "custom-image")
          .map((b) => (
            <button
              key={b.slug}
              type="button"
              title={b.description}
              aria-pressed={form.blueprintSlug === b.slug}
              style={styles.button}
              onClick={() => applyBlueprint(b)}
            >
              {b.name}
            </button>
          ))}
      </fieldset>
      <Field label="Image">
        <input
          {...text("image")}
          required={!form.blueprintSlug}
          placeholder="nginx:alpine"
        />
      </Field>
      <div className="containers-cols" style={styles.cols}>
        <Field label="Name">
          <input {...text("name")} />
        </Field>
        <Field label="Host">
          <select {...text("hostId")}>
            {!form.hostId && <option value="">Default host</option>}
            {!hostListed && (
              <option value={form.hostId}>Host {form.hostId}</option>
            )}
            {hosts.map((host) => (
              <option key={host.id} value={String(host.id)}>
                {host.label || host.name}
                {host.status && !["ready", "unknown"].includes(host.status)
                  ? ` (${host.status})`
                  : ""}
              </option>
            ))}
          </select>
        </Field>
        <Field
          label="Port in the container"
          hint="Leave empty to publish nothing."
        >
          <input {...text("containerPort")} inputMode="numeric" />
        </Field>
        <Field label="Port on the host" hint="Leave empty to pick a free one.">
          <input {...text("hostPort")} inputMode="numeric" />
        </Field>
      </div>
      <Field label="Environment" hint="One per line, as NAME=value.">
        <textarea
          {...text("environment")}
          style={styles.textarea}
          placeholder="PORT=8080"
        />
      </Field>
      <details
        open={advanced}
        onToggle={(e) => setAdvanced(e.currentTarget.open)}
      >
        <summary style={styles.summary}>
          Health check, limits, volumes and files
        </summary>
        <div style={{ ...styles.stack, marginTop: 12 }}>
          <div className="containers-cols" style={styles.cols}>
            <Field label="Health check path" hint="Leave empty for no check.">
              <input {...text("healthPath")} placeholder="/" />
            </Field>
            <Field label="Download the image">
              <select {...text("pullPolicy")}>
                <option value="missing">When missing</option>
                <option value="always">Always</option>
                <option value="never">Never</option>
              </select>
            </Field>
            <Field label="Memory (MB)" hint="0 means no limit.">
              <input {...text("memoryMB")} inputMode="numeric" />
            </Field>
            <Field label="CPUs" hint="0 means no limit.">
              <input {...text("cpu")} inputMode="decimal" />
            </Field>
          </div>
          <Field
            label="Volumes"
            hint="One per line, as name:/path. Data in volumes survives restarts."
          >
            <textarea
              {...text("volumes")}
              style={styles.textarea}
              placeholder="data:/data"
            />
          </Field>
          {form.files.map((file, index) => (
            <div key={index} style={styles.card}>
              <div className="containers-cols" style={styles.cols}>
                <Field label="File path">
                  <input
                    style={styles.input}
                    placeholder="/data/config.yaml"
                    value={file.path}
                    onChange={(e) =>
                      updateFile(index, { path: e.target.value })
                    }
                  />
                </Field>
                <Field label="Mode">
                  <input
                    style={styles.input}
                    value={file.mode}
                    onChange={(e) =>
                      updateFile(index, { mode: e.target.value })
                    }
                  />
                </Field>
              </div>
              <Field label="Content">
                <textarea
                  style={styles.textarea}
                  value={file.content}
                  onChange={(e) =>
                    updateFile(index, { content: e.target.value })
                  }
                />
              </Field>
              <div style={styles.toolbar}>
                <label style={styles.checkboxLabel}>
                  <input
                    type="checkbox"
                    checked={file.secret}
                    onChange={(e) =>
                      updateFile(index, { secret: e.target.checked })
                    }
                  />
                  Secret
                </label>
                <button
                  type="button"
                  style={styles.button}
                  onClick={() =>
                    setForm((f) => ({
                      ...f,
                      files: f.files.filter((_, i) => i !== index),
                    }))
                  }
                >
                  Remove file
                </button>
              </div>
            </div>
          ))}
          <div>
            <button
              type="button"
              style={styles.button}
              onClick={() =>
                setForm((f) => ({
                  ...f,
                  files: [
                    ...f.files,
                    { path: "", content: "", mode: "0600", secret: false },
                  ],
                }))
              }
            >
              Add file
            </button>
          </div>
        </div>
      </details>
      <div style={styles.actions}>
        <button
          type="submit"
          style={styles.primaryButton}
          disabled={busy || (!form.image.trim() && !form.blueprintSlug)}
        >
          {busy ? "Starting..." : "Run container"}
        </button>
        <button type="button" style={styles.button} onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}

const responsiveCSS = `
.containers-panel button:disabled { cursor: not-allowed !important; opacity: .45; }
.containers-panel :focus-visible { outline: 2px solid var(--accent, #38bdf8) !important; outline-offset: 2px; }
.containers-row-actions { min-width: 118px; justify-content: flex-end; }
.containers-row-actions:empty { display: block; }
.containers-panel [role="tabpanel"] > .containers-notice, .containers-panel section > .containers-notice, .containers-run .containers-notice { margin: 0 !important; }
.containers-row:hover { background: var(--bg-hover, rgba(127,127,127,.08)); }
@media (max-width: 720px) {
  .containers-header { padding: 14px 16px !important; }
  .containers-main { padding: 12px !important; }
  .containers-notice { margin: 12px 12px 0 !important; }
  .containers-row-actions { min-width: 0; }
  .containers-panel button, .containers-panel a { min-height: 36px; box-sizing: border-box; }
  .containers-row { flex-wrap: wrap; }
  .containers-row-main { grid-template-columns: minmax(0, 1fr) !important; gap: 4px !important; }
  .containers-details-top { flex-direction: column; }
  .containers-line { flex-wrap: wrap; }
  .containers-facts, .containers-cols { grid-template-columns: minmax(0, 1fr) !important; }
}
`;

const border = "1px solid var(--border, #2a2a2d)";
const mono = "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace";
const muted = "var(--text-muted, #a1a1aa)";
const button: CSSProperties = {
  display: "inline-flex",
  alignItems: "center",
  justifyContent: "center",
  border,
  borderRadius: 6,
  background: "transparent",
  color: "var(--text, #e5e7eb)",
  padding: "6px 10px",
  fontSize: 12,
  fontFamily: "inherit",
  cursor: "pointer",
  whiteSpace: "nowrap",
};
const input: CSSProperties = {
  width: "100%",
  boxSizing: "border-box",
  border,
  borderRadius: 6,
  background: "var(--bg-input, #17171a)",
  color: "var(--text, #e5e7eb)",
  padding: "8px 10px",
  fontSize: 13,
};

const styles = {
  root: {
    height: "100%",
    minHeight: 0,
    display: "flex",
    flexDirection: "column",
    color: "var(--text, #e5e7eb)",
    background: "var(--bg, #0b0b0c)",
    fontSize: 13,
  },
  header: {
    flexShrink: 0,
    display: "flex",
    alignItems: "center",
    justifyContent: "space-between",
    flexWrap: "wrap",
    gap: 12,
    padding: "16px 20px",
    borderBottom: border,
  },
  title: { margin: 0, fontSize: 18, fontWeight: 650 },
  subtitle: { marginTop: 4, fontSize: 12, color: muted },
  main: {
    flex: 1,
    minHeight: 0,
    overflow: "auto",
    padding: 20,
    display: "flex",
    flexDirection: "column",
    gap: 16,
  },
  stack: { display: "flex", flexDirection: "column", gap: 12, minWidth: 0 },
  grow: { flex: 1, minWidth: 0, overflowWrap: "anywhere" },
  sectionTitle: { margin: 0, fontSize: 14, fontWeight: 650 },
  muted: { margin: 0, fontSize: 12, color: muted, lineHeight: 1.45 },
  notice: {
    flexShrink: 0,
    display: "flex",
    alignItems: "flex-start",
    gap: 12,
    margin: "12px 20px 0",
    padding: "10px 12px",
    border,
    borderRadius: 6,
    background: "var(--bg-card, #111114)",
    lineHeight: 1.45,
  },
  summary: { cursor: "pointer", fontSize: 12, color: muted, padding: "4px 0" },
  detailText: {
    margin: "4px 0 0",
    maxHeight: 160,
    overflow: "auto",
    whiteSpace: "pre-wrap",
    overflowWrap: "anywhere",
    fontFamily: mono,
    fontSize: 11,
    color: muted,
  },
  empty: {
    alignItems: "center",
    padding: 32,
    color: muted,
    textAlign: "center",
  },
  list: {
    flexShrink: 0,
    listStyle: "none",
    margin: 0,
    padding: 0,
    border,
    borderRadius: 8,
    background: "var(--bg-card, #111114)",
    overflow: "hidden",
  },
  row: {
    display: "flex",
    alignItems: "center",
    gap: 12,
    padding: "8px 12px",
    borderBottom: border,
  },
  rowMain: {
    flex: 1,
    minWidth: 0,
    display: "grid",
    gridTemplateColumns: "150px minmax(0, 1fr) minmax(0, 220px)",
    alignItems: "center",
    gap: 12,
    border: 0,
    padding: "2px 0",
    background: "transparent",
    color: "inherit",
    font: "inherit",
    textAlign: "left",
    cursor: "pointer",
  },
  rowText: { display: "flex", flexDirection: "column", gap: 2, minWidth: 0 },
  rowError: { fontSize: 12, color: muted },
  workloadName: { fontSize: 14, fontWeight: 650, overflowWrap: "anywhere" },
  mono: {
    fontFamily: mono,
    fontSize: 12,
    color: muted,
    overflowWrap: "anywhere",
  },
  state: {
    display: "inline-flex",
    alignItems: "center",
    gap: 6,
    fontSize: 12,
    fontWeight: 600,
    whiteSpace: "nowrap",
  },
  actions: {
    display: "flex",
    alignItems: "center",
    flexWrap: "wrap",
    gap: 8,
  },
  toolbar: { display: "flex", alignItems: "center", flexWrap: "wrap", gap: 8 },
  nameLine: {
    display: "flex",
    alignItems: "center",
    flexWrap: "wrap",
    gap: 12,
  },
  detailsTop: {
    display: "flex",
    alignItems: "flex-start",
    justifyContent: "space-between",
    gap: 12,
  },
  detailsName: {
    margin: 0,
    fontSize: 16,
    fontWeight: 650,
    overflowWrap: "anywhere",
  },
  tabs: { display: "flex", gap: 4, borderBottom: border, overflowX: "auto" },
  tab: {
    border: 0,
    borderBottom: "2px solid transparent",
    background: "transparent",
    color: muted,
    padding: "8px 12px",
    fontSize: 13,
    fontFamily: "inherit",
    cursor: "pointer",
  },
  tabOn: {
    borderBottom: "2px solid var(--accent, #38bdf8)",
    color: "var(--text, #e5e7eb)",
  },
  facts: {
    margin: 0,
    display: "grid",
    gridTemplateColumns: "repeat(2, minmax(0, 1fr))",
    columnGap: 24,
  },
  fact: {
    display: "flex",
    gap: 12,
    padding: "8px 0",
    borderBottom: border,
    minWidth: 0,
  },
  factLabel: { width: 110, flexShrink: 0, color: muted },
  factValue: { margin: 0, minWidth: 0, overflowWrap: "anywhere" },
  search: { flex: "1 1 160px", width: "auto", maxWidth: 320 },
  logs: {
    margin: 0,
    padding: 12,
    minHeight: 80,
    maxHeight: "60vh",
    overflow: "auto",
    border,
    borderRadius: 8,
    background: "var(--bg-card, #111114)",
    whiteSpace: "pre-wrap",
    overflowWrap: "anywhere",
    fontFamily: mono,
    fontSize: 12,
    lineHeight: 1.5,
  },
  runRow: { borderBottom: border },
  runMain: {
    width: "100%",
    display: "flex",
    flexDirection: "column",
    gap: 4,
    border: 0,
    padding: "10px 12px",
    background: "transparent",
    color: "inherit",
    font: "inherit",
    textAlign: "left",
    cursor: "pointer",
  },
  runCommand: {
    fontFamily: mono,
    fontSize: 12,
    maxHeight: 54,
    overflow: "hidden",
    overflowWrap: "anywhere",
  },
  runMeta: {
    display: "flex",
    flexWrap: "wrap",
    gap: 12,
    fontSize: 12,
    color: muted,
  },
  runBody: {
    display: "flex",
    flexDirection: "column",
    gap: 8,
    padding: "0 12px 12px",
  },
  line: {
    display: "flex",
    alignItems: "center",
    gap: 12,
    padding: "8px 0",
    borderTop: border,
  },
  card: {
    flexShrink: 0,
    display: "flex",
    flexDirection: "column",
    alignItems: "stretch",
    gap: 10,
    border,
    borderRadius: 8,
    background: "var(--bg-card, #111114)",
    padding: 14,
  },
  form: {
    width: "100%",
    maxWidth: 720,
    display: "flex",
    flexDirection: "column",
    gap: 14,
  },
  templates: {
    margin: 0,
    padding: 0,
    border: 0,
    minWidth: 0,
    display: "flex",
    flexWrap: "wrap",
    gap: 8,
  },
  legend: { padding: "0 0 6px", fontSize: 12, color: muted },
  cols: {
    display: "grid",
    gridTemplateColumns: "repeat(2, minmax(0, 1fr))",
    gap: 12,
    alignItems: "start",
  },
  fieldLabel: {
    display: "flex",
    flexDirection: "column",
    gap: 5,
    minWidth: 0,
    fontSize: 12,
  },
  input,
  textarea: {
    ...input,
    minHeight: 72,
    resize: "vertical",
    fontSize: 12,
    fontFamily: mono,
  },
  checkboxLabel: { display: "inline-flex", alignItems: "center", gap: 7 },
  button,
  primaryButton: {
    ...button,
    borderColor: "var(--accent, #38bdf8)",
    background: "var(--accent, #38bdf8)",
    color: "var(--bg, #0b0b0c)",
    fontWeight: 650,
  },
  primaryLink: {
    ...button,
    borderColor: "var(--accent, #38bdf8)",
    color: "var(--accent, #38bdf8)",
    textDecoration: "none",
  },
  dangerText: { ...button, color: "var(--error, #ef4444)" },
  dangerButton: {
    ...button,
    borderColor: "var(--error, #ef4444)",
    background: "var(--error, #ef4444)",
    color: "white",
    fontWeight: 650,
  },
  backdrop: {
    position: "fixed",
    inset: 0,
    background: "rgba(0,0,0,.62)",
    display: "flex",
    alignItems: "center",
    justifyContent: "center",
    padding: 16,
    zIndex: 80,
  },
  dialog: {
    width: "min(100%, 440px)",
    maxHeight: "100%",
    overflow: "auto",
    boxSizing: "border-box",
    display: "flex",
    flexDirection: "column",
    gap: 14,
    border,
    borderRadius: 8,
    background: "var(--bg-card, #111114)",
    padding: 18,
  },
  dialogText: { margin: 0, lineHeight: 1.5 },
} satisfies Record<string, CSSProperties>;
