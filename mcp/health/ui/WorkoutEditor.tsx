import { useState } from "react";
import {
  button,
  card,
  describe,
  input,
  primary,
  rowClass,
} from "./activityTypes";
import type {
  Exercise,
  Field,
  Host,
  Part,
  Session,
  Values,
} from "./activityTypes";
import { History } from "./ExerciseLibrary";

function Efforts({
  rows,
  fields,
  target,
  onChange,
}: {
  rows: Values[];
  fields: Field[];
  target: boolean;
  onChange: (rows: Values[]) => void;
}) {
  function update(
    index: number,
    key: string,
    value: string | number | boolean | undefined,
  ) {
    const next = { ...rows[index] };
    if (value === undefined) delete next[key];
    else next[key] = value;
    onChange(rows.map((r, i) => (i === index ? next : r)));
  }
  return (
    <div className="space-y-2">
      {rows.map((r, i) => (
        <div key={i} className={rowClass}>
          <strong className="text-xs">
            {target ? "Target" : "Effort"} {i + 1}
          </strong>
          {fields.map((f) => (
            <label key={f.key} className="text-xs text-text-muted">
              {f.key}
              {f.unit ? " (" + f.unit + ")" : ""}{" "}
              {f.type === "boolean" ? (
                <select
                  aria-label={f.key}
                  className={input}
                  value={r[f.key] === undefined ? "" : String(r[f.key])}
                  onChange={(e) =>
                    update(
                      i,
                      f.key,
                      e.target.value === ""
                        ? undefined
                        : e.target.value === "true",
                    )
                  }
                >
                  <option value="">—</option>
                  <option value="true">Yes</option>
                  <option value="false">No</option>
                </select>
              ) : (
                <input
                  className={input + " w-24"}
                  type={f.type === "number" ? "number" : "text"}
                  step="any"
                  value={String(r[f.key] ?? "")}
                  onChange={(e) =>
                    update(
                      i,
                      f.key,
                      e.target.value === ""
                        ? undefined
                        : f.type === "number"
                          ? Number(e.target.value)
                          : e.target.value,
                    )
                  }
                />
              )}
            </label>
          ))}
          <button
            type="button"
            className={button}
            onClick={() =>
              onChange([
                ...rows.slice(0, i + 1),
                { ...r },
                ...rows.slice(i + 1),
              ])
            }
          >
            Duplicate
          </button>
          <button
            type="button"
            className={button}
            onClick={() => onChange(rows.filter((_, j) => j !== i))}
          >
            Remove
          </button>
        </div>
      ))}
      <button
        type="button"
        className={button}
        onClick={() => onChange([...rows, {}])}
      >
        {target ? "Add target" : "Add effort"}
      </button>
    </div>
  );
}
export function WorkoutEditor({
  host,
  initial,
  routine,
  exercises,
  onSave,
  onCancel,
  onNew,
}: {
  host: Host;
  initial: Session;
  routine: boolean;
  exercises: Exercise[];
  onSave: (s: Session, finish: boolean) => Promise<void>;
  onCancel: () => void;
  onNew: () => void;
}) {
  const [s, set] = useState(initial),
    [pick, setPick] = useState(""),
    [err, setErr] = useState(""),
    [busy, setBusy] = useState(false);
  const update = (patch: Partial<Session>) => set({ ...s, ...patch });
  const parts = s.parts || [];
  const change = (i: number, patch: Partial<Part>) =>
    update({ parts: parts.map((p, j) => (j === i ? { ...p, ...patch } : p)) });
  async function save(finish: boolean) {
    setBusy(true);
    setErr("");
    try {
      await onSave(s, finish);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <form
      className="space-y-4"
      onSubmit={(e) => {
        e.preventDefault();
        void save(false);
      }}
    >
      <h2 className="text-lg font-semibold">
        {routine
          ? "Workout template"
          : s.state === "finished"
            ? "Edit logged activity"
            : "Log workout or activity"}
      </h2>
      <label>
        Name{" "}
        <input
          autoFocus
          required
          className={input}
          placeholder="e.g. Upper body A or lunchtime walk"
          value={s.name}
          onChange={(e) => update({ name: e.target.value })}
        />
      </label>
      {!routine && (
        <div className={rowClass}>
          <label>
            Started{" "}
            <input
              type="datetime-local"
              className={input}
              value={new Date(
                Date.parse(s.started_at) -
                  new Date(s.started_at).getTimezoneOffset() * 60000,
              )
                .toISOString()
                .slice(0, 16)}
              onChange={(e) => {
                if (e.target.value)
                  update({
                    started_at: new Date(e.target.value).toISOString(),
                  });
              }}
            />
          </label>
          <label>
            Duration (min){" "}
            <input
              className={input + " w-20"}
              type="number"
              min="0"
              value={s.duration_min ?? ""}
              onChange={(e) =>
                update({
                  duration_min:
                    e.target.value === "" ? null : Number(e.target.value),
                })
              }
            />
          </label>
          <label>
            <input
              type="checkbox"
              checked={s.counts_as_workout}
              onChange={(e) => update({ counts_as_workout: e.target.checked })}
            />{" "}
            Count toward workout goal
          </label>
        </div>
      )}
      {!routine && (
        <details>
          <summary>Session measurements</summary>
          <div className={rowClass}>
            {(
              [
                ["distance_km", "Distance (km)"],
                ["avg_hr", "Average heart rate (bpm)"],
                ["perceived", "Perceived effort (1–10)"],
              ] as const
            ).map(([key, label]) => (
              <label key={key}>
                {label}{" "}
                <input
                  className={input + " w-20"}
                  type="number"
                  step={key === "distance_km" ? "any" : "1"}
                  min={key === "distance_km" ? 0 : 1}
                  max={key === "perceived" ? 10 : undefined}
                  value={s[key] ?? ""}
                  onChange={(e) =>
                    update({
                      [key]:
                        e.target.value === "" ? null : Number(e.target.value),
                    })
                  }
                />
              </label>
            ))}
          </div>
        </details>
      )}
      {parts.map((part, i) => {
        const ex = exercises.find((e) => e.id === part.exercise_id);
        if (!ex) return null;
        return (
          <section
            key={i + "-" + ex.id}
            className={card}
            style={{ marginLeft: Math.min(3, part.depth || 0) * 12 }}
          >
            <div className={rowClass}>
              <h3 className="font-semibold">{ex.name}</h3>
              <input
                aria-label="Part label"
                className={input}
                placeholder="Optional lap, round or variation"
                value={part.label || ""}
                onChange={(e) => change(i, { label: e.target.value })}
              />
              {i > 0 && (
                <button
                  type="button"
                  className={button}
                  onClick={() => {
                    const next = parts.slice();
                    [next[i], next[i - 1]] = [next[i - 1], next[i]];
                    update({ parts: normalizeDepth(next) });
                  }}
                >
                  Move up
                </button>
              )}
              {i > 0 && (
                <button
                  type="button"
                  className={button}
                  onClick={() =>
                    update({
                      parts: normalizeDepth(
                        parts.map((p, j) =>
                          j === i
                            ? {
                                ...p,
                                depth: p.depth
                                  ? 0
                                  : Math.min(12, (parts[i - 1].depth || 0) + 1),
                              }
                            : p,
                        ),
                      ),
                    })
                  }
                >
                  {part.depth ? "Unnest" : "Nest"}
                </button>
              )}
              <button
                type="button"
                className={button}
                onClick={() =>
                  update({
                    parts: normalizeDepth(parts.filter((_, j) => j !== i)),
                  })
                }
              >
                {routine ? "Remove exercise" : "Skip / remove"}
              </button>
            </div>
            {!routine && (
              <>
                <details>
                  <summary>Last results</summary>
                  <History host={host} exercise={ex} compact exclude={s.id} />
                </details>
                {!!part.targets?.length && (
                  <div className="text-sm text-text-muted">
                    Planned:{" "}
                    {part.targets
                      .map((v) => describe(v, ex.fields))
                      .join(" / ")}
                  </div>
                )}
              </>
            )}
            <Efforts
              rows={(routine ? part.targets : part.results) || []}
              fields={ex.fields}
              target={routine}
              onChange={(rows) =>
                change(i, routine ? { targets: rows } : { results: rows })
              }
            />
          </section>
        );
      })}
      <div className={rowClass}>
        <select
          aria-label="Exercise library"
          className={input}
          value={pick}
          onChange={(e) => setPick(e.target.value)}
        >
          <option value="">Choose exercise or activity</option>
          {exercises.map((e) => (
            <option key={e.id} value={e.id}>
              {e.name}
            </option>
          ))}
        </select>
        <button
          type="button"
          disabled={!pick}
          className={button}
          onClick={() => {
            update({
              parts: [
                ...parts,
                { exercise_id: Number(pick), targets: [], results: [] },
              ],
            });
            setPick("");
          }}
        >
          Add to {routine ? "template" : "session"}
        </button>
        <button type="button" className={button} onClick={onNew}>
          Create exercise
        </button>
      </div>
      {!routine && (
        <label>
          Session notes{" "}
          <input
            className={input}
            value={s.notes}
            onChange={(e) => update({ notes: e.target.value })}
          />
        </label>
      )}
      {err && <p role="alert">{err}</p>}
      <div className={rowClass}>
        <button className={routine ? primary : button} disabled={busy}>
          {routine
            ? "Save template"
            : s.state === "finished"
              ? "Save changes"
              : "Save progress"}
        </button>
        {!routine && s.state !== "finished" && (
          <button
            type="button"
            disabled={busy || !s.name.trim()}
            className={primary}
            onClick={() => save(true)}
          >
            Finish session
          </button>
        )}
        <button
          type="button"
          className={button}
          onClick={() => {
            if (
              JSON.stringify(initial) === JSON.stringify(s) ||
              confirm("Discard unsaved changes?")
            )
              onCancel();
          }}
        >
          Close editor
        </button>
      </div>
    </form>
  );
}
function normalizeDepth(parts: Part[]) {
  let previous = -1;
  return parts.map((part) => {
    previous = Math.min(part.depth || 0, previous + 1);
    return { ...part, depth: previous };
  });
}
