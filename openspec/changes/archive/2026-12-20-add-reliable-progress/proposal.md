# Proposal

## Why

SIP peers need to acknowledge negotiated provisional INVITE responses and may complete their offer and answer before the final INVITE response. SipForge needs reliable progress without changing the existing ordinary progress and confirmation flow.

## What Changes

- Add explicit endpoint initialization and Disabled, Supported and Required reliability policies for invitations and negotiated re-INVITEs.
- Add bounded reliable provisional sequencing, repeat scheduling, independent PRACK transactions and matching by dialog and RAck.
- Gate a successful INVITE final while reliable SDP is unacknowledged, and preserve the ordinary INVITE ACK lifecycle.
- Support full Pion SDP in reliable 183, PRACK and PRACK success, including a new offer received in PRACK.

## Capabilities

### New Capabilities

- `sip-invite-extensions` adds negotiated reliable progress, PRACK and the associated offer and answer placements.

### Modified Capabilities

- `sip-invite-sessions` recognizes negotiated provisional offer and answer completion when settling an INVITE exchange.

## Impact

The `invite` package owns reliability policy, sequence and media state. Endpoint capability advertisement, dialog filtering and INVITE replay provide the small additions needed for ordinary transaction routing and bounded lifetimes. No new dependency or Go version is required. Handoff traceability covers `sip-invite-extensions` requirements 1–17 and 54.
