import { useEffect, useMemo, useState } from "react";
import { AgentMark } from "./AgentMark";
import { useConversationLocalization } from "./i18n";
import { ToolVisualIcon } from "./ToolActivity";
import type { ConversationsClient } from "./client";
import type { CompactActivityOptions, DisplaySettings } from "./compactActivityModel";
import type { ToolActivity } from "./toolActivityModel";
import { resolveToolVisual, type ToolVisualRegistry } from "./toolVisuals";
import type { AgentInfo } from "./types";

// How long an icon stays before the next tool's replaces it, so quick calls
// don't flicker.
const ICON_HOLD_MS = 900;

function useHeldKey(key: string, holdMs: number): string {
  const [shown, setShown] = useState(() => ({ key, since: Date.now() }));
  useEffect(() => {
    if (key === shown.key) return;
    const timer = window.setTimeout(() => setShown({ key, since: Date.now() }), Math.max(0, shown.since + holdMs - Date.now()));
    return () => window.clearTimeout(timer);
  }, [key, shown, holdMs]);
  return shown.key;
}

/**
 * One line for an agent's work: an icon and dots, optionally the activity
 * title. Screen readers hear what the agent is doing.
 */
export function CompactActivityBubble({
  options,
  registry,
  tool,
  agent,
  title,
  expanded = false,
  onToggle,
  detailsId,
}: {
  options: CompactActivityOptions;
  registry: ToolVisualRegistry;
  /** The call the agent is on; none while it only thinks or waits. */
  tool?: ToolActivity;
  agent?: AgentInfo;
  title?: string;
  expanded?: boolean;
  /** Shows the detailed steps under the bubble. */
  onToggle?: () => void;
  detailsId?: string;
}) {
  const { t } = useConversationLocalization();
  const toolName = useHeldKey(tool?.name ?? "", ICON_HOLD_MS);
  const visual = useMemo(() => toolName ? resolveToolVisual(toolName, registry) : undefined, [toolName, registry]);
  const showTool = options.icon === "tool" && visual;
  const showAgent = options.icon === "agent" || (options.icon === "tool" && !visual);
  const label = options.label === "title" ? title?.trim() : "";
  const spoken = title?.trim() || (visual ? t("compact.using", { app: visual.label }) : t("chat.thinkingLabel"));
  const content = <>
    {showTool && <span key={`tool-${toolName}`} className="chat-compact-icon" aria-hidden="true"><ToolVisualIcon visual={visual} /></span>}
    {!showTool && showAgent && <span key="agent" className="chat-compact-icon" aria-hidden="true"><AgentMark icon={agent?.icon} color={agent?.icon_color} size="xs" /></span>}
    {label && <span className="chat-compact-label">{label}</span>}
    <span className="chat-thinking-dots chat-compact-dots inline-flex items-center gap-1" aria-hidden="true"><span /><span /><span /></span>
  </>;
  const className = `chat-compact-bubble ${showTool || showAgent ? "" : "chat-compact-bubble-bare"}`;
  return (
    <div className="chat-compact-activity" role="status" aria-live="polite" aria-label={spoken} data-compact-activity="">
      {onToggle ? (
        <button type="button" className={className} onClick={onToggle} aria-expanded={expanded} aria-controls={expanded ? detailsId : undefined}
          aria-label={`${spoken}. ${t(expanded ? "compact.hideSteps" : "compact.seeSteps")}`} title={spoken}>
          {content}
        </button>
      ) : <span className={className} title={spoken}>{content}</span>}
    </div>
  );
}

/** "Show 3 steps" under a compact reply; opens the detailed steps in place. */
export function CompactStepsLink({ count, expanded, onToggle, detailsId }: {
  count: number;
  expanded: boolean;
  onToggle: () => void;
  detailsId: string;
}) {
  const { t } = useConversationLocalization();
  return (
    <button type="button" className="chat-compact-steps-link" onClick={onToggle} aria-expanded={expanded} aria-controls={expanded ? detailsId : undefined} data-compact-steps="">
      {expanded ? t("compact.hideSteps") : t("compact.showSteps", { count })}
    </button>
  );
}

const displaySettingsCache = new WeakMap<object, { at: number; value: Promise<DisplaySettings | null>; resolved?: DisplaySettings | null }>();
const DISPLAY_SETTINGS_TTL_MS = 60_000;

/** The install's display defaults, shared by every chat on one client for a minute. */
export function useDisplaySettings(client: ConversationsClient): DisplaySettings | null {
  const [settings, setSettings] = useState<DisplaySettings | null>(() => displaySettingsCache.get(client)?.resolved ?? null);
  useEffect(() => {
    let cancelled = false;
    let entry = displaySettingsCache.get(client);
    if (!entry || Date.now() - entry.at > DISPLAY_SETTINGS_TTL_MS) {
      const next: { at: number; value: Promise<DisplaySettings | null>; resolved?: DisplaySettings | null } = {
        at: Date.now(),
        value: client.displaySettings().then(value => value && typeof value === "object" ? value : null, () => null),
      };
      void next.value.then(value => { next.resolved = value; });
      displaySettingsCache.set(client, next);
      entry = next;
    }
    void entry.value.then(value => { if (!cancelled) setSettings(value); });
    return () => { cancelled = true; };
  }, [client]);
  return settings;
}
