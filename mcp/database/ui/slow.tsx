// How a slow-query entry is described: its filter shape and its plan. Shared
// by the Performance tab and the Slow queries widget.

import { plural } from "./lib";
import type { SlowEntry } from "./lib";
import { Tag } from "./parts";

const WRITES = new Set(["insert", "update", "delete", "upsert"]);

export function shape(e: SlowEntry): string {
  const parts: string[] = [];
  if (e.where?.length) parts.push(`where ${e.where.join(" and ")}`);
  if (e.groupBy?.length) parts.push(`group by ${e.groupBy.join(", ")}`);
  if (e.orderBy?.length) parts.push(`order by ${e.orderBy.join(", ")}`);
  if (e.joins) parts.push(plural(e.joins, "join"));
  if (e.pipeline) parts.push("pipeline");
  if (e.limit) parts.push(`limit ${e.limit}`);
  return parts.join(" · ") || (WRITES.has(e.op) || e.op === "batch" || e.op === "get" ? "" : "all records");
}

/** A filtered read that used no index, so it read every record. */
export function isFullScan(e: SlowEntry): boolean {
  return !!e.plan && !e.plan.indexed && !!e.where?.length;
}

export function PlanTag({ e }: { e: SlowEntry }) {
  if (e.failed) return <Tag kind="error">failed</Tag>;
  if (e.forwarded) return <Tag>engine</Tag>;
  if (!e.plan) return WRITES.has(e.op) ? <Tag>write</Tag> : <Tag>no plan</Tag>;
  if (!e.where?.length && !e.plan.indexed) return <Tag title="No filter: every record is read by design">all records</Tag>;
  if (e.plan.indexed) return <Tag kind="indexed" title={e.plan.steps?.join("\n")}>{e.plan.index ? `index ${e.plan.index}` : "indexed"}</Tag>;
  return <Tag kind="scan" title={e.plan.steps?.join("\n")}>full scan</Tag>;
}
