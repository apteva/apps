import { useEffect, useState } from "react";
import {
  button,
  call,
  card,
  describe,
  field,
  input,
  presets,
  primary,
  rowClass,
} from "./activityTypes";
import type { Exercise, Field, Host, Session } from "./activityTypes";

import Progress from "./Progress";

export function History({
  host,
  exercise,
  compact = false,
  exclude,
}: {
  host: Host;
  exercise: Exercise;
  compact?: boolean;
  exclude?: number;
}) {
  const [entries, setEntries] = useState<Session[]>([]),
    [page, setPage] = useState(0),
    [more, setMore] = useState(false),
    [error, setError] = useState("");
  const limit = compact ? 2 : 15;
  useEffect(() => {
    let live = true;
    setError("");
    call<Session[]>(host, "exercise_history", {
      exercise_id: exercise.id,
      offset: page * limit,
      limit: limit + 1,
    })
      .then((data) => {
        if (live) {
          setMore(data.length > limit);
          const visible = data.slice(0, limit).filter((s) => s.id !== exclude);
          setEntries(compact ? visible.slice(0, 1) : visible);
        }
      })
      .catch((e) => {
        if (live) setError(e.message);
      });
    return () => {
      live = false;
    };
  }, [host, exercise.id, page, exclude, compact]);
  return (
    <div className="space-y-2 text-sm">
      {error && <p role="alert">{error}</p>}
      {entries.length === 0 && !error && (
        <p className="text-text-muted">No previous results.</p>
      )}
      {!compact && <Progress exercise={exercise} sessions={entries} />}
      {entries.map((s) => (
        <div key={s.id}>
          <strong>
            {new Date(s.started_at).toLocaleDateString()} · {s.name}
          </strong>
          {s.parts
            .filter((p) => p.exercise_id === exercise.id)
            .flatMap((p, j) =>
              (p.results || []).map((v, i) => (
                <div key={j + "-" + i} className="text-text-muted">
                  {p.label && p.label + " · "}
                  {describe(v, exercise.fields)}
                </div>
              )),
            )}
        </div>
      ))}
      {!compact && (
        <div className={rowClass}>
          {page > 0 && (
            <button className={button} onClick={() => setPage(page - 1)}>
              Newer
            </button>
          )}
          {more && (
            <button className={button} onClick={() => setPage(page + 1)}>
              Older
            </button>
          )}
        </div>
      )}
    </div>
  );
}
export function ExerciseEditor({
  exercise,
  onSave,
  onCancel,
}: {
  exercise?: Exercise;
  onSave: (e: Exercise) => Promise<void>;
  onCancel: () => void;
}) {
  const [name, setName] = useState(exercise?.name || ""),
    [aliases, setAliases] = useState(exercise?.aliases.join(", ") || ""),
    [fields, setFields] = useState<Field[]>(
      exercise?.fields || presets.Bodyweight,
    ),
    [preset, setPreset] = useState("Bodyweight");
  const [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const change = (i: number, patch: Partial<Field>) =>
    setFields(fields.map((f, j) => (i === j ? { ...f, ...patch } : f)));
  return (
    <form
      className={card}
      onSubmit={async (e) => {
        e.preventDefault();
        setBusy(true);
        try {
          await onSave({
            id: exercise?.id || 0,
            version: exercise?.version || 0,
            name,
            fields,
            aliases: aliases
              .split(",")
              .map((a) => a.trim())
              .filter(Boolean),
          });
        } catch (err) {
          setError((err as Error).message);
        } finally {
          setBusy(false);
        }
      }}
    >
      <h3 className="font-semibold">
        {exercise ? "Edit exercise" : "New exercise or activity"}
      </h3>
      <div className={rowClass}>
        <label>
          Name{" "}
          <input
            required
            autoFocus
            className={input}
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="e.g. Pull-up"
          />
        </label>
        <label>
          Aliases{" "}
          <input
            className={input}
            value={aliases}
            onChange={(e) => setAliases(e.target.value)}
            placeholder="Comma separated"
          />
        </label>
      </div>
      {!exercise && (
        <label>
          Starting fields{" "}
          <select
            className={input}
            value={preset}
            onChange={(e) => {
              setPreset(e.target.value);
              setFields(presets[e.target.value]);
            }}
          >
            {Object.keys(presets).map((n) => (
              <option key={n}>{n}</option>
            ))}
          </select>
        </label>
      )}
      {fields.map((f, i) => {
        const locked = i < (exercise?.fields.length || 0);
        return (
          <div key={i} className={rowClass}>
            <input
              aria-label="Measurement name"
              required
              disabled={locked}
              className={input}
              value={f.key}
              placeholder="Measurement"
              onChange={(e) => change(i, { key: e.target.value })}
            />
            <select
              aria-label="Value type"
              disabled={locked}
              className={input}
              value={f.type}
              onChange={(e) =>
                change(i, { type: e.target.value as Field["type"] })
              }
            >
              <option>number</option>
              <option>text</option>
              <option>boolean</option>
            </select>
            <input
              aria-label="Unit"
              disabled={locked}
              className={input}
              value={f.unit || ""}
              placeholder="Unit (optional)"
              onChange={(e) => change(i, { unit: e.target.value })}
            />
            {!locked && (
              <button
                type="button"
                className={button}
                onClick={() => setFields(fields.filter((_, j) => j !== i))}
              >
                Remove
              </button>
            )}
          </div>
        );
      })}
      <button
        type="button"
        className={button}
        onClick={() => setFields([...fields, field("")])}
      >
        Add measurement
      </button>
      {error && <p role="alert">{error}</p>}
      <div className={rowClass}>
        <button disabled={busy} className={primary}>
          Save exercise
        </button>
        <button type="button" className={button} onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}
