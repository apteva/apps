import type { InstalledAppRow } from "./toolVisuals";

/** One installed app as GET /tool-visuals reports it. */
export interface LiveToolApp {
  name: string;
  display_name?: string;
  icon?: string;
  icon_style?: string;
}

type IconStyle = InstalledAppRow["icon_style"];
const iconStyle = (value: string | undefined): IconStyle =>
  value === "monochrome" || value === "image" ? value : undefined;

/**
 * Overlay the project's installed apps on the built-in app list. A live name
 * wins. Built-in icons are inline and load on every host, so they are kept;
 * a live icon only fills a gap, and only once this host has loaded it.
 */
export function mergeToolSources(
  builtIn: readonly InstalledAppRow[],
  live: readonly LiveToolApp[] = [],
  usableIcons: ReadonlySet<string> = new Set(),
): InstalledAppRow[] {
  const rows = new Map<string, InstalledAppRow>(builtIn.map(row => [row.name, row]));
  for (const app of live) {
    const name = app.name?.trim();
    if (!name) continue;
    const known = rows.get(name);
    const row: InstalledAppRow = { ...known, name, display_name: app.display_name || known?.display_name };
    if (!known?.icon) {
      delete row.icon;
      delete row.icon_style;
      if (app.icon && usableIcons.has(app.icon)) {
        row.icon = app.icon;
        const style = iconStyle(app.icon_style);
        if (style) row.icon_style = style;
      }
    }
    rows.set(name, row);
  }
  return [...rows.values()];
}

/** Live icons the built-in list has no icon for: the only ones worth loading. */
export function liveIconCandidates(builtIn: readonly InstalledAppRow[], live: readonly LiveToolApp[] = []): string[] {
  const withIcon = new Set(builtIn.filter(row => row.icon).map(row => row.name));
  return [...new Set(live.filter(app => app.icon && !withIcon.has(app.name?.trim())).map(app => app.icon!))];
}

interface ProbeEnv {
  page?: { href: string; origin: string };
  fetch?: (input: URL, init?: RequestInit) => Promise<Response>;
}

/**
 * Whether this page can draw an icon. Platform icons are session-protected
 * URLs, and monochrome icons are drawn as a CSS mask, which shows nothing at
 * all when its image fails. So an icon is used only after the same request the
 * mask will make (same-origin credentials, CORS across origins) returns an image.
 */
export async function probeToolIcon(icon: string, env: ProbeEnv = {}): Promise<boolean> {
  if (/^data:image\//i.test(icon)) return true;
  const page = env.page ?? globalThis.location;
  const load = env.fetch ?? globalThis.fetch;
  if (!page || !load) return false;
  let url: URL;
  try {
    url = new URL(icon, page.href);
  } catch {
    return false;
  }
  if (url.origin !== page.origin && url.protocol !== "https:") return false;
  try {
    const signal = typeof AbortSignal.timeout === "function" ? AbortSignal.timeout(8000) : undefined;
    const response = await load(url, { credentials: "same-origin", ...(signal ? { signal } : {}) });
    return response.ok && /^image\//i.test(response.headers.get("content-type") || "");
  } catch {
    return false;
  }
}

const probes = new Map<string, Promise<boolean>>();

/** The candidate icons this page can draw, each loaded at most once per page. */
export async function usableToolIcons(icons: readonly string[]): Promise<Set<string>> {
  const results = await Promise.all(icons.map(async icon => {
    let probe = probes.get(icon);
    if (!probe) {
      probe = probeToolIcon(icon);
      probes.set(icon, probe);
    }
    return [icon, await probe] as const;
  }));
  return new Set(results.filter(([, ok]) => ok).map(([icon]) => icon));
}
