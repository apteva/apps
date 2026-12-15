// Start our own disposable server because the CLI's default remote-only
// supervisor cannot deploy apps requested at runtime via apps_install.
import { mkdtempSync, mkdirSync, rmSync, cpSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { randomUUID } from "node:crypto";
import { YAML } from "bun";
const kind = Bun.argv[2];
if (!["capability", "autonomy", "recovery", "recovery-off"].includes(kind)) throw Error("Choose capability, autonomy, recovery or recovery-off");
const timing = Bun.argv.slice(3);
if (
  timing.length &&
  (kind !== "autonomy" ||
    timing.length !== 2 ||
    timing[0] !== "--speed" ||
    !Number.isFinite(Number(timing[1])) ||
    Number(timing[1]) <= 1)
)
  throw Error("Use autonomy --speed <number greater than one>");
const root = resolve(import.meta.dir, "../..");
const {
  OPENAI_CODEX_ACCESS_TOKEN: access_token,
  OPENAI_CODEX_ACCOUNT_ID: account_id,
  APTEVA_SERVER_BIN,
  APTEVA_CORE_BIN,
} = process.env;
if (!access_token || !APTEVA_SERVER_BIN || !APTEVA_CORE_BIN)
  throw Error("Set OPENAI_CODEX_ACCESS_TOKEN, APTEVA_SERVER_BIN and APTEVA_CORE_BIN");
const out = process.env.MISSIONS_RESULTS
  ? resolve(process.env.MISSIONS_RESULTS)
  : mkdtempSync(join(tmpdir(), "mission-results-"));
if (process.env.MISSIONS_RESULTS) mkdirSync(out, { mode: 0o700 });
const temp = mkdtempSync(join(tmpdir(), "mission-ops-"));
console.error("Private test results", out);
const env: Record<string, string> = { GOWORK: "off", COPYFILE_DISABLE: "1" };
for (const k of ["PATH", "HOME", "TMPDIR", "GOTOOLCHAIN", "GOCACHE", "GOPATH", "LANG", "USER"])
  if (process.env[k]) env[k] = process.env[k]!;
function run(cmd: string[], cwd: string) {
  const p = Bun.spawnSync(cmd, { cwd, env, stdout: "inherit", stderr: "inherit" });
  if (!p.success) throw Error("Failed " + cmd[0]);
}
const files = new Map<string, Response>();
const market = Bun.serve({
  hostname: "127.0.0.1",
  port: 0,
  fetch(req) {
    const path = new URL(req.url).pathname;
    return files.get(path)?.clone() || new Response(null, { status: 404 });
  },
});
const registry = market.url.origin;
type LocalManifest = {
  name: string;
  version: string;
  display_name: string;
  description: string;
  runtime: {
    source: { entry: string };
    resources?: { cpu_limit?: string; memory_limit?: string };
    artifacts?: Record<string, { url: string; sha256: string }>;
  };
  provides: { skills?: { body_file?: string }[] };
};
function pack(dir: string) {
  const manifest = YAML.parse(readFileSync(join(dir, "apteva.yaml"), "utf8")) as LocalManifest;
  const { name, version, display_name, description } = manifest;
  const dest = join(temp, name);
  const pkg = join(dest, "src", manifest.runtime.source.entry);
  mkdirSync(pkg, { recursive: true });
  for (const entry of ["apteva.yaml", "ui", "skills", "migrations"]) {
    const src = join(dir, entry);
    if (existsSync(src)) cpSync(src, join(pkg, entry), { recursive: true });
  }
  // This host's local supervisor rejects the old container CPU/memory limit
  // fields. Adapt only our disposable copy, including the embedded manifest.
  if (manifest.runtime.resources?.cpu_limit || manifest.runtime.resources?.memory_limit) {
    delete manifest.runtime.resources.cpu_limit;
    delete manifest.runtime.resources.memory_limit;
    const build = join(dest, "build");
    cpSync(dir, build, { recursive: true, filter: (path) => !path.includes("/node_modules") });
    for (const dst of [build, pkg]) writeFileSync(join(dst, "apteva.yaml"), JSON.stringify(manifest));
    dir = build;
  }
  run(["go", "build", "-mod=readonly", "-ldflags=-s -w", "-o", join(dest, "bin"), "."], dir);
  run(["tar", "-czf", "package.tgz", "bin", "src"], dest);
  const bytes = readFileSync(join(dest, "package.tgz"));
  const platform = process.platform + "-" + (process.arch === "x64" ? "amd64" : process.arch);
  manifest.runtime.artifacts = {
    [platform]: {
      url: registry + "/" + name + ".tgz",
      sha256: new Bun.CryptoHasher("sha256").update(bytes).digest("hex"),
    },
  };
  files.set("/" + name + ".tgz", new Response(bytes));
  files.set(
    "/" + name + "/apteva.yaml",
    new Response(JSON.stringify(manifest), { headers: { "Content-Type": "application/yaml" } }),
  );
  for (const skill of manifest.provides.skills || []) {
    if (skill.body_file)
      files.set("/" + name + "/" + skill.body_file, new Response(Bun.file(join(pkg, skill.body_file))));
  }
  return {
    name,
    display_name,
    description,
    version,
    author: "Local test",
    manifest_url: registry + "/" + name + "/apteva.yaml",
  };
}
let server: ReturnType<typeof Bun.spawn> | undefined, cli: ReturnType<typeof Bun.spawn> | undefined;
for (const sig of ["SIGINT", "SIGTERM"] as const)
  process.on(sig, () => {
    if (cli) cli.kill("SIGINT");
    else server?.kill();
  });
try {
  const apps = kind.startsWith("recovery") ? [] : [pack(resolve(root, "../processes"))];
  if (kind === "autonomy") apps.push(pack(join(import.meta.dir, "pressroom")));
  files.set("/registry.json", Response.json({ schema: "apteva-app-registry/v1", apps }));
  const socket = Bun.listen({ hostname: "127.0.0.1", port: 0, socket: { data() {} } });
  const addr = "127.0.0.1:" + socket.port;
  const port = socket.port;
  socket.stop(true);
  const base = "http://" + addr;
  server = Bun.spawn([APTEVA_SERVER_BIN], {
    cwd: temp,
    env: {
      ...env,
      APTEVA_APP_REGISTRY_URL: registry + "/registry.json",
      APTEVA_HOME: temp,
      APTEVA_APPS_CACHE: join(temp, "cache"),
      APTEVA_BIND: "127.0.0.1",
      CORE_CMD: APTEVA_CORE_BIN,
      PORT: String(port),
      DB_PATH: join(temp, "apteva.db"),
      DATA_DIR: temp,
      APTEVA_REGISTRATION: "open",
      NO_TUI: "1",
      NO_CONSOLE: "1",
      QUIET: "1",
    },
    stdout: Bun.file(join(out, "server.log")),
    stderr: Bun.file(join(out, "server-errors.log")),
  });
  for (let i = 0; i < 80; i++) {
    if (server.exitCode !== null) throw Error("test server stopped");
    if (
      await fetch(base + "/health")
        .then((r) => r.ok)
        .catch(() => false)
    )
      break;
    await Bun.sleep(250);
  }
  let cookie = "",
    key = "";
  async function post(path: string, body: unknown) {
    const r = await fetch(base + "/api/" + path, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        ...(key ? { Authorization: "Bearer " + key } : { Cookie: cookie }),
      },
      body: JSON.stringify(body),
    });
    if (!r.ok) throw Error(path + " returned " + r.status);
    if (path === "auth/login")
      cookie = r.headers
        .getSetCookie()
        .map((s) => s.split(";")[0])
        .join("; ");
    return r;
  }
  const login = { email: randomUUID() + "@apteva.test", password: randomUUID() };
  await post("auth/register", login);
  await post("auth/login", login);
  key = (await (await post("auth/keys", { name: "scenario" })).json()).key;
  const project = (await (await post("projects", { name: "Operations lab" })).json()).id;
  if (!project || !key) throw Error("Missing isolated project");
  await post("connections", {
    source: "local",
    app_slug: "openai-codex",
    name: "Tier 3 Codex",
    auth_type: "bearer",
    credentials: { access_token, account_id },
    project_id: project,
    created_via: "app_install",
    auto_mcp: false,
  });
  cli = Bun.spawn(
    [
      process.env.APTEVA_TEST_CLI || "apteva",
      "test",
      ...(timing.length ? ["--time", "accelerated", ...timing] : []),
      "--server",
      addr,
      "--project-id",
      project,
      "--provider",
      "openai-codex",
      "--model",
      "gpt-6.2-sol",
      "--artifacts-dir",
      join(out, "artifacts"),
      "--json",
      join(import.meta.dir, kind + ".yaml"),
    ],
    {
      cwd: root,
      env: { ...env, APTEVA_TEST_SERVER_API_KEY: key, MISSIONS_LAB: project, MISSIONS_LOG: join(out, "events.log") },
      stdout: Bun.file(join(out, "result.json")),
      stderr: "inherit",
    },
  );
  process.exitCode = await cli.exited;
} finally {
  server?.kill();
  if (server) {
    await Promise.race([server.exited, Bun.sleep(10000)]);
    if (server.exitCode === null) server.kill("SIGKILL");
    await server.exited;
  }
  market.stop(true);
  rmSync(temp, { recursive: true, force: true });
}
