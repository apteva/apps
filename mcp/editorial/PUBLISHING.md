# Publishing on the planned date

Editorial plans and tracks. It never publishes. This page is a template for the part that does: a procedure in Processes, run by an agent, started by `release.ready`. Replace the values in `<angle brackets>`. Nothing here is created by installing Editorial, and Processes creates assignments and triggers paused.

Any app or agent that can receive app events and call Editorial's tools can take the same role.

## The contract

1. **Signal.** `release.ready` names one release on one channel that should go out now. It is sent once per release and date.
2. **Take it.** Call `editorial_releases_update` with the release `id`, the `revision` from the event and `patch: {status: "scheduled"}`. A conflict means the release changed or someone else took it: read it again and stop unless it is still `planned`.
3. **Check.** Read the item. Stop if it is archived, no longer approved, or not what the event described. Record it as `failed` with a reason, so it does not sit as taken.
4. **Publish** with whatever owns that channel.
5. **Record.** Call `editorial_releases_record` with `status: "published"`, the public `url`, and `app` and `external_id` when the publisher has a record. On failure use `status: "failed"` and an `error` a person can act on.

A release still `scheduled` an hour after its date appears under Needs attention, so a publisher that stops halfway is noticed. Fix a failed release and set it back to `planned` to have it announced again.

## Procedure

```json
{
  "name": "Publish a planned release",
  "description": "Publish one Editorial release on its channel and record the result.",
  "instructions": "Handle exactly one release. Publish the approved text and media as written; do not rewrite them. Never publish when a check fails. Publishing cannot be undone, so before any retry look at the destination for a copy that already went out.",
  "parameters": [
    {"key": "release_id", "label": "Release ID", "type": "number", "required": true},
    {"key": "item_id", "label": "Content ID", "type": "number", "required": true},
    {"key": "revision", "label": "Release revision", "type": "number", "required": true},
    {"key": "channel", "label": "Channel", "type": "string", "required": true}
  ],
  "completion_criteria": "The release is recorded as published with its public URL, or as failed with a reason.",
  "steps": [
    {
      "key": "take", "name": "Take the release", "role": "publisher", "kind": "work",
      "instructions": "Call editorial_releases_update with id release_id, revision and patch {status: scheduled}. On a conflict, read the release: continue only if it is still planned, using its new revision; otherwise finish and say who has it.",
      "expected_output": "The release is scheduled, or the run ends because it was already taken."
    },
    {
      "key": "check", "name": "Check the content", "role": "publisher", "kind": "work", "depends_on": ["take"],
      "instructions": "Read the item with editorial_items_get and the media with editorial_media_resolve. Confirm it is not archived, approval is approved or not_required, the text is complete and every file opens. If not, record the release as failed with the reason and finish.",
      "expected_output": "Final text, media and destination."
    },
    {
      "key": "publish", "name": "Publish", "role": "publisher", "kind": "work", "depends_on": ["check"],
      "instructions": "Publish on the channel using <the app or site that owns it>. Open the public page and confirm it shows this content.",
      "expected_output": "The public URL, and the publisher's record ID if it has one."
    },
    {
      "key": "record", "name": "Record the result", "role": "publisher", "kind": "work", "depends_on": ["publish"],
      "instructions": "Call editorial_releases_record with status published and the url, plus app and external_id for a Social or Campaigns record. If publishing failed, use status failed and an error saying what to fix.",
      "expected_output": "The release shows published with a URL, or failed with a reason."
    }
  ]
}
```

What differs per channel is the publish step. For a website it is the way that site takes new pages: a CMS, or a repository change followed by a deployment. For social posts it is a Social post on the brand's connected account. Make one copy of the procedure per kind of destination, since tools and permissions differ. For a person to look before each publish, add a step of kind `approval` between check and publish.

## Trigger

One trigger per channel, on the matching assignment:

```json
{
  "name": "Publish <channel> when ready",
  "source_install_id": "<Editorial's install ID, a number>",
  "topic": "release.ready",
  "filters": [{"path": "data.channel", "op": "eq", "value": "<channel>"}],
  "mappings": {
    "release_id": "data.id",
    "item_id": "data.item_id",
    "revision": "data.revision",
    "channel": "data.channel"
  }
}
```

Add `{"path": "data.brand_id", "op": "eq", "value": "<brand id>"}` to limit it to one brand, or `{"path": "data.late", "op": "eq", "value": false}` to leave late posts to a person.

## Trying it

1. Leave the trigger paused. Start one run by hand for a test release on a destination nobody reads.
2. Check that the release is published with a working URL and the item followed.
3. Turn the trigger on for that channel only, then add the others.

The check runs every five minutes, so a post goes out within about five minutes of its time.
