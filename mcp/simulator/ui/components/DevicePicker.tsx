// DevicePicker — the device models a host can run, grouped by type.
// The panel uses it to boot one device and to choose where a run goes.

import { useMemo, useState, type ReactNode } from "react";

export interface CatalogRuntime {
  id: string;
  name: string;
  version?: string;
}
export interface CatalogDevice {
  family: string;
  device_type: string;
  name: string;
  runtimes: CatalogRuntime[];
}
export interface DeviceCatalog {
  platform: "ios" | "android";
  host_id: number;
  devices: CatalogDevice[];
  missing_families?: string[];
  error?: string;
}
export interface DeviceChoice {
  platform: "ios" | "android";
  deviceType: string;
  image: string;
  hostId: number;
  label: string;
}

const FAMILIES: [string, string][] = [
  ["iphone", "iPhone"],
  ["ipad", "iPad"],
  ["watch", "Watch"],
  ["tv", "TV"],
  ["vision", "Vision"],
  ["android", "Android"],
];

export function familyLabel(family: string) {
  return FAMILIES.find(([id]) => id === family)?.[1] ?? family;
}

export function choiceKey(choice: DeviceChoice) {
  return `${choice.platform}|${choice.deviceType}|${choice.image}`;
}

export function DevicePicker({
  catalogs,
  loading,
  disabled,
  action,
}: {
  catalogs: DeviceCatalog[];
  loading: boolean;
  disabled?: boolean;
  action: (choice: DeviceChoice) => ReactNode;
}) {
  const [wantedFamily, setFamily] = useState("");
  const [search, setSearch] = useState("");
  const [images, setImages] = useState<Record<string, string>>({});

  const families = FAMILIES.filter(([id]) =>
    catalogs.some((c) => (id === "android") === (c.platform === "android")),
  );
  const family = families.some(([id]) => id === wantedFamily)
    ? wantedFamily
    : families.find(([id]) => catalogs.some((c) => c.devices.some((d) => d.family === id)))?.[0] ?? families[0]?.[0] ?? "";
  const catalog = catalogs.find((c) => (family === "android") === (c.platform === "android"));

  const devices = useMemo(() => {
    const query = search.trim().toLowerCase();
    return (catalog?.devices ?? [])
      .filter((d) => d.family === family && (!query || d.name.toLowerCase().includes(query)))
      .sort((a, b) => b.name.localeCompare(a.name, undefined, { numeric: true }));
  }, [catalog, family, search]);

  if (loading) return <div className="text-xs text-text-muted">Loading devices…</div>;

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap gap-2">
        {families.map(([id, label]) => (
          <button
            key={id}
            type="button"
            onClick={() => setFamily(id)}
            aria-pressed={family === id}
            className={`px-2 py-1 text-xs border rounded ${
              family === id ? "border-accent bg-accent text-bg" : "border-border text-text-muted hover:bg-bg-input/50"
            }`}
          >
            {label}
          </button>
        ))}
      </div>
      {catalog?.error ? (
        <div className="text-xs text-text-muted">{catalog.error}</div>
      ) : catalog?.missing_families?.includes(family) ? (
        <div className="text-xs text-text-muted">
          No {familyLabel(family)} system is installed on this host.
        </div>
      ) : (
        <>
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search devices"
            aria-label="Search devices"
            className="w-full px-2 py-1 text-xs bg-bg-input border border-border rounded text-text"
          />
          {devices.length === 0 && <div className="text-xs text-text-muted">No matching devices.</div>}
          <ul className="flex flex-col">
            {devices.map((d) => {
              const image = images[d.device_type] ?? d.runtimes[0]?.id ?? "";
              const runtime = d.runtimes.find((r) => r.id === image);
              return (
                <li key={d.device_type} className="flex items-center gap-2 py-2 border-b border-border">
                  <div className="flex-1 min-w-0">
                    <div className="text-xs font-medium truncate" title={d.name}>{d.name}</div>
                    {d.runtimes.length > 1 ? (
                      <select
                        value={image}
                        disabled={disabled}
                        aria-label={`System version for ${d.name}`}
                        onChange={(e) => {
                          const value = e.target.value;
                          setImages((all) => ({ ...all, [d.device_type]: value }));
                        }}
                        className="mt-1 text-xs bg-bg-input border border-border rounded text-text"
                      >
                        {d.runtimes.map((r) => (
                          <option key={r.id} value={r.id}>{r.name}</option>
                        ))}
                      </select>
                    ) : (
                      <div className="text-xs text-text-muted">{runtime?.name}</div>
                    )}
                  </div>
                  {action({
                    platform: catalog!.platform,
                    deviceType: d.device_type,
                    image,
                    hostId: catalog!.host_id,
                    label: runtime ? `${d.name}, ${runtime.name}` : d.name,
                  })}
                </li>
              );
            })}
          </ul>
        </>
      )}
    </div>
  );
}
