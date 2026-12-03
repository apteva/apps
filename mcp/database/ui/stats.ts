// Loads collection_stats for every database, one at a time. Results are
// cached by the app for 30 s, so tabs can call this freely.

import { useEffect, useState } from "react";
import type { Api, Database, DatabaseStats } from "./lib";

export interface AllStats {
  byName: Record<string, DatabaseStats>;
  errors: Record<string, string>;
  pending: number;
}

export function useAllStats(api: Api, databases: Database[], tick = 0): AllStats {
  const [state, setState] = useState<AllStats>({ byName: {}, errors: {}, pending: 0 });
  const names = databases.map((d) => d.name).join("\n");
  useEffect(() => {
    let cancelled = false;
    const queue = names ? names.split("\n") : [];
    setState((s) => ({ ...s, pending: queue.length }));
    const worker = async () => {
      for (let name = queue.shift(); name !== undefined; name = queue.shift()) {
        const db = name;
        try {
          const v = await api.call<DatabaseStats>("collection_stats", { database: db });
          if (!cancelled) setState((s) => ({ byName: { ...s.byName, [db]: v }, errors: s.errors, pending: s.pending - 1 }));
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
  }, [api, names, tick]);
  return state;
}
