// What needs attention in a project's databases. Shared by the Overview tab
// and the Database health widget so both raise the same items.

import type { Nav } from "./DatabasePanel";
import { fmtAgo, plural } from "./lib";
import type { BackupList, Database, EngineList, SlowEntry } from "./lib";
import { isFullScan } from "./slow";

export interface Attention { kind: "warn" | "error" | "info"; text: string; action?: { label: string; nav: Nav } }

const DAY = 24 * 3600 * 1000;

export function lastDay(entries: SlowEntry[], now = Date.now()): SlowEntry[] {
  return entries.filter((e) => Date.parse(e.at) >= now - DAY);
}

export function lastBackup(backups: BackupList | null | undefined) {
  return backups?.backups.find((b) => b.state === "done" && b.databases.length > 0);
}

export function healthAttention({ databases, backups, slow, engines, now = Date.now() }: {
  databases: Database[];
  backups: BackupList | null | undefined;
  slow: SlowEntry[] | null | undefined;
  engines?: EngineList | null;
  now?: number;
}): Attention[] {
  const out: Attention[] = [];
  for (const d of databases) if (d.moving) out.push({ kind: "info", text: `${d.name} is moving to another engine and is unavailable until it finishes.`, action: { label: "Open settings", nav: { tab: "settings", database: d.name } } });
  for (const e of engines?.engines || []) if (!e.available && e.databases.length) out.push({ kind: "error", text: `Engine ${e.name} is not running; ${plural(e.databases.length, "database")} on it cannot be reached.`, action: { label: "Open settings", nav: { tab: "settings" } } });
  if (backups) {
    const done = lastBackup(backups);
    const latest = backups.backups[0];
    if (latest?.state === "failed") out.push({ kind: "error", text: `The last backup failed: ${latest.error || "no reason given"}.`, action: { label: "Open backups", nav: { tab: "backups" } } });
    if (!done && databases.length) out.push({ kind: "warn", text: "No backup yet.", action: { label: "Open backups", nav: { tab: "backups" } } });
    else if (done && Date.parse(done.finished || done.started) < now - 7 * DAY) out.push({ kind: "warn", text: `The last backup is ${fmtAgo(done.finished || done.started)}.`, action: { label: "Open backups", nav: { tab: "backups" } } });
  }
  const scans = lastDay(slow || [], now).filter(isFullScan);
  if (scans.length) out.push({ kind: "warn", text: `${plural(scans.length, "slow query", "slow queries")} in the last day read every record of a collection.`, action: { label: "Open performance", nav: { tab: "performance" } } });
  return out;
}
