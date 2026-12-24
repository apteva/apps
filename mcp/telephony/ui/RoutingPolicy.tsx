import { useState } from "react";

type Config = Record<string, unknown>;
type Scalar = string | number | boolean;
type Condition = {
  field?: string;
  op?: string;
  value?: Scalar | Scalar[];
  all?: Condition[];
  any?: Condition[];
  not?: Condition;
};
type Rule = { when: Condition; outcome: string };
type Choice = { id: string; name: string };
type Paths = Record<string, string>;
const input = "h-8 min-w-0 w-full rounded border border-border bg-bg px-2 text-xs";
const button = "rounded border border-border px-2 py-1 text-xs hover:bg-bg-subtle disabled:opacity-40";
const fields: Paths = {
  caller: "Caller number",
  called: "Called number",
  "digits.": "Keypad choice",
  "number.": "Number variable",
  "queue.status": "Previous queue status",
  "queue.reason": "Queue exit reason",
  "queue.freed_destination_id": "Newly available adviser",
  event: "Event",
  call_id: "Call ID",
  node_id: "Step ID",
  "variables.": "Policy variable",
  weekday: "Day of week",
  local_time: "Local time",
  date: "Local date",
  hour: "Hour",
  minute: "Minute",
  offer_count: "Recent offer count",
  "last_offer.outcome": "Last offer outcome",
  "last_offer.destination_id": "Last destination",
  "last_decision.outcome": "Last decision outcome",
  "last_decision.status": "Last decision status",
  attempt: "Decision attempt",
  node_attempt: "Step attempt",
  "queue.waiting_seconds": "Seconds waiting",
  "queue.position": "Queue position",
  "queue.priority": "Queue priority",
  "queue.waiting_callers": "Callers waiting",
  "queue.offers": "Queue offers",
  "queue.queue_id": "Queue ID",
  "queue.wake_reason": "Queue wake reason",
  "target.id": "Target ID",
  "target.kind": "Target type",
  "target.source": "Transfer source",
};
const ops: Paths = {
  eq: "Equals",
  ne: "Does not equal",
  prefix: "Starts with",
  suffix: "Ends with",
  contains: "Contains",
  matches: "Matches regex",
  in: "One of",
  not_in: "None of",
  lt: "Less than",
  lte: "At most",
  gt: "Greater than",
  gte: "At least",
  between: "Between",
  exists: "Is present",
  missing: "Is missing",
};
const numeric = new Set([
  "hour",
  "minute",
  "attempt",
  "node_attempt",
  "offer_count",
  "queue.position",
  "queue.priority",
  "queue.waiting_seconds",
  "queue.waiting_callers",
  "queue.offers",
]);
const initial = (): Condition => ({ field: "caller", op: "prefix", value: "" });
export const newBranch = () => ({
  config: { rules: [{ when: initial(), outcome: "yes" }], otherwise: "no" },
  branches: { yes: "", no: "", fallback: "" },
});
const labels: Paths = {
  yes: "Yes",
  no: "No",
  allow: "Allow",
  deny: "Deny",
  defer: "Check again next round",
  continue: "Continue normally",
  wait: "Wait until next round",
  exit: "Leave via exit step",
  fallback: "Fallback",
};

function TestEditor({
  test,
  change,
  level = 0,
}: {
  test: Condition;
  change: (c: Condition) => void;
  level?: number;
}) {
  const inner = test.not ?? test;
  const set = (c: Condition) => change(test.not ? { not: c } : c);
  const children = inner.all ?? inner.any;
  const update = (items: Condition[]) => set(inner.all ? { all: items } : { any: items });
  const field = inner.field ?? "caller";
  const family = ["digits.", "number.", "variables."].find((prefix) => field.startsWith(prefix));
  const op = inner.op ?? "eq";
  const list = ["in", "not_in", "between"].includes(op);
  const number =
    numeric.has(field) ||
    ["lt", "gt", "lte", "gte"].includes(op) ||
    (op === "between" && field !== "local_time");
  const customType = (family === "number." || family === "variables.") && (op === "eq" || op === "ne");
  const convert = (s: string): Scalar =>
    (number || (customType && typeof inner.value === "number")) &&
    s.trim() !== "" &&
    Number.isFinite(Number(s))
      ? Number(s)
      : s;
  const placeholder =
    op === "between"
      ? field === "local_time"
        ? "09:00, 18:00"
        : "10, 30"
      : field === "weekday"
        ? "mon, tue, wed"
        : list
          ? "Separate with commas"
          : field === "caller"
            ? "+33"
            : "Value";
  return (
    <div className="min-w-0 space-y-2">
      {children ? (
        <div className="space-y-2 border-l-2 border-border pl-2">
          <div className="flex flex-wrap items-center gap-2">
            <select
              aria-label="Match conditions"
              className={input + " max-w-36"}
              value={inner.all ? "all" : "any"}
              onChange={(e) => set({ [e.target.value]: children })}
            >
              <option value="all">All of these</option>
              <option value="any">Any of these</option>
            </select>
            <label>
              <input
                type="checkbox"
                checked={!!test.not}
                onChange={() => change(test.not ? inner : { not: inner })}
              />{" "}
              Invert group
            </label>
          </div>
          {children.map((child, i) => (
            <div key={i} className="flex items-start gap-1">
              <div className="min-w-0 flex-1">
                <TestEditor
                  test={child}
                  change={(c) => update(children.map((v, j) => (i === j ? c : v)))}
                  level={level + 1}
                />
              </div>
              <button
                type="button"
                className={button}
                aria-label="Remove condition"
                disabled={children.length === 1}
                onClick={() => update(children.filter((_, j) => i !== j))}
              >
                ×
              </button>
            </div>
          ))}
          <div className="flex flex-wrap gap-2">
            <button type="button" className={button} onClick={() => update([...children, initial()])}>
              + Condition
            </button>
            {level < 4 && (
              <button
                type="button"
                className={button}
                onClick={() => update([...children, { any: [initial()] }])}
              >
                + Group
              </button>
            )}
          </div>
        </div>
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-1">
            <select
              aria-label="Rule field"
              value={family ?? field}
              className={input + " flex-1 basis-36"}
              onChange={(e) => {
                const name = e.target.value;
                set({
                  field: name,
                  op: name === "caller" ? "prefix" : name === "local_time" ? "between" : "eq",
                  value: "",
                });
              }}
            >
              {Object.entries(fields).map(([v, name]) => (
                <option value={v} key={v}>
                  {name}
                </option>
              ))}
            </select>
            {family && (
              <input
                className={input + " flex-1 basis-24"}
                aria-label="Field key"
                placeholder={family === "digits." ? "Menu step ID" : "Variable name"}
                value={field.slice(family.length)}
                onChange={(e) => set({ ...inner, field: family + e.target.value })}
              />
            )}
            <select
              aria-label="Comparison"
              className={input + " flex-1 basis-28"}
              value={op}
              onChange={(e) => set({ field, op: e.target.value })}
            >
              {Object.entries(ops).map(([v, name]) => (
                <option value={v} key={v}>
                  {name}
                </option>
              ))}
            </select>
            {customType && (
              <select
                className={input + " flex-1 basis-20"}
                aria-label="Value type"
                value={typeof (inner.value ?? "")}
                onChange={(e) =>
                  set({
                    ...inner,
                    value: e.target.value === "boolean" ? true : e.target.value === "number" ? 0 : "",
                  })
                }
              >
                <option value="string">Text</option>
                <option value="number">Number</option>
                <option value="boolean">Boolean</option>
              </select>
            )}
            {customType && typeof inner.value === "boolean" ? (
              <select
                className={input + " flex-1 basis-16"}
                aria-label="Rule value"
                value={String(inner.value)}
                onChange={(e) => set({ ...inner, value: e.target.value === "true" })}
              >
                <option>true</option>
                <option>false</option>
              </select>
            ) : (
              op !== "exists" &&
              op !== "missing" && (
                <input
                  className={input + " flex-1 basis-28"}
                  aria-label="Rule value"
                  placeholder={placeholder}
                  value={Array.isArray(inner.value) ? inner.value.join(",") : String(inner.value ?? "")}
                  onChange={(e) =>
                    set({
                      ...inner,
                      value: list
                        ? e.target.value.split(",").map((s) => convert(s.trim()))
                        : convert(e.target.value),
                    })
                  }
                />
              )
            )}
            <label className="flex items-center gap-1">
              <input
                type="checkbox"
                checked={!!test.not}
                onChange={() => change(test.not ? inner : { not: inner })}
              />{" "}
              Invert
            </label>
          </div>
          {level === 0 && (
            <button type="button" className={button} onClick={() => change({ all: [test, initial()] })}>
              + Condition
            </button>
          )}
        </>
      )}
    </div>
  );
}

export function PolicyEditor({
  config,
  choices,
  update,
  fallback,
}: {
  config: Config;
  choices: string[];
  update: (c: Config) => void;
  fallback: string;
}) {
  const rules = (config.rules ?? []) as Rule[];
  const save = (patch: Config) => update({ ...config, ...patch });
  const change = (i: number, patch: Partial<Rule>) =>
    save({ rules: rules.map((r, j) => (i === j ? { ...r, ...patch } : r)) });
  const fn = config.function_id !== undefined;
  const missing = (key: string) =>
    key && !choices.includes(key) ? (
      <option disabled value={key}>
        Missing outcome · {key}
      </option>
    ) : null;
  const options = choices.map((key) => (
    <option key={key} value={key}>
      {Object.hasOwn(labels, key) ? labels[key] : key}
    </option>
  ));
  return (
    <div className="min-w-0 space-y-3 text-xs">
      <p className="text-text-muted">The first matching rule wins. {fallback}</p>
      {rules.map((r, i) => (
        <div key={i} className="space-y-2 rounded border border-border bg-bg p-2">
          <div className="flex items-center gap-1">
            <strong className="mr-auto">Rule {i + 1}</strong>
            <button
              type="button"
              className={button}
              disabled={!i}
              aria-label="Move rule up"
              onClick={() => {
                const next = rules.slice();
                next.splice(i, 1);
                next.splice(i - 1, 0, r);
                save({ rules: next });
              }}
            >
              ↑
            </button>
            <button
              type="button"
              className={button}
              onClick={() =>
                save({
                  rules: rules.filter((_, j) => i !== j),
                  ...(rules.length === 1 && !fn ? { otherwise: undefined, function_id: 0 } : {}),
                })
              }
            >
              Remove rule
            </button>
          </div>
          <TestEditor test={r.when} change={(when) => change(i, { when })} />
          <label className="flex items-center gap-2">
            Then{" "}
            <select
              className={input + " flex-1"}
              value={r.outcome}
              onChange={(e) => change(i, { outcome: e.target.value })}
            >
              {missing(r.outcome)}
              {options}
            </select>
          </label>
        </div>
      ))}
      <div className="flex flex-wrap items-center gap-2">
        <button
          type="button"
          className={button}
          disabled={rules.length >= 32 || !choices.length}
          onClick={() => save({ rules: [...rules, { when: initial(), outcome: choices[0] }] })}
        >
          + Add rule
        </button>
        <label className="flex min-w-0 flex-1 items-center gap-2">
          Timezone
          <input
            aria-label="Policy timezone"
            className={input + " flex-1"}
            value={String(config.timezone ?? "UTC")}
            onChange={(e) => save({ timezone: e.target.value })}
          />
        </label>
      </div>
      <label className="block space-y-1">
        <span>{rules.length ? "If no rule matches" : "Decision source"}</span>
        <select
          className={input}
          value={fn ? "$function" : String(config.otherwise ?? "")}
          onChange={(e) => {
            const choice = e.target.value;
            save(
              choice === "$function"
                ? { function_id: 0, otherwise: undefined }
                : { function_id: undefined, function_stage: undefined, otherwise: choice || undefined },
            );
          }}
        >
          {rules.length > 0 && (
            <>
              <option value="">Use fallback</option>
              {missing(String(config.otherwise ?? ""))}
              {options}
            </>
          )}
          <option value="$function">Call a Function</option>
        </select>
      </label>
      {fn && (
        <div className="grid gap-2 sm:grid-cols-3">
          <label>
            Function ID
            <input
              type="number"
              min={1}
              className={input}
              value={Number(config.function_id) || ""}
              onChange={(e) => save({ function_id: Number(e.target.value) })}
            />
          </label>
          <label>
            Stage
            <input
              placeholder="Active"
              className={input}
              value={String(config.function_stage ?? "")}
              onChange={(e) => save({ function_stage: e.target.value })}
            />
          </label>
          <label>
            Timeout (ms)
            <input
              type="number"
              min={100}
              max={5000}
              className={input}
              value={Number(config.timeout_ms ?? 2000)}
              onChange={(e) => save({ timeout_ms: Number(e.target.value) })}
            />
          </label>
          <p className="sm:col-span-3 text-text-muted">
            Return one of {choices.join(", ")}. Unknown results and timeouts use the fallback.
          </p>
        </div>
      )}
    </div>
  );
}

export function PathsEditor({
  paths,
  choices,
  update,
  reserved = [],
  placeholder = "Select next step",
}: {
  paths: Paths;
  choices: Choice[];
  update: (next: Paths) => void;
  reserved?: string[];
  placeholder?: string;
}) {
  const [name, setName] = useState("");
  const valid = /^[a-zA-Z][a-zA-Z0-9_-]{0,47}$/.test(name) && !(name in paths) && !reserved.includes(name);
  return (
    <div className="space-y-2 text-xs">
      {Object.entries(paths).map(([key, id]) => (
        <div key={key} className="flex items-center gap-2">
          <label className="flex min-w-0 flex-1 items-center gap-2">
            <span className="w-28 break-all">{Object.hasOwn(labels, key) ? labels[key] : key}</span>
            <select
              className={input + " flex-1"}
              value={id}
              onChange={(e) => update({ ...paths, [key]: e.target.value })}
            >
              <option value="">{placeholder}</option>
              {choices.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
          </label>
          {!reserved.includes(key) && (
            <button
              type="button"
              aria-label={"Remove outcome " + key}
              className={button}
              onClick={() => {
                const next = { ...paths };
                delete next[key];
                update(next);
              }}
            >
              ×
            </button>
          )}
        </div>
      ))}
      <div className="flex gap-2">
        <input
          className={input + " flex-1"}
          aria-label="New outcome"
          placeholder="New outcome name"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
        <button
          type="button"
          disabled={!valid}
          className={button}
          onClick={() => {
            update({ ...paths, [name]: "" });
            setName("");
          }}
        >
          Add outcome
        </button>
      </div>
    </div>
  );
}

export function BranchEditor({
  config,
  branches,
  choices,
  update,
}: {
  config: Config;
  branches: Paths;
  choices: Choice[];
  update: (patch: { config?: Config; branches?: Paths }) => void;
}) {
  return (
    <div className="space-y-3 md:col-span-2">
      <h4 className="text-xs font-semibold">Outcomes and next steps</h4>
      <PathsEditor
        paths={branches}
        choices={choices}
        reserved={["fallback"]}
        update={(paths) => update({ branches: paths })}
      />
      <PolicyEditor
        config={config}
        choices={Object.keys(branches)}
        update={(config) => update({ config })}
        fallback="Connect a fallback step for errors or unmatched calls."
      />
    </div>
  );
}

export function PolicyToggle({
  title,
  value,
  choices,
  update,
  fallback,
}: {
  title: string;
  value: unknown;
  choices: string[];
  update: (config: Config | undefined) => void;
  fallback: string;
}) {
  return (
    <section className="space-y-2 rounded border border-border p-3 text-xs md:col-span-2">
      <label className="flex items-center gap-2 font-semibold">
        <input
          type="checkbox"
          checked={!!value}
          onChange={(e) =>
            update(e.target.checked ? { rules: [{ when: initial(), outcome: choices[0] }] } : undefined)
          }
        />
        {title}
      </label>
      {!!value && (
        <PolicyEditor config={value as Config} choices={choices} update={update} fallback={fallback} />
      )}
    </section>
  );
}
