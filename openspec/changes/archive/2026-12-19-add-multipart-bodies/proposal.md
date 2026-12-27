## Why

The SIP message codec exposes counted body data and media metadata. Multipart SIP bodies need ordered MIME parts, raw storage preservation and bounded message serialization.

## What Changes

- Parse MIME multipart boundaries, physical part headers and opaque payloads without decoding transfer encodings or copying ordinary received spans.
- Construct, inspect, search and independently clone immediate parts and nested multipart entities.
- Encode with bounded output, part metadata rules, enclosing boundary validation and integration with SIP Content-Type and Content-Length.

## Capabilities

### New Capabilities

- `sip-multipart` implements handoff requirements 1–35 for MIME multipart bodies, using read-only counted input and output without a terminator.

## Impact

The standalone SIP package gains multipart constructors, views and writer support. It reuses the bounded body, header and media code and relies on standard MIME behavior where that preserves the required semantics.
