import { callTerminationLabel } from "../frontend/src/client";
import { duration, localTime, recordingStatusLabel, relative, statusClass, TERMINAL_STATUSES } from "./call-format";
import { handlerKind, handlerName, isFiltered, NO_FILTERS, type CallFilters, type ListedCall } from "./call-list";

interface Row extends ListedCall {
  endedAt: string;
  answeredBy: string;
  terminationReason: string;
  recordingMode: string;
  recordingStatus: string;
}

// Numbers have up to 15 digits, which take 9.6rem in a wide font such as Verdana.
const COLUMNS = "7.5rem 10rem 10rem minmax(6rem,1fr) 6rem 6rem";
// Below this the six columns no longer fit, so each call becomes a compact row.
const TABLE_WIDTH = 800;

function DirectionIcon({ direction }: { direction: string }) {
  const inbound = direction === "inbound";
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" role="img" aria-label={inbound ? "Inbound" : "Outbound"} className="shrink-0 text-text-dim">
      {inbound ? <path d="M17 7 7 17M7 9v8h8" /> : <path d="M7 17 17 7M9 7h8v8" />}
    </svg>
  );
}

function recordingText(call: Row): string {
  switch (call.recordingStatus) {
    case "": return call.recordingMode !== "always" ? "Off" : TERMINAL_STATUSES.has(call.status) && !call.answeredAt ? "Not recorded" : "Enabled";
    case "stored": return "Stored";
    case "importing": return "Copying";
    case "failed": return "Not stored";
    default: return recordingStatusLabel(call.recordingStatus);
  }
}

function Status({ call }: { call: Row }) {
  return (
    <span className="flex min-w-0 items-center gap-1.5">
      <DirectionIcon direction={call.direction} />
      <span className={`inline-flex min-w-0 items-center rounded border px-2 py-0.5 text-xs ${statusClass(call.status)}`}>
        <span className="truncate">{call.status || "unknown"}</span>
      </span>
    </span>
  );
}

function notes(call: Row): string[] {
  const out: string[] = [];
  if (call.terminationReason && call.terminationReason !== call.status.replaceAll("-", "_")) {
    out.push(callTerminationLabel({ reason: call.terminationReason }, typeof navigator !== "undefined" ? navigator.language : "en"));
  }
  if (call.answeredBy && call.answeredBy !== "human") out.push(`Answered by ${call.answeredBy}`);
  return out;
}

function CallRow({ call, now, compact }: { call: Row; now: number; compact: boolean }) {
  const handler = handlerName(call), kind = handlerKind(call), length = duration(call, now);
  const started = <span title={localTime(call.placedAt)}>{relative(call.placedAt, now) || "-"}</span>;
  if (compact) {
    return (
      <div className="min-w-0 space-y-1">
        <div className="flex items-center justify-between gap-2">
          <Status call={call} />
          <span className="shrink-0 text-xs text-text-muted">{started}</span>
        </div>
        <div className="flex flex-wrap items-baseline gap-x-2 text-sm tabular-nums">
          <span className="font-medium">{call.fromNumber || "-"}</span>
          <span className="text-text-muted">to {call.toNumber || "-"}</span>
        </div>
        <div className="flex flex-wrap gap-x-3 text-xs text-text-muted">
          {handler ? <span>{handler}{kind && kind !== handler ? ` (${kind})` : ""}</span> : null}
          {length ? <span className="tabular-nums">{length}</span> : null}
          <span>Recording: {recordingText(call).toLowerCase()}</span>
          {notes(call).map((note) => <span key={note} className="text-text-dim">{note}</span>)}
        </div>
      </div>
    );
  }
  return (
    <>
      <div className="min-w-0">
        <Status call={call} />
        {notes(call).map((note) => <div key={note} className="mt-1 truncate text-xs text-text-dim" title={note}>{note}</div>)}
      </div>
      <div className="text-sm font-medium tabular-nums">{call.fromNumber || "-"}</div>
      <div className="text-sm tabular-nums text-text-muted">{call.toNumber || "-"}</div>
      <div className="min-w-0">
        <div className="truncate text-sm" title={handler || undefined}>{handler || "-"}</div>
        {kind && kind !== handler ? <div className="truncate text-xs text-text-dim">{kind}</div> : null}
      </div>
      <div className="min-w-0 text-sm text-text-muted">
        <div>{started}</div>
        {length ? <div className="text-xs tabular-nums text-text-dim">{length}</div> : null}
      </div>
      <div className="truncate text-sm text-text-muted" title={call.recordingStatus ? recordingStatusLabel(call.recordingStatus) : undefined}>{recordingText(call)}</div>
    </>
  );
}

const control = "h-9 min-w-0 rounded border border-border bg-bg px-2 text-sm";

export default function CallList({ calls, now, width, selectedId, onSelect, filters, onFilters, searching, error, onRetry, empty, hasMore, loadingMore, onMore }: {
  calls: Row[];
  now: number;
  width: number;
  selectedId: string;
  onSelect: (id: string) => void;
  filters: CallFilters;
  onFilters: (filters: CallFilters) => void;
  searching: boolean;
  /** Why the list could not be read; never shown as "no calls". */
  error: string;
  onRetry: () => void;
  /** Shown instead of the rows when there are none and nothing is searched. */
  empty: string;
  hasMore: boolean;
  loadingMore: boolean;
  onMore: () => void;
}) {
  const compact = width < TABLE_WIDTH, filtered = isFiltered(filters);
  return (
    <div>
      <div className="sticky top-0 z-10 flex flex-wrap items-center gap-2 border-b border-border bg-bg px-4 py-2" role="search">
        <input type="search" aria-label="Search calls" placeholder="Number, adviser or call ID" value={filters.q} maxLength={100}
          onChange={(event) => onFilters({ ...filters, q: event.target.value })} className={`${control} flex-1`} style={{ minWidth: compact ? "min(100%, 18rem)" : "12rem" }} />
        <select aria-label="Direction" value={filters.direction} onChange={(event) => onFilters({ ...filters, direction: event.target.value as CallFilters["direction"] })} className={control}>
          <option value="">In and out</option>
          <option value="inbound">Inbound</option>
          <option value="outbound">Outbound</option>
        </select>
        <select aria-label="Outcome" value={filters.outcome} onChange={(event) => onFilters({ ...filters, outcome: event.target.value as CallFilters["outcome"] })} className={control}>
          <option value="">Any outcome</option>
          <option value="live">In progress</option>
          <option value="answered">Answered</option>
          <option value="missed">Missed</option>
          <option value="failed">Failed</option>
        </select>
        {filtered ? <button type="button" onClick={() => onFilters(NO_FILTERS)} className="h-9 rounded border border-border px-3 text-xs hover:bg-bg-hover">Clear</button> : null}
      </div>
      {calls.length === 0 ? (
        <div className="flex flex-col items-center justify-center gap-3 px-6 text-center text-sm text-text-muted" style={{ minHeight: "14rem" }} role="status">
          {error && !searching ? <><span>{error}</span><button type="button" onClick={onRetry} className="h-9 rounded border border-border px-3 text-xs hover:bg-bg-hover">Try again</button></>
            : filtered ? (searching ? "Searching…" : "No call matches this search.") : empty}
        </div>
      ) : (
        <div aria-busy={searching}>
          {compact ? null : (
            <div className="grid gap-2 border-b border-border px-4 py-2 text-xs uppercase tracking-normal text-text-dim" style={{ gridTemplateColumns: COLUMNS }}>
              <div>Status</div><div>From</div><div>To</div><div>Handled by</div><div>Started</div><div>Recording</div>
            </div>
          )}
          {calls.map((call) => {
            const picked = selectedId === call.id;
            return (
              <button key={call.id} type="button" onClick={() => onSelect(call.id)} aria-pressed={picked}
                className={`w-full border-b border-border/70 px-4 py-3 text-left hover:bg-bg-subtle ${compact ? "block" : "grid gap-2"}`}
                style={{
                  gridTemplateColumns: compact ? undefined : COLUMNS,
                  backgroundColor: picked ? "color-mix(in srgb, var(--accent, #f97316) 8%, transparent)" : undefined,
                  boxShadow: picked ? "inset 2px 0 color-mix(in srgb, var(--accent, #f97316) 50%, transparent)" : undefined,
                }}>
                <CallRow call={call} now={now} compact={compact} />
              </button>
            );
          })}
          {hasMore ? (
            <div className="p-4 text-center">
              <button type="button" disabled={loadingMore} onClick={onMore} className="h-9 rounded border border-border px-4 text-sm hover:bg-bg-hover disabled:opacity-50">{loadingMore ? "Loading…" : "Load more"}</button>
            </div>
          ) : null}
        </div>
      )}
    </div>
  );
}
