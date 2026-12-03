import { useEffect, useState } from "react";

export interface FunctionInfo { id: number; name: string; status?: string; runtime?: string; description?: string | null }
export interface AppInfo { name: string; display_name?: string; status?: string; description?: string }
export interface Catalog { functions: FunctionInfo[]; apps: AppInfo[]; loading: boolean; error: string }

// One fetch per project for the life of the page; reopening a drawer reuses it.
const cache = new Map<string, Promise<Omit<Catalog, "loading">>>();

async function loadFunctions(projectId: string): Promise<FunctionInfo[]> {
  const out: FunctionInfo[] = [];
  let cursor = "";
  for (let page = 0; page < 10; page++) {
    const q = new URLSearchParams({ project_id: projectId, limit: "500", ...(cursor ? { cursor } : {}) });
    const r = await fetch(`/api/apps/functions/functions?${q}`, { credentials: "same-origin" });
    if (r.status === 404) return out; // Functions app not installed
    if (!r.ok) throw new Error(`Functions: ${r.status}`);
    const body = await r.json();
    out.push(...((body.functions || []) as FunctionInfo[]));
    cursor = body.next_cursor ? String(body.next_cursor) : "";
    if (!cursor) break;
  }
  return out.sort((a, b) => a.name.localeCompare(b.name));
}

async function loadApps(projectId: string): Promise<AppInfo[]> {
  const r = await fetch(`/api/apps?project_id=${encodeURIComponent(projectId)}`, { credentials: "same-origin" });
  if (!r.ok) throw new Error(`Apps: ${r.status}`);
  const body = await r.json();
  const rows: AppInfo[] = Array.isArray(body) ? body : body.apps || body.installs || [];
  const seen = new Set<string>();
  return rows.filter((a) => a.name && !seen.has(a.name) && seen.add(a.name)).sort((a, b) => (a.display_name || a.name).localeCompare(b.display_name || b.name));
}

export function useCatalog(projectId: string): Catalog {
  const [state, setState] = useState<Catalog>({ functions: [], apps: [], loading: true, error: "" });
  useEffect(() => {
    let live = true;
    let p = cache.get(projectId);
    if (!p) {
      p = Promise.allSettled([loadFunctions(projectId), loadApps(projectId)]).then(([f, a]) => ({
        functions: f.status === "fulfilled" ? f.value : [],
        apps: a.status === "fulfilled" ? a.value : [],
        error: [f, a].filter((x) => x.status === "rejected").map((x) => String((x as PromiseRejectedResult).reason?.message || x)).join("; "),
      }));
      cache.set(projectId, p);
      p.then((v) => { if (v.error) cache.delete(projectId); });
    }
    p.then((v) => { if (live) setState({ ...v, loading: false }); });
    return () => { live = false; };
  }, [projectId]);
  return state;
}
