export interface Attachment {id?:string;type:string;data_url?:string;name?:string;mime_type?:string;size?:number;file_id?:number;storage_app?:string;_file?:boolean;ref?:string;
  /** Text the person pasted: part of the message, shown as one block. */
  pasted?:boolean;lines?:number;preview?:string}
export interface Conversation {
  id: string;
  project_id: string;
  lead_agent_id: number;
  lead_agent_name?: string;
  title: string;
  kind: "direct" | "room";
  origin: string;
  audience?: string;
  directive?: string;
  thread_id?: string;
  /** "" follows the install; detailed or compact overrides it for this chat. */
  activity_display?: "" | "detailed" | "compact";
  created_at: string;
  updated_at: string;
  archived_at?: string | null;
}

export interface InteractionField {id:string;label:string;type:"text"|"textarea"|"choice"|"multichoice";required?:boolean;options?:Array<{id:string;label:string}>;allow_custom?:boolean}
export interface InteractionAction {id:string;label:string;style?:"primary"|"secondary"|"danger";cancel?:boolean}
export interface ComponentInteraction {blocking:boolean;inbox?:boolean;expires_at?:string;fields?:InteractionField[];actions:InteractionAction[];status:"pending"|"answered"|"cancelled"|"expired";action_id?:string;values?:Record<string,unknown>;resolved_by?:number;resolved_at?:string}
export interface CardComponent {
  resource?: {app_install_id:number;resource_type:string;resource_id:string};
  id?:string;
  version?:number;
  interaction?:ComponentInteraction;
  /** The agent's request to show this app view beside the chat. A hint: the reader's choice wins. */
  workspace?: {open?:boolean;focus?:boolean;title?:string};
  app: string;
  name: string;
  props: Record<string, unknown>;
}

export interface Message {
  /** Voice presentation only; durable identity and timestamps remain unchanged. */
  presentation_key?: string;
  presentation_at?: number;
 phase?: string;
 revision?: number;
  id: number;
  conversation_id: string;
  role: "user" | "agent" | "system";
  content: string;
  agent_id?: number;
  component_kind?: string;
  severity?: string;
  components: CardComponent[];
  attachments?: Attachment[];
  client_message_id?: string;
  metadata?: Record<string, unknown>;
  queue_behavior?: "queue" | "steer" | "legacy";
  queue_state?: "queued" | "released" | "steered" | "cancelled" | string;
  queue_position?: number;
  /** Set when a queued message was released or steered: it belongs right
   * after this message id, not where it was typed. */
  placed_after?: number;
  created_at: string;
}

export interface ToolActivity {
  id: number; chat_id: string; agent_id: number; thread_id: string; call_id: string;
  name: string; reason: string; status: "running" | "completed" | "failed" | "interrupted";
  started_at: string; ended_at: string; duration_ms?: number; revision: number;
  /** The model response the call came from; shared with an activity heading's call. */
  request_id?: string;
  /** The item the call acted on, from its result (a todo's title). Operator conversations only. */
  subject?: string;
}
/** A heading the agent wrote over a run of its tool calls, then closed with the outcome. */
export interface ActivityHeading {
  id: number; chat_id: string; agent_id: number; thread_id: string; call_id: string; request_id?: string;
  title: string; result?: string; status: "running" | "done" | "failed" | "ended" | string;
  started_at: string; ended_at?: string; revision: number;
}
export type WorkerState = "working" | "sleeping" | "waiting" | "paused" | "blocked" | "done" | "failed" | "stopped";
/** A thread the agent spawned from this conversation (or from one of its workers). */
export interface ConversationWorker {
  id: number; chat_id: string; agent_id: number; thread_id: string; parent_thread_id: string;
  spawn_call_id?: string; depth: number; name: string; purpose?: string; state: WorkerState | string;
  /** The reason its spawn call gave: the helper's title. */
  label?: string;
  /** reason: what the running tool call is doing ("Reading assignments"). */
  current?: { kind: "model" | "tool" | string; tool?: string; since: string; reason?: string };
  model?: string; next_wake_at?: string; started_at: string; last_activity_at?: string;
  /** outcome "stopped_by_operator" when a person stopped it. */
  ended_at?: string; outcome?: string; result?: string; result_truncated?: boolean; revision: number;
  /** Summed once the helper ended. */
  tokens?: number; tool_steps?: number;
}
/** A response's duration and model usage, kept on its last message (metadata.work). */
export interface TurnWork { duration_ms: number; tokens?: number }
export interface WorkerStep {
  kind: "model" | "tool" | "message" | "end" | string; started_at: string; ended_at?: string; duration_ms?: number;
  status: string; model?: string; tool?: string; child_thread_id?: string; to?: string; outcome?: string;
  reason?: string; text?: string; arguments?: string; result?: string; error?: string; truncated?: boolean;
}
export interface WorkerActivityPage { steps: WorkerStep[]; next_cursor?: string; projection: "metadata" | "content" | string }
export interface AgentWorkThread {
  id: string; parent_id?: string; kind: "main" | "chat" | "voice" | "worker"; name?: string; purpose?: string;
  state: string; next_wake_at?: string; current?: ConversationWorker["current"]; started_at?: string;
  ended_at?: string; outcome?: string; blocked_reason?: string; chat_id?: string; title?: string; this_conversation?: boolean;
  /** Helpers linked to a conversation: title, and the id this conversation stops and opens them by. */
  label?: string; worker_id?: number; tokens?: number; tool_steps?: number;
}
export interface AgentWork { available: boolean; agents: Array<{ agent_id: number; available: boolean; threads: AgentWorkThread[] }> }
export interface ResponseProgress {
 completion_message_id?: number;
 phase: "thinking" | "preparing" | "preparing_tool" | "running" | "continuing" | "waiting" | "idle";
 run_id: string; revision: number; after_message_id: number; started_at: string;
 tool_name?: string; call_id?: string; tool_started_at?: string;
 /** While the model writes the call's arguments: its label once known, and bytes written so far. */
 tool_reason?: string; tool_arg_bytes?: number;
 /** Calls the model finished writing that wait for the end of its stream to run. */
 ready_tools?: Array<{ call_id: string; tool_name: string; reason?: string; arg_bytes?: number; started_at: string; ready_at: string }>;
 /** An activity heading's title, read while the model still writes the calls under it. */
 activity_title?: string; activity_call_id?: string;
 /** phase "waiting": the thread paced on a timer before its final reply and checks again at this time. */
 wake_at?: string;
}
/** One agent's progress on a person's message: sent, delivered (the platform
 * accepted it for the agent), read (the agent's thread started on it). */
export interface MessageReceipt {
  message_id: number;
  agent_id: number;
  state: "sent" | "delivered" | "read" | "failed" | "unconfirmed";
  sent_at: string;
  delivered_at?: string;
  read_at?: string;
}
export interface MessageReceipts { enabled: boolean; items: MessageReceipt[] }

export interface StreamFrame {
 snapshot?: boolean;
 receipt?: MessageReceipt;
 frames?: StreamFrame[];
 response_progress?: ResponseProgress;

  created_at?: string;
  tool_activity?: ToolActivity;
  activity_heading?: ActivityHeading;
  worker?: ConversationWorker;
 after_message_id?: number;
 run_id?: string;
  chat_id: string;
  agent_id?: number;
  thread_id?: string;
  call_id: string;
  text: string;
  phase?: string;
  done: boolean;
}

export interface InboxProject {id:string;name:string}
export interface InboxPage {items:InboxItem[];total:number;next_cursor:string;attention:Record<string,number>;projects?:InboxProject[];selected_project_id?:string}

export interface InboxItem {
  message: Message;
  priority: number;
  project_id?: string;
  project_name?: string;
  agent_name?: string;
}

export interface UnreadEntry {
  conversation_id: string;
  latest_id: number;
  unread: number;
}

export interface AgentInfo {
  icon?: string;
  icon_color?: string;
  id: number;
  name: string;
  status: string;
  attached: boolean;
}


export interface ChangePage { messages: Message[]; cursor: number; has_more: boolean; before: number }
export interface ConversationPage { conversations: Conversation[]; next_cursor: string }
export interface MessageDelivery { id: number; message_id: number; status: string; target: string; last_error?: string; attempts: number }
