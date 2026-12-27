# Proposal

## Why

The endpoint can register and match ordinary SIP transactions. Applications need direct transaction sending, automatic timers and duplicate handling to complete basic stateful SIP exchanges.

## What Changes

- Add ordinary client and server send operations with observable Calling, Proceeding and Completed phases.
- Apply client timers E, F and K and server timer J with an endpoint timer profile and reliable-transport behavior.
- Deliver matching provisional and final responses in order. Replay the latest provisional on matching requests and the final on matching UDP requests while Completed.
- Keep counted retransmission bytes and protocol deadlines separate from application send contexts.
- Apply RFC 4320 provisional timing and the local timeout profile without sending a wire 408.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-non-invite-transactions` gains direct sends, ordinary state machines, replay and protocol timers.

## Impact

Adds transaction send methods and timer configuration, extends owner event data and reserves a bounded amount of endpoint replay storage. This change covers [SIP non-INVITE transaction requirements 12–29](../../../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L126). Composite sending, failover and INVITE behavior follow their own roadmap changes.
