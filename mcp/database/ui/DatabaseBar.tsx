// The bar that picks which database a tab works on. Data and Settings share
// it so switching database looks and behaves the same everywhere.

import type { ReactNode } from "react";
import { fmtBytes } from "./lib";
import type { Database } from "./lib";
import { CONTROL_INLINE, Tag } from "./parts";

export function DatabaseBar({ databases, value, onChange, bytes, children }: {
  databases: Database[];
  value: string;
  onChange: (name: string) => void;
  bytes?: number | null;
  children?: ReactNode;
}) {
  const db = databases.find((d) => d.name === value);
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3 border-b border-border">
      <label className="inline-flex items-center gap-2 text-sm">
        <span className="text-text-dim">Database</span>
        <select className={`${CONTROL_INLINE} font-mono text-sm`} value={value} onChange={(e) => onChange(e.target.value)} aria-label="Database" style={{ minWidth: 260 }}>
          {databases.map((d) => <option key={d.id} value={d.name}>{d.name}</option>)}
        </select>
      </label>
      {db && (
        <span className="inline-flex items-center gap-2 text-xs text-text-dim">
          <Tag kind={db.adapter === "aptevadb" ? "aptevadb" : undefined}>{db.adapter}</Tag>
          {db.engine && db.engine !== "local" && <Tag>{db.engine}</Tag>}
          {db.moving && <Tag kind="moving">moving</Tag>}
          {bytes !== undefined && <span className="tabular-nums">{fmtBytes(bytes)} on disk</span>}
        </span>
      )}
      {children}
    </div>
  );
}
