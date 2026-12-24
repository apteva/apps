// Database project page: Overview, Data, Performance, Backups and Settings.
// Each tab loads only its own data while it is open.

import { useCallback, useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import { BackupsTab } from "./BackupsTab";
import { CreateDatabaseDialog } from "./CreateDialogs";
import { DataTab } from "./DataTab";
import { ApiContext, RefreshContext, fmtAgo, makeApi, plural, useLoad } from "./lib";
import type { BackupList, Database } from "./lib";
import { lastBackup as latestBackup } from "./health";
import { OverviewTab } from "./OverviewTab";
import { Button, Notice, Tabs } from "./parts";
import { PerformanceTab } from "./PerformanceTab";
import { SettingsTab } from "./SettingsTab";

interface NativePanelProps {
  projectId: string;
  installId: number;
}

export type Tab = "overview" | "data" | "performance" | "backups" | "settings";
export type DataView = "records" | "query" | "indexes" | "schema";

export interface Nav {
  tab: Tab;
  database?: string;
  collection?: string;
  view?: DataView;
}

/** The tab and database a link asked for (?tab=performance&database=crm). */
export function initialNav(search: string): Nav {
  const q = new URLSearchParams(search.startsWith("?") ? search.slice(1) : search);
  const tab = q.get("tab") as Tab | null;
  const database = q.get("database") || undefined;
  return { tab: tab && TABS.some((t) => t.id === tab) ? tab : "overview", ...(database ? { database } : {}) };
}

const TABS: Array<{ id: Tab; label: string }> = [
  { id: "overview", label: "Overview" },
  { id: "data", label: "Data" },
  { id: "performance", label: "Performance" },
  { id: "backups", label: "Backups" },
  { id: "settings", label: "Settings" },
];

export default function DatabasePanel({ projectId, installId }: NativePanelProps) {
  const api = useMemo(() => makeApi(projectId, installId), [projectId, installId]);
  const [nav, setNav] = useState<Nav>(() => initialNav(typeof window === "undefined" ? "" : window.location.search));
  const [creating, setCreating] = useState(false);
  const databases = useLoad(() => api.call<Database[]>("databases_list"), [api]);
  const backups = useLoad(() => api.call<BackupList>("backups_list"), [api]);
  const list = databases.data || [];
  const lastBackup = latestBackup(backups.data);
  const backingUp = !!backups.data?.backups.some((b) => b.state === "running");
  const [refreshes, setRefreshes] = useState(0);

  useEffect(() => {
    if (!backingUp) return;
    const timer = setInterval(backups.reload, 2000);
    return () => clearInterval(timer);
  }, [backingUp, backups.reload]);

  const go = useCallback((next: Nav) => setNav(next), []);
  const refresh = useCallback(() => { databases.reload(); backups.reload(); setRefreshes((n) => n + 1); }, [databases.reload, backups.reload]);

  const summary = databases.loading && !databases.data
    ? "Loading..."
    : [
      plural(list.length, "database"),
      lastBackup ? `last backup ${fmtAgo(lastBackup.finished || lastBackup.started)}` : "no backup yet",
      list.some((d) => d.moving) ? "a move is running" : "",
    ].filter(Boolean).join(" · ");

  return (
    <ApiContext.Provider value={api}>
    <RefreshContext.Provider value={refreshes}>
      <div className="h-full min-h-0 flex flex-col bg-bg text-text">
        <header className="flex flex-wrap items-center gap-x-4 px-5 pt-4 border-b border-border">
          <div className="min-w-0 pb-3">
            <h1 className="text-base font-semibold">Database</h1>
            <p className="text-xs text-text-dim">{summary}</p>
          </div>
          <div className="self-end">
            <Tabs label="Database sections" tabs={TABS} value={nav.tab} onChange={(tab) => go({ ...nav, tab })} />
          </div>
          <div className="ml-auto flex items-center gap-2 pb-3">
            <Button onClick={refresh}>Refresh</Button>
            <Button kind="primary" onClick={() => setCreating(true)}>New database</Button>
          </div>
        </header>
        {databases.error && <div className="px-5 pt-3"><Notice kind="error">{databases.error}</Notice></div>}
        <main className="flex-1 min-h-0 overflow-hidden flex flex-col">
          {nav.tab === "overview" && <Scroll><OverviewTab databases={list} loading={databases.loading} backups={backups.data} go={go} onCreate={() => setCreating(true)} /></Scroll>}
          {nav.tab === "data" && <DataTab databases={list} loading={databases.loading} nav={nav} go={go} onCreateDatabase={() => setCreating(true)} onDatabasesChanged={databases.reload} />}
          {nav.tab === "performance" && <Scroll><PerformanceTab databases={list} database={nav.database} go={go} /></Scroll>}
          {nav.tab === "backups" && <Scroll><BackupsTab list={backups} /></Scroll>}
          {nav.tab === "settings" && <Scroll><SettingsTab databases={list} nav={nav} go={go} onDatabasesChanged={databases.reload} /></Scroll>}
        </main>
        {creating && (
          <CreateDatabaseDialog
            onClose={() => setCreating(false)}
            onCreated={(name) => { setCreating(false); databases.reload(); go({ tab: "data", database: name }); }}
          />
        )}
      </div>
    </RefreshContext.Provider>
    </ApiContext.Provider>
  );
}

function Scroll({ children }: { children: ReactNode }) {
  return <div className="flex-1 min-h-0 overflow-y-auto">{children}</div>;
}
