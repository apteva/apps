const formats = new Map<string, Intl.NumberFormat>();
function formatter(currency: string, compact = false) {
  const code = (currency || "USD").toUpperCase();
  const key = code + (compact ? "-compact" : "");
  let fmt = formats.get(key);
  if (!fmt) {
    fmt = new Intl.NumberFormat(undefined, {
      style: "currency",
      currency: code,
      ...(compact ? { notation: "compact", maximumFractionDigits: 1 } : {}),
    });
    formats.set(key, fmt);
  }
  return fmt;
}
export function precision(currency: string) {
  return formatter(currency).resolvedOptions().maximumFractionDigits ?? 2;
}
export function major(minor: number, currency: string) {
  return minor / 10 ** precision(currency);
}
export function fmtMoney(minor: number, currency: string, compact = false) {
  if (!Number.isFinite(minor)) return "—";
  try {
    return formatter(currency, compact).format(major(minor, currency));
  } catch {
    return String(minor) + " minor units (" + currency + ")";
  }
}
export function owed(bill: {
  status: string;
  outstanding_minor?: number;
  total_cents: number;
  amount_paid_cents: number;
  credit_minor?: number;
}) {
  return bill.status === "void"
    ? 0
    : Math.max(
        0,
        bill.outstanding_minor ??
          bill.total_cents - (bill.credit_minor ?? 0) - bill.amount_paid_cents,
      );
}
export type Totals = {
  currency?: string;
  bill_count?: number;
  billed_cents?: number;
  paid_cents?: number;
  outstanding_cents?: number;
  by_currency?: Totals[];
};
// May 2026 reference estimates only. Never combine a set with missing rates.
const FX_USD_PER: Record<string, number> = {
  USD: 1.0,
  EUR: 1.08,
  GBP: 1.27,
  CAD: 0.73,
  AUD: 0.66,
  CHF: 1.12,
  JPY: 0.0065,
  INR: 0.012,
  MXN: 0.058,
  BRL: 0.2,
};

// convertCents converts a money amount expressed in `from` cents into
// `to` cents using the FX table. Returns NaN if either currency is
// missing from the table — caller decides how to render that.
export function convertCents(
  amountCents: number,
  from: string,
  to: string,
): number {
  const f = FX_USD_PER[from];
  const t = FX_USD_PER[to];
  if (from === to) return amountCents;
  if (!f || !t) return NaN;
  return Math.round(((major(amountCents, from) * f) / t) * 10 ** precision(to));
}
