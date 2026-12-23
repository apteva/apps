# Call list

`GET /calls` returns calls, newest first. Without parameters it is the latest 100
calls, and `?view=live` limits it to calls in progress and those that ended in the
last ten minutes. Legs that ring a team or an outside number are not listed.

## Search and pages (operators)

Operators can add these optional parameters, in any combination:

| Parameter | Values |
|---|---|
| `q` | Part of a phone number, a call ID, or part of the name of an adviser or destination. At most 100 characters. |
| `direction` | `inbound` or `outbound` |
| `outcome` | `live`, `answered`, `missed` or `failed` |
| `limit` | 1 to 200, default 100 |
| `cursor` | `next_cursor` of the previous page, with the same other parameters |

The response has `calls` and `next_cursor`, which is `""` on the last page. A call
that starts while someone pages through the list does not shift the pages. Any
other value for these parameters is a 400.

- A phone number can be typed as people write it: `06 12 34 56`, `0033 6 12`,
  `+33 6 12` and `612345` all find +33612345678.
- Every call has exactly one outcome. `answered` means a person, an AI agent or an
  outside number was on the call. A caller who hung up while a queue or a menu was
  playing is `missed`, although the line had been answered to play it. An outbound
  call nobody picked up is also `missed`.
- `view=live` returns every live call and takes no other parameter.

Application users get the calls they may see, as before: these parameters have no
effect for them and `next_cursor` is `""`.

## Who handled a call

For operators each call has `handled_by` when somebody has or had it:

```json
{"id":"destination-id","name":"Sales desk","kind":"person"}
```

`kind` is `person`, `ai` or `outside_number`. `id` is the destination; it is the
user ID for a user who was not reached through a destination, the agent ID for an
agent without one, and `""` for an operator. An outbound call belongs to whoever
placed it. The field is left out when nobody took the call.

## Cost

Search reads one index that holds only what it tests, on a read-only connection,
so it does not delay calls. A search that finds nothing reads that index for the
whole project, and stops with an error after five seconds.
