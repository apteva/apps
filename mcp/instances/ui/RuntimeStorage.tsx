import { useEffect, useState } from "react";

type Store = {
  used_bytes: number;
  max_bytes: number;
  package_count: number;
  max_packages: number;
  sealed_count: number;
  incomplete_count: number;
  disk_available_bytes: number | null;
  reserve_bytes: number;
};

function bytes(n: number) {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  const index = Math.min(units.length - 1, Math.floor(Math.log2(Math.max(1, n)) / 10));
  return `${Number((n / 1024 ** index).toFixed(1))} ${units[index]}`;
}

export function useRuntimeStorage(url: string, refresh: number) {
  const [result, setResult] = useState<{ url: string; store?: Store }>();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout>;
    async function load() {
      try {
        const response = await fetch(url, { credentials: "same-origin", signal, cache: "no-store" });
        if (!response.ok) throw new Error();
        const store: Store = await response.json();
        if (!signal.aborted) setResult({ url, store });
      } catch {
        if (!signal.aborted) setResult({ url });
      } finally {
        if (!signal.aborted) timer = setTimeout(poll, 10000);
      }
    }
    function poll() {
      if (document.hidden) timer = setTimeout(poll, 10000);
      else void load();
    }
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [url, refresh]);
  if (result?.url !== url) return undefined;
  return result.store ?? null;
}

function severity(pct: number) {
  return pct >= 95 ? "text-red" : pct >= 80 ? "text-amber" : "";
}

export function storageWarning(store?: Store | null) {
  if (!store) return "";
  if (store.disk_available_bytes === null || store.disk_available_bytes <= store.reserve_bytes) return "text-red";
  return severity(100 * Math.max(store.used_bytes / store.max_bytes, store.package_count / store.max_packages));
}

function Meter({ label, used, limit, format = String }: {
  label: string; used: number; limit: number; format?: (n: number) => string;
}) {
  const pct = 100 * used / limit;
  const color = severity(pct);
  return <div className="space-y-2">
    <div className="flex flex-wrap justify-between gap-2">
      <span>{label}</span>
      <span className={`font-mono ${color}`}>{format(used)} / {format(limit)} · {Math.floor(pct)}%</span>
    </div>
    <div className="rounded-full bg-bg-input overflow-hidden" role="meter" aria-label={label}
      aria-valuenow={Math.min(100, pct)} aria-valuemin={0} aria-valuemax={100}>
      <div className={`h-1.5 rounded-full ${color || "text-accent"}`} style={{ width: Math.min(100, pct) + "%", backgroundColor: "currentColor" }} />
    </div>
    {color && <p role="status" className={color}>{pct >= 100 ? "Limit reached" : pct >= 95 ? "Almost full" : "Approaching limit"}</p>}
  </div>;
}

export function RuntimeStorage({ store }: { store: Store | null | undefined }) {
  if (!store) return <p className="p-3 text-sm text-text-muted">{store === null ? "Package storage unavailable. Try Refresh." : "Loading storage…"}</p>;
  const free = store.disk_available_bytes;
  return <section className="max-w-2xl rounded-lg border border-border p-4 space-y-5 text-xs text-text">
    <div>
      <h2 className="font-semibold text-sm">Native runtime storage</h2>
      <p className="mt-1 text-text-muted">All apps on this Instances installation share this store. Registered packages include incomplete uploads.</p>
    </div>
    <Meter label="Package storage" used={store.used_bytes} limit={store.max_bytes} format={bytes} />
    <Meter label="Registered packages" used={store.package_count} limit={store.max_packages} />
    <dl className="grid grid-cols-2 gap-2 border-t border-border pt-3">
      {[
        ["Sealed packages", store.sealed_count],
        ["Incomplete uploads", store.incomplete_count],
        ["Available disk space", free === null ? "Unknown" : bytes(free)],
        ["Disk reserve", bytes(store.reserve_bytes)],
      ].map(([label, value]) => <div key={label} className="space-y-1">
        <dt className="text-text-muted">{label}</dt><dd className="font-mono">{value}</dd>
      </div>)}
    </dl>
    {(free === null || free <= store.reserve_bytes) && <p role="alert" className="text-red">
      {free === null ? "Disk space could not be checked." : "The disk has reached its reserve."} New uploads are blocked.
    </p>}
    <p className="text-text-muted">Change the storage limit or disk reserve in Instances settings, then restart Instances. Each package can contain up to 512 MiB.</p>
  </section>;
}
