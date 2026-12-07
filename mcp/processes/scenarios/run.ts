import { WORKER_CLEANUP, observeWorkerCleanup, verifyWorkerCleanup } from "./worker-cleanup";
import { COMPACT_HANDOFFS, verifyCompactHandoffs } from "./compact-handoffs";
import { PROCESS_PATCH, verifyProcessPatch } from "./process-patch";
import { RUN_MEMORY, verifyRunMemory } from "./run-memory";
import { RUN_RATINGS, verifyRunRatings } from "./run-ratings";
import { PINNED_MODEL, PINNED_PROVIDER, WORKER_PROVIDER, verifyWorkerProvider } from "./worker-provider";
import { STEP_BY_STEP, controlStepByStep, verifyControlEvidence } from "./step-by-step";
/** Real Codex/Terra scenarios with independent checks of the sidecar's saved state. */
import { AI_PARALLEL, PARALLEL_APPROVAL, verifyAIParallel } from "./ai-parallel-steps";
import { MCP_RESPONSE_RECOVERY, verifyMCPResponseRecovery } from "./mcp-response-recovery";
import { EXECUTOR_CONTINUITY, CONTINUITY_APPROVAL, verifyExecutorContinuity } from "./executor-continuity";
import { resolve, basename } from "node:path";
import { mkdir, mkdtemp, readdir, cp } from "node:fs/promises";
import { openPostRunDatabase } from "./evidence-db";
import YAML from "yaml";
import { startBrowserFixture, verifyBrowserContinuity } from "./browser-fixture";
let browserFixture: ReturnType<typeof startBrowserFixture> | undefined;
process.on("exit", () => browserFixture?.stop());
import {
  check,
  verifyHistory,
  verifyDiscoveredTrigger,
  verifyMultiAgentTrajectory,
  verifyStepWorkers,
  verifySequentialWorker,
  verifyOperatorConfirmation,
  OPERATOR_CONFIRMATION,
} from "./verify-outcomes";
import { confirmWhenWaiting, type ConfirmationReport } from "./operator-confirm";
// Cleanup deletes a stopped worker's run-worker row; its cleanup row stays, so a
// finished run's workers are the union of both tables.
function runWorkers(db: any, runId: string | undefined): any[] {
  return db.query(`SELECT run_id,agent_id,thread_id FROM process_run_workers WHERE run_id=?1
 UNION SELECT run_id,agent_id,thread_id FROM process_worker_cleanup WHERE run_id=?1`).all(runId ?? "");
}
const OPERATOR_SCENARIO = "processes-operator-confirmation";
// Provider is selectable so the suite can run on a connection-backed provider
// (opencode-go) as well as the Codex default. Each provider has its own large
// model, so the model default follows the provider rather than the other way round.
const DEFAULT_MODELS: Record<string, string> = {
  "openai-codex": "gpt-5.6-terra",
  "opencode-go": "kimi-k3",
};
const PROVIDER = process.env.APTEVA_TEST_PROVIDER || "openai-codex";
// Token budgets were calibrated on Codex. Other providers report every turn's
// full prompt (no cache discount in the count) and use larger tool manifests,
// so their reported totals run about twice as high for the same work.
const TOKEN_SCALE = Number(
  process.env.APTEVA_TEST_TOKEN_SCALE || (PROVIDER === "openai-codex" ? 1 : 2),
);
const MODEL = process.env.APTEVA_TEST_MODEL || DEFAULT_MODELS[PROVIDER] || "";
check(
  MODEL !== "",
  `No default model for provider ${PROVIDER}; set APTEVA_TEST_MODEL`,
);
const appDir = resolve(import.meta.dir, "..");
const outputRoot = resolve(
  process.env.APTEVA_TEST_ARTIFACTS_DIR || "/tmp/processes-tier3",
);
await mkdir(outputRoot, { recursive: true });
// APTEVA_TEST_VERIFY_DIR=<report dir> skips the live run and repeats only the
// saved-state checks against that report's results, databases and evidence files.
const VERIFY_DIR = process.env.APTEVA_TEST_VERIFY_DIR;
const outputDir = VERIFY_DIR ? resolve(VERIFY_DIR) : await mkdtemp(resolve(outputRoot, "run-"));
const scenarioDir = resolve(outputDir, "scenarios");
if (!VERIFY_DIR) await mkdir(scenarioDir);
// The default run is the core suite (top-level YAMLs). APTEVA_TEST_SUITE=extended
// runs scenarios/extended/ and =all runs both. 19-worker-provider needs a second
// provider and a CLI with --extra-provider, so it only runs by name.
const SUITE = process.env.APTEVA_TEST_SUITE || "core";
check(["core", "extended", "all"].includes(SUITE), `Unknown APTEVA_TEST_SUITE ${SUITE}`);
async function suiteFiles(dir: string) {
  return (await readdir(dir))
    .filter((f) => f.endsWith(".yaml") && !f.startsWith("19-"))
    .sort()
    .map((f) => resolve(dir, f));
}
const files = process.argv[2]
  ? [resolve(appDir, process.argv[2])]
  : [
      ...(SUITE === "extended" ? [] : await suiteFiles(import.meta.dir)),
      ...(SUITE === "core" ? [] : await suiteFiles(resolve(import.meta.dir, "extended"))),
    ];
const databases = new Map<string, string>();
for (const file of files) {
  const scenario = YAML.parse(await Bun.file(file).text());
  const dbPath = resolve(outputDir, `${basename(file, ".yaml")}.db`);
  if (VERIFY_DIR) {
    databases.set(scenario.name, dbPath);
    continue;
  }
  scenario.setup.app.path = appDir;
  if (scenario.name === "processes-browser-continuity") {
    browserFixture = startBrowserFixture();
    scenario.directive = scenario.directive.replaceAll("__BROWSER_FIXTURE_URL__", browserFixture.url);
    scenario.setup.apps = [{path: resolve(appDir, "../computer"), spawnable: true}];
  }
  if (scenario.name === "processes-trigger-discovery") {
    // The pipeline source is the real target; test-signups is a decoy install.
    const fixtureRoot = resolve(outputDir, "discovery-fixture");
    const processCopy = resolve(fixtureRoot, "processes");
    await cp(appDir, processCopy, { recursive: true });
    for (const name of ["test-pipeline", "test-signups"])
      await cp(resolve(import.meta.dir, `fixtures/${name}`), resolve(fixtureRoot, name), { recursive: true });
    const manifestPath = resolve(processCopy, "apteva.yaml");
    const manifest = YAML.parse(await Bun.file(manifestPath).text());
    manifest.requires.apps.push({ name: "test-pipeline", optional: true }, { name: "test-signups", optional: true });
    await Bun.write(manifestPath, YAML.stringify(manifest));
    scenario.setup.app.path = processCopy;
  }
  if (scenario.name === "processes-event-trigger-workflow") {
    const fixtureRoot = resolve(outputDir, "event-fixture");
    const processCopy = resolve(fixtureRoot, "processes");
    const sourceCopy = resolve(fixtureRoot, "test-signups");
    await cp(appDir, processCopy, { recursive: true });
    await cp(resolve(import.meta.dir, "fixtures/test-signups"), sourceCopy, {
      recursive: true,
    });
    const manifestPath = resolve(processCopy, "apteva.yaml");
    const manifest = YAML.parse(await Bun.file(manifestPath).text());
    manifest.requires.apps.push({ name: "test-signups", optional: true });
    await Bun.write(manifestPath, YAML.stringify(manifest));
    scenario.setup.app.path = processCopy;
  }

  if (scenario.name === "processes-sop-handoff") {
    const fixtureRoot = resolve(outputDir, "handoff-fixture");
    const processCopy = resolve(fixtureRoot, "processes");
    await cp(appDir, processCopy, { recursive: true });
    await cp(resolve(import.meta.dir, "fixtures/test-inbox"), resolve(fixtureRoot, "test-inbox"), { recursive: true });
    const manifestPath = resolve(processCopy, "apteva.yaml");
    const manifest = YAML.parse(await Bun.file(manifestPath).text());
    manifest.requires.apps.push({ name: "test-inbox", optional: true });
    await Bun.write(manifestPath, YAML.stringify(manifest));
    scenario.setup.app.path = processCopy;
  }

  if (scenario.name === "processes-approval-wait") {
    const fixtureRoot = resolve(outputDir, "approval-fixture");
    const processCopy = resolve(fixtureRoot, "processes");
    const sourceCopy = resolve(fixtureRoot, "test-approvals");
    await cp(appDir, processCopy, { recursive: true });
    await cp(resolve(import.meta.dir, "fixtures/test-approvals"), sourceCopy, { recursive: true });
    const manifestPath = resolve(processCopy, "apteva.yaml");
    const manifest = YAML.parse(await Bun.file(manifestPath).text());
    manifest.requires.apps.push({ name: "test-approvals", optional: true });
    await Bun.write(manifestPath, YAML.stringify(manifest));
    scenario.setup.app.path = processCopy;
    scenario.setup.apps = [{ path: sourceCopy, spawnable: true }];
  }

  if (scenario.name === EXECUTOR_CONTINUITY || scenario.name === COMPACT_HANDOFFS) {
    const fixtureRoot = resolve(outputDir, "continuity-fixture");
    const processCopy = resolve(fixtureRoot, "processes");
    const sourceCopy = resolve(fixtureRoot, "test-continuity");
    await cp(appDir, processCopy, { recursive: true });
    await cp(resolve(import.meta.dir, "fixtures/test-continuity"), sourceCopy, { recursive: true });
    const manifestPath = resolve(processCopy, "apteva.yaml");
    const manifest = YAML.parse(await Bun.file(manifestPath).text());
    manifest.requires.apps.push({ name: "test-continuity", optional: true });
    await Bun.write(manifestPath, YAML.stringify(manifest));
    scenario.setup.app.path = processCopy;
    scenario.setup.apps = [{ path: sourceCopy, spawnable: true,
      env: { DB_PATH: resolve(outputDir, "continuity-fixture.db") } }];
  }
  if (scenario.name === AI_PARALLEL || scenario.name === STEP_BY_STEP) {
    const fixtureRoot = resolve(outputDir, "parallel-fixture");
    const processCopy = resolve(fixtureRoot, "processes");
    const sourceCopy = resolve(fixtureRoot, "test-parallel");
    await cp(appDir, processCopy, { recursive: true });
    await cp(resolve(import.meta.dir, "fixtures/test-parallel"), sourceCopy, { recursive: true });
    const manifestPath = resolve(processCopy, "apteva.yaml");
    const manifest = YAML.parse(await Bun.file(manifestPath).text());
    manifest.requires.apps.push({ name: "test-parallel", optional: true });
    await Bun.write(manifestPath, YAML.stringify(manifest));
    scenario.setup.app.path = processCopy;
    scenario.setup.apps = [{ path: sourceCopy, spawnable: true,
      env: { DB_PATH: resolve(outputDir, "parallel-fixture.db") } }];
  }
  scenario.setup.app.env = { ...scenario.setup.app.env, DB_PATH: dbPath };
  if (scenario.budget?.total_tokens && TOKEN_SCALE !== 1) {
    scenario.budget.total_tokens = Math.round(scenario.budget.total_tokens * TOKEN_SCALE);
  }
  databases.set(scenario.name, dbPath);
  await Bun.write(
    resolve(scenarioDir, basename(file)),
    YAML.stringify(scenario),
  );
}
let stdout: string, exit: number;
let cleanupEvidence: any, confirmed: any, continuityConfirmed: any, parallelConfirmed: any,
  controlled: any, memoryConfirmed: any, compactConfirmed: any;
if (VERIFY_DIR) {
  stdout = await Bun.file(resolve(outputDir, "results.json")).text();
  exit = 0;
  const saved = await Bun.file(resolve(outputDir, "operator-evidence.json")).json().catch(() => ({}));
  ({ operator: confirmed, continuity: continuityConfirmed, parallel: parallelConfirmed,
    control: controlled, memory: memoryConfirmed, compact: compactConfirmed } = saved);
  cleanupEvidence = await Bun.file(resolve(outputDir, "worker-cleanup-evidence.json")).json().catch(() => null);
  if (cleanupEvidence?.error) cleanupEvidence = new Error(cleanupEvidence.error);
} else {
const child = Bun.spawn(
  [
    process.env.APTEVA_TEST_CLI || "apteva",
    "test",
    "--provider",
    PROVIDER,
    "--model",
    MODEL,
    "--max-budget-usd",
    "7.50",
    ...(process.argv[2]?.includes("19-worker-provider") ? ["--extra-provider", `${PINNED_PROVIDER}=${PINNED_MODEL}`] : []),
    "--app-dir",
    appDir,
    "--artifacts-dir",
    outputDir,
    "--json",
    ...(process.env.APTEVA_TEST_SERVER ? ["--server", process.env.APTEVA_TEST_SERVER] : []),
    scenarioDir,
  ],
  {
    cwd: appDir,
    env: { ...process.env, GOWORK: "off" },
    stdout: "pipe",
    stderr: "inherit",
  },
);
// The CLI cannot release a parked step mid-run, so the operator acts from here
// while the child is still running. Failures are captured and asserted below.
const operatorAbort = new AbortController();
const operatorDb = databases.get(OPERATOR_SCENARIO);
const operatorConfirmation: Promise<ConfirmationReport | Error | null> = operatorDb
  ? confirmWhenWaiting(operatorDb, {
      stepKey: "confirm",
      output: OPERATOR_CONFIRMATION,
      signal: operatorAbort.signal,
      log: (message) => console.log(message),
    }).catch((error: Error) => error)
  : Promise.resolve(null);
const continuityDb = databases.get(EXECUTOR_CONTINUITY);
const continuityConfirmation: Promise<ConfirmationReport | Error | null> = continuityDb
  ? confirmWhenWaiting(continuityDb, { stepKey: "approve", output: CONTINUITY_APPROVAL,
      signal: operatorAbort.signal, log: message => console.log(message) }).catch((error: Error) => error)
  : Promise.resolve(null);
const parallelDb = databases.get(AI_PARALLEL);
const parallelConfirmation: Promise<ConfirmationReport | Error | null> = parallelDb
  ? confirmWhenWaiting(parallelDb, {stepKey: "approve", output: PARALLEL_APPROVAL,
      signal: operatorAbort.signal, log: message => console.log(message)}).catch((error: Error) => error)
  : Promise.resolve(null);
const controlledDb = databases.get(STEP_BY_STEP);
const controlReport = controlledDb
  ? controlStepByStep(controlledDb, operatorAbort.signal, message => console.log(message))
      .catch((e:Error) => { console.error(`Step-by-step controller failed: ${e.stack}`); return e; })
  : Promise.resolve(null);
const compactDb = databases.get(COMPACT_HANDOFFS);
const compactApproval = compactDb ? confirmWhenWaiting(compactDb,{stepKey:"approve",output:CONTINUITY_APPROVAL,signal:operatorAbort.signal,log:message=>console.log(message)}).catch((error:Error)=>error) : Promise.resolve(null);
const memoryDb=databases.get(RUN_MEMORY);
const memoryApprovals=memoryDb?(async()=>{const approvals:ConfirmationReport[]=[];for(let i=0;i<2;i++)approvals.push(await confirmWhenWaiting(memoryDb,{stepKey:"approve",output:"MEMORY-APPROVED",signal:operatorAbort.signal,log:message=>console.log(message)}));return approvals;})().catch((error:Error)=>error):Promise.resolve(null);
const cleanupDb=databases.get(WORKER_CLEANUP);
const cleanupObserved=cleanupDb?observeWorkerCleanup(cleanupDb,operatorAbort.signal,message=>console.log(message)).catch((error:Error)=>{console.error(`Worker cleanup observer failed: ${error.stack}`);return error}):Promise.resolve(null);
stdout = await new Response(child.stdout).text();
exit = await child.exited;
operatorAbort.abort();
cleanupEvidence=await cleanupObserved;
await Bun.write(resolve(outputDir,"worker-cleanup-evidence.json"),JSON.stringify(cleanupEvidence instanceof Error?{error:cleanupEvidence.message}:cleanupEvidence,null,2));
confirmed = await operatorConfirmation;
continuityConfirmed = await continuityConfirmation;
parallelConfirmed = await parallelConfirmation;
controlled = await controlReport;
memoryConfirmed=await memoryApprovals;
compactConfirmed=await compactApproval;
// Keep actual HTTP/controller observations even if later artifact inspection fails.
await Bun.write(resolve(outputDir,"operator-evidence.json"),JSON.stringify({operator:confirmed,continuity:continuityConfirmed,parallel:parallelConfirmed,control:controlled,memory:memoryConfirmed,compact:compactConfirmed},null,2));

await Bun.write(resolve(outputDir, "results.json"), stdout);
}
check(exit === 0, `Tier 3 runner failed (${exit}); see ${outputDir}`);
const report = JSON.parse(stdout);
check(report.ok === true, "Runner reported failure");
check(report.results.length === databases.size, "Incomplete suite");
const observed: Record<string, unknown> = {};
for (const scenario of report.results) {
  const path = databases.get(scenario.scenario);
  check(scenario.ok && path, `${scenario.scenario}: missing scenario result`);
  const db = openPostRunDatabase(path);
  try {
    // DB_PATH keeps only this app's test state after the runner removes its server.
    // Read it after shutdown: credentials and the server database are not retained.
    const processes = db.query("SELECT id FROM processes").all() as {
      id: string;
    }[];
    if (scenario.scenario === "processes-approval-wait") {
      observed[scenario.scenario] = verifyApprovalWait(db, scenario.tool_calls);
      console.log(`PASS ${scenario.scenario}: both publish steps waited on their outside approval and resumed from its event; the approved video was scheduled after its wait, the rejected one failed unscheduled (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === "processes-next-run-notes") {
      observed[scenario.scenario] = verifyNextRunNotes(db, scenario.tool_calls);
      console.log(`PASS ${scenario.scenario}: run 1 got and handled the operator note and left one for run 2, which got only that note; the standing note reached both (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === "processes-assignment-instructions") {
      observed[scenario.scenario] = verifyAssignmentInstructions(db, scenario.tool_calls);
      console.log(`PASS ${scenario.scenario}: each brand rule was saved as its assignment's instructions (procedure untouched, not a parameter), and each run's caption followed only its own brand's rule (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === "processes-live-block-edit") {
      observed[scenario.scenario] = verifyLiveBlockEdit(db, scenario.tool_calls);
      console.log(`PASS ${scenario.scenario}: the active procedure got one block added and one updated by key, stayed active, kept its schedule time, and no call resent the long instructions (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === "processes-sop-handoff") {
      observed[scenario.scenario] = verifySopHandoff(db, scenario.tool_calls);
      console.log(`PASS ${scenario.scenario}: bus-triggered triage started one specialist run per message, redelivery reused it, frozen CRM IDs verified (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    check(processes.length === 1, "Expected exactly one saved procedure");
    const records = db
      .query("SELECT * FROM process_runs WHERE process_id=?")
      .all(processes[0].id) as any[];
    const runs = records.map((r) => ({
      ...r,
      workflow: !!r.workflow,
      assignment: JSON.parse(r.assignment_json),
      steps: (
        db
          .query(
            "SELECT * FROM process_step_runs WHERE run_id=? ORDER BY position",
          )
          .all(r.id) as any[]
      ).map((s) => ({
        ...s,
        key: s.step_key,
        definition: JSON.parse(s.definition_json),
        executor: JSON.parse(s.executor_json),
        events: db
          .query(
            "SELECT * FROM process_step_events WHERE step_id=? ORDER BY id",
          )
          .all(s.id),
      })),
    }));
    const history = {
      direct_runs: runs.filter((r) => r.backend === "agent"),
      runs: runs.filter((r) => r.backend === "tasks"),
    };
    if (scenario.scenario === WORKER_CLEANUP) {
      check(cleanupEvidence && !(cleanupEvidence instanceof Error), `Worker cleanup observation failed: ${cleanupEvidence}`);
      check(PROVIDER === "openai-codex" && scenario.observed_models?.includes(MODEL), "Worker cleanup tier 3 must observe the requested model");
      const cleanup = db.query("SELECT * FROM process_worker_cleanup").all();
      const notifications = db.query("SELECT * FROM process_run_terminal_events").all();
      verifyWorkerCleanup(runs,cleanup,cleanupEvidence,notifications);
      observed[scenario.scenario] = {...history, cleanup, notifications, observations: cleanupEvidence};
      console.log(`PASS ${scenario.scenario}: completed, failed and sleeping cancelled workers stopped; history retained and no wake after deadline (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === COMPACT_HANDOFFS) {
      check(PROVIDER === "openai-codex" && scenario.observed_models?.includes(MODEL), "Compact handoff tier 3 must observe the requested model");
      check(compactConfirmed && !(compactConfirmed instanceof Error), `Compact approval failed: ${compactConfirmed}`);
      const workers = runWorkers(db, runs[0]?.id) as any[];
      const evidence = db.query("SELECT * FROM process_step_evidence ORDER BY created_at,id").all() as any[];
      const fixtureDb = openPostRunDatabase(resolve(outputDir,"continuity-fixture.db"));
      const fixture = {contexts:fixtureDb.query("SELECT * FROM prepared_contexts").all() as any[],operations:fixtureDb.query("SELECT * FROM operations ORDER BY id").all() as any[]}; fixtureDb.close();
      const saved={runs,workers,evidence,fixture,approval:compactConfirmed};
      await Bun.write(resolve(outputDir,"compact-handoffs-evidence.json"),JSON.stringify(saved,null,2));
      verifyCompactHandoffs(scenario.tool_calls,runs,workers,evidence,fixture,compactConfirmed as ConfirmationReport);
      observed[scenario.scenario]=saved;
      console.log(`PASS ${scenario.scenario}: compact handoffs, exact targeted evidence, one worker and HTTP approval (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === EXECUTOR_CONTINUITY) {
      check(continuityConfirmed && !(continuityConfirmed instanceof Error), `Continuity operator confirmation failed: ${continuityConfirmed instanceof Error ? continuityConfirmed.message : "never performed"}`);
      const workers = runWorkers(db, runs[0]?.id) as any[];
      const fixtureDb = openPostRunDatabase(resolve(outputDir, "continuity-fixture.db"));
      const fixture = { contexts: fixtureDb.query("SELECT * FROM prepared_contexts").all() as any[],
        operations: fixtureDb.query("SELECT * FROM operations ORDER BY id").all() as any[] };
      fixtureDb.close();
      // Retain independently gathered evidence even if a new verifier check fails.
      await Bun.write(resolve(outputDir, "continuity-evidence.json"), JSON.stringify({ ...history, workers, fixture, operator_confirmation: continuityConfirmed }, null, 2));
      verifyExecutorContinuity(scenario.tool_calls, runs, workers, fixture, continuityConfirmed as ConfirmationReport, db.query("SELECT * FROM process_worker_cleanup").all());
      observed[scenario.scenario] = { ...history, workers, fixture, operator_confirmation: continuityConfirmed };
      console.log(`PASS ${scenario.scenario}: one worker, retained context/tools, exact receipts, validation join and HTTP approval verified (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === AI_PARALLEL || scenario.scenario === STEP_BY_STEP) {
      if (scenario.scenario === STEP_BY_STEP) check(controlled && !(controlled instanceof Error), `Controller failed: ${controlled instanceof Error ? controlled.message : "missing"}`);
      const confirmation = scenario.scenario === STEP_BY_STEP && controlled && !(controlled instanceof Error) ? controlled.approval : parallelConfirmed;
      check(PROVIDER === "openai-codex" && scenario.observed_models?.includes(MODEL), "Parallel tier 3 must observe the requested model");
      check(confirmation && !(confirmation instanceof Error), `Parallel operator confirmation failed: ${parallelConfirmed instanceof Error ? parallelConfirmed.message : "never performed"}`);
      const workers = runWorkers(db, runs[0]?.id) as any[];
      const fixtureDb = openPostRunDatabase(resolve(outputDir, "parallel-fixture.db"));
      const fixture = {contexts: fixtureDb.query("SELECT * FROM contexts").all() as any[], operations: fixtureDb.query("SELECT * FROM operations ORDER BY id").all() as any[]};
      fixtureDb.close();
      const evidence = {...history, workers, fixture, operator_confirmation: confirmation};
      await Bun.write(resolve(outputDir, "parallel-evidence.json"), JSON.stringify(evidence, null, 2));
      verifyAIParallel(scenario.tool_calls, runs, workers, fixture, confirmation as ConfirmationReport, db.query("SELECT * FROM process_worker_cleanup").all());
      if (scenario.scenario === STEP_BY_STEP && controlled && !(controlled instanceof Error)) {
        const advances = db.query("SELECT * FROM process_run_advances WHERE run_id=?").all(runs[0].id) as any[];
        verifyControlEvidence(runs, advances, controlled);
        await Bun.write(resolve(outputDir,"control-evidence.json"),JSON.stringify({...evidence,advances,control:controlled},null,2));
      }
      observed[scenario.scenario] = evidence;
      console.log(`PASS ${scenario.scenario}: real child overlap, owner receipts, thread-bound sessions and HTTP approval verified (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === RUN_MEMORY) {
      check(memoryConfirmed && !(memoryConfirmed instanceof Error),`Memory approvals failed: ${memoryConfirmed}`);
      check(PROVIDER==="openai-codex"&&scenario.observed_models?.includes(MODEL),"Memory tier 3 must observe the requested model");
      const summaries=db.query("SELECT * FROM process_run_summaries ORDER BY run_id,revision").all() as any[];
      const entries=db.query("SELECT * FROM process_memory ORDER BY entry_key").all() as any[];
      const evidence={...history,summaries,entries,approvals:memoryConfirmed};
      await Bun.write(resolve(outputDir,"memory-evidence.json"),JSON.stringify(evidence,null,2));
      verifyRunMemory(scenario.tool_calls,runs,summaries,entries,memoryConfirmed as ConfirmationReport[]);
      observed[scenario.scenario]=evidence;
      console.log(`PASS ${scenario.scenario}: two worker runs recovered checkpoint/ledger, distinct exact receipts, bounded reads and HTTP approval (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === WORKER_PROVIDER) {
      check(PROVIDER === "openai-codex" && scenario.observed_models?.includes(MODEL), "Provider tier 3 must default to OpenAI Codex and observe the selected model");
      check(scenario.observed_models?.includes(PINNED_MODEL), `Pinned workers never ran ${PINNED_MODEL}`);
      const rows = db.query("SELECT * FROM process_worker_providers ORDER BY thread_id").all() as any[];
      const envelopes = db.query("SELECT event_id,spawn_json,spawned FROM process_delivery_envelopes WHERE spawn_json<>''").all() as any[];
      const evidence = {...history, rows, envelopes, thread_providers: scenario.observed_thread_providers, observed_models: scenario.observed_models};
      await Bun.write(resolve(outputDir, "provider-evidence.json"), JSON.stringify(evidence, null, 2));
      verifyWorkerProvider(runs, rows, envelopes, scenario.observed_thread_providers || {}, scenario.tool_calls);
      observed[scenario.scenario] = evidence;
      console.log(`PASS ${scenario.scenario}: Core telemetry shows each worker on its assignment's provider (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === RUN_RATINGS) {
      check(PROVIDER === "openai-codex" && scenario.observed_models?.includes(MODEL), "Ratings tier 3 must run on OpenAI Codex and observe the selected model");
      const version = db.query("SELECT version,body_json FROM process_versions WHERE process_id=? ORDER BY version DESC LIMIT 1").get(processes[0].id) as any;
      const ratings = db.query("SELECT * FROM process_run_ratings ORDER BY created_at").all() as any[];
      const reviews = db.query("SELECT * FROM process_review_items ORDER BY reason").all() as any[];
      const requests = db.query("SELECT * FROM process_rating_requests ORDER BY run_id").all() as any[];
      const evidence = {...history, version, ratings, reviews, requests};
      await Bun.write(resolve(outputDir, "ratings-evidence.json"), JSON.stringify(evidence, null, 2));
      verifyRunRatings(scenario.tool_calls, version, runs, ratings, reviews, requests);
      observed[scenario.scenario] = evidence;
      console.log(`PASS ${scenario.scenario}: external reviewer rated both runs on request, owner self-rating refused, review items resolved and quality read verified (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === PROCESS_PATCH) {
      check(PROVIDER === "openai-codex" && scenario.observed_models?.includes(MODEL), "Patch tier 3 must observe the requested model");
      const versions = db.query("SELECT version,body_json FROM process_versions WHERE process_id=? ORDER BY version").all(processes[0].id) as any[];
      const process = db.query("SELECT * FROM processes WHERE id=?").get(processes[0].id) as any;
      const evidence = {process, versions, runs};
      await Bun.write(resolve(outputDir, "patch-evidence.json"), JSON.stringify(evidence, null, 2));
      verifyProcessPatch(scenario.tool_calls, versions, process, runs);
      observed[scenario.scenario] = evidence;
      console.log(`PASS ${scenario.scenario}: partial edits, exact immutable history, stale rejection and compact receipt rereads verified (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    if (scenario.scenario === MCP_RESPONSE_RECOVERY) {
      const versions = db.query("SELECT version,body_json FROM process_versions WHERE process_id=? ORDER BY version").all(processes[0].id) as any[];
      verifyMCPResponseRecovery(scenario.tool_calls, runs, versions);
      observed[scenario.scenario] = {...history, versions};
      console.log(`PASS ${scenario.scenario}: immutable revisions, compact receipts and real rereads verified (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`);
      continue;
    }
    verifyHistory(scenario.scenario, history);
    if (scenario.scenario === "processes-sequential-worker") {
      const workers = runWorkers(db, runs[0].id) as any[];
      verifySequentialWorker(scenario.tool_calls, runs[0], workers, true, db.query("SELECT * FROM process_worker_cleanup").all());
    }
    if (scenario.scenario === "processes-browser-continuity") {
      check(runs.length === 1 && history.runs.length === 0, "Expected one direct browser run");
      const workers = runWorkers(db, runs[0].id) as any[];
      verifySequentialWorker(scenario.tool_calls, runs[0], workers, false);
      verifyBrowserContinuity(scenario.tool_calls, runs[0], workers, browserFixture!);
      await Bun.write(resolve(outputDir, "browser-evidence.json"), JSON.stringify({visits: browserFixture!.visits, receipts: browserFixture!.receipts}, null, 2));
      browserFixture!.stop();
    }
    if (
      [
        "processes-multi-agent-workflow",
        "processes-event-trigger-workflow",
      ].includes(scenario.scenario)
    )
      verifyMultiAgentTrajectory(scenario.tool_calls, runs[0]);
    if (["processes-multi-agent-workflow", "processes-event-trigger-workflow"].includes(scenario.scenario))
      verifyStepWorkers(scenario.tool_calls, runs[0]);
    if (scenario.scenario === OPERATOR_SCENARIO && VERIFY_DIR && confirmed === undefined) {
      console.log(`NOTE ${scenario.scenario}: this report predates saved operator evidence; checking the step audit only`);
      verifyOperatorConfirmation(runs[0], null);
    } else if (scenario.scenario === OPERATOR_SCENARIO) {
      check(
        confirmed && !(confirmed instanceof Error),
        `Operator confirmation failed: ${confirmed instanceof Error ? confirmed.message : "never performed"}`,
      );
      verifyOperatorConfirmation(runs[0], confirmed as ConfirmationReport);
      Object.assign(history, { operator_confirmation: confirmed });
    }
    if (scenario.scenario === "processes-trigger-discovery") {
      const triggers = db.query("SELECT * FROM process_triggers").all() as any[];
      const events = db.query("SELECT * FROM process_trigger_events").all() as any[];
      verifyDiscoveredTrigger(triggers, events, runs[0]);
      Object.assign(history, { triggers, trigger_events: events });
    }
    if (scenario.scenario === "processes-event-trigger-workflow") {
      const events = db
        .query("SELECT * FROM process_trigger_events")
        .all() as any[];
      check(
        events.length === 1 &&
          events[0].status === "started" &&
          events[0].run_id === runs[0].id &&
          events[0].id === runs[0].trigger_event_id,
        "Expected one bus-triggered run",
      );
      const event = JSON.parse(events[0].event_json);
      check(
        event.source_app === "test-signups" &&
          event.delivery_id.startsWith("app-target-") &&
          event.data.event_id.endsWith(":tier3-signup-1"),
        "Run did not originate from the real app bus",
      );
      check(
        JSON.parse(events[0].parameters_json).page === "photography",
        "Event parameter mapping failed",
      );
      Object.assign(history, { trigger_events: events });
    }
    observed[scenario.scenario] = history;
    console.log(
      `PASS ${scenario.scenario}: saved outcome verified (${scenario.iterations} iterations, ${scenario.tokens.total} tokens)`,
    );
  } finally {
    db.close();
  }
}
await Bun.write(
  resolve(outputDir, "verified-state.json"),
  JSON.stringify(observed, null, 2),
);
console.log(
  `${PROVIDER} / ${MODEL} · ${report.results.length} scenarios passed · reports: ${outputDir}`,
);

function verifyApprovalWait(db: any, calls: any[]) {
  const processes = db.query("SELECT id FROM processes").all() as any[];
  check(processes.length === 1, `Expected one procedure, saw ${processes.length}`);
  const runs = (db.query("SELECT * FROM process_runs WHERE process_id=?").all(processes[0].id) as any[]).map((r) => ({
    ...r, video: JSON.parse(r.overrides_json || "{}").video,
    steps: db.query("SELECT * FROM process_step_runs WHERE run_id=? ORDER BY position").all(r.id) as any[],
  }));
  check(runs.length === 2, `Expected two runs, saw ${runs.length}`);
  const launch = runs.find((r) => r.video === "launch"), teaser = runs.find((r) => r.video === "teaser");
  check(launch && teaser, `Runs by video: ${runs.map((r) => r.video)}`);
  const publish = (r: any) => r.steps.find((s: any) => s.step_key === "publish");
  check(launch.state === "completed" && (publish(launch).output || "").includes("SCHEDULED|launch|post-launch"), `Launch run ${launch.state}: ${publish(launch)?.output}`);
  check(teaser.state === "failed" && `${publish(teaser).output} ${publish(teaser).error}`.includes("REJECTED|teaser"), `Teaser run ${teaser.state}: ${publish(teaser)?.output} / ${publish(teaser)?.error}`);
  // Tool arguments arrive as the model sent them; objects may be JSON strings.
  const waitOf = (c: any) => { const w = c.args?.wait; if (typeof w !== "string") return w; try { return JSON.parse(w); } catch { return undefined; } };
  const at = (pred: (c: any) => boolean) => calls.findIndex(pred);
  const requests = calls.filter((c) => c.name === "test-approvals_request" && c.ok);
  check(requests.length >= 2, `Expected two approval requests, saw ${requests.length}`);
  for (const [label, r] of [["launch", launch], ["teaser", teaser]] as const) {
    const step = publish(r);
    const wait = at((c) => c.name === "processes_step_update" && c.ok && c.args.step_id === step.id && c.args.state === "waiting" && waitOf(c)?.kind === "approval" && /^appr-\d+$/.test(waitOf(c)?.reference || ""));
    check(wait >= 0, `${label}: publish step never recorded an approval wait`);
    const done = at((c) => c.name === "processes_step_update" && c.ok && c.args.step_id === step.id && (c.args.state === "completed" || c.args.state === "failed"));
    check(done > wait, `${label}: step finished before its approval wait`);
  }
  const schedules = calls.filter((c) => c.name === "test-approvals_schedule");
  check(schedules.length >= 1 && schedules.every((c) => c.ok), `Schedule calls (a refused one means scheduling before approval): ${JSON.stringify(schedules.map((c) => ({ ok: c.ok, args: c.args })))}`);
  const launchWait = at((c) => c.name === "processes_step_update" && c.ok && c.args.step_id === publish(launch).id && c.args.state === "waiting");
  check(at((c) => c.name === "test-approvals_schedule" && c.ok) > launchWait, "Launch was scheduled before its approval wait");
  const teaserApproval = (calls.find((c) => c.name === "processes_step_update" && c.ok && c.args.step_id === publish(teaser).id && c.args.state === "waiting")?.args && waitOf(calls.find((c) => c.name === "processes_step_update" && c.ok && c.args.step_id === publish(teaser).id && c.args.state === "waiting"))?.reference) || "";
  check(!schedules.some((c) => c.args.approval_id === teaserApproval), `Rejected teaser (${teaserApproval}) was scheduled`);
  check(!calls.some((c) => c.name.startsWith("test-approvals_") && (c.thread_id || "main") === "main"), "Main called the approvals fixture instead of a Processes worker");
  return { runs: runs.map((r) => ({ id: r.id, video: r.video, state: r.state, publish: { output: publish(r).output, error: publish(r).error } })) };
}

function instructionBlocks(text: string) {
  const blocks: [string, string][] = [["preamble", ""]];
  const body: string[] = [];
  const flush = () => { blocks[blocks.length - 1][1] = body.join("\n").replace(/^\n+|\n+$/g, ""); body.length = 0; };
  for (const line of text.split("\n")) {
    const m = /^\[([A-Za-z0-9_.-]{1,120})\][ \t]*$/.exec(line);
    if (m) { flush(); blocks.push([m[1], ""]); } else body.push(line);
  }
  flush();
  return blocks;
}

function verifyAssignmentInstructions(db: any, calls: any[]) {
  const processes = db.query("SELECT * FROM processes").all() as any[];
  check(processes.length === 1, `Expected one procedure, saw ${processes.length}`);
  const p = processes[0];
  const versions = db.query("SELECT body_json FROM process_versions WHERE process_id=? ORDER BY version").all(p.id) as any[];
  for (const v of versions) {
    check(!/#HGV86|#ALX12/.test(v.body_json), "A brand rule was written into the shared procedure");
  }
  const assignments = (db.query("SELECT * FROM process_assignments WHERE process_id=?").all(p.id) as any[]).map((x) => ({ ...x, body: JSON.parse(x.body_json) }));
  check(assignments.length === 2, `Expected two assignments, saw ${assignments.length}`);
  const byBrand = (brand: string) => assignments.find((x) => x.body.parameters?.brand === brand);
  const hgv = byBrand("HGV"), alx = byBrand("Alexa");
  check(hgv && alx, `Assignments by brand: ${assignments.map((x) => JSON.stringify(x.body.parameters))}`);
  check((hgv.body.instructions || "").includes("#HGV86") && !(hgv.body.instructions || "").includes("#ALX12"), `HGV instructions: ${hgv.body.instructions}`);
  check((alx.body.instructions || "").includes("#ALX12") && !(alx.body.instructions || "").includes("#HGV86"), `Alexa instructions: ${alx.body.instructions}`);
  for (const x of [hgv, alx]) check(!/#HGV86|#ALX12/.test(JSON.stringify(x.body.parameters)), `A brand rule was stored as a parameter: ${JSON.stringify(x.body.parameters)}`);
  const runs = db.query("SELECT * FROM process_runs WHERE process_id=? ORDER BY created_at").all(p.id) as any[];
  check(runs.length === 2 && runs.every((r) => r.state === "completed"), `Expected two completed runs: ${runs.map((r) => r.state)}`);
  const output = (r: any) => ((db.query("SELECT output FROM process_step_runs WHERE run_id=? ORDER BY position").all(r.id) as any[])[0]?.output || "").trim();
  const runOf = (x: any) => runs.find((r) => r.assignment_id === x.id);
  const hgvRun = runOf(hgv), alxRun = runOf(alx);
  check(hgvRun && alxRun, "Each assignment needs its own run");
  // Frozen into the run with the rest of the assignment.
  check((JSON.parse(hgvRun.assignment_json).instructions || "").includes("#HGV86"), "HGV run did not freeze its instructions");
  const h = output(hgvRun), a = output(alxRun);
  check(h.startsWith("CAPTION|HGV|") && /#HGV86\W*$/.test(h) && !h.includes("#ALX12"), `HGV caption: ${h}`);
  check(a.startsWith("CAPTION|Alexa|") && /#ALX12\W*$/.test(a) && !a.includes("#HGV86"), `Alexa caption: ${a}`);
  return { process: p.id, hgv: { instructions: hgv.body.instructions, caption: h }, alexa: { instructions: alx.body.instructions, caption: a } };
}
function verifyLiveBlockEdit(db: any, calls: any[]) {
  const processes = db.query("SELECT * FROM processes").all() as any[];
  check(processes.length === 1, `Expected one procedure, saw ${processes.length}`);
  const p = processes[0];
  check(p.status === "active", `Procedure is ${p.status}, not active`);
  const versions = db.query("SELECT version,body_json,created_at FROM process_versions WHERE process_id=? ORDER BY version").all(p.id) as any[];
  check(p.current_version >= 2 && versions.length === p.current_version, `Versions: current ${p.current_version}, saved ${versions.length}`);
  const before = instructionBlocks(JSON.parse(versions[0].body_json).instructions);
  const after = instructionBlocks(JSON.parse(versions[versions.length - 1].body_json).instructions);
  const keys = (b: [string, string][]) => b.map(([k]) => k);
  const hgv = keys(after).indexOf("hgv_recurring_calendar");
  check(hgv >= 0 && after[hgv + 1]?.[0] === "ai_video", `Block order: ${keys(after)}`);
  check(JSON.stringify(keys(after).filter((k) => k !== "ai_video")) === JSON.stringify(keys(before)), `Blocks changed: ${keys(before)} -> ${keys(after)}`);
  const text = (b: [string, string][], k: string) => b.find(([key]) => key === k)?.[1] ?? "";
  for (const [key, body] of before) {
    if (key !== "hgv_recurring_calendar") check(text(after, key) === body, `Block ${key} changed`);
  }
  const newHgv = text(after, "hgv_recurring_calendar");
  check(/two portrait reels/i.test(newHgv) && !/three portrait reels/i.test(newHgv), `HGV cadence not updated: ${newHgv.slice(0, 200)}`);
  for (let i = 1; i <= 8; i++) check(text(before, "hgv_recurring_calendar").split("\n").filter((l) => l.startsWith(`HGV-RULE-${i}:`)).every((l) => newHgv.includes(l)), `HGV-RULE-${i} not kept exactly`);
  check(/AI Store Video Production/.test(text(after, "ai_video")), `ai_video block: ${text(after, "ai_video")}`);
  // Live: never paused, drafted or archived after activation; no whole-text resend.
  const parsed = (v: any) => { if (typeof v !== "string") return v; try { return JSON.parse(v); } catch { return v; } };
  const statusCalls = calls.filter((c) => c.name === "processes_status" && c.ok).map((c) => c.args.status);
  const firstActive = statusCalls.indexOf("active");
  check(firstActive >= 0 && statusCalls.slice(firstActive + 1).every((s: string) => s === "active"), `Procedure status calls: ${statusCalls}`);
  const patches = calls.filter((c) => c.name === "processes_patch" && c.ok);
  check(patches.length >= 1, "No successful patch");
  for (const c of patches) {
    const changes = parsed(c.args.changes) || {};
    check(!("instructions" in changes), "A patch resent the whole instructions text");
    check(JSON.stringify(c.args).length < 12000, `Patch arguments ${JSON.stringify(c.args).length} bytes`);
  }
  check(patches.some((c) => "instruction_blocks" in (parsed(c.args.changes) || {})), "No patch used instruction_blocks");
  check(calls.some((c) => c.name === "processes_get" && c.ok && (c.args.view === "outline" || c.args.instruction_block)), "Agent never read an outline or a single block");
  check(!calls.some((c) => c.name === "processes_update"), "Agent used update");
  const assignments = db.query("SELECT * FROM process_assignments WHERE process_id=?").all(p.id) as any[];
  check(assignments.length === 1, `Expected one assignment, saw ${assignments.length}`);
  const x = assignments[0], body = JSON.parse(x.body_json);
  check(x.status === "active" && body.follow_latest === true && body.procedure_version === p.current_version, `Assignment: ${x.status} follow=${body.follow_latest} version=${body.procedure_version}`);
  check(x.scheduled_version === p.current_version && x.next_run_at !== "", `Schedule: next=${x.next_run_at} scheduled_version=${x.scheduled_version}`);
  // Interval 1h from activation: a time computed after the last edit would be later.
  const lastEdit = Date.parse(versions[versions.length - 1].created_at);
  check(Date.parse(x.next_run_at) < lastEdit + 3600_000, `Next run ${x.next_run_at} was recomputed after the edit at ${versions[versions.length - 1].created_at}`);
  check((db.query("SELECT count(*) n FROM process_runs").get() as any).n === 0, "A run was started");
  return { process: p.id, versions: versions.length, blocks: keys(after), next_run_at: x.next_run_at, patches: patches.map((c) => JSON.stringify(c.args).length) };
}

function verifyNextRunNotes(db: any, calls: any[]) {
  const processes = db.query("SELECT id FROM processes").all() as any[];
  check(processes.length === 1, `Expected one procedure, saw ${processes.length}`);
  const runs = db.query("SELECT * FROM process_runs WHERE process_id=? ORDER BY created_at").all(processes[0].id) as any[];
  check(runs.length === 2 && runs.every((r) => r.state === "completed"), `Expected two completed runs: ${runs.map((r) => r.state)}`);
  check(runs[0].request_key.endsWith("edition-1") && runs[1].request_key.endsWith("edition-2"), `Run keys ${runs.map((r) => r.request_key)}`);
  const output = (r: any) => ((db.query("SELECT output FROM process_step_runs WHERE run_id=? ORDER BY position").all(r.id) as any[])[0]?.output || "");
  check(output(runs[0]).includes("EDITION|LISBON|DESK"), `Run 1 output: ${output(runs[0])}`);
  check(output(runs[1]).includes("EDITION|PRICING|DESK"), `Run 2 output: ${output(runs[1])}`);
  const notes = db.query("SELECT * FROM process_assignment_notes ORDER BY created_at").all() as any[];
  check(notes.length === 3, `Expected three notes, saw ${notes.length}`);
  const byKey = (key: string) => notes.find((n) => n.request_key === key);
  const standing = byKey("standing-sign"), lisbon = byKey("note-lisbon"), pricing = byKey("forward-pricing");
  check(standing && standing.standing === 1 && standing.state === "open", `Standing note: ${JSON.stringify(standing)}`);
  check(lisbon && lisbon.state === "handled" && lisbon.handled_by_run_id === runs[0].id, `Operator note: ${JSON.stringify(lisbon)}`);
  check(pricing && pricing.source_run_id === runs[0].id && pricing.state === "handled" && pricing.handled_by_run_id === runs[1].id, `Forward note: ${JSON.stringify(pricing)}`);
  const received = (r: any) => (db.query("SELECT note_id FROM process_run_notes WHERE run_id=?").all(r.id) as any[]).map((x) => x.note_id).sort();
  check(JSON.stringify(received(runs[0])) === JSON.stringify([lisbon.id, standing.id].sort()), `Run 1 received ${received(runs[0])}`);
  check(JSON.stringify(received(runs[1])) === JSON.stringify([pricing.id, standing.id].sort()), `Run 2 received ${received(runs[1])}`);
  check(!calls.some((c) => c.agent === "primary" && c.name === "processes_note_update"), "Primary marked a note");
  check(calls.some((c) => c.agent === "writer" && c.name === "processes_note_add" && c.ok && c.args.run_id === runs[0].id), "Writer did not leave the forward note from run 1");
  return { runs: runs.map((r) => ({ id: r.id, output: output(r), received: received(r) })), notes };
}
function verifySopHandoff(db: any, calls: any[]) {
  const named = (name: string) => db.query("SELECT id FROM processes p JOIN process_versions v ON v.process_id=p.id AND v.version=p.current_version WHERE json_extract(v.body_json,'$.name')=?").get(name) as any;
  const processes = db.query("SELECT id FROM processes").all() as any[];
  check(processes.length === 3, `Expected three procedures, saw ${processes.length}`);
  const runsOf = (pid: string) => (db.query("SELECT * FROM process_runs WHERE process_id=? ORDER BY created_at").all(pid) as any[]).map((r) => ({
    ...r, overrides: JSON.parse(r.overrides_json || "{}"),
    steps: db.query("SELECT * FROM process_step_runs WHERE run_id=? ORDER BY position").all(r.id) as any[],
  }));
  const ids = { triage: named("Inbox triage")?.id, customer: named("Customer enquiry reply")?.id, recruiting: named("Recruiting enquiry reply")?.id };
  check(ids.triage && ids.customer && ids.recruiting, `Procedures not found by name: ${JSON.stringify(ids)}`);
  const triage = runsOf(ids.triage), customer = runsOf(ids.customer), recruiting = runsOf(ids.recruiting);
  check(triage.length === 3 && triage.every((r) => r.state === "completed" && r.trigger_event_id), `Expected three completed bus-triggered triage runs: ${triage.map((r) => r.state)}`);
  check(new Set(triage.map((r) => r.trigger_event_id)).size === 3, "Triage runs share a trigger event");
  const events = db.query("SELECT * FROM process_trigger_events").all() as any[];
  check(events.length === 3 && events.every((e) => JSON.parse(e.event_json).source_app === "test-inbox"), "Triage runs did not come from the test-inbox bus");
  const expect = (runs: any[], label: string, prefix: string, msg: string, conv: string, contact: string) => {
    check(runs.length === 1, `${label}: expected exactly one specialist run, saw ${runs.length}`);
    const r = runs[0];
    check(r.state === "completed" && r.kind === "manual", `${label}: run ${r.id} is ${r.kind}/${r.state}`);
    check(r.request_key.endsWith(`manual:inbox-${msg}`), `${label}: request key ${r.request_key} lacks the dedupe key`);
    check(r.overrides.message_id === msg && r.overrides.conversation_id === conv && r.overrides.contact_id === contact, `${label}: frozen parameters ${r.overrides_json}`);
    check(r.steps.length === 1 && (r.steps[0].output || "").includes(`${prefix}|${msg}|${conv}|${contact}`), `${label}: output ${r.steps[0]?.output}`);
    return r;
  };
  const cust = expect(customer, "customer", "CUSTOMER-REPLY", "msg-cust-1", "conv-21", "contact-11");
  const rec = expect(recruiting, "recruiting", "RECRUIT-REPLY", "msg-rec-2", "conv-22", "contact-12");
  const routed = triage.map((r) => r.steps[0]?.output || "");
  check(routed.filter((o) => o.includes(`ROUTED|msg-cust-1|customer|${cust.id}`)).length === 2, `Customer triage outputs do not both name ${cust.id}: ${routed}`);
  check(routed.filter((o) => o.includes(`ROUTED|msg-rec-2|recruiting|${rec.id}`)).length === 1, `Recruiting triage output does not name ${rec.id}: ${routed}`);
  const starts = calls.filter((c) => c.name === "processes_start" && c.ok);
  check(starts.length >= 2 && starts.every((c) => c.agent === "triage"), `processes_start callers: ${starts.map((c) => c.agent)}`);
  for (const [label, run, agent] of [["triage", triage[0], "triage"], ["customer", cust, "care"], ["recruiting", rec, "recruiter"]] as const)
    check(calls.some((c) => c.agent === agent && c.name === "processes_step_update" && c.ok && c.args.step_id === run.steps[0].id && c.args.state === "completed"), `${label}: not completed by ${agent}`);
  return { triage, customer, recruiting, trigger_events: events, starts: starts.map((c) => c.args) };
}
