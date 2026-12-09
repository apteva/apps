import { useConversationLocalization, type ConversationMessageKey, type ConversationMessageParams } from "./i18n";
import { useConversationAPI } from "./context";
import { useEffect, useState } from "react";
import type { ActivityHeading, ToolActivity as StoredActivity } from "./types";
import type { TimelineHeading, ToolActivity } from "./toolActivityModel";
import { buildToolVisualRegistry } from "./toolVisuals";
import { toolSources } from "./toolSources";
import { liveIconCandidates, mergeToolSources, usableToolIcons } from "./liveToolSources";

export const toolVisualRegistry = buildToolVisualRegistry([...toolSources], [], []);
// Installed apps fill in apps released after this bundle. Names apply at
// once; their icons only after this page has loaded them (see liveToolSources).
export function useToolVisualRegistry() {
  const { conversationsClient } = useConversationAPI();
  const [registry, setRegistry] = useState(toolVisualRegistry);
  useEffect(() => {
    let active = true;
    conversationsClient.toolVisuals().then(async ({ integrations = [], apps = [] }) => {
      if (!active || (!integrations.length && !apps.length)) return;
      const connections = integrations.map(i => ({app_slug:i.slug, app_name:i.name, logo:i.logo}));
      setRegistry(buildToolVisualRegistry(mergeToolSources(toolSources, apps), connections, []));
      const usable = await usableToolIcons(liveIconCandidates(toolSources, apps));
      if (active && usable.size) setRegistry(buildToolVisualRegistry(mergeToolSources(toolSources, apps, usable), connections, []));
    }).catch(() => {});
    return () => { active = false; };
  }, [conversationsClient]);
  return registry;
}
export function useToolTranslation() {
  const localization=useConversationLocalization();
  return {t:(key:string,options?:Record<string,unknown>)=>localization.t(key as ConversationMessageKey,options as ConversationMessageParams)};
}
export function toChatToolActivity(activity:StoredActivity):ToolActivity {
  const startedAt=Date.parse(activity.started_at)||0;
  const finishedAt=activity.ended_at ? Date.parse(activity.ended_at) : undefined;
  return {id:String(activity.id),callId:activity.call_id,agentId:activity.agent_id,threadId:activity.thread_id,
    name:activity.name,reason:activity.reason,state:activity.status === "running" ? "running" : activity.status === "interrupted" ? "interrupted" : "done",
    success:activity.status === "failed" ? false : activity.status === "completed" ? true : undefined,
    startedAt,finishedAt,durationMs:Number.isFinite(activity.duration_ms) && activity.duration_ms! >= 0 ? activity.duration_ms : finishedAt===undefined?undefined:Math.max(0,finishedAt-startedAt),
    ...(activity.request_id ? {requestId:activity.request_id} : {}),...(activity.subject ? {subject:activity.subject} : {})};
}
export function toTimelineHeading(heading:ActivityHeading):TimelineHeading {
  const finishedAt=heading.ended_at ? Date.parse(heading.ended_at) || undefined : undefined;
  return {id:`heading-${heading.id}`,agentId:heading.agent_id,threadId:heading.thread_id,...(heading.request_id ? {requestId:heading.request_id} : {}),
    title:heading.title,...(heading.result ? {result:heading.result} : {}),status:heading.status,startedAt:Date.parse(heading.started_at)||0,
    ...(finishedAt!==undefined ? {finishedAt} : {})};
}
