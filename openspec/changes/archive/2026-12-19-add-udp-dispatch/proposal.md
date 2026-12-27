# Proposal

## Why

Endpoint delivery needs UDP startup, attachment and SIP dispatch through the same module and ownership rules used for local deliveries.

## What Changes

- Register bound IPv4 and IPv6 UDP transports, separate actual and published identities, and transfer owned socket lifetime on successful attachment.
- Deliver complete datagrams with typed peer and timing information to ordered receive hooks. Support manual resume, read-only frame holds and independent receive clones.
- Expose selected transport and destination to ordered transmit hooks. Honor veto, pre-encoding edits and post-encoding byte inspection.
- Withdraw UDP and loop transports gracefully and retain their state through outstanding references and operations.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-transports` adds UDP datagrams, publication, attachment and held transport lifetime.
- `sip-endpoint` adds receive and transmit dispatch, retained ingress and manual resume.

## Impact

Covers SIP transport handoff 4, 7–12 and 18–19 and endpoint handoff 13–19. It uses existing message framing, endpoint and socket ownership. UDP pause and restart follow in 27.
