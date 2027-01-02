import { useEffect, useMemo, useState } from "react";
import { OverviewPanel, type Overview } from "./ledger";
import { convertCents, fmtMoney, major } from "./money";
import type { ApiCall } from "./BillsPanel";
// One (month, currency) spend bucket from /bills/summary.
type SummaryRow = {
  ym: string;
  currency: string;
  paid_cents: number;
  unpaid_cents: number;
};

// SpendChart — "Spend over time" for the no-bill-selected pane.
// Buckets by month and currency, splitting each bar into paid (bottom)
// and not-yet-paid (top, dimmer). Hover tooltips via native <title>.
//
// The buckets come from a dedicated server aggregation
// (/bills/summary) over EVERY non-void bill in the trailing 6 months —
// deliberately NOT the paginated/filtered table list, which would only
// reflect the 50 rows on screen and badly understate spend. This is
// the complete picture regardless of the table's page or filter.
//
// When the bills span multiple currencies, an estimated combined
// chart sits on top (converted to the dominant currency using rough
// hardcoded FX rates) so the user gets a single "total spend"
// picture. The per-currency charts stay underneath as the source of
// truth.
export function SpendChart({
  apiCall,
  select,
  revision,
}: {
  apiCall: ApiCall;
  select: (id: number) => void;
  revision: number;
}) {
  type MonthBucket = { paid: number; unpaid: number };
  const [rows, setRows] = useState<SummaryRow[]>([]);
  const [data, setData] = useState<Overview>({});
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    const ctrl = new AbortController();
    apiCall<{ months: SummaryRow[]; overview: Overview }>(
      "GET",
      "/bills/summary",
      undefined,
      {},
      ctrl.signal,
    )
      .then((res) => {
        if (!ctrl.signal.aborted) {
          setRows(res.months || []);
          setData(res.overview || {});
          setError("");
          setLoaded(true);
        }
      })
      .catch((err) => {
        if (!ctrl.signal.aborted) setError(err.message);
      });
    return () => ctrl.abort();
  }, [apiCall, revision]);
  const { byCurrency, base, combined, totals } = useMemo(() => {
    const byCur: Record<string, Record<string, MonthBucket>> = {};
    const curTotals: Record<string, number> = {};
    for (const r of rows) {
      const cur = (r.currency || "USD").toUpperCase();
      if (!byCur[cur]) byCur[cur] = {};
      byCur[cur][r.ym] = { paid: r.paid_cents, unpaid: r.unpaid_cents };
      curTotals[cur] = (curTotals[cur] || 0) + r.paid_cents + r.unpaid_cents;
    }
    // Pick base = the currency with the highest total spend. Tie-break
    // is alphabetical (stable). If everything is one currency, base is
    // that one and the combined chart is skipped below.
    const baseCur =
      Object.keys(curTotals).sort((a, b) => {
        const diff =
          convertCents(curTotals[b], b, "USD") -
          convertCents(curTotals[a], a, "USD");
        return diff !== 0 ? diff : a.localeCompare(b);
      })[0] || "USD";
    // Build the combined chart by converting every per-currency bucket
    // into the base currency.
    const combinedBuckets: Record<string, MonthBucket> = {};
    for (const cur of Object.keys(byCur)) {
      for (const ym of Object.keys(byCur[cur])) {
        const b = byCur[cur][ym];
        if (!combinedBuckets[ym]) combinedBuckets[ym] = { paid: 0, unpaid: 0 };
        combinedBuckets[ym].paid += convertCents(b.paid, cur, baseCur);
        combinedBuckets[ym].unpaid += convertCents(b.unpaid, cur, baseCur);
      }
    }
    return {
      byCurrency: byCur,
      base: baseCur,
      combined: combinedBuckets,
      totals: curTotals,
    };
  }, [rows]);

  const currencies = Object.keys(byCurrency).sort(
    (a, b) => (totals[b] || 0) - (totals[a] || 0) || a.localeCompare(b),
  );
  if (error) {
    return (
      <div className="text-text-muted text-sm">
        Couldn’t load spend summary: {error}
      </div>
    );
  }
  if (!loaded) {
    return <div className="text-text-muted text-sm">Loading spend…</div>;
  }
  if (currencies.length === 0 && !Object.keys(data).length) {
    return (
      <div className="text-text-muted text-sm">
        No spend in the last 6 months yet — upload a bill to get started.
      </div>
    );
  }
  const showCombined =
    currencies.length > 1 &&
    currencies.every((c) => Number.isFinite(convertCents(1, c, base)));
  return (
    <div className="space-y-4">
      <OverviewPanel data={data} select={select} />
      {currencies.length > 0 && (
        <details className="rounded border border-border p-3">
          <summary className="cursor-pointer font-medium text-sm">
            Invoice trends · 6 months
          </summary>
          <div className="space-y-4 max-w-2xl">
            <div>
              <h2 className="text-sm font-medium text-text">Spend over time</h2>
              <p className="text-xs text-text-muted mt-1">
                Last 6 months · grouped by invoice date · all bills, not just
                this page.
              </p>
            </div>
            {showCombined && (
              <CurrencyChart
                currency={base}
                months={combined}
                subtitle={`combined · estimated using May 2026 rates`}
                estimate
              />
            )}
            {currencies.map((cur) => (
              <CurrencyChart
                key={cur}
                currency={cur}
                months={byCurrency[cur]}
              />
            ))}
          </div>
        </details>
      )}
    </div>
  );
}

function CurrencyChart({
  currency,
  months,
  subtitle,
  estimate,
}: {
  currency: string;
  months: Record<string, { paid: number; unpaid: number }>;
  subtitle?: string;
  estimate?: boolean;
}) {
  // Always plot the trailing 6 months ending this month, even when
  // some buckets are empty — gaps in spend are signal too.
  const labels: string[] = useMemo(() => {
    const now = new Date();
    const arr: string[] = [];
    for (let i = 5; i >= 0; i--) {
      const d = new Date(now.getUTCFullYear(), now.getUTCMonth() - i, 1);
      arr.push(
        `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`,
      );
    }
    return arr;
  }, []);
  const data = labels.map((ym) => months[ym] || { paid: 0, unpaid: 0 });
  const max = Math.max(1, ...data.map((d) => d.paid + d.unpaid));
  const total = data.reduce((s, d) => s + d.paid + d.unpaid, 0);
  const paidTotal = data.reduce((s, d) => s + d.paid, 0);

  // SVG viewBox in arbitrary units; the wrapper scales it to the
  // container width.
  const W = 520;
  const H = 180;
  const padTop = 16;
  const padBottom = 32;
  const padLeft = 56;
  const padRight = 12;
  const chartH = H - padTop - padBottom;
  const chartW = W - padLeft - padRight;
  const slotW = chartW / labels.length;
  const barW = slotW * 0.7;
  const barOff = slotW * 0.15;

  const fmtShort = (cents: number) => {
    const v = major(cents, currency);
    if (v >= 1000) return `${(v / 1000).toFixed(1)}k`;
    return v.toFixed(0);
  };

  return (
    <div>
      <div className="flex items-baseline justify-between gap-3 mb-2">
        <div className="flex items-baseline gap-3 flex-wrap">
          <h3 className="text-xs uppercase tracking-wide text-text-dim">
            {estimate ? `≈ ${currency}` : currency}
          </h3>
          <span className="text-xs text-text-muted">
            {fmtMoney(total, currency)} total · {fmtMoney(paidTotal, currency)}{" "}
            paid
          </span>
          {subtitle && (
            <span className="text-[10px] text-text-dim italic">{subtitle}</span>
          )}
        </div>
        <div className="flex items-center gap-3 text-[10px] text-text-muted">
          <span className="inline-flex items-center gap-1">
            <span
              className="inline-block h-2 w-2 rounded-sm"
              style={{ backgroundColor: "rgba(34, 197, 94, 0.85)" }}
            />
            paid
          </span>
          <span className="inline-flex items-center gap-1">
            <span
              className="inline-block h-2 w-2 rounded-sm"
              style={{ backgroundColor: "rgba(234, 179, 8, 0.7)" }}
            />
            pending
          </span>
        </div>
      </div>
      <svg
        viewBox={`0 0 ${W} ${H}`}
        className="w-full"
        preserveAspectRatio="xMidYMid meet"
        role="img"
        aria-label={`Spend over the last 6 months in ${currency}`}
      >
        {/* y=max + y=0 reference lines. SVG attributes — not Tailwind —
            because the dashboard's Tailwind JIT doesn't scan panel TSX
            sources, so utility classes like "fill-green-500/80" or
            "text-text-dim" silently render as currentColor (i.e. black
            on the dark theme). Inline style w/ CSS vars keeps things
            themable; literal rgba covers the green/yellow accents. */}
        <line
          x1={padLeft}
          y1={padTop}
          x2={W - padRight}
          y2={padTop}
          stroke="var(--border)"
          strokeOpacity={0.6}
        />
        <line
          x1={padLeft}
          y1={padTop + chartH}
          x2={W - padRight}
          y2={padTop + chartH}
          stroke="var(--border)"
        />
        <text
          x={padLeft - 6}
          y={padTop + 4}
          textAnchor="end"
          fill="var(--text-dim)"
          fontSize="10"
        >
          {fmtShort(max)}
        </text>
        <text
          x={padLeft - 6}
          y={padTop + chartH + 4}
          textAnchor="end"
          fill="var(--text-dim)"
          fontSize="10"
        >
          0
        </text>

        {data.map((d, i) => {
          const total = d.paid + d.unpaid;
          const totalH = (total / max) * chartH;
          const paidH = (d.paid / max) * chartH;
          const x = padLeft + i * slotW + barOff;
          const yTop = padTop + chartH - totalH;
          const yPaidTop = padTop + chartH - paidH;
          const monthShort = new Date(labels[i] + "-01").toLocaleDateString(
            undefined,
            {
              month: "short",
            },
          );
          return (
            <g key={labels[i]}>
              {/* unpaid stack (top) */}
              {totalH - paidH > 0 && (
                <rect
                  x={x}
                  y={yTop}
                  width={barW}
                  height={totalH - paidH}
                  fill="rgba(234, 179, 8, 0.7)"
                  rx={1}
                >
                  <title>
                    {labels[i]} pending: {fmtMoney(d.unpaid, currency)}
                  </title>
                </rect>
              )}
              {/* paid stack (bottom) */}
              {paidH > 0 && (
                <rect
                  x={x}
                  y={yPaidTop}
                  width={barW}
                  height={paidH}
                  fill="rgba(34, 197, 94, 0.85)"
                  rx={1}
                >
                  <title>
                    {labels[i]} paid: {fmtMoney(d.paid, currency)}
                  </title>
                </rect>
              )}
              {/* empty-bucket dotted baseline so the eye picks up the gap */}
              {total === 0 && (
                <line
                  x1={x}
                  y1={padTop + chartH}
                  x2={x + barW}
                  y2={padTop + chartH}
                  stroke="var(--text-dim)"
                  strokeWidth={1.5}
                  strokeOpacity={0.6}
                />
              )}
              <text
                x={x + barW / 2}
                y={padTop + chartH + 16}
                textAnchor="middle"
                fill="var(--text-muted)"
                fontSize="10"
              >
                {monthShort}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}
