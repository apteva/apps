# Conversations frontend

This app-owned package contains the existing Conversations UI and a headless
client over the app's HTTP API. Dashboard entry points in `../ui` are thin
wrappers around the same source. Manifest names remain `agent-conversations`
and `inbox-overview`.

External applications install only the shared SDK and React:

```sh
bun add @apteva/web-sdk@^0.7.0 react react-dom
```

```tsx
import * as React from "react";
import { AptevaClient } from "@apteva/web-sdk";

const client = new AptevaClient({ baseURL, accessToken, refreshAccessToken });
const loaded = await client.apps.load("conversations", {
  projectId, installId, react: React,
  clientOptions: { storageKey: signedInUserId }, // optional non-secret identity
});
const Chat = loaded.components["conversation-chat"];
const Inbox = loaded.components["inbox-overview"];
<Chat conversations={loaded.client} agentId={agentId} />
<Inbox conversations={loaded.client} agentId={agentId} />
// After unmounting consumers:
loaded.dispose();
```

This JSX example uses JavaScript; TypeScript hosts can supply client and component
contracts through `apps.load<ClientContract, React.ComponentType<HostProps>>`.
The included `example/main.tsx` demonstrates loading, errors, cancellation and cleanup
with no imports from this app. Omit `react` for a headless client. The loaded client
uses public audience by default; the backend still enforces the token's permissions.

Retain the loaded client across renders. On logout or a subject/scope change,
unmount the old UI, dispose it and load a fresh instance. Use a unique non-secret
`storageKey` per user when drafts should survive remounts. Tokens never enter draft
storage. A parent must supply a usable height. Styles are loaded automatically,
scoped under `.apteva-conversations`, and removed after the final consumer disposes.

Run `bun run scripts/build-panels.ts --app conversations` from the apps repository.
Native dashboard panels embed the same generated, scoped CSS that the Web SDK loader mounts for external hosts. They do not depend on a dashboard Tailwind source scan or a separate dashboard release. Host theme tokens (for example `--font-base`, `--bg`, `--text`, and `--accent`) are inherited; unthemed hosts get local defaults.

It builds dashboard bundles and `/ui/frontend.json` plus content-addressed client,
UI and style assets. The normal app release includes these files. Hosts may use
the platform-served frontend above or pin the same UI through the npm package
`@apteva/conversations`. A platform upgrade is not required.

The SDK requires HTTPS or localhost and a host CSP allowing `script-src blob:`
and inline styles. It checks asset integrity and uses authenticated fetches with
explicit project/install scope. Pass the host's React 19 instance; no extra React
copy or import map is loaded. Explicit loading trusts this app's code in the host.

Component names include `conversation-chat`, `agent-conversations` (browser layout),
`conversation-thread`, `conversations-panel`, `inbox-overview`, `approval-card`,
`report-card`, and `alert-card`. The original manifest names stay intact. Inject
the trusted `conversations` client separately from untrusted message props.
Agent chat components accept `agentId`; dashboard wrappers translate their
existing `instanceId` prop. Only an explicit `apps.load` call loads app code.

The client exposes list/get/create/update/remove, history/changes/send/subscribe,
markSeen/unread, agents, inbox/act/dismiss, and delivery status/retry. Sends require
a stable `client_message_id`; preserve the entire request when retrying an
uncertain response. REST change pages own the durable replay cursor. SSE stream
frames remain ephemeral and cannot advance that cursor or suppress later edits.

## Persistent views

Conversations 0.26.0 adds shared side-panel and in-page floating placement for
installed-app cards. See [the producer guide](../COMPONENT_VIEWS.md) for existing
SDK declarations, canonical resource references and the optional injected
`presentation` prop. The exported React surfaces include the same workspace.
Native channels keep their own supported presentation.

From 0.51.0 kept views are tabs, saved for each reader on the server, and an
agent can ask for a view to open beside the chat (`components[].workspace`).
Every surface takes `agentViews`: `"default"` follows the install setting
(operator chats only), `"on"` and `"off"` decide for that surface.
`useCardWorkspaceLayout()` reports how much room a docked view takes, so a host
with its own side column can fold it while there is no room for both.

## Installed app message cards

Dashboard chat, agent/project widgets and Inbox details resolve message cards
from the existing `provides.ui_components` catalog. The declared component must
allow `chat.message_attachment`. Modules load through the authenticated app
proxy using the installation version and the message's project, including items
opened from a global Inbox. Project and installation context override message
props. Missing declarations and failed modules show an unavailable state; Retry
reloads the catalog and module. `apteva:apps-changed` refreshes mounted cards.

Exported React surfaces accept `componentRenderers` for explicit local exports,
or an optional `appComponentLoader` with `catalog(projectId)` and
`loadModule(url)` methods. These are trusted host inputs. The same adapters are
available as `ConversationComponentProvider` and `InstalledAppComponentProvider`
in the React package. External hosts do not automatically execute code from
other apps. Hosts opting into module loading must supply the app modules' shared
React/UI-kit runtime and authorized API access. Native/external-channel rendering
continues to depend on that host's supported renderer or fallback.

## Localization and host wording

All eight exported surfaces accept optional `locale`, `timeZone`, and `messages`
props. This includes `conversation-chat`, `agent-conversations`,
`conversation-thread`, `conversations-panel`, `inbox-overview`, and the three cards.
No Web SDK change or extra frontend dependency is required:

```tsx
const Chat = loaded.components["conversation-chat"];
<Chat
  conversations={loaded.client}
  agentId={agentId}
  locale="fr-FR"
  timeZone="Europe/Paris"
  messages={{
    "chat.empty": "Aucun message pour le moment. Comment puis-je vous aider ?",
    "chat.placeholder": "Écrivez votre message…",
  }}
/>
```

English remains the default. Bundled dictionaries cover English, French, and
Spanish, including dialogs, inbox/card chrome, accessibility text, and Telegram
administration. Regional locales such as `fr-CA` use the French dictionary while
retaining regional number/date formatting. Unsupported languages fall back to
English copy; invalid locale tags fall back to `en`. Absolute timestamps use the
supplied IANA timezone, or the browser timezone when omitted/invalid. Relative
times and plurals use `Intl` with the selected locale.

`messages` overrides individual stable keys; missing keys use the selected
language, then English. An empty string is a valid override. Strings are rendered
as text, never HTML. Keys and bundled translations are in `src/locales.ts` and
`src/telegramLocales.ts`. Common host overrides include `chat.empty`,
`chat.placeholder`, `chat.reconnectingPlaceholder`, `chat.history`, `chat.new`,
`chat.send`, and `inbox.caughtUp`.

Messages with parameters use `{name}` or `{count}`. For plural copy, provide an
object with `other` and optional CLDR categories (`zero`, `one`, `two`, `few`,
`many`), for example:

```tsx
messages={{
  "inbox.count": { one: "{count} demande", other: "{count} demandes" },
}}
```

The host owns the current language and its override dictionary. Pass updated
props when the user changes language; keep `loaded.client` and component keys
stable. Updating localization does not reload the app, reset drafts, or restart
chat subscriptions. The example hosts demonstrate live language switching.
Settings are scoped to each mounted surface, so separate users/embeds do not
share a global locale. Source consumers can also use
`ConversationLocalizationProvider` or the localization props on
`ConversationsProvider`; nested component props override inherited settings.
The dashboard wrappers accept the same props. Connecting them to the dashboard's
language preference is a separate host change.

Localization applies to UI chrome. Authored chat content, conversation titles,
reports, custom approval action labels, and server-provided error details are
preserved. It does not change agent instructions, generated response language,
API enum values, or the default stored Telegram conversation-title prefix.

## Application-user boundary

Application-user credentials are platform-issued tokens, not arbitrary Auth JWTs.
For an external host, the issuer policy must grant `app_user` on `conversations`,
explicit `agent_ids`, and only the required actions:

- Chat: `chat.read`, `chat.create`, `message.read`, `message.send`, `stream.read`,
  `chat.seen`, `delivery.read`.
- Optional owner operations: `chat.update`, `chat.delete`, `delivery.retry`.
- Optional integration logos: `tool_visuals.read` for `GET /tool-visuals` (no installed-app list for application users).
- Own inbox and cards: `inbox.read`, `inbox.dismiss`, `approval.act`.

Integration-logo metadata requires the exact `tool_visuals.read` action in the
issuer policy, alongside the usual explicit `agent_ids`. Chat/message read
permissions do not imply this action. Requests without it remain forbidden;
the frontend retains its static icon registry if metadata is unavailable.
This action grants visual metadata only, not chat access or tool execution.

For signed-in platform users, `GET /tool-visuals` also lists the project's
installed apps (`apps`: name, display name, icon, icon style), so apps released
after this bundle still get their name and icon on tool rows. Application
users get an empty list. The built-in list keeps its inline icons; a live icon
only fills a gap, and only after the page has loaded it with the same request
the CSS mask makes, so hosts without a platform session keep the glyph.

External subjects are isolated by project, issuer app/install, organization and
subject type/ID. Migration 010 creates the app-local identity map; negative local
user IDs cannot overlap positive platform user IDs. Existing ownership and data
are unchanged. External users cannot see ownerless project-wide conversations,
operator conversations, another subject's history, or Telegram administration.
Creation is restricted to permitted agents and public audience; directives come
from issuer policy. Multi-agent tokens must provide an allowed agent projection
for aggregate reads. Scope parameters and the component registry grant no access.

External hosts require a platform with application-user token minting, trusted
subject headers, scoped app routing and allowed-origin CORS. Configure the host
origin in the issuer policy; dashboard session cookies stay on the dashboard.

## Validation

```sh
bun test mcp/conversations/ui mcp/conversations/frontend/tests/client.test.ts mcp/conversations/frontend/tests/localization.test.ts
bunx --no-install tsc -p mcp/conversations/tsconfig.json
bun run scripts/build-panels.ts --app conversations
bunx --no-install playwright test -c mcp/conversations/frontend/playwright.config.ts
```

The browser fixture deliberately supplies no app stylesheet to the dashboard: its panel must carry its own. It compares computed typography and layout with SDK-loaded chat, checks theme inheritance and isolation, and renders real Markdown replies, multiple speakers, delivery failures and streaming text. It tests both hosts at desktop/mobile widths and exercises
report/approval UI over a controlled HTTP/SSE service. Real platform/token and
real-Codex evidence is recorded separately; a fixture token does not establish
backend isolation.

### Tool activity

Dashboard panels and exported chat share the `ChatToolActivity` renderer, grouping rules and scoped styles. Tool rows show the source icon and activity text by default. Failed calls still show their failure indicator. In the full Conversations panel, **Display** lets the viewer enable completed checkmarks and execution time; the choice is saved in that browser. The dashboard agent-conversations widget exposes `show_tool_completion` and `show_tool_duration` settings (both default to false). React hosts can pass `showToolCompletion` and `showToolDuration` to `ConversationChat`, `AgentConversations`, or `ConversationThread`. First-party app icons are bundled from public app metadata; custom sources use the fallback resolver when no matching metadata is available.

Message status shows under a person's latest message how far it got with each agent it went to: **Sent** (stored), **Delivered** (the platform accepted its event for the agent) and **Read** with a time (the agent's thread started on it: the platform's lifecycle callback for the message's event, `event.active` or else `event.settled`, or the agent's reply). Earlier messages show theirs on hover or focus, and the line's tooltip lists every time. Two agents are named ("Read by Ada 7:51 · Delivered to Max"); three or more are counted ("Read by 2 of 3"). A failed or unconfirmed delivery keeps its own error and retry instead. It is on by default: the install's `message_status` setting turns it off everywhere, **Display → Show message status** turns it off for one viewer, the agent-conversations widget has `show_message_status`, and React hosts can pass `showMessageStatus={false}`. Clients read `GET /receipts?chat_id=` (`{enabled, items}`) and live `receipt` stream frames.

Agent activity can be **detailed** (the default: each tool call, heading, helper and wait as its own row) or **compact**: while an agent works, one bubble with the current tool's icon and dots replaces all of that, for people who only need to know it is working. Thinking before any call shows the agent's mark; the icon changes as tools change, holding each for under a second so quick calls don't flicker. Agent messages, replies, cards, approvals, questions, errors, queued messages and message status always show. Four fields tune the bubble: `icon` (`tool`, `agent` or `none`), `label` (`none` for dots only, or `title` for the activity title the agent wrote), `afterReply` (`hidden`, `steps` for a "Show 3 steps" link under the reply that opens the detailed rows in place, or `work` for "Worked for…") and `expandable` (tap the bubble to see the steps while it works). Screen readers still hear what the agent is doing ("Using News", the activity title, or "Thinking").

The first level that chooses wins: the viewer's **Display → Agent activity** (or a widget's `activity_display`, or React's `activityDisplay` prop), then the conversation's **Agent activity** in its details (`PATCH /chats?id=` with `activity_display`: `""`, `detailed` or `compact`), then the install's `activity_display` setting, where `auto` is compact for public conversations and detailed for operators. The bubble's fields come from the install (`compact_icon`, `compact_label`, `compact_after_reply`, `compact_expandable`), overridden per widget with the same names or per React host with `compactActivity={{ icon, label, afterReply, expandable }}`. Clients read the install's defaults from `GET /display-settings`.

The shared transcript displays conversation-bound tool starts and results. Activity is stored separately from messages and replayed through `/activity` on load, reconnect and periodic reconciliation. Live updates travel in `stream` frames under `tool_activity`, with stable IDs and revisions. The endpoint uses the same conversation and delegated `message.read` access checks as history. It carries display metadata only, never tool arguments or raw results, and does not create unread messages or outbound deliveries. Activity collected after this feature is installed survives refreshes; older platform telemetry is not imported automatically.

Running calls animate until their result arrives. If the response continues after a result, the completed call stops animating and the transcript shows Thinking while the model prepares its next step. New message timestamps retain subsecond precision so messages and tool calls within the same second sort in their recorded order.

The main composer action pauses an active reply or tool when the input is empty, and switches to send as soon as a draft is entered. Pausing remains an advisory request.

### Pasted text

From 0.52.0 a paste of more than 2,000 characters or 30 lines becomes a **Pasted text** block above the input, in every chat surface. The reader can open it (Copy, Download, and Move to message while composing), remove it, add more, and send it with or without words of their own. Shorter pastes and paste as plain text (with Shift) go into the input. The sent message keeps the block; `Attachment` then carries `pasted`, `lines` and `preview`, and `attachment(chatId, id)` returns the text.

A block is message text, not a file: the agent receives all of it inside the message. Typed and pasted text share a limit of 256 KB; the composer refuses more before sending and offers to attach it as a file when `files` is on. Blocks count toward `maxFiles`, but not toward `accept` or `files: false`.

Turn it off for an install with **Fold long pasted text** (`pasted_text`), or for one host with `composer={{ pastedText: false }}`. Headless hosts can call `upload(chatId, uploadId, "Pasted text.txt", contentBase64, { pasted: true })`; if the returned attachment has no `pasted`, the sidecar is older than 0.52.0 and the text belongs in `content`.

A send the app refuses (HTTP 4xx) stores nothing: the composer drops that request and the next send uses what it holds. Only an unconfirmed send (network, timeout, 5xx) is retried with its original idempotency key.

### Composer attachments

Every chat surface uses the same attachment composer and message renderer. Its `+` menu includes files/photos and screenshot capture; paste and drag/drop work too. Attachments can be sent with or without text while an agent is active. Completed uploads remain in the per-conversation session draft; a pending send retains its original idempotency key. Unsaved uploads interrupted by a reload must be selected again.

For a fixed one-row textarea, use `composer={{ layout: "single-line" }}`. The attachment button, input and send/pause button stay on one row at every width. Image/file previews remain above the controls; long or multiline drafts scroll inside the textarea. Enter sends, Shift+Enter inserts a newline. French locale strings and screenshot/file handling are unchanged. Unknown layout values throw a descriptive error, including for JavaScript hosts.

The composer is a rounded box with the draft on top at full width and a slim tools row beneath it: `+` and the microphone on the left, send/pause on the right. The text is never squeezed between buttons. The send button is grey until there is something to send. The composer defaults to `layout: "auto"`: the compact spacing when its chat container is 480px wide or narrower (phones, docks, the Helper), and the expanded spacing otherwise. Set `composer={{ layout: "compact" }}` to always use the tighter spacing (a one-line draft row that grows as you type), or `composer={{ layout: "expanded" }}` to always keep the larger box. Long text grows vertically up to six lines, then scrolls; attachment previews appear above the draft. Switching layouts preserves the draft and attachments. The dashboard widget exposes the same choice under **Composer layout** (`composer_layout`). Before 0.28.0, compact and narrow automatic composers put `+`, the text and send on one row.

Configure `composer` on `ConversationChat`, `ConversationThread`, `AgentConversations`, `ConversationsPanel`, or `ConversationsProvider` (and the native dashboard wrappers):

```tsx
<ConversationChat conversations={conversations} agentId={agentId}
  composer={{
    layout: "auto",
    files: true,
    pastedText: true,
    screenshot: true,
    accept: "image/*,.txt,.pdf",
    maxFiles: 5,
    maxFileBytes: 10 * 1024 * 1024,
    // Optional native capture bridge; return null when canceled.
    captureScreenshot: async () => nativeHost.captureScreenshot(),
    actions: [{ id: "notes", label: "Attach notes", run: async () =>
      new File(["My notes"], "notes.txt", { type: "text/plain" }) }],
  }} />
```

Browser screen capture uses the browser's screen/window/tab picker in a secure context, captures one frame and stops the media tracks immediately. Unsupported browsers can still paste or upload a screenshot. Native callbacks are trusted host code; serialized message content cannot register actions.

The headless client offers `upload(chatId, uploadId, filename, contentBase64)` and `attachment(chatId, attachmentId)`. Upload IDs must be 16–80 characters and reused on retries. Send references as `attachments: [{id, type}]`; the server resolves canonical metadata and rejects cross-conversation or cross-sender references. Reads require `message.read`; uploads and sends require `message.send`. Exported hosts use the same delegated Conversations permissions, without granting visitors Storage access.

Uploads are limited server-side to 10 MiB each, ten attachments per message, and 100 MiB of pending originals per conversation. PNG/JPEG/WebP/GIF images are decoded with a 40-megapixel limit and resized to a bounded JPEG for preview and Core vision. Originals remain available for authenticated downloads. Messages persist previews and attachment IDs; originals live in the app database and follow its backup/restore and conversation deletion. Unsent local uploads older than one day are reclaimed on the next upload.

To also retain files in Storage, bind a Storage app (v0.12.3+) and enable **Copy attachments to Storage** (`attachment_storage=true`) in Conversations settings. Sending then creates private copies and includes `storage_app: "storage"` and `file_id` on the returned message attachments. This is optional and uses the binding's selected install. Conversations retains originals for reliable authorized history; Storage copies have independent retention. Storage failure prevents sending and allows retry with the same IDs.

User image thumbnails are capped at 180px and aligned right above the text in both dashboard and exported chat. Click to enlarge, view metadata or download the original. This display limit does not reduce the image sent to the agent.

Images are delivered as actual Core `image_url` content parts in the existing conversation event. Conversations instructs the agent to inspect current images directly and answer simple image questions without a preliminary acknowledgement or attachment-reading call. Non-image events retain the Conversations `conversation_id` and `attachment_id`, and optionally include a Storage `file_id` when attachment copying is enabled. They also include a server-backed file handle that a compatible file, document, or ZIP-import tool can consume directly; the platform supplies the bytes and the model never sees base64. The Conversations attachment ID itself is scoped to this app and is not a generic blob reference. A file ID alone never substitutes for vision data. This is an app-level routing and instruction change; Core image retention is unchanged. PDF/Office content is not automatically extracted. File contents remain user-provided data.

Agents may also attach a server-backed `blobref://` handle produced by image generation or another compatible tool when calling `conversations_send`. Conversations stores the opaque handle in the durable message, and authorized viewers resolve it through the authenticated message route on demand. The browser never receives a bearer reference without the conversation and message authorization checks; revocation or removal of the source thread makes the image unavailable.

## Pinning the shared UI in a TypeScript host

```sh
bun add @apteva/conversations@0.23.12
```

```tsx
import { ConversationChat, type ChatProps, type ComposerOptions } from "@apteva/conversations/react";
import type { ConversationsClient } from "@apteva/conversations";
import "@apteva/conversations/styles.css";

// Load only the app client: omit React so the loader does not mount another UI or stylesheet.
const loaded = await client.apps.load<ConversationsClient>("conversations", {
  projectId, installId, clientOptions: { storageKey: signedInUserId },
});
const composer = { layout: "single-line" } satisfies ComposerOptions;
<ConversationChat conversations={loaded.client} agentId={agentId} locale="fr-FR" composer={composer} />;
```

The named React export checks all props without an `any` component cast. The
package and dashboard use the same `ConversationChatView` and scoped stylesheet.
Keep the installed Conversations backend current for attachment/tool APIs.

Agent icons are optional in embedded React surfaces: set `agentAvatars` to
`"header"`, `"threads"`, or `"both"` (`"hidden"` is the embedded default).
The full `ConversationsPanel` defaults to `"both"`. Dashboard widget settings
use the equivalent `agent_avatars` property. Direct chats use Server's agent
appearance metadata; rooms use a group symbol. Older servers fall back to the
generic robot. Icons follow the active Apteva theme and do not change activity
or unread indicators. The renderer is a checked-in snapshot of the shared UI
kit so apps remain compatible with older hosts; refresh it explicitly using
`bun run sync-agent-mark.ts /path/to/ui-kit/src/AgentMark.tsx`.

## Interactive message components

Agents use the existing `conversations_send.components` argument. No extra tool
is required. A component has an ID unique within its message, `version: 1`, an
`app/name` renderer identity, display `props`, and an optional `interaction`.
For example:

```json
{
  "id": "tone",
  "version": 1,
  "app": "conversations",
  "name": "question-card",
  "props": {"title": "Which tone?", "body": "I will use concise and continue."},
  "interaction": {
    "blocking": false,
    "inbox": true,
    "fields": [{
      "id": "tone", "label": "Tone", "type": "choice", "required": true,
      "allow_custom": true,
      "options": [{"id": "concise", "label": "Concise"}, {"id": "detailed", "label": "Detailed"}]
    }]
  }
}
```

`blocking` defaults to false and `inbox` defaults to true. Optional questions
remain answerable after the agent's final reply; they do not keep Thinking or
thread activity active. The agent continues using an explicit assumption.
Blocking input requires a final-phase send followed by waiting; its card says
“Waiting for your answer.” It does not keep the response animation active.
This version supports interactive components in operator conversations.

Fields support `text`, `textarea`, `choice`, and `multichoice`. Free-text choices
are available for single-choice fields. Up to 12 fields, 8 actions, and 20
components are accepted. If actions are omitted, Submit and Skip are added.
Explicit actions use `{id,label,style?,cancel?}`; `cancel: true` skips without
requiring field values. Optional `expires_at` uses a future RFC3339 timestamp;
the delivery worker persists expiry and notifies the requester.

The app owns pending/answered/cancelled/expired state, values, and resolution
actor/time. Chat and inbox read the same durable message. Submit through the
existing `/message-action` route with `{message_id,component_id,action_id,values}`
or `client.actComponent(messageId, componentId, actionId, values)`. Identical
retries return the saved result; changed answers or conflicting concurrent
writes return a conflict. Reload before retrying a concurrent conflict.
The last inbox-visible pending component must resolve before the inbox row
clears. A question with `inbox: false` is still actionable in chat.

Results enter the durable delivery ledger and return as `[component.result]`
to the original agent/thread, including conversation/message/component IDs,
status, action, values, and actor. The stable source event identity deduplicates
transport retries. Values are user data; answers never authorize gated actions.
Existing approval tools retain their authorization and verdict behavior.
Approvals, reports, alerts, and forms share `MessageComponents` rendering;
previously saved cards without IDs or versions remain supported. Pending form
drafts use the existing client storage scope, survive pane/layout remounts, and
are cleared after a successful answer or skip.

Hosts using the React package can register future widgets:

```tsx
import {
  ConversationChat, ConversationComponentProvider,
  type ConversationComponentProps,
} from "@apteva/conversations/react";

function Picker({component, submit}: ConversationComponentProps) {
  return <button onClick={() => void submit("submit", {tone: "concise"})}>
    {String(component.props.title)}
  </button>;
}

<ConversationComponentProvider renderers={{"example/picker": Picker}}>
  <ConversationChat conversations={conversations} agentId={agentId} />
</ConversationComponentProvider>
```

Custom renderers reuse the same submission/lifecycle contract; they must handle
pending/resolved display and submission errors. Unknown interactive names fall
back to the built-in form renderer. Unsupported component versions are displayed
read-only. Display-only unknown components remain inspectable as details.

## Thread actions

Thread lists in the panel, browser widget and focused-widget history share a
right-click menu. The same actions are available from a row's ellipsis button,
visible on hover/focus and always visible on mobile. Shift+F10 or the Context
Menu key opens it; arrows, Home/End, Enter and Escape support keyboard use.
Opening the menu does not select a thread, mark it read or touch its draft.

Actions include Rename, Mark as read when unread, Conversation details,
Archive/Restore and confirmed Delete. Archive confirmation explains cancellation
of queued work. API access checks remain authoritative; failures remain visible
and preserve the pending input. Native popovers keep menus in the top layer
without losing host theme inheritance. Text inputs, links and content outside
thread rows retain the browser context menu.

All React chat/panel exports accept `threadActions: false` to disable these menus,
or `{enabled?: boolean, actions?: ThreadAction[]}` to add host actions. Host
actions receive the clicked conversation and scoped Conversations client.
The dashboard browser widget also accepts `widgetSettings.thread_context_menu`
(default true). No agent tool or Core change is required.

```tsx
<ConversationChat conversations={conversations} agentId={agentId}
  threadActions={{actions:[{id:"inspect",label:"Inspect",
    onSelect: (conversation) => inspectConversation(conversation.id)}]}} />
```

## Suggested next message

An agent may attach one display-only component to the same non-empty final reply:

```json
{
  "app": "conversations",
  "name": "reply-suggestions",
  "props": {"items": [{"id": "next", "text": "Implement the fix and run the relevant tests."}]}
}
```

This first version accepts exactly one item with 1-500 characters of plain text,
and no `interaction`. It uses the existing send tool and message persistence;
there is no extra generation call, inbox item or answer event. A suggestion is
optional and should describe a useful next user message. Routine replies need
none. Multiple items and progress-only suggestions are rejected.

The shared composer presents the same text as a muted ghost on desktop and
mobile. Tab from the focused, empty textarea or tapping the ghost fills the
editable draft without sending. Enter/Send remains a separate action and uses
the existing queue behavior. Escape dismisses the current hint. Shift+Tab and
IME composition retain their normal behavior. Accept/dismiss never calls an
agent tool or message endpoint. The ghost uses native button semantics for
assistive technology, without a separate row of suggestion/option buttons.

Only the latest final reply in this conversation is eligible. Later user turns
(including queued turns), later replies, existing drafts/attachments, active
responses, unresolved blocking inputs/approvals, offline agents, uncertain sends,
archived chats and voice input suppress hints. Suggestions do not take focus
when they arrive. User typing replaces the hint with their own draft.

The suggestion is stored with the server-side message. Acceptance/dismissal is
remembered in session storage under the same client/user/project/conversation
scope as drafts. Hosts that need drafts and dismissals to survive page reload
should provide a stable non-secret user `storageKey`, as for existing drafts.
It is not a shared decision or cross-device acknowledgement. All React chat and
panel exports accept `replySuggestions={false}` to disable agent hints. Existing
host-provided empty-conversation welcome suggestions remain independent.

## Floating host assistant on mobile

The panel, agent widget and exported `ConversationChat`, `AgentConversations`,
`ConversationThread` and `ConversationsPanel` accept an optional `host` matching
the shared host UI contract (`ConversationHost` is exported from `/react`).
Dashboard injects this prop for its panels and contributions; other hosts can
pass their compatible `AppHost` directly.

A mounted conversation pane requests
`host.ui.request({chatAssistant:{launcher:"hidden_on_compact"}})` only when
`host.capabilities.ui.chatAssistantLauncher` is enabled. It releases the request
when the pane closes, unmounts, or receives a replacement host. In the full
panel, mobile Back unmounts the pane even though its conversation remains
selected, so the launcher reappears on the list. Inbox lists, Telegram settings,
empty selections and new-conversation forms make no request.

The host decides its compact breakpoint and foreground eligibility. Desktop
keeps the floating launcher. Requests change neither user preferences nor the
assistant's open conversation, drafts or voice session. No manifest `host_ui`
default is declared. Older hosts without the capability retain their existing
behavior; installing this app alone does not add the capability to an older
Dashboard. No runtime import of the unreleased host SDK is required.

## Live voice transcript revisions

Core's `realtime.user` / `realtime.assistant` events may be cumulative updates
for one `transcript.id`, rather than complete new messages. Conversations saves
one row per conversation, voice thread, speaker, generation and transcript ID;
later checkpoints update its content and metadata under the same message ID.
The normal durable revision cursor and SSE message channel carry these edits.
Voice transcript updates never become fresh inbound agent turns.

The shared chat view groups adjacent same-speaker segments from the same voice
session/generation when their recorded audio ranges are contiguous or separated
by at most 1.5 seconds. Other speakers, typed messages, cards, attachments and
longer gaps remain boundaries. Grouping is display-only; durable segment IDs,
status and timing metadata remain intact. Blocked transcripts are hidden.

Older Core events without transcript metadata retain event-level idempotency.
Older saved rows without identities are left intact: similar text alone cannot
distinguish repeated speech from the old capture defect. This release prevents
new corruption rather than deleting or guessing away historical messages.
