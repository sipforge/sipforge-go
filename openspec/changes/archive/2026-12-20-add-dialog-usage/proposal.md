# Proposal

## Why

Established and early dialog branches need to prepare and send in-dialog requests using their saved routing and sequence state. Incoming requests need an ordered application dispatch path that preserves transaction matching and observable sequence outcomes.

## What Changes

- Prepare dialog requests, advance CSeq on accepted ordinary submission and prepare the per-branch ACK for a successful INVITE.
- Register dialog usages, dispatch matching requests in priority order and deliver transaction events independently of receive handling.
- Track remote sequence state and capability fields, preserve the confirmed route set and support explicitly bound UDP transport and Via sent-by selection.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-dialogs` adds dialog request submission, successful INVITE acknowledgement, usage dispatch, remote capabilities and transport selection.

## Impact

Extend the root dialog and transaction APIs while reusing existing routing, SIP fields and transports. This change covers [SIP dialogs 12–20 and 25–30](../../../handoff/openspec/specs/sip-dialogs/spec.md#L117). The approved Go ownership rule preserves a rejected prepared send reference. Target refresh and session-layer policy have their own changes.
