# Proposal

## Why

An INVITE can remain pending after a provisional response even when its caller wants to stop the attempt. SIP CANCEL needs its own request and transaction while the original INVITE retains responsibility for its final response and acknowledgement.

## What Changes

- Prepare an independently owned, unsent CANCEL from the original transmitted INVITE.
- Submit cancellation over the INVITE's original transport and destination after a provisional response. Retain the INVITE independently until its own final or cancellation deadline.
- Match an incoming CANCEL to a live INVITE separately from the ordinary CANCEL transaction. Respond to CANCEL and terminate a pending target through their respective transaction machines.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-invite-transactions`: Add controlled CANCEL derivation, client submission, server association and independent cancellation outcomes.

## Impact

Use the existing INVITE and non-INVITE transport, registry and timer machinery. This change covers [SIP INVITE transactions 25–31](../../../../handoff/openspec/specs/sip-invite-transactions/spec.md#L269). The signaling owner remains responsible for confirming a successful INVITE that races with cancellation.
