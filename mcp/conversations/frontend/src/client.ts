import { defineAppExtension, type AppHandle, type SubscribeOptions } from "@apteva/web-sdk";
import type { Attachment, AgentInfo, ChangePage, Conversation, ConversationPage, InboxPage, Message, MessageDelivery, MessageReceipts, ToolActivity, StreamFrame, UnreadEntry, ConversationWorker, WorkerActivityPage, AgentWork, ActivityHeading } from "./types";
import type { DisplaySettings } from "./compactActivityModel";
import type { WorkspaceDocument, WorkspaceState } from "./cardWorkspaceModel";
import type { LiveToolApp } from "./liveToolSources";

export interface CreateConversation {
  title?: string;
  agent_ids: number[];
  lead_agent_id: number;
  audience?: "operator" | "public";
  conversation_key?: string;
  directive?: string;
}
export interface SendMessage {
  page_context?: import("./pageContext").PageContext;
  content: string;
  client_message_id: string;
  attachments?: Message["attachments"];
  intent?: "soft_break";
  target_agent_ids?: number[];
  target_call_id?: string;
  /** Queue is the default: while a response is active the row waits server-side.
   * Use steer for an explicit immediate dispatch or legacy for old behavior. */
  next_message_behavior?: "queue" | "steer" | "legacy";
}
export interface ListConversations {
  agent_id?: number;
  lead_agent_id?: number;
  archived?: boolean;
  query?: string;
  cursor?: string;
  limit?: number;
}
export interface ConversationSubscription {
  onMessage?: (message: Message) => void;
  onFrame?: (frame: StreamFrame) => void;
  onResync?: () => void;
  onOpen?: () => void;
  onError?: (error: unknown) => void;
  signal?: AbortSignal;
}
export interface ConversationActivitySubscription {
  onFrame: (frame: StreamFrame) => void;
  onMessage?: (message: Message) => void;
  onResync?: () => void;
  onOpen?: () => void;
  onError?: (error: unknown) => void;
  signal?: AbortSignal;
}
export interface VoiceSession {
  id?: string;
  conversation_id?: string;
  agent_id?: number;
  thread_id?: string;
  status: "starting" | "active" | "closed";
  mode?: "live" | "dictation";
  audio_bridge_url?: string;
}
const query = (path: string, values: Record<string, string | number | boolean | undefined>) => {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(values)) {
    if (value !== undefined) params.set(key, typeof value === "boolean" ? (value ? "1" : "0") : String(value));
  }
  return `${path}?${params}`;
};

// getRandomValues also works on local HTTP dashboards without randomUUID.
const instanceKey = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), value => value.toString(16).padStart(2,"0")).join("");

/** App-owned contract. AppHandle supplies authentication, routing and cancellation. */
export class ConversationsClient {
  readonly instanceKey = instanceKey();
  readonly projectId: string;
  readonly installId: number | undefined;
  readonly storageKey: string;

  constructor(readonly app: AppHandle, storageKey?: string, readonly audience?: "public" | "operator", readonly global = false) {
    if (app.name !== "conversations" || (!app.projectId && !global)) throw new Error("Conversations requires a project-scoped conversations app handle");
    this.projectId = app.projectId ?? "";
    this.installId = app.installId;
    // Hosts may provide a stable, non-secret user key. Default isolates client instances.
    this.storageKey = `${app.projectId ?? "global"}:${app.installId ?? "default"}:${storageKey ?? instanceKey()}`;
  }

  list = (options: ListConversations = {}, init?: RequestInit) =>
    this.app.get<ConversationPage>(query("/chats", { ...options, page: 1 }), init);
  get = (id: string, init?: RequestInit) => this.app.get<Conversation>(query("/chats", { id }), init);
  create = (input: CreateConversation, init?: RequestInit) =>
    this.app.post<Conversation>("/chats", { ...input, audience: this.audience ?? input.audience, project_id: this.projectId }, init);
  update = (id: string, input: { title?: string; directive?: string; archived?: boolean }, init?: RequestInit) =>
    this.app.patch<Conversation>(query("/chats", { id }), input, init);
  remove = (id: string, init?: RequestInit) => this.app.del(query("/chats", { id }), init);
  history = (id: string, options: { before?: number; limit?: number } = {}, init?: RequestInit) =>
    this.app.get<ChangePage>(query("/messages", { chat_id: id, page: 1, ...options }), init);
  changes = (id: string, cursor: number, init?: RequestInit) =>
    this.app.get<ChangePage>(query("/changes", { chat_id: id, cursor }), init);
  send = (id: string, input: SendMessage, init?: RequestInit) =>
    this.app.post<Message>(query("/messages", { chat_id: id }), input, init);
  editQueued = (id: string, messageID: number, content: string) =>
    this.app.patch<Message>(query("/messages", { chat_id: id, id: messageID }), { content });
  removeQueued = (id: string, messageID: number) =>
    this.app.del<Message>(query("/messages", { chat_id: id, id: messageID }));
  steerQueued = (id: string, messageID: number) =>
    this.app.post<Message>("/message-queue", { chat_id: id, message_id: messageID, action: "steer" });
  voiceStatus = (id: string) => this.app.get<VoiceSession>(query("/voice", { chat_id: id }));
  startVoice = (id: string) => this.app.post<VoiceSession>(query("/voice", { chat_id: id }));
  renewVoice = (id: string) => this.app.patch<VoiceSession>(query("/voice", { chat_id: id }));
  endVoice = (id: string) => this.app.del<VoiceSession>(query("/voice", { chat_id: id }));
  voiceWorkletURL = () => {
    const url = new URL(this.app.mcpURL(), window.location.href);
    url.pathname = url.pathname.replace(/\/mcp$/, "/ui/realtime-capture-worklet.js");
    return url.toString();
  };
  upload = (chat:string,id:string,name:string,content_base64:string,options:{pasted?:boolean}={}) => this.app.post<Attachment>(query("/attachments",{chat_id:chat}),{id,name,content_base64,...(options.pasted?{pasted:true}:{})});
  attachment = (chat:string,id:string) => this.app.get<{attachment:Attachment;content_base64:string}>(query("/attachments",{chat_id:chat,id}));
  attachmentReference = (chat:string,messageID:number,ref:string) => this.app.get<{attachment:Attachment;content_base64:string}>(query("/attachment-reference",{chat_id:chat,message_id:messageID,ref}));
  /** This reader's app views kept beside the chat. Absent on sidecars before 0.51.0. */
  workspace = (id: string, init?: RequestInit) => this.app.get<WorkspaceDocument>(query("/workspace", { chat_id: id }), init);
  saveWorkspace = (id: string, revision: number, state: WorkspaceState, init?: RequestInit) =>
    this.app.post<WorkspaceDocument>("/workspace", { chat_id: id, revision, state }, init);
  markSeen = (id: string, lastSeenId: number, init?: RequestInit) =>
    this.app.post("/seen", { chat_id: id, last_seen_id: lastSeenId }, init);
  unread = (agentId?: number, init?: RequestInit) =>
    this.app.get<UnreadEntry[]>(query("/unread-summary", { agent_id: agentId }), init);
  activity = (id: string, init?: RequestInit) => this.app.get<ToolActivity[]>(query("/activity", { chat_id: id }), init);
  activityHeadings = (id: string, init?: RequestInit) => this.app.get<ActivityHeading[]>(query("/activity/headings", { chat_id: id }), init);
  workers = (id: string, init?: RequestInit) => this.app.get<ConversationWorker[]>(query("/workers", { chat_id: id }), init);
  workerActivity = (id: string, agentId: number, threadId: string, options: { cursor?: string; detail?: boolean; limit?: number } = {}, init?: RequestInit) =>
    this.app.get<WorkerActivityPage>(query("/workers/activity", { chat_id: id, agent_id: agentId, thread_id: threadId, cursor: options.cursor || undefined, detail: options.detail ? 1 : undefined, limit: options.limit }), init);
  agentWork = (id: string, init?: RequestInit) => this.app.get<AgentWork>(query("/agent-work", { chat_id: id }), init);
  stopWorker = (id: string, workerId: number, init?: RequestInit) =>
    this.app.post<{ workers: ConversationWorker[]; parent_notified: boolean }>("/workers/stop", { chat_id: id, worker_id: workerId }, init);
  // apps is absent from older sidecars and empty for visitors of exported chats.
  toolVisuals = (init?: RequestInit) => this.app.get<{ integrations?: Array<{slug:string;name:string;logo?:string}>; apps?: LiveToolApp[] }>("/tool-visuals", init);
  agents = (init?: RequestInit) => this.app.get<AgentInfo[]>("/agents", init);
  inbox = (options: { agent_id?: number; cursor?: string; limit?: number; project_id?: string } = {}, init?: RequestInit) =>
    this.app.get<InboxPage>(query("/inbox", { page: 1, scope: this.global ? "global" : undefined, ...options }), init);
  act = (messageId: number, actionId: string, note = "", init?: RequestInit) =>
    this.app.post<{ message: Message }>("/message-action", { message_id: messageId, action_id: actionId, note }, init);
  actComponent = (messageId:number,componentId:string,actionId:string,values:Record<string,unknown> = {},init?:RequestInit) =>
    this.app.post<{message:Message;result_delivery_status:string}>("/message-action",{message_id:messageId,component_id:componentId,action_id:actionId,values},init);
  dismiss = (messageId: number, init?: RequestInit) => this.app.post("/message-dismiss", { message_id: messageId }, init);
  deliveries = (id: string, init?: RequestInit) => this.app.get<MessageDelivery[]>(query("/deliveries", { chat_id: id }), init);
  receipts = (id: string, init?: RequestInit) => this.app.get<MessageReceipts>(query("/receipts", { chat_id: id }), init);
  /** The install's display defaults (message status, agent activity). */
  displaySettings = (init?: RequestInit) => this.app.get<DisplaySettings>("/display-settings", init);
  retryDelivery = (id: number, init?: RequestInit) => this.app.post("/delivery-failures", { id }, init);

  subscribe = (id: string, handlers: ConversationSubscription) => {
    const options: SubscribeOptions = {
      eventTypes: ["message", "stream", "resync"],
      signal: handlers.signal,
      onOpen: handlers.onOpen,
      onError: handlers.onError,
    };
    // REST change pages own the durable cursor; ephemeral SSE IDs never advance it.
    return this.app.subscribe<Message | StreamFrame>(query("/stream", { chat_id: id }), (event, meta) => {
      if (meta.event === "resync") handlers.onResync?.();
      else if (meta.event === "stream") {
        if ((event as StreamFrame).chat_id === id) handlers.onFrame?.(event as StreamFrame);
      } else if ((event as Message).conversation_id === id) handlers.onMessage?.(event as Message);
    }, options);
  };

  // The existing user-scoped stream also carries progress-only snapshots for
  // thread lists. One SSE connection covers every visible conversation.
  subscribeActivity = (agentId: number | undefined, handlers: ConversationActivitySubscription) =>
    this.app.subscribe<StreamFrame | Message>(query("/stream", { scope: "user", agent_id: agentId }), (event, meta) => {
      if (meta.event === "stream") handlers.onFrame(event as StreamFrame);
      else if (meta.event === "message") handlers.onMessage?.(event as Message);
      else if (meta.event === "resync") handlers.onResync?.();
    }, {
      eventTypes: ["stream", "message", "resync"],
      signal: handlers.signal,
      onOpen: handlers.onOpen,
      onError: handlers.onError,
    });

  // Shared adapter for administrative UI routes; scope comes exclusively from the handle.
  private checkProject(projectId: string) {
    if (this.global) {
      if (!projectId) throw new Error("Global Conversations actions require the item's project scope");
      return;
    }
    if (projectId !== this.projectId) throw new Error("Conversation project does not match the host scope");
  }
  private scopedPath(path: string, projectId: string) {
    this.checkProject(projectId);
    if (!this.global) return path;
    const url = new URL(path, "http://conversations.invalid");
    url.searchParams.set("project_id", projectId);
    return `${url.pathname}${url.search}`;
  }
  apiGet = <T>(path: string, projectId = this.projectId): Promise<T> => {
    return this.app.get<T>(this.scopedPath(path, projectId));
  };
  apiPost = <T>(path: string, body: unknown, projectId = this.projectId): Promise<T> => {
    const scopedPath = this.scopedPath(path, projectId);
    if (path === "/chats" && this.audience && body && typeof body === "object") body = { ...body, audience: this.audience };
    return this.app.post<T>(scopedPath, body);
  };
  apiPatch = <T>(path: string, body: unknown, projectId = this.projectId): Promise<T> => {
    return this.app.patch<T>(this.scopedPath(path, projectId), body);
  };
  apiDelete = <T>(path: string, projectId = this.projectId): Promise<T> => {
    return this.app.del<T>(this.scopedPath(path, projectId));
  };
}

export function conversationsExtension(options: { storageKey?: string; audience?: "public" | "operator"; global?: boolean } = {}) {
  return defineAppExtension({ app: "conversations", create: ({ app }) => new ConversationsClient(app, options.storageKey, options.audience, options.global) });
}
