// Inline SVG icons. App panels never use emoji: they render differently per
// platform and ignore the theme colour.

const base = {
  viewBox: "0 0 16 16", fill: "none", stroke: "currentColor", strokeWidth: 1.4,
  strokeLinecap: "round" as const, strokeLinejoin: "round" as const,
  "aria-hidden": true,
};

export const iconPaths = {
  email: "M2 4h12v8.5H2zM2 4.5l6 4.5 6-4.5",
  whatsapp: "M8 2a6 6 0 0 0-5.2 9L2 14l3.1-.8A6 6 0 1 0 8 2zM6 6c0 2.2 1.8 4 4 4",
  sms: "M2.5 3h11v8H7l-3 2.5V11H2.5zM5 6h6M5 8.2h4",
  call: "M5.5 2.5l1.2 3-1.5 1.2a8 8 0 0 0 4 4l1.2-1.5 3 1.2v2.1a1 1 0 0 1-1.1 1A11 11 0 0 1 2.5 3.6a1 1 0 0 1 1-1.1z",
  meeting: "M2.5 3.5h11v10h-11zM2.5 6.5h11M5.5 2v3M10.5 2v3",
  note: "M3 13l.6-2.8L10.8 3 13 5.2 5.8 12.4zM9.5 4.3l2.2 2.2",
  system: "M8 5.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM8 1.8v2M8 12.2v2M1.8 8h2M12.2 8h2M3.6 3.6L5 5M11 11l1.4 1.4M12.4 3.6L11 5M5 11l-1.4 1.4",
  other: "M8 7a1 1 0 1 0 0 2 1 1 0 0 0 0-2z",
  paperclip: "M13 7.3l-5.3 5.3a3.2 3.2 0 0 1-4.5-4.5L8.8 2.5a2.1 2.1 0 0 1 3 3L6.3 11a1 1 0 0 1-1.5-1.5l5-5",
  warning: "M8 2.2L14.5 13.5h-13zM8 6.5v3.2M8 11.6v.1",
  check: "M3 8.5l3.2 3.2L13 4.8",
};

export type IconName = keyof typeof iconPaths;

export function Icon({ name, size = 14 }: { name: IconName; size?: number }) {
  return <svg {...base} width={size} height={size} data-icon={name} style={{ display: "inline-block", flexShrink: 0, verticalAlign: "-2px" }}><path d={iconPaths[name]} /></svg>;
}

export function ChannelIcon({ channel, size = 11 }: { channel: string; size?: number }) {
  return channel === "email" || channel === "whatsapp" || channel === "sms" ? <Icon name={channel} size={size} /> : null;
}

export function activityIcon(kind: string): IconName {
  if (kind.startsWith("email_")) return "email";
  if (kind.startsWith("sms_")) return "sms";
  if (kind.startsWith("whatsapp_")) return "whatsapp";
  if (kind === "call" || kind === "meeting" || kind === "note" || kind === "system") return kind;
  return "other";
}
