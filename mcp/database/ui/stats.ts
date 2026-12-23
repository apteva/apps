// Loads collection_stats for every database, one at a time. Results are
// cached by the app for 30 s, so tabs can call this freely.

import { useContext, useEffect, useRef, useState } from "react";
import { RefreshContext } from "./lib";
import type { Api, Database, DatabaseStats } from "./lib";

export interface AllStats {
  byName: Record<string, DatabaseStats>;
  errors: Record<string, string>;
  pending: number;
}

export function useAllStats(api: Api, databases: Database[], tick = 0): AllStats {
  const [state, setState] = useState<AllStats>({ byName: {}, errors: {}, pending: 0 });
  const names = databases.map((d) => d.name).join("\n");
  const refresh = useContext(RefreshContext);
  const seen = useRef({ tick, refresh });
  useEffect(() => {
    let cancelled = false;
    const again = seen.current.tick !== tick || seen.current.refresh !== refresh;
    seen.current = { tick, refresh };
    const queue = names ? names.split("\n") : [];
    // Forget databases that were dropped.
    const known = new Set(queue);
    const keep = <T,>(o: Record<string, T>) => Object.fromEntries(Object.entries(o).filter(([k]) => known.has(k)));
    setState((s) => ({ byName: keep(s.byName), errors: keep(s.errors), pending: queue.length }));
    const worker = async () => {
      for (let name = queue.shift(); name !== undefined; name = queue.shift()) {
        const db = name;
        try {
          const v = await api.call<DatabaseStats>("collection_stats", { database: db, ...(again ? { refresh: true } : {}) });
          if (!cancelled) setState((s) => {
            const { [db]: _, ...errors } = s.errors;
            return { byName: { ...s.byName, [db]: v }, errors, pending: s.pending - 1 };
          });
        } catch (e) {
          if (!cancelled) setState((s) => ({ byName: s.byName, errors: { ...s.errors, [db]: (e as Error).message }, pending: s.pending - 1 }));
        }
      }
    };
    // One database at a time: each already counts 4 collections in parallel,
    // and AptevaDB admits only a few queries at once, so more would queue the
    // counts past their budget.
    void worker();
    return () => { cancelled = true; };
  }, [api, names, tick, refresh]);
  return state;
}
