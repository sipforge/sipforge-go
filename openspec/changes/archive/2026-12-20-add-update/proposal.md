# Proposal

## Why

Early and established SIP dialogs need UPDATE for independent media changes and address refresh. Reliable INVITE progress now supplies the early offer and answer completion that makes an offered UPDATE eligible.

## What Changes

- Add live-dialog UPDATE preparation, send, response control and capability discovery.
- Serialize competing offers and incoming UPDATE transactions, preserve active descriptions on ordinary failure and support optional collision retry.
- Apply Contact target refresh on its accepted signaling evidence, including reliable INVITE progress, with stable route sets and independent media outcomes.
- Preserve newer UPDATE descriptions when an earlier reliably completed INVITE confirms.

## Capabilities

### New Capabilities

### Modified Capabilities

- `sip-invite-extensions` adds UPDATE and its early and confirmed SDP placement rules.
- `sip-dialogs` adds completed target refresh from admitted requests, reliable provisional responses and successful finals.

## Impact

The endpoint dialog and transaction layer owns Contact validation, ordering and publication. The session service owns UPDATE media and exclusion alongside existing INVITE exchanges. The Go and Pion baselines stay at their approved versions. Traceability covers extension requirements 18–32 and 55 and dialog requirements 21–22.
