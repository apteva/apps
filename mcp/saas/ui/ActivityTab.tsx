import { useState } from "react";
import type { Nav } from "./SaaSPanel";
import { fmtAgo, statusLabel, useApi, useLoad } from "./lib";
import type { ActivityItem } from "./lib";
import { Badge, Button, CONTROL, Card, Empty, Notice, grid } from "./parts";

const KINDS = [
  { id: "", label: "Everything" },
  { id: "event", label: "Events" },
  { id: "fulfillment", label: "Fulfillment" },
  { id: "checkout", label: "Checkouts" },
  { id: "plan_change", label: "Plan changes" },
];
const PAGE = 50;

export function ActivityTab({ go }: { go: (n: Nav) => void }) {
  const api = useApi();
  const [kind, setKind] = useState("");
  const [problems, setProblems] = useState(false);
  const [offset, setOffset] = useState(0);
  const data = useLoad(() => api.call<{ items: ActivityItem[]; has_more: boolean }>("saas_activity_list", {
    kind: kind || undefined, problems, limit: PAGE, offset,
  }), [api, kind, problems, offset]);
  return (
    <div className="p-5 space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <div style={{ width: 180 }}>
          <select aria-label="Filter activity" value={kind} onChange={(e) => { setKind(e.target.value); setOffset(0); }} className={CONTROL}>
            {KINDS.map((k) => <option key={k.id} value={k.id}>{k.label}</option>)}
          </select>
        </div>
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={problems} onChange={(e) => { setProblems(e.target.checked); setOffset(0); }} />
          Only failures
        </label>
        <Button onClick={() => data.reload()}>Refresh</Button>
      </div>
      {data.error && <Notice kind="error">{data.error}</Notice>}
      <Card padded={false}>
        <ActivityList items={data.data?.items || []} loading={data.loading && !data.data} showAccount
          onAccount={(id) => go({ tab: "accounts", accountId: id })} />
        <nav className="flex items-center gap-2 px-4 py-2 border-t border-border">
          <Button disabled={offset === 0 || data.loading} onClick={() => setOffset(Math.max(0, offset - PAGE))}>Newer</Button>
          <Button disabled={!data.data?.has_more || data.loading} onClick={() => setOffset(offset + PAGE)}>Older</Button>
        </nav>
      </Card>
    </div>
  );
}

function describe(item: ActivityItem): string {
  switch (item.kind) {
    case "fulfillment": return "Action";
    case "checkout": return "Checkout";
    case "plan_change": return `Plan ${item.type}`;
    default: return "Event";
  }
}

export function ActivityList({ items, loading, showAccount, onAccount }: {
  items: ActivityItem[];
  loading: boolean;
  showAccount: boolean;
  onAccount?: (id: string) => void;
}) {
  const [open, setOpen] = useState<string>("");
  if (loading) return <Empty>Loading...</Empty>;
  if (items.length === 0) return <Empty>Nothing yet.</Empty>;
  const cols = showAccount ? "80px 130px minmax(0, 1fr) 160px 90px" : "80px 130px minmax(0, 1fr) 90px";
  return (
    <ul className="divide-y divide-border">
      {items.map((item) => {
        const id = `${item.kind}:${item.id}`;
        return (
          <li key={id}>
            <button type="button" onClick={() => setOpen(open === id ? "" : id)}
              style={grid(cols, 12)} className="w-full text-left px-4 py-2 hover:bg-bg-hover items-center text-sm">
              <span className="text-xs text-text-dim" title={item.at}>{fmtAgo(item.at)}</span>
              <span className="text-xs text-text-dim truncate">{describe(item)}</span>
              <span className="min-w-0">
                <span className="block truncate font-mono text-xs">{item.kind === "fulfillment" ? `${statusLabel(item.type)}: ${item.title}` : item.title}</span>
                {item.error && <span className="block truncate text-xs text-red">{item.error}</span>}
              </span>
              {showAccount && (
                <span className="truncate font-mono text-xs">
                  {item.account_id && onAccount ? (
                    <span role="link" tabIndex={0} className="hover:text-accent"
                      onClick={(e) => { e.stopPropagation(); onAccount(item.account_id!); }}
                      onKeyDown={(e) => { if (e.key === "Enter") { e.stopPropagation(); onAccount(item.account_id!); } }}>
                      {item.account_slug || item.account_id}
                    </span>
                  ) : item.account_slug || ""}
                </span>
              )}
              <span>{item.status ? <Badge status={item.status} /> : null}</span>
            </button>
            {open === id && (
              <div className="px-4 pb-3">
                <pre className="text-xs font-mono whitespace-pre-wrap break-all bg-bg-input border border-border rounded p-2 text-text-dim">
                  {JSON.stringify({ id: item.id, at: item.at, type: item.type, status: item.status, error: item.error || undefined, ...(item.detail ? { detail: item.detail } : {}) }, null, 2)}
                </pre>
              </div>
            )}
          </li>
        );
      })}
    </ul>
  );
}
