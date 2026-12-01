import type { CSSProperties, ReactElement } from "react";
import { Facebook, Globe, Instagram, Linkedin, Mail, Podcast, Send, Twitter, Youtube } from "lucide-react";

const destinationKey = (value: string) => value.trim().toLowerCase();

const icons = new Map([
  ["facebook", Facebook], ["facebook page", Facebook], ["facebook pages", Facebook],
  ["instagram", Instagram], ["instagram business", Instagram], ["instagram reel", Instagram],
  ["linkedin", Linkedin], ["linkedin page", Linkedin], ["linkedin profile", Linkedin],
  ["youtube", Youtube], ["youtube shorts", Youtube],
  ["twitter", Twitter],
  ["website", Globe], ["blog", Globe],
  ["newsletter", Mail], ["email", Mail], ["podcast", Podcast],
]);

export function itemDestinations(releases: { item_id: number; channel: string; archived: boolean }[]) {
  const byItem = new Map<number, string[]>();
  for (const release of releases) {
    const channel = release.channel.trim();
    if (release.archived || !channel) continue;
    const destinations = byItem.get(release.item_id) || [];
    destinations.push(channel);
    byItem.set(release.item_id, destinations);
  }
  return byItem;
}

export function destinationNames(channels: readonly string[] = []) {
  const names = new Map<string, string>();
  for (const value of channels) {
    const name = value.trim();
    const key = destinationKey(name);
    if (key && !names.has(key)) names.set(key, name);
  }
  return [...names.values()].sort((a, b) => a.localeCompare(b));
}

// Platforms lucide has no glyph for are drawn here, in the same 24px stroke
// style as the rest of the set.
const drawn: Record<string, ReactElement> = {
  x: <path d="M4 3h4l12 18h-4L4 3Zm16 0L4 21" />,
  tiktok: <path d="M14 3v11.5a3.5 3.5 0 1 1-3.5-3.5M14 3c.4 2.6 2.2 4.4 5 4.6" />,
  patreon: <><circle cx="14.5" cy="9.5" r="5.5" /><path d="M5 4v16" /></>,
};
const drawnKeys = new Map([
  ["x", "x"], ["x (twitter)", "x"], ["tiktok", "tiktok"], ["tik tok", "tiktok"], ["patreon", "patreon"],
]);

// One colour per platform, so a row reads at a glance. Values are mid-tone
// so they stay legible on both the dark and the light theme; X and anything
// unknown use the text colour.
const channelColors = new Map([
  ["facebook", "#4a8af4"], ["instagram", "#e1497d"], ["tiktok", "#ee3f66"], ["youtube", "#ef4444"],
  ["linkedin", "#3b8ad6"], ["twitter", "#38a1f3"], ["patreon", "#f2604b"], ["newsletter", "#d9a03b"],
  ["email", "#d9a03b"], ["website", "#2fb380"], ["blog", "#2fb380"], ["podcast", "#9b6cf0"],
]);
export const channelColor = (name: string) => {
  const key = destinationKey(name);
  return channelColors.get(key) || channelColors.get(key.split(" ")[0]) || "";
};

// Release delivery states, as the dot beside a channel shows them.
export const channelStates = ["planned", "scheduled", "published", "failed", "cancelled"] as const;

export function DestinationBadges({ channels, states }: { channels?: readonly string[]; states?: Record<string, string> }) {
  const names = destinationNames(channels);
  if (!names.length) return null;
  const stateOf = (name: string) => states?.[name] ?? states?.[destinationKey(name)];
  return (
    <span className={`ed-destinations ${names.length > 1 ? "multiple" : ""}`}>
      {names.map((name) => {
        const key = destinationKey(name);
        const Icon = icons.get(key);
        const drawnKey = drawnKeys.get(key);
        const Glyph = Icon || Send;
        const color = channelColor(name);
        const state = stateOf(name);
        return (
          <span
            className="ed-destination"
            data-known-icon={Icon || drawnKey ? "" : undefined}
            data-state={state || undefined}
            key={key}
            title={state ? `${name}: ${statusLabel(state).toLowerCase()}` : name}
            style={color ? ({ "--ed-channel": color } as CSSProperties) : undefined}
          >
            {drawnKey ? (
              <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                {drawn[drawnKey]}
              </svg>
            ) : <Glyph aria-hidden="true" strokeWidth={1.8} />}
            <span className="ed-destination-name">{name}</span>
            {state && <span className="ed-destination-state" aria-label={statusLabel(state)} />}
          </span>
        );
      })}
    </span>
  );
}

const tones = new Map([
  ["approved", "success"], ["published", "success"], ["completed", "success"],
  ["scheduled", "info"], ["ready", "info"],
  ["in_progress", "accent"], ["drafting", "accent"],
  ["pending", "warn"], ["review", "warn"], ["in_review", "warn"], ["blocked", "warn"],
  ["failed", "error"], ["changes_requested", "error"],
]);

export function statusLabel(value: string) {
  return value.replaceAll("_", " ").replace(/^./, (c) => c.toUpperCase());
}

export function StatusBadge({ value }: { value: string }) {
  const tone = tones.get(value.trim().toLowerCase().replace(/[\s-]+/g, "_")) || "neutral";
  return (
    <span className="ed-status" data-tone={tone}>
      <span className="ed-status-dot" aria-hidden="true" />
      <span className="ed-status-name">{statusLabel(value)}</span>
    </span>
  );
}

export const badgeStyles = `
.ed-destinations{display:inline-flex;flex-wrap:wrap;align-items:center;gap:4px;min-width:0}
.ed-destination,.ed-status{display:inline-flex;align-items:center;gap:4px;border-radius:4px;padding:2px 5px;line-height:1.3;font-size:10px;font-weight:600;vertical-align:middle}
.ed-destination{--ed-channel:currentColor;border:1px solid color-mix(in srgb,var(--ed-channel) 45%,var(--color-border,var(--border,#444)));background:color-mix(in srgb,var(--ed-channel) 9%,transparent);min-width:0;max-width:100%}
.ed-destination svg{width:12px;height:12px;flex:none;color:var(--ed-channel)}
.ed-destination-state{width:6px;height:6px;border-radius:50%;flex:none;background:var(--color-text-muted,var(--text-muted,#999))}
.ed-destination[data-state=scheduled] .ed-destination-state{background:var(--color-info,var(--info,#60a5fa))}
.ed-destination[data-state=published] .ed-destination-state{background:var(--color-success,var(--success,#22c55e))}
.ed-destination[data-state=failed] .ed-destination-state{background:var(--color-error,var(--error,#f87171))}
.ed-destination[data-state=cancelled]{opacity:.5;text-decoration:line-through}
.ed-destination-name{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.ed-status{--ed-tone:var(--color-text-muted,var(--text-muted,#999));background:color-mix(in srgb,var(--ed-tone) 16%,transparent);white-space:nowrap}
.ed-status[data-tone=success]{--ed-tone:var(--color-success,var(--success,#22c55e))}
.ed-status[data-tone=info]{--ed-tone:var(--color-info,var(--info,#60a5fa))}
.ed-status[data-tone=accent]{--ed-tone:var(--color-accent,var(--accent,#ff8c36))}
.ed-status[data-tone=warn]{--ed-tone:var(--color-warn,var(--warn,#eab308))}
.ed-status[data-tone=error]{--ed-tone:var(--color-error,var(--error,#f87171))}
.ed-status-dot{height:6px;width:6px;border-radius:50%;background:var(--ed-tone);flex:none}
`;
