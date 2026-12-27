# Proposal

## Why

Established TLS streams need bounded plaintext I/O and predictable retirement before SIP transports can deliver framed messages.

## What Changes

- Add plaintext read chains and inline or asynchronous sends to authenticated streams.
- Retain the operation identity, buffer lifetime and count through terminal delivery.
- Distinguish orderly TLS alert shutdown from forced retirement and report peer EOF through the read callback.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `secure-sockets` adds plaintext transfer and shutdown on established streams.

## Impact

Extends the internal Go TLS stream and reuses the active I/O service. Covers secure sockets handoff 19–28. SIP framing and transport publication follow in 29.
