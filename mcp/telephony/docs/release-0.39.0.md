# Telephony 0.39.0

## Routing decisions

In **Routing → Advanced flows**, add a **Decision** step to choose the next step from named outcomes. Combine conditions with AND, OR and NOT. Rules can use caller and line information, keypad choices, local business hours, queue state and recent outcomes. The first matching rule wins. Use a Function for unmatched calls or as the only decision source.

Queues can check each round and decide whether to forward to an outside number, choose an alternate number, wait or stay with the internal team. A flow can also require approval before transferring a connected call. A denied transfer leaves the conversation connected.

Simulation evaluates local rules and accepts mock Function results. The trace shows which rule or fallback applied. See [Routing policies](routing-policies.md) for examples and the Function contract.

## WebRTC diagnostics

Selected media endpoints now report IPv6 addresses without local interface names. The ICE transport keeps the full scoped address for sending and receiving audio.

## Compatibility

All new checks are optional. Existing adviser decisions appear as **Adviser selection** and retain their original configuration. A keypad choice that moves to a decision or queue now uses the destination step's ID. Active calls retain their original flow version when a new flow is published.

This release requires no database migration. Only policies that call a Function require a Functions binding. Review the fallback path and simulate each outcome before publishing a new flow.
