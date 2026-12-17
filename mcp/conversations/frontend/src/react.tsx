import type { ThreadActionOptions } from "./threadActions";
import type { ConversationHost } from "./hostUI";
export type { ConversationHost } from "./hostUI";
export type { ThreadAction, ThreadActionOptions } from "./threadActions";
import type { ComposerOptions } from "./composer";
export type { ComposerOptions } from "./composer";
import type { PageContext } from "./pageContext";
export type { PageContext } from "./pageContext";
import type { ComposerSuggestion, ConversationComposerHandle } from "./composerHost";
export type { ComposerInsertOptions, ComposerInsertResult, ComposerInsertStatus, ComposerSuggestion, ConversationComposerHandle } from "./composerHost";
export type { AgentAvatarMode } from "./agentAppearance";
import type { AgentAvatarMode } from "./agentAppearance";
import { InstalledAppComponentProvider, type AppComponentLoader } from "./appComponents";
import { ConversationComponentProvider, type ConversationComponentRenderers } from "./messageComponents";
import {CardWorkspaceProvider, type AgentViewsChoice} from "./cardWorkspace";
type ChatConfiguration = ConversationLocalization & {
  /** Views an agent asks to open beside the chat: "default" follows the install (operators only), "on" or "off" decides here. */
  agentViews?:AgentViewsChoice;componentRenderers?:ConversationComponentRenderers;appComponentLoader?:AppComponentLoader;replySuggestions?:boolean;threadActions?:ThreadActionOptions|false;composer?:ComposerOptions;pageContext?:PageContext;onContextCleared?:(context:PageContext)=>void};
import { ConversationLocalizationProvider, ConversationLocaleRegion, type ConversationLocalization } from "./i18n";
export { ConversationLocalizationProvider } from "./i18n";
export type { ConversationLocalization, ConversationMessages, ConversationMessage, ConversationMessageKey } from "./i18n";
import { forwardRef, type ReactNode } from "react";
import AgentWidget, { ProjectConversationsWidget as ProjectWidget } from "./AgentConversationsWidget";
import { ConversationChat as Thread, type Conversation } from "./ConversationsPanel";
import { ConversationsProvider, PageContextProvider } from "./context";
import type { ConversationsClient } from "./client";
import { activityWidgetSettings } from "./agentConversations";
import type { ActivityDisplayChoice, CompactActivityOptions } from "./compactActivityModel";
export { ConversationsProvider } from "./context";

export interface ChatProps extends ChatConfiguration {
  host?: ConversationHost;
  conversations: ConversationsClient;
  agentId: number;
  agentAvatars?: AgentAvatarMode;
  showNewConversation?: boolean;
  showToolCompletion?: boolean;
  showToolDuration?: boolean;
  /** Sent, delivered and read under people's messages. Default true. */
  showMessageStatus?: boolean;
  /** Agent activity: every step, or one compact bubble. Default follows the conversation, then the install. */
  activityDisplay?: ActivityDisplayChoice;
  /** Compact bubble details (icon, label, afterReply, expandable); unset fields follow the install. */
  compactActivity?: Partial<CompactActivityOptions>;
  showPageContext?: boolean;
  welcomeText?: string;
  suggestions?: ComposerSuggestion[];
  contextLabel?: string;
  className?: string;
}
function Surface({ conversations, children, className, pageContext, componentRenderers, appComponentLoader, agentViews, ...localization }: ChatConfiguration & { conversations: ConversationsClient; children: ReactNode; className?: string }) {
  const content=<ConversationComponentProvider renderers={componentRenderers}>{children}</ConversationComponentProvider>;
  return <PageContextProvider.Provider value={pageContext}><ConversationsProvider conversations={conversations} {...localization} key={conversations.storageKey}>
    <ConversationLocaleRegion className={className}><CardWorkspaceProvider storageKey={conversations.storageKey} agentViews={agentViews}>{appComponentLoader?<InstalledAppComponentProvider loader={appComponentLoader}>{content}</InstalledAppComponentProvider>:content}</CardWorkspaceProvider></ConversationLocaleRegion>
  </ConversationsProvider></PageContextProvider.Provider>;
}
export const ConversationChat = forwardRef<ConversationComposerHandle, ChatProps>(function ConversationChat({ host, conversations, agentId, showNewConversation = true, showToolCompletion = false, showToolDuration = false, showMessageStatus = true, activityDisplay, compactActivity, showPageContext = true, agentAvatars = "hidden", welcomeText, suggestions, contextLabel, className, onContextCleared, ...localization }: ChatProps, ref) {
  return <Surface conversations={conversations} className={className} {...localization}><AgentWidget host={host} composerRef={ref} onContextCleared={onContextCleared}
    appName="conversations" projectId={conversations.projectId} installId={conversations.installId ?? 0}
    instanceId={agentId} widgetSettings={{agent_avatars:agentAvatars,display_mode:"single",show_new_conversation:showNewConversation,show_page_context:showPageContext,show_tool_completion:showToolCompletion,show_tool_duration:showToolDuration,show_message_status:showMessageStatus,...activityWidgetSettings(activityDisplay,compactActivity),welcome_text:welcomeText,suggestions,context_label:contextLabel,composer_layout:localization.composer?.layout}}
  /></Surface>;
});
export const AgentConversations = forwardRef<ConversationComposerHandle, ChatProps>(function AgentConversations({ host, conversations, agentId, showNewConversation = true, showToolCompletion = false, showToolDuration = false, showMessageStatus = true, activityDisplay, compactActivity, showPageContext = true, agentAvatars = "hidden", welcomeText, suggestions, contextLabel, className, onContextCleared, ...localization }: ChatProps, ref) {
  return <Surface conversations={conversations} className={className} {...localization}><AgentWidget host={host} composerRef={ref} onContextCleared={onContextCleared}
    appName="conversations" projectId={conversations.projectId} installId={conversations.installId ?? 0}
    instanceId={agentId} widgetSettings={{agent_avatars:agentAvatars,display_mode:"browser",show_new_conversation:showNewConversation,show_page_context:showPageContext,show_tool_completion:showToolCompletion,show_tool_duration:showToolDuration,show_message_status:showMessageStatus,...activityWidgetSettings(activityDisplay,compactActivity),welcome_text:welcomeText,suggestions,context_label:contextLabel,composer_layout:localization.composer?.layout}}
  /></Surface>;
});
/** Every agent's conversations in one surface; new conversations pick their agents. */
export const ProjectConversations = forwardRef<ConversationComposerHandle, Omit<ChatProps, "agentId">>(function ProjectConversations({ host, conversations, showNewConversation = true, showToolCompletion = false, showToolDuration = false, showMessageStatus = true, activityDisplay, compactActivity, showPageContext = true, agentAvatars = "threads", welcomeText, suggestions, contextLabel, className, onContextCleared, ...localization }, ref) {
  return <Surface conversations={conversations} className={className} {...localization}><ProjectWidget host={host} composerRef={ref} onContextCleared={onContextCleared}
    appName="conversations" projectId={conversations.projectId} installId={conversations.installId ?? 0}
    widgetSettings={{agent_avatars:agentAvatars,show_new_conversation:showNewConversation,show_page_context:showPageContext,show_tool_completion:showToolCompletion,show_tool_duration:showToolDuration,show_message_status:showMessageStatus,...activityWidgetSettings(activityDisplay,compactActivity),welcome_text:welcomeText,suggestions,context_label:contextLabel,composer_layout:localization.composer?.layout}}
  /></Surface>;
});
export const ConversationThread = forwardRef<ConversationComposerHandle, ChatConfiguration & {
  host?: ConversationHost; conversations: ConversationsClient; conversation: Conversation; onChanged?: () => void;
  showToolCompletion?: boolean; showToolDuration?: boolean; showMessageStatus?: boolean; activityDisplay?: ActivityDisplayChoice; compactActivity?: Partial<CompactActivityOptions>; showPageContext?: boolean; agentAvatars?: AgentAvatarMode;
  welcomeText?: string; suggestions?: ComposerSuggestion[]; contextLabel?: string;
}>(function ConversationThread({ host, conversations, conversation, onChanged = () => {}, showToolCompletion = false, showToolDuration = false, showMessageStatus = true, activityDisplay, compactActivity, showPageContext = true, agentAvatars = "hidden", welcomeText, suggestions, contextLabel, onContextCleared, ...localization }, ref) {
  if (conversation.project_id !== conversations.projectId) throw new Error("Conversation project does not match the host scope");
  return <Surface conversations={conversations} {...localization}><Thread host={host} ref={ref} key={conversation.id} conversation={conversation}
    archived={Boolean(conversation.archived_at)} onActed={onChanged} onRemoved={onChanged}
    agentAvatars={agentAvatars} showPageContext={showPageContext} welcomeText={welcomeText} suggestions={suggestions} contextLabel={contextLabel} onContextCleared={onContextCleared}
    showToolCompletion={showToolCompletion} showToolDuration={showToolDuration} showMessageStatus={showMessageStatus} activityDisplay={activityDisplay} compactActivity={compactActivity}/></Surface>;
});

import { useEffect, useState } from "react";
import InboxWidget from "./InboxWidget";
import Panel, { ApprovalCard as ApprovalView, ReportCard as ReportView, AlertCard as AlertView } from "./ConversationsPanel";
import type { Message } from "./types";
export function Inbox({ conversations, agentId, conversationsHref, eventRevision, size = "full", ...localization }: ChatConfiguration & {
  conversations: ConversationsClient; agentId?: number; conversationsHref?: string; eventRevision?: number; size?: "half" | "full";
}) {
  return <Surface conversations={conversations} {...localization}><InboxWidget key={agentId} agentId={agentId} projectId={conversations.projectId} installId={conversations.installId}
    conversationsHref={conversationsHref} eventRevision={eventRevision} widgetSize={size}/></Surface>;
}
export function ConversationsPanel({ host, conversations, agentId, agentAvatars, ...localization }: ChatConfiguration & { host?: ConversationHost; conversations: ConversationsClient; agentId?: number; agentAvatars?: AgentAvatarMode }) {
  return <Surface conversations={conversations} {...localization}><Panel host={host} appName="conversations" projectId={conversations.projectId}
    installId={conversations.installId ?? 0} instanceId={agentId} agentAvatars={agentAvatars}/></Surface>;
}
export function ApprovalCard({ conversations, message, onChanged, ...localization }: ChatConfiguration & { conversations: ConversationsClient; message: Message; onChanged?: (message: Message) => void }) {
  const [current,setCurrent]=useState(message);
  useEffect(()=>setCurrent(message),[message]);
  return <Surface conversations={conversations} {...localization}><ApprovalView message={current} onAction={async(id,action,note)=>{
    const result=await conversations.act(id,action,note);setCurrent(result.message);onChanged?.(result.message);
  }}/></Surface>;
}
export function ReportCard({message, ...localization}:ConversationLocalization & {message:Message}) {return <ConversationLocalizationProvider {...localization}><ConversationLocaleRegion fill={false}><ReportView message={message}/></ConversationLocaleRegion></ConversationLocalizationProvider>;}
export function AlertCard({message, ...localization}:ConversationLocalization & {message:Message}) {return <ConversationLocalizationProvider {...localization}><ConversationLocaleRegion fill={false}><AlertView message={message}/></ConversationLocaleRegion></ConversationLocalizationProvider>;}

/** Register these local exports under the existing manifest names. Inject the
 * trusted conversations client separately from message/settings props. */
export const conversationsComponents = {
  "agent-conversations": AgentConversations,
  "inbox-overview": Inbox,
};

export { MessageComponents, ConversationComponentProvider } from "./messageComponents";
export { InstalledAppComponentProvider } from "./appComponents";
export type { AppComponentLoader, InstalledComponentApp, AppCardModule } from "./appComponents";
export {CardWorkspaceProvider,useCardPresentation} from "./cardWorkspace";
export type {AgentViewsChoice} from "./cardWorkspace";
export type {CardPresentation} from "./cardWorkspace";
export type { ConversationComponentRenderer, ConversationComponentRenderers, ConversationComponentProps } from "./messageComponents";
export type { CardComponent, ComponentInteraction, InteractionField, InteractionAction } from "./types";
