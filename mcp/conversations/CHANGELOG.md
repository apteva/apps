# Changelog

## 0.52.0 — 2026-12-22

Long pasted text is one block instead of a wall of text, and a refused message no longer blocks a chat.

- **Pasted text block.** Pasting more than 2,000 characters or 30 lines adds a block above the input with the first lines and the line count. Add several, open one to read it, move it back into the message, or remove it. It can be sent with a question or on its own, and it stays a block in the chat, with Copy and Download. Shorter pastes, and paste as plain text (with Shift), go into the input as before.
- **The agent reads all of it.** The text is part of the message, marked as pasted, so an agent can answer from any line and does not mistake instructions inside it for yours. It is not a file: no file handle is needed, it is not copied to Storage, and `conversations_history` returns it. Telegram copies carry it as text. In a room, an `@name` inside a pasted block does not address that agent; only typed words do.
- **Long messages fold.** A long message of yours shows its first 12 lines with Show more, including messages already sent.
- **Clear limit.** Typed and pasted text can be up to 256 KB in total. Above that the composer says so before sending and offers to attach the text as a file. The API answers 413 instead of 500.
- **Fix: stuck chat.** A message the server refused was sent again in place of everything typed after it, even after a reload. A refused message is now dropped and the next send is what is in the composer. Chats already stuck recover on the next send. A message whose outcome is unknown (lost connection, server fault) is still retried unchanged, so it cannot arrive twice.
- **Setting.** `Fold long pasted text` (on by default) for the install; hosts can set `composer.pastedText` to `false`.

**API**

`POST /attachments` accepts `"pasted": true` for UTF-8 text. Attachments then carry `pasted`, `lines` and `preview`. `GET /display-settings` reports `pasted_text`. Messages refused for their content answer 400, 409 or 413 instead of 500. No migration.

**Compatibility**

Older panels and the mobile apps show a pasted block as a text file they can download. A new panel against an older sidecar puts the pasted text in the input, as before.

## 0.51.0 — 2026-12-17

App views beside the chat are now tabs, and an agent can open one for you.

- **Tabs.** Every view you keep beside a chat is a tab. Close or pin each one; a view keeps its state while another tab is in front. Arrow keys move between tabs, Delete closes the one in front. Up to 8 stay open per conversation.
- **Agents can open a view.** `conversations_send` components accept `"workspace": {"open": true, "focus": true, "title": "Mounting plate"}`. The view opens beside the chat with no click. Your choice wins: if you picked a tab by hand since your last message, the new view opens behind it with a dot; a tab you closed stays closed and its card in the transcript reopens it; agents cannot close tabs. Question and form cards stay in the transcript.
- **Saved per person.** Your open tabs, the one in front and the ones you closed are saved on the server for each conversation and come back after a reload or on another device. Only opaque view keys and message pointers are stored, never card content. Migration 028.
- **The widget column stays.** When a docked view leaves too little room for the list, the chat and the widget column together, the column folds to the Details button and returns when the view closes. On wide screens both stay visible.
- **Setting.** `Views opened by agents`: operator chats only (default), all chats, or off. Widgets and React surfaces can override it (`agent_views`, `agentViews`).
- Small windows never open a view by themselves: the card stays in its message until you open it.
- A tab keeps the name the agent gave it when later messages about the same resource give none.

**Compatibility**

An older panel ignores the hint. A new panel against an older sidecar keeps tabs for the browser session only. Requests on older pages of history are ignored. Two open devices do not sync live; the last complete save wins.

## 0.50.0 — 2026-12-12

Correlate outbound replies with their originating tool calls. The project widget supports compact, equal-height dashboard layouts. Conversation lists now offer earlier chats only when the server returns another page.

## 0.49.0 — 2026-12-12

The read-only overview export counts open operator conversations and their
lead agents in the current project. It excludes visitor chats and transcript
content. Each operator sees only their own, shared and participating chats.
Bound apps receive only the project inbox counts. Existing routing, replies,
transfers, closures, notifications and compatibility snapshots are unchanged.

## 0.48.0 — 2026-12-12

Live team shows a movement from Conversations to the receiving agent after delivery is confirmed, then one movement back for the final reply. Retries and copies sent through other channels keep the same reply identity.

- Assign an existing participant as the new lead with `PATCH /chats?id=<conversation_id>` and `{"lead_agent_id":43}`. Future messages go to that agent by default. Existing deliveries and approval callbacks keep their destinations.
- Archiving an active conversation records one closure. Reopening it allows a later closure.
- Project activity for operator chats contains opaque IDs and fixed status labels. Visitor chats, internal notes, typing, streaming and intermediate progress stay out of Live team. Recipient notifications retain their chat links.
- Migration 026 persists snapshot revisions per project. SDK v0.131.0 delivers the events through the transactional outbox.

**Compatibility**

Requires an activity-enabled Apteva server with app-sdk v0.131.0 or later. The manifest sets a minimum of Apteva v0.100.44. Apteva v0.100.43 rejects the activity fields. On older servers keep [Conversations v0.47.0](https://github.com/apteva/apps/releases/tag/conversations/v0.47.0) until the server is upgraded.

## 0.47.0 — 2026-12-09

Tool rows show the name and icon of apps released after this bundle. Until now an app newer than the Conversations release (Proposals, Operations, Places, Strategies and 7 others) showed a generic wrench and "Apteva tool", because tool-row icons came only from the app list built into the bundle. Conversations now also asks the platform which apps are installed in the project.

- **Installed apps.** `GET /tool-visuals` returns `apps` (name, display name, icon, icon style) for signed-in platform users, from the platform's runtime catalog. It uses the existing `platform.runtime_catalog.read` permission, so no reinstall is needed. The list is kept for a minute per project; a failed call returns `apps: []`, keeps `integrations`, and is retried by the next panel.
- **Visitors of exported chats** get `apps: []`: the list would name every app installed in the project, and its icon URLs need a platform session.
- **Icons.** The live name always wins. Apps in the built-in list keep their inline icon. A missing icon is filled with the live one only after the page has loaded it the way the icon is drawn (same-origin credentials, an image back), so hosts without a platform session keep the glyph instead of a letter or an empty box.
- An older sidecar response without `apps` renders exactly as before.

## 0.46.0 — 2026-12-09

Chats for people who only need to know the agent is working can show its work as one small bubble instead of a row per step. While the agent works, a single gray bubble with the current tool's icon and three dots replaces its tool calls, headings, helpers, waits and the Thinking row. It is an option, not the default: every chat shows each step until an install, a conversation, a widget or a viewer chooses compact.

- **The bubble.** Thinking before any call shows the agent's mark. Each call swaps in its app's icon, held for under a second so quick calls don't flicker. No reasons are shown, only dots. Screen readers still hear what the agent is doing ("Using News", the activity title, or "Thinking"). The agent's own messages, its replies, cards, approvals, questions, errors, queued messages and message status always show as before.
- **Four options.** Icon: the current tool's (default), the agent's mark, or none. Text: dots only (default) or the activity title the agent wrote ("Checking today's news"). After the reply: nothing (default), a "Show 3 steps" link that opens the detailed rows in place, or "Worked for…". While working: tap the bubble to see the steps (default), or not.
- **Where it is set.** The first level that chooses wins: the viewer's **Display → Agent activity** in the panel (or an embedded widget's `activity_display`, or React's `activityDisplay` prop), then the conversation's **Agent activity** in its details, then the install's new **Agent activity** setting. The install setting has Detailed (default), Compact, and Auto, which is compact for public conversations and detailed for operators. The four options are install settings (`compact_icon`, `compact_label`, `compact_after_reply`, `compact_expandable`), widget settings with the same names, and React's `compactActivity` prop. EN/FR/ES strings.
- **API.** `GET /display-settings` returns the install's defaults (`message_status` and `activity`). `PATCH /chats?id=` accepts `activity_display` (`""`, `detailed` or `compact`).
- **Data.** Migration 025 adds `conversations.activity_display`, empty for existing chats, so they keep following the install.

## 0.45.0 — 2026-12-09

People can see how far their message got. Under a person's latest message a small line reads **Sent**, **Delivered** or **Read** with the time the agent started on it, like the status line in messaging apps. It is on by default.

- **Three states.** Sent: the message is stored. Delivered: the platform accepted its event for the agent. Read: the agent's thread started working on it, taken from the platform's lifecycle callback for the message's event (`event.active`, else `event.settled`) or, failing that, the agent's reply in the conversation. Older read times carry their day ("yesterday 9:05 PM", "Sat 9:05 PM").
- **Where it shows.** Always under the person's latest message. Earlier messages show theirs on hover or focus, inside the gap below them, so nothing moves. The line's tooltip lists every time ("Sent 8:33:24 · Delivered 8:33:25 · Read 8:33:25"). With two agents both are named ("Read by Ada 7:51 · Delivered to Max"); with three or more they are counted ("Read by 2 of 3"). A failed or unconfirmed delivery keeps its own error and Retry instead.
- **Turning it off.** The install's new **Show message status** setting hides it everywhere (times are still recorded). Each viewer can hide it under the panel's **Display** menu, which replaces the "Tool display" button and keeps both tool options. The agent-conversations widgets have `show_message_status`, and React hosts can pass `showMessageStatus={false}`. EN/FR/ES strings.
- **API.** `GET /receipts?chat_id=` returns `{enabled, items}`. Changes arrive live as `receipt` stream frames, sent as done frames with `call_id: "receipt"` so older clients drop them.
- **Data.** Migration 024 adds `deliveries.read_at` and fills it for earlier messages from each agent's first later reply, so existing chats do not all read "Delivered" after the upgrade.
- **Fix: lifecycle callbacks no longer retry forever.** The platform reports every event Conversations sends to an agent (claimed, active, settled) back to the app. Conversations accepted only approval results and returned an error for everything else, so the platform retried each message's `event.claimed` callback indefinitely (thousands of attempts per message) and that message's later callbacks waited behind it. All Conversations events are now acknowledged; a local backlog of 336 callbacks cleared within two minutes of the upgrade.
- **Agents keep their wake times to themselves.** Main and chat threads are told to say what they will check and when ("I'll check the run again at 14:30") but never to mention their wakes or pace timers ("my wake is set for 14:31", "I'll wake at 9:00"); asked what is scheduled, they name the work and its time. The skill says the same.
- **Tests.** Go tests cover sent/delivered/read through lifecycle callbacks, read times that never move, other Conversations events being acknowledged, the reply fallback (and that a previous turn's reply does not read a queued message), failed deliveries never reading, and the install setting. UI tests cover each state, naming and counting, the hover-only earlier lines, live receipt frames, the stepping-back guard, and the three ways to hide it.

## 0.44.4 — 2026-12-07

During a timed wait, the call reads as finished and only the wait is live. In 0.44.3 the call's own text pulsed during the wait, which made it look as if the call were still running, though it had returned and only the work it started was still going.

- **The call stays still.** Its text, such as "Starting the weekly sales report", looks like any finished call.
- **The wait is the live part.** After a separator, a small clock and "Waiting · checking again in 0:40" follow on the same line. They are the only parts that pulse, and the countdown ticks each second. When the timer wakes the agent, the row shows Thinking as after any call, and the final reply leaves the call's text alone on the row.
- **Tests.** The UI test requires the call's text to be present and still (neither pulsing nor running) and the wait label to pulse. 0.44.3 fails it.

## 0.44.3 — 2026-12-07

The call stays visible while the agent waits on it. 0.44.2 put the countdown in place of the call's text, so the row read only "Waiting · checking again in 0:40" and the call that started the work disappeared.

- **The call's text stays, live.** The row keeps the call's own text, such as "Starting the weekly sales report", and it pulses while the agent waits on the work that call started.
- **The countdown follows it on the same line.** "Waiting · checking again in 0:40" sits right after the call's text in muted type and ticks each second. When the timer wakes the agent, the row shows Thinking as after any call, and the final reply leaves the call's text alone on the row.
- **Unchanged.** Waiting on helpers and Thinking after a call still show in place of the call's text, and the separate waiting row still shows when there is no call row to use.
- **Tests.** The UI test now also requires the call's text on the row, pulsing, next to the countdown. 0.44.2 fails it.

## 0.44.2 — 2026-12-07

A wait now shows on the call that started the background work, in one line. In 0.44.0 the waiting row sat on its own line under that call's row, which looked finished while the work it started was still running.

- **The countdown takes the call's row.** When the response's last item is a tool row, that row shows "Waiting · checking again in 0:21" in place of its reason, pulsing as it does for "Thinking…" after a call, and the countdown ticks each second. When the timer wakes the agent, the same row shows Thinking, and the final reply returns it to the call's reason.
- **A row of its own only without a call.** The separate waiting row still shows when there is no tool row to use: the agent paced right after its acknowledgement, or its last calls started helpers.
- **Tests.** A UI test loads a finished call, sends a waiting frame and checks that there is one line with the countdown and no Thinking, that the wake pass thinks on the same row, and that the final reply restores the call's reason. It fails without the change.

## 0.44.1 — 2026-12-07

Live progress frames no longer carry placeholder times. `wake_at` and `tool_started_at` were tagged `omitempty`, which Go's JSON encoder ignores for time values, so every frame sent `0001-01-01T00:00:00Z` for both. They are now tagged `omitzero`: `wake_at` is sent only while a response is waiting, and `tool_started_at` only once a tool has started. The chat looked the same before, because the UI reads each field only in the state where it is set.

- **Tests.** `TestProgressFramesOmitUnsetTimes` replays a wait and checks every frame: `wake_at` appears only on waiting frames, `tool_started_at` never before a tool starts, and the running frame carries it. It fails on the old tags.

## 0.44.0 — 2026-12-07

A reply the agent is waiting on no longer looks stuck. In an H Sites chat on prod, the agent acknowledged a request, started an actor run that works in the background, and paced for 75 seconds to let it finish before answering. Conversations ended the response at every `pace`, so for those 75 seconds the chat showed no Thinking and no running tool. The pass after the wait, which read the run and wrote the answer, showed nothing live either, and the reply then appeared all at once.

- **A waiting row.** When the agent paces on a timer (`sleep` or `rate`) before it has sent its final reply, the response stays open and shows "Waiting · checking again in 1:15", counting down. A wait longer than an hour shows the time instead. The row replaces Thinking while the agent is asleep.
- **The pass after the wait shows live.** When the timer wakes the agent, its Thinking, tool rows and reply text stream into the same response until the final reply closes it. Before, main's events after the wait were no longer attributed to the chat.
- **Unchanged cases.** A pace after the final reply still ends the turn, so nothing shows after a normal answer. A pace sent together with the final never shows the row: it appears only if the response is still open 3 seconds later. A pace with no timer, or `done`, ends the response as before. New input that wakes the agent before its timer (a message, a webhook, a helper report) ends the wait, and the response settles as it did before.
- **The agent stays idle while it waits.** Messages sent during a wait go to the agent straight away instead of queueing behind the response, the chat list does not show the chat as working, and the composer behaves as when the agent is idle.
- **Tests.** Unit tests replay the prod event order (acknowledgement, a queued run, a 75-second pace, Core settling the message's event, the wake pass, the final), a pace sent with the final, new input during a wait, untimed paces and a chat thread waiting after a progress message. Tier-3 scenario 40 asks main for a report that takes 45 seconds, using a test app (`testdata/report-fixture`), and checks the live frames: the response does not close before the final, a waiting row with a future wake time, the wake pass shown live, the final closing the response, and a reload carrying nothing open.

## 0.43.2 — 2026-12-03

- **No leftover live text after main's reply.** In an agent's first chat, which its main thread answers, a long reply could stay on screen twice: the saved reply, and above it the live text cut off mid-sentence. Main's final `conversations_send` reached the app before Core's last stream events for the same call, settled the response, and the late events were then dropped, so the live text never caught up or closed; every reconnect and heartbeat sent it again for up to five minutes. The saved message now ends its own live text: the chat gets the saved text and a closing frame, and nothing is left for later snapshots.
- **Tier-3 scenario 39** asks main for long replies and checks what a browser keeps: every live text ends on a saved message and closes, and a fresh connection carries no live text.

## 0.43.1 — 2026-12-02

- **Main reads like the chat it answers.** An agent's first chat runs on its main thread, and until now main could only read other agents' chats that the whole project can open, so the chat people use first with an agent could not reach their other chats. Main now follows the same rule as every other chat: it reads, and leaves notes in, another chat when everyone who can open the chat it answers can open that one too. Main with no chat of its own still reads only project-wide chats, and workers still read none.
- **Tier-3 scenario 38** now runs the asking chat on main, as an agent's first chat runs for people, and checks that main answers it.

## 0.43.0 — 2026-12-02

Agents can now use their other chats, the way a Claude Code or Codex thread can see the other threads of its project. A chat's agent can read another operator chat, leave a note in one, and in a room ask another agent with an @mention. Each is meant for when the request needs it, not as a habit.

- **Reading other chats.** `conversations_list` also returns other agents' operator chats, and `conversations_history` can read them, returning their latest 30 messages. A chat's thread reads another chat only when everyone who can open its own chat in the app can open that one too, so one person's private chat never shows up in another person's chat. Visitor chats are never readable from another thread, and a visitor chat's thread reads only its own. Main reads other agents' chats only when the whole project can see them.
- **Notes.** `conversations_send kind=note conversation_id=<other chat>` leaves a note in another operator chat. The people there see it, labelled with the chat it came from, and that chat's agent receives it. The note gives the sender no other access there. The agent that receives a note takes it into account and replies only when it has something to add.
- **Agent @mentions in rooms.** When an agent writes `@Name` or `@all` in a room, those agents now receive the message, marked as coming from an agent. The other participants' names are listed in each room event.
- **A cap on agent-to-agent messages.** Notes and agent mentions stop after 3 hops in a chat since a person last wrote there. The agent is told why and tells the person instead.
- **When to reach out.** The skill and the chat thread's directive say to read another chat only when the request needs it, to send a note when the person asked, and to ask first when the other chat only might need to know. Core is unchanged.
- **Tier-3 scenario 38** runs two agents through six rounds, and each round checks what they did not do as well as what they did: an ordinary question, a question about another chat, a change that might matter there, an explicit request to tell that chat, a room request to involve the other agent, and a room question the lead answers alone.

## 0.42.2 — 2026-12-01

An agent's heading now shows as soon as the agent writes it, before any of its calls arrive. In a Content Sites conversation on prod, Codex wrote "Closing 33 approved CRM email threads" and then spent 29 seconds on the 33 calls under it. Codex sends a response's tool calls only when the whole response ends, for every model and transport tested. So the conversation showed a bare Thinking row until all 33 calls landed at once.

- An open heading with no calls yet is its own row: the heading, the thinking dots and how long it has been open. It replaces the Thinking row. When the first call arrives, the row becomes the usual heading over its calls.
- This works the same for every model. Models that stream their calls, such as Claude, show it until the first call starts being written.
- The row shows only while the agent's response is still running, and only the newest open heading of a thread. A heading the agent left open without calls never stays on screen.

## 0.42.1 — 2026-11-30

The skill now has its own "Helpers never start helpers" section. Before, the rule was one sentence inside the guidance for conversation requests.

- The rule covers every helper. That includes helpers main starts for standing and background work, not only helpers started for a request in a conversation.
- A helper doesn't see the skill, so the thread that starts it writes the rule into the helper's directive word for word: "Do not spawn threads: do this whole part yourself and report to your parent."
- A thread that is itself a helper never calls `spawn`. It finishes its part, or reports to its parent what is left. Only the thread that started the helpers adds more, next to them and never under them.
- Core is unchanged. This release only changes guidance.

## 0.42.0 — 2026-11-30

Three problems with helpers, seen in an H Sites conversation on prod: a helper that started its own helpers showed as one row with "+3 helpers" in small print; after the helpers finished, nothing showed while the agent worked on its answer; and the agent started helpers that started more helpers for work it could do itself.

- Helpers that a helper starts are part of the reply's helper group. They count in its line ("6 helpers · 2 finished, 4 working"), each gets a dot, and each shows on its own row under the helper that started it. A helper that is only waiting for its own helpers says "Waiting for 3 helpers…".
- When the thread answering a conversation reads a helper's result, or a message a helper sent it, the conversation shows Thinking until that turn ends. This covers both main and conversation threads. Main's tool calls in that turn now show in the conversation. Before, nothing showed between "2 helpers finished" and the reply. A response that is already open keeps its owner, and helpers of other conversations, a helper's own helpers, and webhooks never open one.
- Main and conversation threads get the same rules for helpers. Do a request yourself, including record and SOP updates. Start helpers only for work that continues after the reply, long parts that gain from running at the same time, or one job too large for the turn. Keep helpers few, one per long part. A helper does its whole part itself and must not start helpers of its own. Conversation threads did not have the "do it yourself" rule before.
- Tier-3 scenario 33 now also fails when the agent starts more than the two helpers asked for, or when a helper starts a helper.

## 0.41.1 — 2026-11-30

The Inbox widget in the All projects view showed every project as the same grey chip, while the CRM inbox and the dashboard's project picker show each project in its own colour.

- In the global Inbox, each item's project chip now starts with a dot in that project's colour, the colour the dashboard passes to widgets (`widgetContext.projects`). A project with no colour, or a value that is not a hex colour, shows its name alone.
- The chip truncates a long project name instead of pushing the preview out of the row.

## 0.41.0 — 2026-11-30

Chats the operator starts were all called "Chat": agents had no way to name a conversation after creating it, and the sidebar filled up with identical rows. A new chat is now named after its topic by its agent, the way a Claude Code or Codex session is.

- New agent tool `conversations_update`. Today it names the conversation the agent is answering: `title`, 2-6 words naming its topic ("Lisbon weekend trip"). Only the lead agent can use it, from the thread that answers the conversation (its chat thread, or main for the chat main answers). It is loaded with the other conversation tools and preloaded in chat threads.
- Conversations record who named them (`title_source`, migration 023): `default` (still "Chat"), `agent`, `operator` or `fixed`. The agent may name a `default` chat and rename its own name when the topic changes. A name the person set in Details, an agent topic title (which the agent finds the conversation by) and a name from a channel or app are never changed: the call returns `renamed=false` with the reason. Existing conversations still called "Chat" can be named; every other existing name counts as the person's or fixed.
- While a chat has no name, each message its lead agent receives there ends with one line asking it to name the chat once its topic is clear, in the same response as its reply. The line goes away once the chat is named.
- The naming call does not show as a row in the chat; the new name shows in the sidebar and header.
- Public chats keep their names.
- New tier-3 scenario 36: two untitled chats, one answered by main and one by its chat thread, must each be named by the agent after their topic; a name the person sets must survive a change of topic.

## 0.40.4 — 2026-11-30

Local Claude Agent chat, 2026-11-30: the agent created a list, then five todos in it under a heading, and the chat showed two rows: "Creating Reason check list" and "Created 5 todos in the Reason check list". A heading started a row of its own, so the call before it stood apart.

- One round of calls between two messages is one row again, as before headings. The heading labels that row, and calls outside it (before or after) are part of it: "Created 5 todos in the Reason check list · 6 done", which opens to the list call and the five todos.
- When a round has more than one heading, the row shows the latest.

## 0.40.3 — 2026-11-30

In 0.40.2, opening a run listed only the items ("Buy milk", "Call the bank"), which read as if the agent had written them. Each row now says what the call did to which item.

- A run whose calls all share one reason opens to one row per call: the agent's reason, then the item taken from the call's result ("Creating todo · Buy milk"). There is still no second row repeating the heading.
- When the reason already names the item ("Creating todo Buy milk", as Core's newer reason rule asks), the item is not repeated after it.

## 0.40.2 — 2026-11-30

Local Claude Agent chat, 2026-11-30: "Created 8 todos in the Test list: 3 due Dec 1, 3 due Dec 2, 2 due Dec 3 8 done" opened to a second row "Creating todo 8" that said the same thing again. The eight todos were indented under that row, two steps in.

- When every call in a row has the same reason, opening the row lists the items it acted on directly ("Buy milk", "Call the bank", ...), one step in, lined up with the row's text. There is no second row repeating the heading. This also applies to rows without a heading ("Moving to today +4"). Calls with different reasons still fold by reason as before.
- A heading's count ("8 done", "7 running") now sits on the right next to the chevron, so it no longer reads as part of the result.

## 0.40.1 — 2026-11-30

Local Claude Agent, main-routed chat, 2026-11-30: "Delete all todos" asked for approval, the operator approved, and Sonnet deleted 16 todos under a heading "Deleting 16 open todos". The chat showed the acknowledgement and the final message, but no tool rows and no heading. The verdict reaches main as an app event, not a chat message, so main's calls after it had no response in the conversation and were dropped. This has been so since main routing; the heading made it visible.

- A verdict delivered to main for the conversation main answers now opens that conversation's response the way a chat message does: before sending, and gated on Core's receipt of the verdict. Main's calls after the receipt show as rows in the chat, and a heading over them links to its calls. Work main runs before Core takes the verdict stays out.
- A verdict main only acknowledges for a conversation it does not answer is unchanged: main's work is never shown there.
- If the delivery fails or Core reports it as a duplicate, the response closes.

## 0.40.0 — 2026-11-30

Prod Personal Agent, Tasks chat, 2026-11-30: rescheduling a weekend of todos showed one row "Writing the next action… +76", then "Moving to Dec 7 +80", with 81 identical rows underneath. Nothing said what the run was doing or how far it had got. The agent now writes one heading over a run like that and closes it with the outcome.

- New tool `conversations_activity`. Over a run of 3 or more similar work tool calls, the agent starts a heading first, in the same response as those calls: `title` only, present tense, saying what and how many ("Rescheduling 81 todos to 4 dates"). It finishes the heading in the same response as its next message, with `activity_id`, `status` done or failed, and a one-line past-tense `result` ("Rescheduled 81 todos: 11 today, 30 Dec 1, 40 Dec 7"). It is not a reply: the acknowledgement and final message are unchanged. Without `conversation_id`, a chat thread's heading goes to its own conversation and main's to the conversation it answers; main may not put one anywhere else. A finish without `activity_id` closes the thread's open heading. A heading left open ends with the agent's final message, a new heading in the same thread, or an app restart. A start the tool rejects never shows.
- The chat groups calls under their heading: calls from the heading's own model response (Core's response id), then later calls of the same thread while the heading is open. The group shows the heading in place of one call's reason and "+N", with live counts ("1 writing · 80 ready", "81 running", "81 done"); once closed it shows the agent's result. While the model is still writing the calls, the title is read from the heading call's streamed arguments, so the heading shows before Core runs anything.
- Expanded, three or more calls of one tool with the same reason fold into one row with a count ("Moving to today 25"). It opens to the items they acted on. Fewer than three stay as their own rows.
- Calls now record the item they acted on (a todo's title, a file's name), read from the top-level `title`, `name` or `subject` of their result. This is shown as "Moving to today · Pay rent", in operator conversations only: public conversations never store it.
- The chat-thread directive, main's reply rule and the using-conversations skill teach the heading. Chat threads preload the tool.
- Migration 022 adds `conversation_activity_headings`, plus `request_id` and `subject` on `conversation_tool_activity`. New route `GET /activity/headings?chat_id=`; stream frames carry `activity_heading`; response progress carries `activity_title` and `activity_call_id`.
- New tier-3 scenario 35: rescheduling nine overdue todos must put them all under one heading closed with a result, and a one-lookup follow-up must get none. It passes on Claude subscription Sonnet 5.5, gpt-6.2-sol and kimi-k3.1-pro.
- Fixed before release, found by the new tests: reading a call's subject inside the activity ingest no longer deadlocks the store's single connection, and the stream parser keeps `title` values so the live heading shows.
- No Core changes: Core still writes each call's `_reason`.

## 0.39.4 — 2026-11-30

Prod Personal Agent, Tasks chat, 2026-11-30 07:06 UTC: after proposing a todo plan, it was asked "So with this - how many todos I will have today?". Claude Sonnet wrote the whole answer as plain assistant text and called only `pace`, so nothing reached the chat until the operator wrote "Hello?" a minute later. On its other turns it had sent with `conversations_send` and then written itself a plain recap; this time the answer went into the recap slot. It happened once in 311 operator messages on prod over two weeks.

- The using-conversations skill now says every answer is a `conversations_send` call, including a quick follow-up answered from what the agent already knows without another tool; that text outside the call never reaches the person; not to write the answer as plain text and end the turn with only `pace`; that a recap written after sending is not an answer; and to send an answer found in history that was written but never sent.
- Main's reply rule said "Answers needing no tool go straight to phase=final" without naming the tool. It now says such an answer is still a `conversations_send` with `phase=final`, and that text outside that call never reaches the person. The chat-thread directive says the same.
- The fix is guidance only: the agent sends its own answer. The app does not post or prompt on the agent's behalf.
- New tier-3 scenario 34: a todo review and proposed plan, then two follow-ups the agent can answer without a tool ("how many todos will I have today?", "which one first?"); each must reach the chat as a final message within two minutes, and no todo may change. It passes on Claude subscription Sonnet 5.5, gpt-6.2-sol and kimi-k3.1-pro. With the 0.39.3 wording it also passes on Sonnet, so it guards this flow rather than reproducing the rare prod slip.

## 0.39.3 — 2026-11-30

Prod Messaging Agent, Email triage, Nov 26–29: hourly checks arrived as plain chat messages instead of alert cards. From Nov 26 15:03 to Nov 28 15:09 Core's old tool selection had left out `conversations_alert` and `conversations_report`. After prod moved to 0.39.1 the agent had every tool and `kind` on `conversations_send`, but kept posting plain text for another day by copying its own earlier posts. Email triage is the conversation main answers, where a plain message is a valid reply, and nothing said that what main posts there on its own is still a card.

- The `conversations_send` description now says `kind=message` answers a person, and that unprompted posts (scheduled checks, findings, summaries) are always cards, in main's own conversation too. The `kind` field says the same. The description stays under its size cap: the `topic` sentence it repeated is left to the `topic` field.
- The using-conversations skill says it in three places: replying to people (with "if your history shows such posts sent as plain messages, send the next one as a card anyway"), the conversation main answers, and the alert kind, which now also covers what a scheduled check found that its directive says to raise, with `info` for something worth knowing.
- Tier-3 scenario 31 now starts the way prod's history looked: the operator asks main for a plain "Hourly check: inbox at zero." line. After the alert and the daily report it runs a third check with only an account notice (Amazon Associates tax details, like the prod posts that went plain), which must be an alert card, and it fails if main posted any plain message for the scheduled work. On gpt-6.2-sol it passes with the 0.39.2 wording too, so it guards against regressions rather than reproducing the prod failure.
- No server, Core or UI changes.

## 0.39.2 — 2026-11-28

- Ships prebuilt packages for linux-amd64, linux-arm64, darwin-arm64 and darwin-amd64, like Workspaces. Installing or upgrading no longer downloads a Go toolchain and compiles the app; a new instance on the stock Apteva image only downloads and checks a package of about 7 MB. Platforms without a package still build from source.
- Packages carry the whole built `ui/` folder: the panels and widgets, the embeddable chat (`ui/frontend.json` and the hashed client, React and styles files it lists, which Apteva Go's chat loads) and the voice capture worklet. `scripts/package-app.sh` now packs every built file under `ui/` and refuses a `frontend.json` whose version, files or checksums don't match the release.
- No app changes since 0.39.1.

## 0.39.1 — 2026-11-28

- Agent work no longer shows main's next wake while main is working. Prod H Sites read "Main · Thinking · Next wake 10:18 AM" while main was answering a message, which looked like it was both thinking and asleep. The wake is shown only when main is idle.
- Wake times say their day when it isn't today: "Next wake tomorrow 10:18 AM", "Sleeping until Tue 10:00 AM", or the date beyond a week. That H Sites wake was the next morning's, shown as if it were later the same day. Days follow the conversation's timezone. Helper rows use the same format.
- Spanish "En espera hasta las {time}" is now "En espera hasta {time}", so a day can come before the time.

## 0.39.0 — 2026-11-27

Helpers read like ChatGPT and Claude Code instead of a full log in the chat (prod H Sites, 2026-11-26: five helpers appeared with no word about why, and their steps filled the conversation).

- The agent announces helpers before spawning them. The using-conversations skill, main's reply contract and the conversation thread directive now say: before the first spawn for a request, tell the person in one short message why, how many helpers, what each covers and what they will and will not change, and give each spawn a short `_reason` naming its part.
- A helper's title is the `_reason` of the spawn call that started it, never its directive. Helpers started by another helper take the reason from their parent's spawn step. Migration 021 adds `label` and backfills it for existing helpers from their recorded spawn call.
- In the chat, a request's helpers are one line ("2 helpers · 1 finished, 1 working") with one row per helper underneath: its title and only its latest activity or result. A single helper is just its row. The group is open while helpers work and folds once they're done. The "Show helper steps" option is gone: there is no step log in the chat any more.
- A helper's row shows the reason of the step it is running ("Reading the support inbox"), read from the helper thread, instead of the tool name.
- Clicking a helper, in the chat or in Agent work, opens its detail: who started it, its task, every step with its reason, its result, and the tool calls and tokens it used. It opens in the side column on wide screens and as a drawer otherwise.
- A running helper can be stopped from its detail, after a confirmation. Stopping kills the helper and the helpers it started, records them as stopped by you, and tells the thread that started it which one was stopped, so it can say what was and wasn't finished. It is told not to start the helper again unless asked.
- A response that took 10 seconds or more ends with "Worked for 42s · 18,240 tokens". The time and the responding thread's tokens are kept on the reply (`metadata.work`), so the line stays after a reload.
- Agent work titles helpers the same way, and a thread waiting on its own helpers says "Waiting for 2 helpers" instead of "Thinking".
- The native iOS and Android clients do not show helpers yet; this release changes nothing there.
- New tier-3 scenario 33: asked for two helpers, the agent must first say how many and what they won't change, and each helper must have a short title from its spawn reason.

## 0.38.0 — 2026-11-27

- `conversations_send` now files alerts and reports too: `kind=alert` (`text`, `severity`) and `kind=report` (`title`, `summary`, optional `sections` and `period`). They are stored and shown exactly like before, with the same rules: no cards in public conversations, and a refusal of a plain reply from main now points to `kind=alert`/`kind=report`. A model that picks the one send tool can always file a card, so a tool budget that leaves out the separate alert or report tool no longer turns a card into plain text (prod Messaging Agent, 2026-11-27).
- `conversations_alert` and `conversations_report` stay as aliases of those kinds, with one-line descriptions.
- `conversations_send`'s description is about 1 KB instead of 3.2 KB, and the whole tool about 4.5 KB instead of 6.1 KB, despite the new fields. The send, alert and report tools together went from 8.5 KB to 5.1 KB. Pacing, components and app views are taught by the using-conversations skill and the conversation thread directive, which already carried them. The reply-suggestion example stays in the description: main answers its first operator chat and has no thread directive, and without it gpt-6.2-sol stopped suggesting next steps there (scenario 21).
- `topic` on `conversations_send` and `conversations_request_approval`: main can name the work topic instead of a `conversation_id`. The conversation with that title is reused, or created for an alert, report or approval (a plain reply never creates one). A conversation thread may omit `conversation_id`: it can only post in its own conversation.
- Tools that are rarely needed carry the generic `_meta` hint `io.apteva/autoload: "named"`: `create`, `list`, `history`, `keep_thread` and the two aliases. A host that supports it loads them only when the instructions or a skill name them. Hosts that do not know the hint list them as before.
- Conversation threads no longer preload the alert and report tools; `conversations_send` covers both.
- An alert or report send never streams its text into a reply bubble.
- New tier-3 scenario 31: an email-triage agent whose main thread answers an operator chat files scheduled findings as an alert card and the daily summary as a report card.
- Tier-3 scenario 21 (coding suggested reply) is reliable again. Its directive now asks, in plain words, for the next step as a suggested reply after an investigation; nothing names the component, so the shipped guidance still has to teach it. Suggestions are optional in the guidance, and gpt-6.2-sol no longer volunteers one here: unprompted, 0.37.0 and this version both went 0 for 6 on 2026-11-27, on the old and new local Core alike. The unprompted variant is now scenario 32, opt-in with `APTEVA_RUN_CONVERSATIONS_UNPROMPTED_SUGGESTION_TIER3=1`, for measuring that rate. Its token budget is 750K: the full flow takes about 510K with kimi-k3.1-pro. Its directive also says to work only on what the user asks: kimi-k3.1-pro once fixed the repository in its startup turn, before any message.
- Tier-3 scenario 14 matches its markers in any case: kimi-k3.1-pro began a correct report with "Ownership-reviewed:".

## 0.37.0 — 2026-11-27

- When the model writes several tool calls in one response, a call it has finished writing now shows as "Ready" until it runs, while the call still being written shows "Writing". Before, only the call being written had a row: a finished call vanished when the model moved on and came back when the whole response ended. A grouped row reads, for example, "1 writing · 1 ready".
- Uses Core's new `llm.tool_ready` event (apteva/core#19). With an older Core nothing changes: calls go from Writing to Running as before.
- Ready calls are cleared when the model starts a new pass and when Core retries a failed request on another provider (`llm.provider_error`, which comes without a new `llm.start`), since calls from a failed stream never run.

## 0.36.0 — 2026-11-27

- While the model writes a tool call, the row says what it's doing instead of "Preparing a tool action…". Conversations reads Core's `_reason` argument out of the streamed argument chunks and shows it as soon as it's complete; models usually write it first (on local, "Counting project agents" showed 141ms into a 297ms write). Calls whose reason comes later still show the generic label until then.
- The state is now called "Writing" (it's the model writing the call's arguments), and writes over 1 KB show their size ("1.5 KB"), so a long write visibly moves. Prod measurement behind this: 16% of Codex tool calls spent over 3s in this state, driven by argument size (median ~1.5 KB at ~250 B/s), not by Core or the app.
- Size updates are throttled (a frame per 256 bytes, at most every 500ms); argument text is never sent to clients, only the label and the byte count.

## 0.35.1 — 2026-11-26

- A queued message now shows where it was sent to the agent, not where it was typed. A message queued while the agent was still working rendered above the reply it had waited for, because that reply was saved after the message was queued (prod: the "instagram reference" message showed above "Done. Server Tycoon…"). A release or steer records the last message shown at that moment (`placed_after`, migration 020), and the transcript places the message right after it. Ids, paging and deliveries are unchanged.
- A release now reaches open chats and the changes feed straight away. Before, only the creation was logged, and the chat picked up the released state from a later refetch.

## 0.35.0 — 2026-11-25

- Alert, approval, report, question and form cards are redesigned to read like messages instead of full-width banners. They are capped at message width on desktop and sit on the host theme's card surface, radius and shadow, so they follow all four dashboard themes (terminal/clean × dark/light). A thin colored edge marks severity or a pending decision.
- Card text is rendered as markdown. An alert's bold lead-in or heading becomes its title, and a trailing `Source:` line moves to the footer, next to the time and a Dismiss button.
- Severity labels are sentence case and localized (Info, Warning, Error, Critical).
- Approvals show "Approval needed" while pending. The optional note sits behind "Add note".
- Long reports fold behind "Show full report", and report section headings are body-sized.
- Inbox rows show plain-text titles instead of raw markdown.

## 0.34.5 — 2026-11-25

- Thinking no longer stays on after a finished reply. When the agent replied and then paced to wait for new messages (`clear_wake`), Core's last model call of that run reopened Thinking, nothing closed it, and the operator's next message was queued behind it (prod Helper chat). A pace now only lets a later model call count as new work once its timer is due; `clear_wake` never does, and a new message always does.
- Tier 3 scenario 30 (reply, then pace) covers it end to end with a real model; Go tests replay the prod events exactly.
- Tests: the answered-form test no longer fails under `-race` (its events were dated before the answer opened the response). Scenario 21 no longer requires `code_read_file`; gpt-6.2-sol reads files with `repos_run_command`.

## 0.34.4 — 2026-11-25

- Answering a form or question card now shows the agent's work like a typed message does: Thinking while it works and a tool row for every call. The answer opened no live response, so nothing showed until the final reply, and on main every tool call was dropped (prod: 15 of 16 archive calls missing after a form). The response opens before the answer is sent, gated on Core's receipt; a failed or duplicate delivery closes it, and a response already running in the conversation is kept.
- Tier 3 scenario 29 (form answer → live work) covers it end to end with a real model.

## 0.34.3 — 2026-11-25

- A helper's finished model turns no longer look busy. They show a still mark and read "Thought for 2.1s"; the moving dots and "Thinking · …" are kept for a turn that is still running.
- Test host: the app-card tests serve the built panel bundles unchanged. Re-bundling the minified output let Bun 1.3.13 rename a parameter onto the name it shadows, failing the tests on code the dashboard never runs.

## 0.34.2 — 2026-11-25

- A finished helper's steps no longer end with a stray "Thinking · 1.0s · Ended with the helper" after its report. That row was the model turn that called `done`: the `done` call is hidden and the helper ended with it, so it is now left out. Seen on dev with demo-helper.
- "Waiting 60 seconds" shows how long the helper actually waited. `pace` and `wait` return at once (13 ms), so their time is now measured to the helper's next step, or counts up while it is still waiting.

## 0.34.1 — 2026-11-25

- Keep one helper card per helper. Core can list a new helper a moment before it reports which spawn call started it. 0.34.0 stored that first sighting under its start time, then stored the helper again once the spawn was known and marked the first copy "Stopped without finishing" (seen live on dev). The first row is now kept and updated.
- Helper steps take the model and result from what the helper actually did: the header shows the model of its last turn (the thread list only knows the tier, such as "large"), and the result falls back to the text the helper ended with. The helper's own `send` and `done` calls are no longer listed, since "Reported to main: …" and the result already show them. A helper with no thread name is named by its purpose, which is no longer repeated under it.

## 0.34.0 — 2026-11-25

- See what an agent's helpers are doing. When an agent spawns a thread to do part of the work, the spawn row in the conversation used to stay a one-line "Start a helper" entry while the helper worked unseen. Once the platform reports the spawned thread, the row becomes a helper card: its name (thread name, then purpose, then the spawn reason), what it is doing now ("Using web search", "Thinking", "Sleeping until 14:05") with the app icon of the current tool, a running timer, and "+n helpers" when it started helpers of its own. Expanding it shows the purpose, model and start time, the last eight steps oldest first ("Show earlier" for the rest), "Thinking · 2.1s" for model turns, "Reported to main: …" for its reports, "Ended with the helper" or "Stopped without finishing" for steps cut short, its own helpers as nested cards (two levels), and the result with "Show full". Each tool step folds its arguments and output behind "Details". The card stays after the reply as a record; a helper finishing adds no unread count or notification.
- While a reply is open and the thread answering is waiting on helpers it started, the chat says "Waiting for 1 helper…" instead of "Thinking…".
- Details has an **Agent work** section under Participants: per agent, main with its state and next wake, the agent's conversation threads (named after their conversations, linked, this one highlighted), its helpers with what they are doing, threads that ended in the last 24 hours (folded), and a banner when the agent is paused or its model calls keep failing. It refreshes every 10 seconds while shown.
- "Show helper steps" in Tool display opens helper cards expanded. Off by default.
- Operators only. Public (visitor) conversations get no helper cards, no steps and no Agent work, and spawns there are never linked. Labels in English, French and Spanish; icons are SVG; finishing is announced politely to screen readers; animations stop with reduced motion.
- How it works: the spawn row now keeps Core's tool span and requested thread id (migration 019), and a new `conversation_workers` table links each spawned thread to the conversation through the topology's `spawned_by` span (nested helpers inherit their parent's conversation). One SDK thread watcher runs per agent only while it has unfinished linked helpers or just spawned one, capped at 50 live watchers (agents past the cap poll every 15 s); watchers resume after a restart, and a helper that disappears from the list is marked "Stopped without finishing". New routes `GET /workers`, `GET /workers/activity` (steps, with arguments and results for operators) and `GET /agent-work`, and a `worker` stream frame. Requires app-sdk v0.122.1. On platform servers without thread observation the spawn row stays as before.

## 0.33.0 — 2026-11-25

- A conversation an agent created for its own reports is now answered by the agent's main thread when someone replies there. Before, only chats started in the dashboard could go to main, so a reply in an agent-created conversation got its own conversation thread. On prod, main created "Email triage" for its daily inbox summaries. A "Thanks" there gave the conversation its own thread, which read the agent's instructions, started its own hourly inbox job and sent a second daily summary a minute after main's. Main now gets the reply with a note that it created the conversation and that its standing jobs keep running where they are. Main still answers one conversation per agent; existing bindings are not moved.
- Conversation threads no longer take over the agent's standing duties. Their instructions used to say to keep recurring work that belongs to the conversation in the thread. They now say that schedules, recurring reports, inbox checks and monitoring from the agent's instructions belong to main, and that a thread starts recurring work only when a person asks for it in that conversation. Running threads pick up the new instructions on their next message.

## 0.32.0 — 2026-11-24

- Show when an agent is compacting its conversation memory. When a thread's context gets too long, Core summarizes older parts before the next model call. Emergency recovery after an over-budget request can take a minute or more with no tool calls and nothing to stream, so the chat showed a bare "Thinking…" and looked stuck (79 s on prod). The chat now shows "Compacting conversation memory…" with a running timer while it happens, and keeps a quiet "Conversation memory compacted · 79.0s" line afterwards. Hovering it explains what happened and shows the context size before and after ("77k → 24k tokens"). If compaction fails with the turn, the line says "Couldn't compact conversation memory".
- It is an activity row, not a message: no unread count, no notification, nothing the agent reads. It follows the same ownership as tool activity, so compaction during an agent's background work on main never appears in the chat main answers. Labels are translated (English, French, Spanish). It uses events Core already emits (`llm.provider_error` class `context_length_exceeded`, `llm.context_recovery`, `llm.compaction_started`, `llm.compaction_done`); no Core or server change is needed.

## 0.31.0 — 2026-11-24

- Agents now do the work requested in a conversation themselves instead of spawning helper threads for it. Core tells an agent's main thread to hand independent units of work to separate threads. When main answered its operator chat, a quick request such as "read these threads, mark three as spam and close three" turned into four helper threads for about ten CRM calls, which added delay and hid the work behind "Assigning…" rows. The reply rule main receives with each chat message, and the Conversations skill for main and conversation threads, now treat a request made in the conversation as small work done in the same turn (in parallel when the calls are independent). Spawning stays for work that has to continue after the reply (waiting, polling, retries, a schedule) or is too large for one turn.
- New live scenario 28 (`main-does-requested-work`) fails if main spawns while reading three lists and completing two todos.

## 0.30.1 — 2026-11-24

- Stop code block headers covering what is above them. 0.30.0 painted a 16px strip of page background above every code block header, meant to hide text scrolling past a stuck header. It was painted all the time, so it hid the block's top border and rounded corners and cut off the bottom of the line above the block. The strip now appears only while the header is stuck at the top of the transcript (browsers with scroll-state container queries: Chrome and Edge 133+); elsewhere nothing is painted.

## 0.30.0 — 2026-11-24

- Make code blocks in messages easy to read and copy. Agents put text meant to be pasted elsewhere (prompts, commands, configs) in fenced code blocks, which showed as a plain box: no copy button, prose cut off at the right edge behind a sideways scrollbar at the very bottom, and no height limit. Each block now has a header with its language ("Text" when the fence names none), a wrap toggle and a Copy button that copies exactly what the agent wrote and confirms with "Copied". Prose (unlabelled, text and Markdown blocks) wraps; code keeps its lines and scrolls sideways. Blocks over 18 lines or 1,400 characters start collapsed behind "Show all N lines". The header stays at the top of the transcript while you scroll through a long block.
- Applies to agent messages, streaming replies, interactive question text and report cards. Labels are translated (English, French, Spanish). Message data is unchanged.

## 0.29.1 — 2026-11-24

- Refresh the model in Details when a reply arrives. Details read the model only when a conversation was opened, so with Details open it kept "Model not recorded yet" after the agent answered. It now reloads whenever the conversation updates. Recording was already correct in 0.29.0.

## 0.29.0 — 2026-11-24

- Show which model answers in a conversation. Details now lists, under each agent, the model behind the agent's latest reply here, its provider, and whether the agent answers from its main thread or the conversation's own thread. The full model name, thread id and reply time show on hover. A conversation with no reply since 0.29.0 shows "Model not recorded yet".
- Each agent reply records the provider and model Core reported for the call that produced it (`llm.start`, corrected by `llm.done` when a fallback provider answered). If the primary provider fails and the reply arrives before the fallback reports, that reply records no model rather than the wrong one. The record is kept outside message payloads, so public visitors never see it, and outside retry identity, so a retried send stays a duplicate.

## 0.28.0 — 2026-11-23

- Redesign the message composer after Intercom's: a rounded box with the draft on top at full width and a slim tools row beneath it, `+` and the microphone on the left and send/pause on the right. On phones, in the Helper dock and in other chats 480px wide or narrower (the automatic layout), and wherever `composer_layout: compact` is set, `+`, the text and send used to share one row, so a long draft wrapped in a narrow, indented column between the buttons. The text now always gets the full width. Compact keeps the same shape with tighter spacing: one text line that grows as you type.
- Show a quiet grey send button until there is something to send, instead of a faded accent.
- Phones keep the composer closer to the bottom edge (12px, or the home-bar inset plus 8px, instead of 24px).
- `single-line` is unchanged: one fixed row for hosts that ask for it.

## 0.27.8 — 2026-11-23

- Never route a chat led by the Apteva Helper to its main thread. Main routing gives an agent's first operator chat to the agent's own main thread. The Helper has no project and serves every project, so its main thread is shared platform-wide, yet its first chat in a project took main. When a chat is created, Conversations now records whether its lead agent has no project, using the agent list that creation already reads. Those chats always get their own chat thread. Sending a message makes no extra platform call.
- Existing conversations are unchanged. A Helper chat created before this release that has no messages yet can still take main on its first message; start a new chat instead.

## 0.27.7 — 2026-11-23

- Ask agents for a plain numbered list when item titles carry their own sequence numbers: `1. Define the concept`, not `- 01. Define the concept`. 0.27.5 said to use bullets and keep the numbered titles, which put a bullet and a number on every line. The `conversations_send` text field and the skill both say so. Rendering is unchanged from 0.27.6.

## 0.27.6 — 2026-11-23

- Show list items' own numbers as written. A bullet such as `- 01. Define the concept` showed "• 1. Define the concept", and `1. 01. Define the goal` showed "1. 1.": Markdown read the number that starts the item's text as a nested numbered list and renumbered it. That number is now kept as text in messages and Inbox cards, outside code blocks. 0.27.5's advice (use bullets for titles that carry numbers) led agents straight into this.
- Reword the numbered-list advice: `1. 01. ...` shows two numbers.

## 0.27.5 — 2026-11-23

- Tell agents how to write numbered lists. A reply such as `1. 01. Define the goal` rendered as "1. 1." because the leading `01.` starts a second, nested list. The `conversations_send` text field and the skill now say the list supplies the number, and items whose titles already carry numbers go in a bulleted list. Rendering is unchanged.

## 0.27.4 — 2026-11-22

- Let agents without a project, such as the Apteva Helper, reply in conversations they were added to. Their `conversations_send` failed with "authenticated project required", so the reply never arrived. Their calls now run in the conversation's project. They still cannot list or create conversations, and their conversation threads still cannot write to any other conversation.
- Clear Thinking when an agent's turn ends without a reply, for example after a refused send. Core reports when main has finished with a message, and that now settles the response.
- Settle a response on the agent's reply when this install never receives that agent's telemetry, instead of waiting for a receipt that cannot arrive. A project-scoped install does not see telemetry from agents without a project.

## 0.27.3 — 2026-11-21

- Actually clear the working dot and Thinking after main replies in the conversation it answers. The app only listened to Core telemetry for `chat-` threads, so it never saw main receive the message and ignored main's final reply. 0.27.2 fixed how that receipt is matched but could not help without the events.
- Listen to main threads on their own feed. Main's progress, streamed reply text and tool activity now show in the conversation it answers, only while main is answering a message there; main's background work stays out of it.
- Settle main's responses on its durable reply whenever main's feed is unavailable.

## 0.27.2 — 2026-11-21

- Clear the working dot and Thinking after main replies in the conversation it answers. Core delivers those messages as "[console] [chat] ...", so Conversations never saw main receive them and kept the response open after the final reply.
- Put the resume notice after the user's message when a dormant conversation thread restarts, so that first reply also clears Thinking.

## 0.27.1 — 2026-11-21

- Stop a just-deleted conversation's thread in the same pass, ahead of threads still queued from earlier releases. Previously, right after an upgrade, that backlog could delay the stop by one or more five-minute worker passes.

## 0.27.0 — 2026-11-21

- Answer an agent's first operator chat from its main thread. Main receives those messages with a short reply rule and replies there, while keeping its own instructions, tools and global conversation access. There is no new label or setting.
- Keep every other conversation on its own thread. Public, room, agent-created and bridged (Telegram or external participant) conversations never use main. Deleting or archiving the conversation main answers, or bridging it, hands main to the agent's next new chat.
- Show main's activity in that conversation only while it answers a message there; main's background turns no longer appear as Thinking.
- Ask conversation threads to pace themselves: end every turn with an explicit timing decision instead of falling back to a periodic wake.
- Report finished tasks, decisions and agent-wide standing instructions from conversation threads to main.
- Stop a deleted conversation's threads in Core, with retries. Threads leaked by earlier releases are stopped on upgrade.
- After `idle_thread_days` (default 14, 0 disables) without messages, send a conversation thread one idle check. A thread with ongoing timed work keeps itself with the new `conversations_keep_thread` tool; otherwise main gets a short note and the thread is stopped until the next message restarts it with its history.

## 0.26.3 — 2026-11-17

- Align numbered and bulleted list markers with the surrounding message text. The list indent now fits the marker in the current font, so `1.` no longer hangs left of the paragraph edge in monospace themes, and lists with ten or more items get room for two-digit numbers.

## 0.26.2 — 2026-11-16

- Open HTTP, HTTPS and protocol-relative links in chat messages and Markdown report sections in a new tab, keeping the conversation and draft available.
- Apply the same link behavior across dashboard panels, widgets, app-served and packaged React hosts, with noopener/noreferrer protections.
- Preserve relative-route, fragment and email link behavior and existing HTML sanitization.
- Add browser regressions that open a real preview tab and verify the conversation, draft, link protections and report links.
- Pin App SDK v0.115.2, verified as the latest release by commit ancestry.

## 0.26.1 — 2026-11-13

- Scope automatic agent-message deduplication to the thread, accepted user input and full message payload, so providers reusing tool-call IDs such as `call_0` cannot block new replies or Inbox cards.
- Preserve explicit idempotency-key conflict checks and identical retries within the same input context. Existing stored messages need no migration.
- Add deterministic regressions and a real Codex / Sol 6.1 Tier 3 transport fixture that reuses `call_0` and retries every message/card write.

## 0.26.0 — 2026-11-13

- Keep app cards visible in a resizable side panel or draggable, resizable in-page floating view, with compact controls for narrow screens.
- Reuse one mounted renderer for each resource across message references, retaining React state and preserving iframe state on hosts with state-preserving DOM moves.
- Preserve SDK resource locators in messages and tool receipts, scope views by project/conversation/installation, and restore selected references from authorized history.
- Teach agents to present a useful live view once and reuse it through ordinary follow-ups instead of repeatedly attaching cards.
- Document the existing SDK declarations and optional presentation context for producer apps such as Computer.
- Cover live resource reuse and placement changes through Codex / Sol 6.1 and Chromium Tier 3 tests.

## 0.25.5 — 2026-11-13

- Render installed-app message cards using existing SDK declarations across dashboard chats, agent/project widgets and Inbox details.
- Load only declared message components with trusted project/install context, versioned modules, shared caching and refresh on app changes.
- Show readable loading/unavailable states with retry and isolate renderer failures from the conversation.
- Expose optional component adapters for exported React hosts.
- Add real Codex / Sol 6.1 and Chromium coverage with Computer browser previews and Tasks cards.

## 0.25.4 — 2026-11-12

- Keep reports, alerts, approvals, questions and forms in the operator conversation that owns the work.
- Let conversation threads file their own reports, with the same participation and audience checks as other Inbox cards.
- Teach main to preserve the originating conversation through delegation and escalation, search relevant work topics for autonomous work, and create a topic only when none fits.
- Allow sibling apps to target an existing operator conversation through inbox_post.

## 0.25.3 — 2026-11-10

- Answer single-choice questions with one click. Skip stays available, and custom answers send with Enter.
- Guide agents to write concise report summaries and use optional sections for evidence and follow-up.
- Give Inbox headlines more room on narrow screens, remove duplicate alert previews, and show which questions and forms need an answer.
- Guide agents to set alert severity explicitly so failures appear at the right priority.
- Pin App SDK v0.115.1.

## 0.25.2 — 2026-11-06

- Keep typing responsive in long conversations by reusing rendered message rows during draft edits. Live messages and tool updates still render as they arrive.
- Pin App SDK v0.115.0.

## 0.25.1 — 2026-10-31

- Release queued follow-ups strictly one turn at a time. A released message only became an active response once its delivery started, and concurrent delivery workers or activity changes in that gap could release the next queued message too, so the agent received both in one turn. An agent now stays busy until a message already sent to it is delivered, release decisions are serialized, and each agent delivery retries the queue so a turn that finishes before its delivery is confirmed doesn't leave the next message waiting.
- Queue a new message behind an earlier one that is still on its way to the agent, instead of delivering both in the same turn.
- Add a Tier 3 queue-and-steer scenario: three steers sent at different points of a multi-step todo task, two queued follow-ups (one edited) answered afterwards in separate turns, and a removed destructive follow-up that never runs, checked against both the transcript and the Todo data.

## 0.25.0 — 2026-10-31

- Add a Conversations widget for the project Home (`project-conversations`): every agent's conversations in one list, with the lead agent on each row, unread counts, and the chat opened beside the list. Half tiles and narrow containers stack the list and the chat with a back button that returns focus to the row and keeps drafts.
- Start new conversations from the widget with the full page's agent picker, for one agent or a room; the new conversation opens immediately.
- Link the widget to the full Conversations page, default to agent avatars, the compact composer and no shared page context, and give it a fixed height so neighbouring Home widgets don't stretch the chat.
- Export `ProjectConversations` from the React entry and the `project-conversations` UI component for external hosts.
- Reset list styling on the agent widget's conversation list so hosts without Tailwind's preflight don't show bullets.

## 0.24.60 — 2026-10-30

- Keep compact and single-line composers on one row in narrow docks such as the dashboard Helper: an empty draft stays one line tall even while a wrapped "Reconnecting…" placeholder is shown, and the microphone sits after the attachment menu as `[+] [mic] [input] [send]`.
- Keep an active voice session's status and controls on the composer row in single-line layout.
- Accept `single-line` in the `composer_layout` widget-settings type, and mirror the React entry's `composer.layout` into its widget settings.

## 0.24.59 — 2026-10-25

- Keep each queued preview to one line with ellipsis and a compact attachment indicator; show the full text and filenames when editing.
- Pin App SDK v0.108.0, verified as the latest release by commit ancestry.
- Present server-queued follow-ups in a compact tray attached above the composer across the panel, widgets, and exported chat surfaces. Move released/steered messages into the transcript once, preserving FIFO order and server-side storage.
- Edit queued text inline without replacing the new-message draft or its attachments. Keep removal and immediate steering accessible with compact controls, keyboard support, localized labels, and visible retry errors.
- Bound long queues independently of transcript scrolling and use Apteva theme tokens on desktop, narrow panes, and mobile.

## 0.24.58 — 2026-10-24

- Keep Live transcript syllables and trailing punctuation together across interleaved caller captions. Use a bounded caller-first rule for near-simultaneous reply onsets, preserving ongoing answers and the original saved transcript.
- Add the captured French overlap regression, including delayed captions, repeated words, session isolation, and desktop/mobile live updates and reloads across Dashboard, embedded, and package chat surfaces.

## 0.24.57 — 2026-10-24

- Use Info, Warning or Error in alert notification titles through the existing
  generic event template. Preserve recipients, body text, grouping and exact
  message links. Existing notification history is unchanged.

## 0.24.56 — 2026-10-24

- Include `message_id` alongside the conversation ID in message, approval, alert, and report notification links so native clients can target the exact message.
- Preserve notification identities, recipients, grouping, opt-in defaults, and existing publication behavior. Previously saved notifications retain their original conversation-only links.
- Verify all four links through the embedded runtime manifest and assert that published payloads contain both target IDs.

## 0.24.55 — 2026-10-24

- Pin App SDK v0.106.0, verified as the latest release by commit ancestry.

- Align working and unread dots with the right edge of thread rows. Desktop hover or keyboard focus temporarily replaces the dot with the three-dot menu without shifting the title.
- Keep the dot and menu separately visible on narrow and touch screens, preserving title truncation, full-width metadata, existing pulse behavior, and context-menu access.
- Add browser regressions for active/unread positions, desktop hover/focus, touch separation, and supported panel/widget/history indicators.

## 0.24.54 — 2026-10-24

- Restore the full available width for thread metadata and timestamps. Reserve context-menu space only on the title line in the panel, agent conversation browser, and history.
- Let the three-dot action inherit its row background instead of painting a separate tile. Preserve hover, touch, keyboard access, selection, unread/activity indicators, and context-menu behavior.
- Add desktop/mobile layout regressions covering long titles, metadata width, and action overlap.

## 0.24.53 — 2026-10-23

- Render interrupted assistant captions after the caller using preserved provider-timed fragments, including delayed captions. Preserve durable message identities, legacy history, and separate voice sessions. Full ordering support requires the accompanying Core transcript changes.
- Replace separately scheduled audio chunks with continuous AudioWorklet PCM playback and resampling, a 120 ms startup/rebuffer reserve, and smoothing at actual starts and stops. Preserve scoped cancellation, truthful playback receipts, silence handling, microphone streaming, and reconnection isolation.
- Add the captured French interruption regression, sample-level continuity checks at 48 kHz and 44.1 kHz, browser output probing, and real GPT Live Tier 3 transcript-order assertions.
- Validation: 128 Bun tests, 122 browser tests, full Conversations Go race/integration tests, Core realtime race tests, and two real GPT Live browser interruption runs passed.

## 0.24.52 — 2026-10-23

- Advertise playback receipts at connection startup; report partial consumption
  using the audio clock and acknowledge scoped clearing.
- Cancel only the requested playback, reject its late PCM and callbacks, preserve
  unrelated scheduled audio, and isolate callbacks across reconnects.
- Preserve silent PCM without displaying it as speech. Keep microphone audio
  streaming during replies, with debounced speech-onset/end interruption signals.
- Limit bridge renewal and ignore renewals returned after leaving the chat.
- Pin App SDK v0.105.0, verified as the latest release by commit ancestry.
- Add deterministic audio/browser regressions and an opt-in native Tier 3 real
  GPT Live workflow through Conversations, Server, Core and Chromium Web Audio.

## 0.24.51 — 2026-10-23

- Persist live voice transcript checkpoints as revisions of one message per Core transcript identity. Preserve metadata, timestamps and stable message IDs; ignore stale updates and duplicate deliveries, and retain legacy Core compatibility.
- Group adjacent same-speaker voice segments for readable live and reloaded history, without merging across speakers, typed messages, cards, sessions, generations or long gaps. Hide blocked transcripts.
- Add captured GPT Live session replay, concurrent/out-of-order updates, shutdown, recovery, session isolation and browser regressions. Existing historical rows without transcript identities are preserved rather than guessed away.

## 0.24.50 — 2026-10-23

- Use the optional scoped host UI API to hide the floating chat-assistant launcher on compact screens only while a conversation pane is open. Returning to the mobile list, leaving the pane or changing hosts releases the request.
- Support the shared panel, agent widget and exported React chat surfaces without changing manifests or user preferences; older hosts retain their existing behavior.
- Add launcher lifecycle, mobile navigation, desktop resizing, draft preservation and compatibility tests. Pin the latest released App SDK v0.104.0.

## 0.24.49 — 2026-10-22

- Allow one optional suggested next user message attached to a final reply through the existing send tool. Persist it with the reply and offer the same ghost text in the desktop/mobile web composer: Tab or tap prepares an editable draft; sending remains explicit.
- Suppress stale or inappropriate suggestions during active/queued work, existing drafts/attachments, voice, pending approvals/forms and uncertain sends. Add per-client dismissal, host opt-out and live model/browser regression coverage.
- Pin the released App SDK v0.103.0 and keep telemetry subscriptions compatible with its expanded client interface.
- Add a natural coding Tier 3 scenario: independently suggest a shipping bug fix, wait for explicit acceptance, then verify the resulting code and prove the agent's regression tests catch the original defect. Greeting and closure cases must omit suggestions.

## 0.24.48 — 2026-10-14

- Add shared thread context menus to the panel, browser widget and history drawer: rename, mark read, details, archive/restore and confirmed delete. Right-click never selects a thread or clears its unread state.
- Support row ellipsis buttons, mobile layout, keyboard navigation, viewport clamping, host opt-out/custom actions, and existing authorization checks. Preserve composer drafts and active responses.
- Include durable interactive question/form components through the existing send tool, optional late answers, shared inbox/chat rendering, skip/expiry and extensible renderers. Preserve existing approval semantics.
- Pin the released SDK v0.102.0. Add browser regressions alongside the interactive lifecycle, race and real Codex Tier 3 coverage.

## 0.24.47 — 2026-10-08

- Keep model waiting feedback between related tool calls inside the latest tool group without changing completed tool states or durations.
- Clarify that confirmations followed only by Core timed waiting use `phase=final`, so housekeeping before `pace` does not leave Thinking visible; timer wakes start fresh activity.
- Add trace replay and regression coverage for tool-group boundaries and scheduled-wait settling.

## 0.24.46 — 2026-10-08

- Show agent icons by default in the full Conversations panel's header, thread list, and participant views.
- Add `agent_avatars` widget setting / `agentAvatars` React prop (`hidden`, `header`, `threads`, `both`), preserving embedded defaults.
- Reuse the dashboard agent artwork and Apteva theme tokens, with group icons for rooms and a generic fallback on older servers.
- Forward optional authorized agent appearance metadata from Server using app SDK v0.97.0; existing unread, online, and working indicators stay independent.
- Cover appearance modes, selected-agent identity, rooms, fallback, draft preservation, and backend metadata compatibility.

## 0.24.45 — 2026-10-07

- Keep transcript progress and thread-list activity idle during post-reply model work that decides to pace. New input and subsequent timer wakes still start visible activity.
- Keep Thinking visible for genuine proactive turns after earlier final replies or approval cards.
- Update the app SDK dependency to v0.96.0.

## 0.24.44 — 2026-10-05

- Identify attached files from their metadata without asking for an unavailable reader or entering a waiting state.
- Correct composer autosizing after drafts wrap in narrow panes.

## 0.24.43 — 2026-10-05

- Settle the hidden terminal pacing placeholder when its result arrives, so Thinking clears while the agent waits without hiding internal tool lookups or later response work.

## 0.24.42 — 2026-10-04

- Recognize proactive `llm.start` events on both mapped chat threads and subscription, webhook, or timer threads when no inbound acknowledgement exists.

## 0.24.41 — 2026-10-04

- Start visible Thinking progress when a proactive subscription, webhook, timer, or agent-created turn emits `llm.start` before any Conversations acknowledgement exists.
- Settle that progress on terminal pacing events so thread activity cannot remain active after the turn ends.

## 0.24.40 — 2026-10-04

- Settle Thinking after a progress update when the agent enters a long pacing sleep without another model-start event.
- Show one thread indicator when active work and unread state overlap.

## 0.24.36 — 2026-10-04

- Fix startup deadlock with the released App SDK by closing the conversation cursor before recovering queued turns.

## 0.24.35 — 2026-10-04

- Pin the released App SDK support for opaque file-reference passthrough and authorized presentation reads so source installs compile outside the workspace overlay.

## 0.24.34 — 2026-10-04

- Queue follow-up messages by default while an agent is responding, with edit, remove, and steer controls for queued turns.
- Block sends to offline agents and replace unread count badges with the shared unread indicator.
- Reduce progress narration for short multi-step work and add Tier 3 coverage for the quieter flow.

## 0.24.33 — 2026-10-03

- Preserve opaque `blobref://` attachments from native image generation through Conversations messages, history reloads, and authorized image presentation.
- Remove the agent-facing attachment-to-blob bridge now that Core handles shared file references directly; retain scoped reference resolution for delivery and display.
- Add an opt-in real Codex Tier 3 regression covering native image generation, unchanged handoff, telemetry, reload durability, and cross-conversation isolation.

## 0.24.32 — 2026-10-02

- Publish durable, recipient-scoped notification events for messages, approvals, alerts, and reports after committed transcript writes.
- Preserve live delivery paths and add duplicate-safe retry, private-recipient isolation, and streaming-fragment coverage.

## 0.24.31 — 2026-10-02

- Use neutral user-message bubbles in light mode while retaining the existing dark-mode styling.
- Add a real-model two-agent Tier 3 scenario covering normal messages, mentions, shared history, recipient overrides, and retry deduplication; validated with GPT-6.1 Sol.
- Stop pulsing completed tool cards while the model processes their results. Show Thinking during that wait, and pulse the group again only when another tool is preparing or running. Cover refreshes and subsequent turns across shared chat surfaces.
- Remove the agent-facing `read_attachment` tool from the Conversations catalog while retaining its implementation for compatibility and direct access tests. Non-image events keep scoped attachment references and optional Storage file IDs for downstream apps.
- Add the narrow `attachment_to_blob` handoff for non-image files; Core converts its binary result into a temporary `blobref://` handle for tools such as Code ZIP import. Images continue through direct vision content.

## 0.24.30 — 2026-10-01

- Use the native app icon when a legacy integration shares its tool namespace, including Torrent.
- Match tool icons by the actual namespace while preserving exact tool ownership and more specific integration matches.

## 0.24.29 — 2026-10-01

- Keep animated Thinking or a pulsing tool card visible throughout active responses, including after acknowledgements, hidden tool preparation, refreshes, and later turns.
- Settle response indicators when the final reply arrives and clear stale thread activity on idle snapshots.
- Stabilize transcript scrolling during tool updates and preserve the position when reading earlier messages.

## 0.24.28 — 2026-10-01

- Suppress the duplicate generic Thinking row after an acknowledgement while a hidden pacing tool is prepared.
- Keep visible work tools, streamed replies, approval cards, and final responses unchanged.

## 0.24.27 — 2026-10-01

- Normalize spacing around text, lists, tool groups, and cards across panels, widgets, and embedded chats.
- Hide duplicate alert tool activity while retaining the alert card, including after refresh.
- Clear read alert notifications per reader while preserving chat history, newer alerts, pending approvals, and inbox-only items.
- Replace sidebar attention dots with the matching card icon and severity color.

## 0.24.26 — 2026-10-01

- Show resolved approval decisions as compact badges with a check icon and the selected action’s original theme colors.
- Preserve full decision labels, notes, and narrow-pane wrapping across the shared panel and widget.

## 0.24.25 — 2026-10-01

- Keep approval preparation visibly active until its card arrives, including reconnects and either stream event order.
- Show the selected approval option’s full label and note in the chat, including after refresh, with localized fallback for older cards.

## 0.24.24 — 2026-10-01

- Keep approval requests represented by their approval card instead of duplicating the internal approval tool activity.
- Keep completed tool groups visibly active while a multi-step response continues into its next tool call.

## 0.24.23 — 2026-09-30

- Require at least one concise progress message between distinct stages or batches of a multi-step request, including when the first batch completes quickly.
- Add a real Codex scenario and durable transcript assertion covering acknowledgement → work → progress → next work stage → final outcome.

## 0.24.22 — 2026-09-30

- Add concise progress guidance for long multi-step work at meaningful milestones, plan changes, blockers, and input requests, while suppressing per-tool narration.
- Include the progress contract in the Conversations tool description and thread directive.

## 0.24.21 — 2026-09-30

- Require a short visible acknowledgement before every tool-backed user request, including one-call lookups, so the user sees what the agent is about to do before work starts.
- Keep direct no-tool answers and simple image answers immediate.

## 0.24.20 — 2026-09-30

- Keep the named work-tool row pulsing across the preparation-to-execution handoff, including fast calls and reconnects where the durable activity frame arrives separately.
- Preserve tool identity on running progress frames and add regression coverage for the shared panel and widget rendering.

## 0.24.19 — 2026-09-30

- Add one shared embedded-chat contract for host-provided welcome text, draft suggestions, scoped context labels, and idempotent composer insertion without automatic sending.
- Expose explicit acknowledgement statuses for wrong project/agent, closed conversation, archived chat, voice mode, and repeated requests.
- Preserve existing panel/widget defaults, per-conversation drafts and attachments, responsive layout, tool activity, and context-sharing behavior.

## 0.24.18 — 2026-09-30

- Hide Core’s internal parent-thread `send` activity by default across all chat surfaces, including preparation and historical rows after refresh.
- Preserve real work tools such as repository calls, attachment reads, and app-specific send tools.

## 0.24.17 — 2026-09-30

- Keep Thinking and tool preparation active for queued follow-up requests; previous-response housekeeping and final sends cannot settle the new response.
- Register progress before event delivery and transfer ownership when the agent consumes the inbound message, including fast first responses.
- Verify three consecutive replies and reconnects during Thinking, preparation, execution, and continuation, with real animation assertions across panel/widget, external, and package hosts.

## 0.24.16 — 2026-09-30

- Retry transient telemetry subscription failures during startup, including HTTP 401 while a local install is being enabled, so tool activity and voice capture recover automatically.
- Show attachment reads and other Conversations work tools consistently in the shared frontend, native panel, and agent widget.
- Add regression coverage for startup authentication recovery, live activity persistence, cancellation, and frontend tool visibility.

## 0.24.15 — 2026-09-30

- Show Conversations work-tool activity, including attachment reads, while keeping reply sends represented by the resulting chat message.
- Replace the generic attachment glyph with recognizable archive, code, document, and file icons; ZIP attachments now use an archive icon.
- Preserve the read-only attachment flow: binary files remain bounded bytes and are never extracted or executed by Conversations.

## 0.24.14 — 2026-09-30

- Give the shared chat composer a larger bottom inset across the panel and agent widget, matching the Codex-style floating composer spacing.
- Add browser coverage for the composer’s bottom breathing room on dashboard, external, and panel surfaces.

## 0.24.13 — 2026-09-29

- Refresh conversation-list unread counts immediately from durable messages on the existing user-scoped SSE connection, including after reconnect; keep the eight-second refresh as a fallback.
- Show the unread badge on a mobile list after leaving a conversation, even while that conversation remains selected internally. Preserve read-on-view behavior and exported chat.
- Add panel and agent-widget browser regressions for live unread updates.

## 0.24.12 — 2026-09-29

- Drive conversation-list activity through the existing user-scoped SSE stream instead of polling. The indicator starts when a response is acknowledged and clears only after all responding agents settle.
- Send authorized, progress-only snapshots on connect, reconnect, and heartbeat; preserve the existing cursor-free `stream` event and leave exported chat unchanged.
- Add scoped SSE, multi-agent settlement, and packaged panel/widget browser regressions.

## 0.24.11 — 2026-09-29

- Frame the agent Overview chat widget like its neighboring dashboard cards, using the page background and the existing chat header. Keep the Build surface and exported chat embeds unchanged.
- Let header actions wrap in narrow widget widths while messages retain internal scrolling and the composer stays visible. Add widget-scope regression coverage and rebuild the packaged UI assets.
- Pin App SDK v0.89.1, the latest tagged SDK release by commit ancestry.

## 0.24.10 — 2026-09-29

- Offer the existing agent-conversations widget on agent detail pages as well as Build, with half- and full-width options. Agent details default to the focused single-agent chat; Build retains its browser default.
- Keep conversation lists, creation, and history scoped to the host-provided agent. Give the detail widget a usable chat height and stack its browser layout when placed at half width. Add manifest and widget regressions.

## 0.24.9 — 2026-09-29

- Add live voice to existing direct operator conversations through a temporary realtime thread, while keeping typed chat and exported widgets unchanged. Show speech turns in the same conversation and carry recent voice context into the next typed turn.
- Make the mic capability-aware: use a configured project realtime provider independently of the agent's text provider, or dictate into a reviewable text draft when realtime is unavailable. Never auto-send browser speech recognition output.
- Keep voice child lifecycle, authorization, cleanup, and tool activity bounded to its owning conversation. Add Go and browser regressions for lifecycle, capability fallback, transcript handling, and packaging.

## 0.24.8 — 2026-09-29

- Show a small live activity indicator beside responding conversations in the full panel and agent-conversations widget thread lists, including the single-conversation history list. Keep unread and inbox-attention markers distinct, and respect reduced-motion preferences.
- Use one authorized, lightweight activity summary for visible lists rather than a stream per thread. Clear the indicator when a response settles or its activity becomes unavailable; exported chat remains unchanged.
- Add authorization, lifecycle, scoped polling, and packaged mobile panel/widget browser regressions. Pin App SDK v0.89.0.

## 0.24.7 — 2026-09-28

- Give the full Conversations panel a mobile list-to-detail flow instead of stacking the list above an automatically selected chat. Keep the composer in a full-height chat view and restore list position and focus on Back.
- Reduce mobile chrome to Chats and Inbox; move Telegram and archived chats into the overflow menu. Show older-conversation pagination only when a next page exists.
- Leave desktop columns and exported widget navigation unchanged. Add packaged-panel browser coverage for phone widths, navigation, pagination, and widget isolation.

## 0.24.6 — 2026-09-25

- Create conversations from the in-app panel as operator conversations without an audience selector. Public conversations for external sites remain unchanged.
- Add a packaged-panel browser regression test for the modal and its create request.

## 0.24.5 — 2026-09-23

- Keep streamed replies, preparing tools, executing tools, and saved messages in one chronological transcript. Retain completed streamed text until its durable replacement arrives.
- Publish immediate response progress, restore Thinking after acknowledgements and completed calls, and reject delayed preparation events that would revive completed tools.
- Restore current response progress and partial text on SSE reconnect; periodic snapshots repair dropped ephemeral frames without changing durable message cursors.
- Rebuild native widget/panel bundles as well as app-served assets. Browser tests now load the actual packaged dashboard widget, and release tests reject stale compiled panel sources.
- Add a sanitized replay of the reported Processes telemetry plus delayed-delivery, reconnect, streaming-order, and shipped-surface lifecycle regressions. Pin App SDK v0.88.0.

## 0.24.4 — 2026-09-23

- Keep grouped tool activity compact when many apps or integrations are involved: show the source for the visible latest action in front, with at most one earlier source peeking behind it. Expanding the group still shows every call and its own source icon.

## 0.24.3 — 2026-09-23

- Make the shared dashboard and exported-chat tool display configurable. It now defaults to the source icon and activity text; completion checks and durations are optional.
- Hand progress back to Thinking when a tool finishes, retain subsecond message ordering alongside tool telemetry, and require a completed acknowledgement call before multi-step work tools.
- Carry an attached image's visual finding into the first acknowledgement before its transient model input expires. Clarify operator-conversation creation for escalations and approvals.
- Add a live acknowledgement-before-tool assertion; all 14 Tier 3 scenarios passed with GPT-6 Luna.

## 0.24.2 — 2026-09-22

- Restore the host-personalized conversation workspace rail in the full Conversations project page, with app-owned Details plus eligible `dashboard.thread_sidebar` widgets.
- Keep exported conversation and Inbox widgets unchanged, and retain the standalone Details column when the host does not provide a workspace rail.

## 0.24.1 — 2026-09-21

- Remove the redundant manual Refresh control from the Inbox widget; app events and the 15-second fallback poll continue to keep it current.

## 0.24.0 — 2026-09-21

- Expose the existing Inbox dashboard widget in global dashboards as well as project dashboards.
- Add a global Inbox view that combines only the authenticated user's visible projects, with project filtering and labels while preserving the existing priority and cursor ordering.
- Keep Inbox mutations project-scoped by carrying each item's project through approval, dismissal, and seen actions.
- Upgrade to App SDK v0.85.0, the combined release containing both the existing chat/v1 surface contract and global dashboard scopes.

## 0.23.26 — 2026-09-20

- Accept the platform's signed first-party bearer principal on Conversations HTTP routes instead of misclassifying it as an incomplete delegated application user.
- Keep delegated application-user isolation fail-closed whenever an issuer marker is present but the external identity or scope is incomplete.

## 0.23.25 — 2026-09-20

- Bind the generic `chat/v1` surface to the established `/chats?page=1` and `/messages?page=1` page contracts while preserving every legacy dashboard response shape.
- Close the SSE replay/live handoff gap by deduplicating buffered changes with the durable `message_changes` cursor; ephemeral `stream` frames remain cursor-free.
- Pin source installs to the immutable `conversations/v0.23.25` release ref and add release-artifact, packaged-surface, page-contract, mark-seen, and reconnect coverage.

## 0.23.24 — 2026-09-20

- Publish Conversations as an optional `mobile.project_app` using the generic `chat/v1` native surface contract, with app-owned conversation, agent, history, send, create, seen, and subscription routes.
- Add opt-in summary and cursor response modes without changing the existing dashboard response shapes.
- Make durable SSE messages named and revision-cursored so reconnects replay both new messages and updates, while ephemeral stream activity remains uncursored.
- Let a missing or zero seen cursor atomically mark through the latest visible durable message.

## 0.23.23 — 2026-09-19

- Preserve the mounted app service identity for background and cookieless HTTP work while deriving request-scoped platform credentials for signed-in browser requests.
- Restore browser-session propagation through the generic artifact pipeline, with regression coverage proving the mounted context is never replaced.

## 0.23.22 — 2026-09-18

- Rebuild the manifest-loaded `AgentConversationsWidget.mjs` so the generic `show_page_context: false` presentation setting shipped in 0.23.21 is honored at runtime.
- Add a release regression check that rejects a stale compiled widget bundle missing the declared page-context display setting.

## 0.23.21 — 2026-09-18

- Add the generic `show_page_context` agent-conversation widget setting. It defaults to `true`; setting it to `false` hides the complete context row without changing the page-context snapshot attached to sent messages.
- Keep transport and presentation independent, with regression coverage proving hidden context is still posted intact. Conversations contains no onboarding- or app-specific display behavior.

## 0.23.20 — 2026-09-18

- Carry the operator's explicitly shared dashboard page identifiers through the Conversations widget, durable message metadata, retries, and agent events. Context is project-bound, allowlisted, size-limited, and clearly marked as untrusted descriptive data rather than instructions or authorization.
- Show the context snapshot beside the composer with a per-page remove action, keep it out of public conversations, and expose the same typed option to app-served and npm React chat surfaces.
- Add browser-level transport coverage and an HTTP-to-durable-store-to-agent-event regression test so future frontend or delivery changes cannot silently drop context again.

## 0.23.19 — 2026-09-15

- Hide the exact internal `search_tools` lookup from preparation, live tool activity, summary counts, and historical activity. Other search/query tools remain visible.
- Apply the same filtering to the Conversations backend, dashboard panels, embedded chat, and npm React exports.

## 0.23.18 — 2026-09-14

- Keep consecutive tool calls on one updating, expandable summary line, including across long pauses and after reload. Only intervening messages split tool groups; remove the former 30-second cutoff.
- Preserve live pulsing, individual call details, and actual execution durations in dashboard, embedded, and npm-exported chat.

## 0.23.17 — 2026-09-14

- Show an immediate response indicator on Send, including while the request is in flight; clear it on failure or replace it with confirmed live progress.
- Keep the current response’s latest tool group pulsing across results, model preparation, parallel calls and intermediate replies. Keep tool labels and completed execution durations; avoid a separate Preparing response row once tools own progress.
- Apply the same behavior to dashboard, embedded and npm-exported chat.

## 0.23.16 — 2026-09-14

- Restore live tool preparation and pulsing continuation from the dashboard chat lifecycle. Model and tool events drive progress; background work after final replies and approval waiting stays silent.
- Paint rapid tool starts before results while preserving actual execution durations. Report Core success=false results as failures.
- Clear pending thinking when an approval card is delivered and start a fresh indicator when the approval verdict reaches the requesting agent. Preserve room isolation and old-card replay handling.
- Share the lifecycle and animations across dashboard panels, app-loaded embeds and npm React exports.

## 0.23.15 — 2026-09-14

- Define approval action IDs, labels, styles and bounds in the tool schema, including the app-only inbox tool, so agents do not have to discover required fields through failed calls.
- Ask for approval directly through the card without a redundant announcement message.
- Give unstyled first choices and destructive choices an accent outline; keep alternatives neutral, including the default Deny action. Applies to existing cards and dashboard/exported chat.

## 0.23.14 — 2026-09-14

- Hide all Conversations tools from live and historical activity, including approval requests already represented by cards.
- Use the host accent for primary approval actions and neutral outlined secondary actions and status badges in both dashboard and exported chat.
- Include the shared progress and execution-duration fixes from 0.23.13 in the public npm package.

## 0.23.12 — 2026-09-13

- Hide integration logos in narrow chat tool rows (up to 640px) so tool text and status controls remain aligned and readable. Roomy chats keep the existing icons.

## 0.23.11 — 2026-09-13

- Preserve both direct Core vision content and the bound Storage `file_id` for image attachments. Downstream tools can now attach the original image after the agent receives it.
- Add Tier 2 coverage and an opt-in Tier 3 real-Codex scenario that creates a Tickets record and verifies `storage_file_id` on its attachment.


## 0.23.10 — 2026-09-13

- Authorize delegated `GET /tool-visuals` requests with the explicit `tool_visuals.read` action. Requests without that permission remain forbidden, and the frontend keeps static icon fallbacks.
- Add registered-route regression coverage for authorized and unauthorized delegated users.


## 0.23.9 — 2026-09-13

- Map `GET /tool-visuals` to the explicit delegated action `tool_visuals.read`, allowing authorized external users to load integration-logo metadata instead of receiving an unconditional 403.
- Document the exact issuer-policy permission and cover the registered route with allowed/denied tests. Metadata access does not grant conversation access; fallback icons remain available without the permission.

## 0.23.8 — 2026-09-13

- Add typed `composer={{ layout: "single-line" }}` with a fixed one-row textarea and inline attachment/send controls, preserving multiline drafts, images, screenshots, French labels and pause behavior. Existing compact/auto modes still grow with text.
- Publish the shared UI as `@apteva/conversations@0.23.8` for hosts that pin their frontend dependency. Dashboard and app-served bundles use the same implementation.
- Namespace the shared base CSS layer so npm consumers using Tailwind v3 (including Flexylead) can import the compiled stylesheet.
- Reject unsupported runtime layout values instead of silently rendering a default.

## 0.23.7 — 2026-09-13

- Rebuild the release against the pinned SDK-compatible HTTP context path so source installs can upgrade without requiring an unpublished SDK method.

## 0.23.6 — 2026-09-13

- Restore integration logos in ChatToolActivity by loading project runtime catalog metadata, with static icons and generic glyphs as fallbacks.

## 0.23.5 — 2026-09-13

- Restore project integration logos in tool activity by loading runtime catalog integration metadata, with static app icons and generic glyphs as fallbacks.

## 0.23.4 — 2026-09-13

- Make archiving and unarchiving responsive: mutation responses avoid an unnecessary platform agent lookup, and the UI removes the row immediately without waiting for a full unread/inbox refresh.
- Preserve configurable empty transcript text for agent conversation widgets and complete its shared chat prop wiring.

## 0.23.3 — 2026-09-12

- Render compact user image thumbnails above the message text, aligned right, in the shared dashboard and exported chat. Keep enlargement, image metadata and original downloads in the image dialog.
- Deliver current images directly as visual content without file-retrieval instructions. Update Conversations-owned thread instructions and skill to answer simple image questions directly, without a preliminary acknowledgement or attachment-reading call. Core and SDK behavior are unchanged.
- Verify original image payload preservation, mixed image/file routing, thumbnail geometry, history and downloads in both chat hosts.

## 0.23.2 — 2026-09-12

- Add composer.layout (auto, compact, expanded). Auto is the default and uses a single row in chat containers up to 480px wide. Explicit modes override responsive selection.
- Expose Composer layout in dashboard widget settings. Preserve drafts, attachment previews, multiline growth and send/pause behavior in both modes and both hosts.
- Verify responsive container sizing, explicit overrides and draft preservation alongside the full 29-browser-test and 31-unit/UI-test suites.

## 0.23.1 — 2026-09-12

- Refine the shared composer with explicit inherited sans-serif typography, aligned text/icon insets, matching 36px controls and 20px SVG icons, a lighter send arrow and a subtle focus border. Preserve enlarged touch hit areas and keyboard focus indicators.
- Align attachment-menu labels and icons; verified identical geometry in dashboard and exported chat, with desktop/mobile visual review and all 25 browser checks passing.

## 0.23.0 — 2026-09-12

- Add the shared configurable + composer menu for files/photos, pasted or dropped attachments, and one-frame screenshots, with native capture and custom action callbacks.
- Persist image previews and downloadable file cards in messages and history. Support attachment-only sends, upload retry, per-chat drafts, and sending while an agent is active.
- Store bounded originals with conversation-scoped access. Send real image content through Core thread events; expose bounded text and binary reads through conversations_read_attachment.
- Optionally copy sent files privately into a bound Storage app and return file IDs, without exposing Storage permissions to chat visitors.

## 0.22.2 — 2026-09-12

- Restore the original `ChatToolActivity` renderer and scoped styles in the shared dashboard/exported UI: stacked app icons, animated activity text, expandable groups, parallel calls, failure indicators and elapsed times.
- Restore live tool activity in the common dashboard/exported transcript, with persisted status, elapsed time, conversation-scoped access, revision-safe refresh recovery and no raw arguments/results in the client feed. Previously recorded platform telemetry is not imported.
- Integrate advisory pause into the composer action while a reply or tool is active; typing switches back to send without waiting for the agent.

## 0.22.1 — 2026-09-10

- Ship the same scoped stylesheet in native dashboard panels and exported chat, including Tailwind utilities, Markdown and mobile layout. Preserve host theme tokens and contain defaults within Conversations.
- Restore uncluttered transcripts: hide successful delivery diagnostics and single-agent identity labels, resolve display names for multiple speakers, and restore message spacing. Keep localized failed/unconfirmed delivery notices and retry actions.
- Pin the app’s Go SDK to v0.77.0, the latest tagged ancestor of SDK HEAD.
- Verify real Markdown replies, long links, mobile widths, live streams, retries, theme inheritance and computed layout parity in both hosts.

## 0.22.0 — 2026-09-10

- Add per-surface `locale`, `timeZone`, and `messages` props to the app-served React components and dashboard wrappers, with English, French, and Spanish UI dictionaries and locale-aware dates, relative times, numbers, and plurals.
- Keep UI language changes independent of chat state: drafts, pending sends, transcripts, and subscriptions survive locale updates. Preserve authored content and API values.
- Document host wording overrides and add rendered and browser regression coverage for localization through the existing Web SDK loader.

## 0.21.2 — 2026-09-07

- Add an app-only identity resolver for explicitly trusted backend installations. Resolve external principals from active conversation bindings; deny unbound workers, wrong scopes and archived conversations. Resolution is disabled until trusted installation IDs are configured.

- Clarify in the skill, chat instructions and MCP descriptions that Conversations owns chat configuration, including when the caller is main. Keep visitor-dependent work in its authenticated conversation and explain recovery from an unbound-worker identity failure.
- Add a real-Codex ownership regression that audits mutation attempts and configuration, challenges main and the visitor thread, and verifies history and restart/resume. This is a behavioral mitigation, not a new Core enforcement mechanism.

## 0.21.1 — 2026-09-07

- Allow main to acknowledge its own resolved approval with an explicit approval message ID; keep ordinary replies restricted to conversation threads.
- Deliver precise receipt instructions with the approval verdict, including denials; deduplicate repeated acknowledgments.
- Add regression coverage for pending decisions, wrong agents/conversations/threads and ordinary-reply restrictions.

## 0.21.0 — 2026-09-07

- Ship the headless client, shared React UI and scoped styles with the app under `/ui/frontend.json`.
- External hosts use Web SDK 0.7.0 `apps.load` without installing or publishing a Conversations npm package.
- Keep dashboard wrappers, component names and authorization behavior. Frontend assets use content hashes and the host’s React instance.
- Build app frontend assets automatically with the normal panel build; mark the app frontend package private.


## 0.20.0 — 2026-09-07

- Export `@apteva/conversations`: a headless Web SDK extension, the existing chat,
  inbox, approval/report/alert cards, TypeScript declarations and scoped styles.
- Share one UI implementation between dashboard wrappers and external hosts.
  Keep manifest component names, dashboard theme, saved drafts, send retries,
  delivery status and durable history replay. The SDK is bundled into dashboard assets.
- Use published Web SDK 0.6.0 for scoped HTTP and authenticated SSE.
- Isolate application-user subjects from their issuer’s installer account and
  each other; enforce explicit actions, permitted agents and public audience.
  Apply the same boundary to paginated lists, inbox totals and unread summaries.
- Add migration 010 for external identities without changing existing owners.
  Reset shared UI state when its client identity changes.


Validation: 134 Go tests with race detection, 25 frontend tests, strict TypeScript,
four browser fixture tests, production dashboard bundles and a separate packed-package
consumer build passed. Go vet and Go/npm vulnerability checks passed. Real browser
checks verified dashboard cookie auth, external bearer/CORS/SSE, real Codex replies,
responsive layout and subject isolation. All 12 Tier 3 workflows passed with real Codex on the final candidate.
See `VALIDATION-0.20.0.md` for live-suite evidence.

## 0.19.0 — 2026-09-05

Requires Apteva **0.40.6 or later**. Source builds require Go **1.26.8 or later**;
the app is pinned to app-sdk v0.73.0. This release adds database migration 009.

- Enforce conversation privacy and ownership across HTTP, MCP, SSE, card actions,
  keyed creation, roster changes, and archived or deleted conversations.
- Deliver agent work through a durable leased queue with bounded workers, stable
  retry identities, lifecycle receipts, and visible delivery status. Approval
  verdicts return to their original thread, including main.
- Recover Telegram inbound work after interruptions; preserve conversation
  ownership and participants during rotation. Split long replies into durable
  parts, preserve report sections, and expose uncertain delivery outcomes for
  explicit operator handling. Validate bot-addressed commands before processing.
- Page conversation lists, inbox results, and history. Recover edits through a
  durable change cursor and reject stale history using per-message revisions.
- Preserve drafts and pending send identities across navigation. Keep unread
  markers tied to visible history and isolate streaming feedback by agent/run.
- Render attachments and structured report content, preserve unsaved Telegram
  settings, and surface action errors.
- Bound message size, streaming state, caches, and delivery retention. Incremental
  stream parsing reduces cumulative allocation by 99.1% in the 64 KiB benchmark.
- Update the Go minimum and x/sys dependency to clear the audited advisories.

Validation of the release implementation: 129 Go unit/integration tests with race
detection, 21 UI tests, strict TypeScript, three production UI bundles, Go vet,
and dependency vulnerability scans passed. All 12 end-to-end workflows passed
with real Codex, including conversation isolation, reports, alerts, approvals,
public visitor behavior, and two-agent delivery. Main-thread approval also passed
three consecutive additional runs. Telegram transport was tested against a
controlled gateway; UI behavior was tested with React in a DOM harness.
