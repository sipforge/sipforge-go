# Proposal

## Why

SIP delivery needs a deterministic, endpoint-owned loop transport for exercising message admission, encoded bytes and independent receive and completion timing without network infrastructure.

## What Changes

- Define network and local transport metadata and case-insensitive network protocol name lookup.
- Start a datagram loop with endpoint-owned registration and explicit retained references.
- Submit a prepared message on a selected transport and distinguish immediate success, immediate failure and one pending completion.
- Reflect encoded SIP locally by default. Allow independent receive and completion delays, discard and simulated failure.
- Preserve caller ownership on rejection and transfer exactly one reference when delivery is admitted.

## Capabilities

### New Capabilities

- `sip-transports` defines SIP transport metadata and delivery. The first implementation provides the datagram loop.

### Modified Capabilities

- `sip-endpoint` adds admission of prepared contexts onto an explicit transport and exposes local receive metadata.

## Impact

Covers handoff SIP transport requirements 1–3, 6 and 20–25. Physical network transports, full module dispatch and stateless candidate selection are added by their owning changes.
