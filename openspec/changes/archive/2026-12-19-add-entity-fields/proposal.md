## Why

The SIP codec exposes typed routing fields. Capability and entity metadata, stable compact output and diagnostic recovery complete the standalone envelope profile before multipart and transport changes.

## What Changes

- Parse and write typed capability lists, hop and expiration intervals, Retry-After, Content-Length and Content-Type.
- Expose ordered and copied field values, media comparison modes, canonical and compact output profiles, and wire validation for singleton fields and repeated parameter names.
- Recover malformed rows with optional diagnostics in messages and standalone lists.
- Use the same built-in name registry for typed header lookup and for known compact aliases in URI header matching.

## Capabilities

### Modified Capabilities

- `sip-header-fields` adds requirements 1–4 and 25–34 from the handoff.
- `sip-message-envelope` adds recoverable row diagnostics and standalone header-list behavior from requirements 14 and 18–19.
- `sip-uris` supplies the built-in compact alias mapping in URI header comparisons.

## Impact

Changes remain in the standalone `sip` codec and preserve counted ownership and writer bounds. Custom parser registration remains in 23.
