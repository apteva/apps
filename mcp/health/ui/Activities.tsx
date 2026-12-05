import { useEffect, useRef, useState } from "react";
import {
  button,
  call,
  card,
  endpoint,
  input,
  newSession,
  primary,
  rowClass,
} from "./activityTypes";
import type { Exercise, Host, Routine, Session } from "./activityTypes";
import { ExerciseEditor, History } from "./ExerciseLibrary";
import { WorkoutEditor } from "./WorkoutEditor";
type Tab = "Sessions" | "Workout templates" | "Exercise library";
type Edit = { item: Session; routine: boolean; key: string };
export default function Activities({ host }: { host: Host }) {
  const [tab, setTab] = useState<Tab>("Sessions"),
    [exercises, setExercises] = useState<Exercise[]>([]),
    [routines, setRoutines] = useState<Routine[]>([]),
    [sessions, setSessions] = useState<Session[]>([]);
  const [edit, setEdit] = useState<Edit | null>(null),
    [exEdit, setExEdit] = useState<Exercise | null | undefined>(undefined),
    [selected, select] = useState(0),
    [filter, setFilter] = useState("");
  const [page, setPage] = useState(0),
    [more, setMore] = useState(false),
    [error, setError] = useState(""),
    [status, setStatus] = useState(""),
    [reload, setReload] = useState(0),
    [busy, setBusy] = useState(false);
  const [quick, setQuick] = useState(""),
    [undo, setUndo] = useState<{ id: number; version: number } | null>(null);
  const retry = useRef(new Map<string, string>());
  useEffect(() => {
    let live = true;
    Promise.all([
      call<Exercise[]>(host, "exercises_list"),
      call<Routine[]>(host, "routines_list"),
      call<Session[]>(host, "sessions_list", { limit: 21, offset: page * 20 }),
    ])
      .then(([e, r, s]) => {
        if (live) {
          setExercises(e);
          setRoutines(r);
          setSessions(s.slice(0, 20));
          setMore(s.length > 20);
          setError("");
        }
      })
      .catch((e) => {
        if (live) setError(e.message);
      });
    return () => {
      live = false;
    };
  }, [host, reload, page]);
  async function write(op: string, args: object) {
    const payload = JSON.stringify([op, args]);
    const id = retry.current.get(payload) || crypto.randomUUID();
    retry.current.set(payload, id);
    const out = await call<{ id: number; version: number }>(host, op, {
      ...args,
      request_id: id,
    });
    retry.current.delete(payload);
    setReload((r) => r + 1);
    return out;
  }
  function editor(item: Session, routine = false) {
    setStatus("");
    setEdit({ item, routine, key: crypto.randomUUID() });
  }
  async function start(r: Routine) {
    setBusy(true);
    try {
      const res = await write("session_save", { routine_id: r.id });
      const [s] = await call<Session[]>(host, "sessions_list", { id: res.id });
      editor(s);
      setTab("Sessions");
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  async function remove(op: string, item: Routine) {
    if (!confirm("Delete " + item.name + "?")) return;
    try {
      await write(op, { id: item.id, version: item.version });
      setStatus("Deleted.");
    } catch (e) {
      setError((e as Error).message);
    }
  }
  const current = exercises.find((e) => e.id === selected);
  return (
    <main className="p-4 overflow-auto space-y-4 text-text">
      <div role="status">{status}</div>
      {error && (
        <div role="alert">
          {error}{" "}
          <button className={button} onClick={() => setReload((r) => r + 1)}>
            Reload
          </button>
        </div>
      )}
      {exEdit !== undefined && (
        <ExerciseEditor
          exercise={exEdit || undefined}
          onCancel={() => setExEdit(undefined)}
          onSave={async (e) => {
            const out = await write("exercise_save", e);
            const saved = { ...e, ...out };
            setExercises((all) =>
              [...all.filter((x) => x.id !== out.id), saved].sort((a, b) =>
                a.name.localeCompare(b.name),
              ),
            );
            select(out.id);
            setExEdit(undefined);
            setStatus("Exercise saved.");
          }}
        />
      )}
      {edit && (
        <div hidden={exEdit !== undefined}>
          <WorkoutEditor
            key={edit.key}
            host={host}
            initial={edit.item}
            routine={edit.routine}
            exercises={exercises}
            onNew={() => setExEdit(null)}
            onCancel={() => setEdit(null)}
            onSave={async (s, finish) => {
              if (edit.routine) {
                await write("routine_save", {
                  id: s.id,
                  version: s.version,
                  name: s.name,
                  parts: s.parts,
                });
                setStatus("Template saved.");
                setEdit(null);
                return;
              }
              const updated = {
                ...s,
                state: finish ? ("finished" as const) : s.state,
              };
              const result = await write("session_save", updated);
              if (updated.state === "active") {
                setEdit({
                  ...edit,
                  item: { ...updated, ...result },
                  key: crypto.randomUUID(),
                });
                setStatus("Progress saved.");
              } else {
                setEdit(null);
                setStatus("Session saved.");
                setTab("Sessions");
                setPage(0);
              }
            }}
          />
        </div>
      )}
      {!edit && exEdit === undefined && (
        <>
          <nav className={rowClass}>
            {(
              ["Sessions", "Workout templates", "Exercise library"] as Tab[]
            ).map((t) => (
              <button
                key={t}
                aria-pressed={tab === t}
                className={tab === t ? primary : button}
                onClick={() => {
                  setTab(t);
                  setStatus("");
                }}
              >
                {t}
              </button>
            ))}
          </nav>
          {tab === "Sessions" && (
            <>
              <div className={rowClass}>
                <button
                  className={primary}
                  onClick={() => editor(newSession())}
                >
                  Start empty session
                </button>
                {routines.length > 0 && (
                  <select
                    aria-label="Start from template"
                    className={input}
                    value=""
                    disabled={busy}
                    onChange={(e) => {
                      const r = routines.find(
                        (r) => r.id === Number(e.target.value),
                      );
                      if (r) void start(r);
                    }}
                  >
                    <option value="">Start from template…</option>
                    {routines.map((r) => (
                      <option key={r.id} value={r.id}>
                        {r.name}
                      </option>
                    ))}
                  </select>
                )}
              </div>
              <form
                className={rowClass}
                onSubmit={async (e) => {
                  e.preventDefault();
                  if (!quick.trim()) return;
                  setBusy(true);
                  try {
                    const res = await write("activity_quick_log", {
                      text: quick,
                    });
                    setUndo(res);
                    setStatus("Activity logged.");
                    setQuick("");
                    setPage(0);
                  } catch (err) {
                    setError((err as Error).message);
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                <label>
                  Quick log{" "}
                  <input
                    required
                    className={input}
                    value={quick}
                    onChange={(e) => setQuick(e.target.value)}
                    placeholder="Pull-up 3x8 or Gardening | Duration=45 min"
                  />
                </label>
                <button className={button} disabled={busy}>
                  Log activity
                </button>
                {undo && (
                  <button
                    type="button"
                    className={button}
                    onClick={async () => {
                      try {
                        await write("session_delete", undo);
                        setUndo(null);
                        setStatus("Entry removed.");
                      } catch (e) {
                        setError((e as Error).message);
                      }
                    }}
                  >
                    Undo quick log
                  </button>
                )}
              </form>
              {sessions.length === 0 && <p>No activity sessions yet.</p>}
              {sessions.map((s) => (
                <article key={s.id} className={card}>
                  <div className={rowClass}>
                    <strong>{s.name}</strong>
                    <span>{new Date(s.started_at).toLocaleString()}</span>
                    {s.duration_min !== null && (
                      <span>{s.duration_min} min</span>
                    )}
                    <button className={button} onClick={() => editor(s)}>
                      {s.state === "active" ? "Resume" : "View / edit"}
                    </button>
                    <button
                      className={button}
                      onClick={() =>
                        editor({
                          ...s,
                          id: 0,
                          version: 0,
                          started_at: new Date().toISOString(),
                          duration_min: null,
                          distance_km: null,
                          avg_hr: null,
                          perceived: null,
                          state: "active",
                          notes: "",
                          parts: (s.parts || []).map((p) => ({
                            ...p,
                            targets: p.results?.length ? p.results : p.targets,
                            results: [],
                          })),
                        })
                      }
                    >
                      Repeat session
                    </button>
                    <button
                      className={button}
                      onClick={() => remove("session_delete", s)}
                    >
                      Delete
                    </button>
                  </div>
                </article>
              ))}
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
            </>
          )}
          {tab === "Workout templates" && (
            <>
              <button
                className={primary}
                onClick={() => editor(newSession(), true)}
              >
                Create workout template
              </button>
              {routines.map((r) => (
                <article key={r.id} className={card}>
                  <strong>{r.name}</strong>
                  <p>
                    {r.parts
                      .map(
                        (p) =>
                          exercises.find((e) => e.id === p.exercise_id)?.name,
                      )
                      .join(" · ")}
                  </p>
                  <div className={rowClass}>
                    <button
                      disabled={busy}
                      className={primary}
                      onClick={() => start(r)}
                    >
                      Start workout
                    </button>
                    <button
                      className={button}
                      onClick={() => editor({ ...newSession(), ...r }, true)}
                    >
                      Edit template
                    </button>
                    <button
                      className={button}
                      onClick={() => remove("routine_delete", r)}
                    >
                      Delete
                    </button>
                  </div>
                </article>
              ))}
            </>
          )}
          {tab === "Exercise library" && (
            <>
              <div className={rowClass}>
                <button className={primary} onClick={() => setExEdit(null)}>
                  Create exercise
                </button>
                <input
                  className={input}
                  aria-label="Search exercises"
                  placeholder="Search names or aliases"
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                />
              </div>
              <div className={rowClass}>
                {exercises
                  .filter((e) =>
                    [e.name, ...e.aliases]
                      .join(" ")
                      .toLowerCase()
                      .includes(filter.toLowerCase()),
                  )
                  .map((e) => (
                    <button
                      key={e.id}
                      className={e.id === selected ? primary : button}
                      onClick={() => select(e.id)}
                    >
                      {e.name}
                    </button>
                  ))}
              </div>
              {current && (
                <section className={card}>
                  <div className={rowClass}>
                    <h2 className="font-semibold">{current.name}</h2>
                    <button
                      className={button}
                      onClick={() => setExEdit(current)}
                    >
                      Edit exercise
                    </button>
                  </div>
                  <p>
                    {current.fields
                      .map((f) => f.key + (f.unit ? " (" + f.unit + ")" : ""))
                      .join(" · ")}
                  </p>
                  <h3>History</h3>
                  <History key={current.id} host={host} exercise={current} />
                  <ExerciseGoal
                    key={"goal" + current.id}
                    host={host}
                    exercise={current}
                  />
                </section>
              )}
            </>
          )}
        </>
      )}
    </main>
  );
}
function ExerciseGoal({ host, exercise }: { host: Host; exercise: Exercise }) {
  const [measure, setMeasure] = useState("sessions"),
    [target, setTarget] = useState("3"),
    [cadence, setCadence] = useState("weekly"),
    [status, setStatus] = useState("");
  return (
    <form
      className={rowClass}
      onSubmit={async (e) => {
        e.preventDefault();
        try {
          const res = await fetch(endpoint(host, "/goals"), {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              kind: "exercise:" + exercise.id + ":" + measure,
              op: "gte",
              target: Number(target),
              cadence,
            }),
          });
          if (!res.ok) throw Error(await res.text());
          setStatus("Goal saved.");
        } catch (e) {
          setStatus((e as Error).message);
        }
      }}
    >
      <label>
        Goal{" "}
        <select
          aria-label="Goal measurement"
          className={input}
          value={measure}
          onChange={(e) => setMeasure(e.target.value)}
        >
          <option value="sessions">Sessions</option>
          <option value="days">Distinct days</option>
          {exercise.fields
            .filter((f) => f.type === "number")
            .map((f) => (
              <option key={f.key} value={"sum:" + f.key}>
                Total {f.key} {f.unit}
              </option>
            ))}
        </select>
      </label>
      <input
        aria-label="Goal target"
        required
        type="number"
        step="any"
        min="0"
        className={input + " w-20"}
        value={target}
        onChange={(e) => setTarget(e.target.value)}
      />
      <select
        aria-label="Goal period"
        className={input}
        value={cadence}
        onChange={(e) => setCadence(e.target.value)}
      >
        <option value="weekly">per week</option>
        <option value="daily">per day</option>
      </select>
      <button className={button}>Save goal</button>
      <output>{status}</output>
    </form>
  );
}
