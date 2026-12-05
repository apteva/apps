export type Field = {
  key: string;
  type: "number" | "text" | "boolean";
  unit?: string;
};
export type Exercise = {
  id: number;
  version: number;
  name: string;
  fields: Field[];
  aliases: string[];
};
export type Values = Record<string, number | boolean | string>;
export type Part = {
  exercise_id: number;
  label?: string;
  depth?: number;
  targets?: Values[];
  results?: Values[];
};
export type Routine = {
  id: number;
  version: number;
  name: string;
  parts: Part[];
};
export type Session = Routine & {
  state: "active" | "finished";
  started_at: string;
  duration_min: number | null;
  distance_km?: number | null;
  avg_hr?: number | null;
  perceived?: number | null;
  counts_as_workout: boolean;
  notes: string;
};
export type Host = { appName: string; installId: number; projectId: string };
export function endpoint(host: Host, path: string) {
  const url = new URL(
    "/api/apps/" + encodeURIComponent(host.appName || "health") + path,
    window.location.origin,
  );
  if (host.installId)
    url.searchParams.set("install_id", String(host.installId));
  if (host.projectId) url.searchParams.set("project_id", host.projectId);
  return url.pathname + url.search;
}
export async function call<T>(
  host: Host,
  op: string,
  args: object = {},
): Promise<T> {
  const response = await fetch(endpoint(host, "/activities/" + op), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(args),
  });
  if (!response.ok) throw new Error((await response.text()).trim());
  return response.json();
}
export const field = (
  key: string,
  unit = "",
  type: Field["type"] = "number",
): Field => ({ key, unit, type });
export const presets: Record<string, Field[]> = {
  Bodyweight: [
    field("Reps"),
    field("Added load", "kg"),
    field("Assistance", "kg"),
    field("Band", "", "text"),
    field("Variation", "", "text"),
  ],
  Strength: [field("Reps"), field("Load", "kg"), field("Side", "", "text")],
  Endurance: [
    field("Distance", "km"),
    field("Duration", "min"),
    field("Ascent", "m"),
  ],
  Intervals: [
    field("Distance", "m"),
    field("Time", "s"),
    field("Rest", "s"),
    field("Stroke", "", "text"),
  ],
  "Timed hold": [field("Duration", "s"), field("Side", "", "text")],
  Match: [
    field("Score for"),
    field("Score against"),
    field("Format", "", "text"),
  ],
  Attempts: [field("Grade", "", "text"), field("Completed", "", "boolean")],
  Duration: [field("Duration", "min")],
  Custom: [],
};
export function describe(row: Values, fields: Field[]) {
  return (
    fields
      .filter((f) => row[f.key] !== undefined)
      .map(({ key, unit }) =>
        [
          key,
          typeof row[key] === "boolean" ? (row[key] ? "yes" : "no") : row[key],
          unit,
        ]
          .filter((v) => v !== undefined && v !== "")
          .join(" "),
      )
      .join(" · ") || "Completed"
  );
}
export const input =
  "border border-border rounded bg-bg-input px-2 py-1 text-sm max-w-full";
export const button =
  "border border-border rounded px-3 py-1 text-sm text-text hover:bg-bg-card";
export const primary =
  "bg-accent text-white rounded px-3 py-1 text-sm font-medium";
export const card = "border border-border rounded p-3 space-y-3";
export const rowClass = "flex flex-wrap items-center gap-2";
export function newSession(): Session {
  return {
    id: 0,
    version: 0,
    name: "",
    parts: [],
    state: "active",
    started_at: new Date().toISOString(),
    duration_min: null,
    counts_as_workout: true,
    notes: "",
  };
}
