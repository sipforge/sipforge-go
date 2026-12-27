## Why

Applications need to construct and consume RFC 3994 composition indications independently of SIP message delivery and application timers.

## What Changes

- Add owned standalone UTF-8 XML output and a typed SIP composition body.
- Parse counted indication XML with namespace-aware standard field validation and optional status values.
- Provide bounded output and preserve independently usable results.

## Capabilities

### New Capabilities

- `sip-message-composition`: Standalone composition XML and typed SIP bodies.

### Modified Capabilities

None.

## Impact

Adds composition operations in `message`. Maps all sixteen composition handoff requirements and uses the existing SIP body and XML resource contracts. SIP MESSAGE exchange remains a separate change.
