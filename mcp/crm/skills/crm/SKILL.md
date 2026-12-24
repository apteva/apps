---
name: crm
description: Use CRM tools for contacts, customer conversations, lists, segments, leads, opportunities, pipelines, and messaging-related CRM work. Activate when the user asks about customers, contacts, inbox triage, sales stages, active leads, or CRM health.
compatibility: Requires the CRM MCP tools supplied by an Apteva app installation.
metadata:
  author: apteva
  version: "1.4"
---

# CRM

Use the CRM tools as the authoritative, project-scoped source for contacts,
customer conversations, lists, segments, opportunities, and pipelines.

## Operating rules

1. Read before writing. Retrieve the relevant contact, conversation, list,
   segment, pipeline, or opportunity before changing it.
2. Use the narrowest tool that answers the request. Do not hand a simple CRM
   lookup to another thread when the needed CRM tool is available here.
3. Never invent IDs, counts, stages, senders, or delivery results. Report the
   values returned by the tools.
4. Treat create, update, merge, archive, status, and message operations as
   mutations. Confirm ambiguous targets or destructive intent first.
5. CRM data is scoped by the host to the current Apteva project. Do not imply
   that a result covers another project unless the host explicitly provides
   that scope.

## Contacts and conversations

- Prefer `contacts_search` to locate a person. Use `contacts_get` for the
  authoritative current record: core fields, channels, tags, custom
  attributes, and active list memberships.
- `contacts_get` intentionally excludes activities/notes, conversations, and
  opportunities. Never interpret those resources as empty from that response;
  use `contacts_get_context` before a consequential change or whenever history
  or sales context matters.
- `contacts_get_context` returns bounded recent collections. Inspect each
  `collection_info.<resource>.truncated` value before claiming that the returned
  history is complete.
- Use `contacts_upsert_by_channel` only when find-or-create behavior is
  intended. Preserve and report its `was_created` result.
- Use `conversations_inbox` for cross-contact triage and
  `contacts_get_conversation` for one conversation's evidence. It returns the
  20 most recent activities and marks cut bodies with `body_truncated`. When
  `has_more` is true, pass `next_activity_offset` as `activity_offset`. Pass
  `full_bodies: true` only when the whole text is needed.
- Use `contacts_set_conversation_status` only when the user asks to change
  workflow state or when the requested workflow clearly requires it.

- Change primary addresses through `channels`; `primary_email` and `primary_phone`
  are read-only mirrors. Include the contact's `updated_at` as
  `expected_updated_at` in update patches, and reread on a stale-edit conflict.
- Archived contacts remain readable and can be restored with `status: active`.
  A merged record exposes `merged_into_id`; use the surviving contact for work.

## Lists, segments, and pipeline

- Lists are explicit memberships. Segments are saved predicates or snapshots.
  Choose the model that matches the request rather than treating them as the
  same thing.
- Inspect pipelines and their valid stages before creating or moving an
  opportunity.
- Use opportunity search for pipeline totals and current sales work. State the
  filters used when a count could otherwise be ambiguous.

- Preserve declared JSON types in attribute predicates. Static segments populate
  snapshots on creation and definition updates; `not_in_segment` accepts only
  active static references from the same project.
- Segment definitions are AND-ed arrays. A copyable tag example is
  `{"name":"VIP contacts","definition":[{"predicate":"tag_in","tags":["vip"]}]}`.
  Supported predicates are `tag_in`, `tag_not_in`, `attribute`,
  `last_activity_within`, `channel_present`, `in_list`, `not_in_list`, and
  `not_in_segment`; core-field conditions use `{"field","op","value"}`.
- Page list/segment evaluation using `next_after_contact_id` until an empty page.
  Resolve an audience before sending; static membership alone is not eligibility.

## Typed attributes and dossier readiness

- Call the read-only `contacts_attribute_definitions_list` with `{}` before
  research-to-CRM promotion or attribute writes. It returns `attribute_defs`
  (keys, types, required flags, allowed `enum_values`, labels and system flags)
  and `count`, including built-in defaults without database writes. Do not guess
  keys/options or use `contacts_define_attribute` just to inspect definitions.
- The same applies to `contacts_create` and `contacts_upsert_by_channel`
  `defaults`: `attributes` takes only defined keys. One unknown key rejects
  the whole create and saves nothing. Never invent a key to store something
  (an id from another app, a note); put it in a note or tag instead, and only
  call `contacts_define_attribute` when the operator asked for a new field.
- Batch updates use **an array inside patch.attributes**, not a dictionary:
  `{"id":123,"patch":{"attributes":[{"key":"lead_score","value":88},{"key":"do_not_contact","value":false}]},"source":"agent:Research"}`.
  Each item requires key/value and may override source. Update patches require
  native JSON types; they do not perform legacy number/bool string conversion.
  Omitted attributes and `[]` leave existing values unchanged; explicit
  `value:null` clears only optional values. Missing values fail without clearing.
  Invalid batches do not partially update the contact. Use
  `patch.expected_updated_at` for stale-edit protection and verify readback.
- `contacts_set_attribute` writes a value according to its project-owned
  definition. Use native JSON numbers for numeric scores and booleans for flags:
  `{"contact_id":123,"key":"opportunity_score","value":88}` and
  `{"contact_id":123,"key":"do_not_contact","value":false}`.
- Legacy scalar-string adapters are supported only for number/bool definitions:
  `"88"` becomes numeric 88, `"false"` becomes boolean false. Text/select/date/URL
  values are never inferred from their content; `"00123"` remains text for a
  text definition. Multi-select requires an array of allowed strings. Explicit
  JSON null clears an optional attribute; missing `value` is an error.
- Before setting `research_status: solution_ready`, a readiness tag, or another
  workflow completion state, read the contact with `contacts_get` and verify
  EVERY workflow-required attribute, including a numeric `opportunity_score`
  when the workflow requires one. A successful write response alone is not
  readback. If any write fails, readback is missing/wrongly typed, or required
  dossier content is incomplete, do not advance readiness; report the failure.
- Existing readiness labels are not proof of completeness. CRM does not
  hard-code a project-specific score requirement for all contacts. This safety
  rule must also be followed by the workflow driving those labels.

## Messaging safety

- An email saying "unsubscribe" is a request, not proof of a saved opt-out.
  For an authorized operator action, use `contacts_unsubscribe_email` with
  `conversation_id` (and optional `id` contact safety check) to preview first.
  After confirmation, pass `dry_run:false` and the exact `expected_address`
  returned by that preview. It stops ALL outbound email to that address in the
  current project, including campaigns and manual replies; it is not a
  marketing-only preference. No email is sent and history/status stay intact.
- Unsubscribe requires Messaging v0.13.59+ and confirmed suppression readback.
  Incoming replies remain allowed unless an existing inbound/domain/spam block
  already applies. Existing stronger blocks are never weakened. If a request
  fails or its result is uncertain, do not claim success: refresh/retry the same
  pinned address. Never substitute Spam, block a mailbox-provider domain, set
  contact-wide do_not_contact, or unsubscribe other projects/addresses.

- To draft a reply, use `conversation_drafts_create` with `conversation_id`,
  optional `reply_to_activity_id`, and proposed `body`/`body_html`/attachments.
  Saving never sends, creates message activities, or changes thread status.
  Multiple CRM-local drafts are supported; they are not synchronized to Gmail.
- First outreach does NOT require an inbound conversation: save with
  `{"mode":"message","contact_id":42,"channel":"email","subject":"Introduction","body":"Hello"}`.
  The contact must already exist. Optional `to` must be a stored contact channel;
  otherwise its primary channel is pinned. Saving creates no conversation.
- For an outbound-only follow-up use
  `{"mode":"message","conversation_id":123,"body":"Following up"}`. This pins
  the original outgoing recipient/sender and keeps email threading at send.
  With conversation_id, omitted mode still defaults to reply and requires an
  inbound anchor. Message draft recipient/channel/mode/conversation cannot be
  changed; create a separate draft for a different destination.
- Inspect full content with `conversation_drafts_get`; `conversation_drafts_list`
  returns paged summaries by conversation_id OR contact_id (including first
  outreach drafts without a conversation). Use the returned `revision` as
  `expected_revision` for update/discard/send. Conflicts require reloading and
  reviewing the newer content, never blindly overwriting it.
- `conversation_drafts_send` is a real external send, only after explicit user
  approval. A draft's recipient is pinned; reply drafts also pin an inbound
  anchor. First outreach creates a thread only when sent. Sending
  rechecks verified sender, Messaging binding, ownership, contact eligibility,
  suppression and WhatsApp reply window. Never silently redirect or switch
  transport. Freeform WhatsApp text can be drafted outside the 24-hour window
  but cannot be sent until eligible; use a template or SMS only explicitly.
- Failure responses preserve content and return the latest draft/revision.
  `status:send_failed` means delivery is uncertain: content/discard are locked.
  Retry that SAME saved draft with its new revision, not a new draft or ordinary
  reply tool. `status:sending` is leased; wait/reload before retrying. `sent`
  retries return the original result without a new send. Discard is soft/audited.

- `contacts_send_message`, `contacts_reply`, and `contacts_send_test` create
  real external messages. Call them only when the user explicitly requests a
  send or a previously approved workflow requires it.
- Replies use the inbound message's Reply-To/From and receiving identity. Use
  `reply_to_activity_id` for a specific inbound message; do not work around a
  blocked reply route by silently sending to a different address.
- Normal email replies require Messaging v0.15.0+ and use its `send_message`
  reply mode internally. Messaging derives RFC/Gmail threading, subject and
  supported ticket identifiers from the selected/latest inbound message.
  `reply_to_activity_id` also identifies its conversation when `conversation_id`
  is omitted. Automatic deduplication is scoped to the selected inbound activity.
  Intentional sender/subject overrides retain regular sends with the selected
  RFC reference chain; unknown legacy source IDs are never looked up remotely.
- For legacy activities without a usable Messaging anchor, both
  `contacts_send_message` with an email `conversation_id` and `contacts_reply` inherit `Re: <original subject>` for omitted/blank subject,
  before dispatch and automatic idempotency. Existing Re: prefixes are not
  duplicated. Nonblank explicit subjects are preserved; if the conversation
  subject is also blank, supply an explicit subject instead of accepting a
  subjectless send. Standalone templates still own their Messaging subject.
  Never resend earlier deliveries merely to repair their subject.
- For an explicitly requested SMS fallback to WhatsApp, call `contacts_reply`
  with `channel: "sms"`, `conversation_id`, and a verified SMS `from` from
  `messaging_senders_list`. It keeps the exact inbound phone and conversation;
  subsequent SMS received at that sender returns to this conversation. No old
  SMS history is merged. Email conversations cannot change transport. Omit
  `channel` to reply on the selected/latest inbound phone message's transport.
- `messaging_whatsapp_session_check` returns `active`, `last_inbound`,
  `expires_at`, and `checked_at`. The 24-hour window starts at the customer's
  latest inbound WhatsApp message to the chosen sender. Outside it, use an
  approved template or explicitly requested SMS; never silently switch channels.
- `do_not_contact` blocks sending and audience eligibility. Delivery recovery
  does not remove Messaging suppressions. Legacy messages with unknown source
  installation retain local history but omit remote status enrichment.
- For free-form sends, pass `body` and omit `template_id`, `content_sid`,
  `template_vars`, and every other unused optional field. Never manufacture
  placeholders such as `template_id: 0`, `list_id: 0`, or empty strings/maps.
- Supply `template_id` and `template_vars` only when intentionally sending an
  approved template. A real template ID must be a positive integer.
- Use `messaging_senders_list` for configuration checks. Never send a
  placeholder message merely to test whether a sender is configured.
- Preserve returned delivery, threading, and deduplication information in the
  user-facing result.
- Each stored email or phone channel can include per-transport `deliverability`
  state. Treat `messageable: false` as authoritative for CRM selection; an
  email, SMS route, or WhatsApp route may be blocked without deactivating the
  contact or the phone's other transport.
- `contacts_list_messageable` already excludes suppressed, quarantined, hard
  bounced, complained, and unsubscribed routes for the requested transport.
  It returns one page: when `has_more` is true, pass `next_cursor` as `cursor`.
- `contacts_resolve_audience` is the paginated bulk contract for downstream
  apps. It evaluates one segment, list, or contact for a selected transport,
  returns healthy resolved addresses, and reports exact raw, eligible, and
  excluded counts without exposing CRM tables.

## Email verification

- Contact writes may return `email_verifications` for new or changed email
  channels. Treat these as address-validity annotations, not Messaging delivery
  state and not proof that the
  contact owns the address; `verified_at` has separate semantics.
- Do not repeatedly verify an unchanged address. Use `contacts_verify_email`
  only when the user asks for a recheck or current delivery evidence matters.
- The optional SMTP probe contacts recipient mail servers and may be slower or
  inconclusive. Set `smtp: true` only for an explicitly requested deeper check.
- Never replace an address with `suggested_value` automatically. Present the
  suggestion to the user for review.

## Reporting

Give a concise answer with the relevant CRM evidence. For multi-step work,
publish meaningful progress at phase boundaries, not for every read. If a tool
fails, identify the failed operation and leave the CRM state unclaimed rather
than guessing whether a mutation succeeded.
