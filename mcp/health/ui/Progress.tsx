import { useState } from "react";
import type { Exercise, Session, Values } from "./activityTypes";
import { input, rowClass } from "./activityTypes";
const units: Record<string, [string, number][]> = {
  kg: [
    ["kg", 1],
    ["lb", 2.20462262],
  ],
  lb: [
    ["lb", 1],
    ["kg", 0.45359237],
  ],
  km: [
    ["km", 1],
    ["mi", 0.62137119],
  ],
  m: [
    ["m", 1],
    ["km", 0.001],
  ],
  s: [
    ["s", 1],
    ["min", 1 / 60],
  ],
  min: [
    ["min", 1],
    ["h", 1 / 60],
  ],
};
function loadMode(row: Values) {
  if (Number(row.Assistance) > 0 || row.Band) return "Assisted";
  if (Number(row["Added load"]) > 0) return "Weighted";
  return "Bodyweight";
}
export default function Progress({
  exercise,
  sessions,
}: {
  exercise: Exercise;
  sessions: Session[];
}) {
  const numeric = exercise.fields.filter((f) => f.type === "number");
  const [metric, setMetric] = useState(numeric[0]?.key || ""),
    [agg, setAgg] = useState("max"),
    [mode, setMode] = useState("All variations"),
    [unit, setUnit] = useState("");
  const distance = exercise.fields.find(
    (f) =>
      f.key.toLowerCase() === "distance" &&
      ["km", "m", "mi"].includes(f.unit || ""),
  );
  const duration = exercise.fields.find(
    (f) =>
      ["duration", "time"].includes(f.key.toLowerCase()) &&
      ["s", "min", "h"].includes(f.unit || ""),
  );
  const pace = metric === "$pace";
  const selected = numeric.find((f) => f.key === metric);
  const from = pace ? "min/km" : selected?.unit || "";
  const choices = units[from] || [[from, 1]];
  const chosen = choices.find(([label]) => label === unit) || choices[0];
  const points = sessions.flatMap((s) => {
    const rows = s.parts
      .filter((p) => p.exercise_id === exercise.id)
      .flatMap((p) => p.results || [])
      .filter((r) => mode === "All variations" || mode === loadMode(r));
    let value: number;
    if (pace && duration && distance) {
      let km = 0,
        minutes = 0;
      for (const r of rows) {
        const t = r[duration.key],
          d = r[distance.key];
        if (typeof t !== "number" || typeof d !== "number" || d <= 0 || t < 0)
          continue;
        km +=
          d *
          (distance.unit === "m"
            ? 0.001
            : distance.unit === "mi"
              ? 1.609344
              : 1);
        minutes +=
          t * (duration.unit === "s" ? 1 / 60 : duration.unit === "h" ? 60 : 1);
      }
      if (km <= 0) return [];
      value = minutes / km;
    } else {
      const values = rows
        .map((r) => r[metric])
        .filter((v): v is number => typeof v === "number");
      if (!values.length) return [];
      if (agg === "max") value = values.reduce((a, b) => Math.max(a, b));
      else if (agg === "min") value = values.reduce((a, b) => Math.min(a, b));
      else
        value =
          values.reduce((a, b) => a + b, 0) /
          (agg === "mean" ? values.length : 1);
    }
    return [{ session: s, value: value * Number(chosen[1]) }];
  });
  if (numeric.length === 0 || sessions.length === 0) return null;
  return (
    <details className="space-y-2">
      <summary>Compare sessions</summary>
      <div className={rowClass}>
        <select
          aria-label="Compare measurement"
          className={input}
          value={metric}
          onChange={(e) => {
            setMetric(e.target.value);
            setUnit("");
          }}
        >
          {numeric.map((f) => (
            <option key={f.key}>{f.key}</option>
          ))}
          {distance && duration && <option value="$pace">Pace</option>}
        </select>
        {!pace && (
          <select
            aria-label="Summary per session"
            className={input}
            value={agg}
            onChange={(e) => setAgg(e.target.value)}
          >
            <option value="max">Highest per session</option>
            <option value="min">Lowest per session</option>
            <option value="sum">Total per session</option>
            <option value="mean">Average per effort</option>
          </select>
        )}
        {choices.length > 1 && (
          <select
            aria-label="Display unit"
            className={input}
            value={chosen[0]}
            onChange={(e) => setUnit(e.target.value)}
          >
            {choices.map(([label]) => (
              <option key={label}>{label}</option>
            ))}
          </select>
        )}
        {exercise.fields.some(
          (f) => f.key === "Assistance" || f.key === "Added load",
        ) && (
          <select
            aria-label="Compare variation"
            className={input}
            value={mode}
            onChange={(e) => setMode(e.target.value)}
          >
            {["All variations", "Bodyweight", "Weighted", "Assisted"].map(
              (m) => (
                <option key={m}>{m}</option>
              ),
            )}
          </select>
        )}
      </div>
      {points.length === 0 ? (
        <p>No matching measurements on this page.</p>
      ) : (
        <table className="text-sm">
          <thead>
            <tr>
              <th>Session</th>
              <th>
                {pace ? "Pace" : metric} {chosen[0]}
              </th>
            </tr>
          </thead>
          <tbody>
            {points.map(({ session, value }) => (
              <tr key={session.id}>
                <td className="pr-3">
                  {new Date(session.started_at).toLocaleDateString()} ·{" "}
                  {session.name}
                </td>
                <td>{Number(value.toFixed(2))}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </details>
  );
}
