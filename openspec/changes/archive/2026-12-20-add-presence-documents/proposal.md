# PIDF presence documents

## Why

Presence publication needs an independently editable PIDF document and a typed body builder. Exact lexical XML access and owned decoded status serve different ownership needs.

## What Changes

- Add namespace-aware raw PIDF creation, parsing, counted serialization and tuple edits.
- Build full PIDF bodies from typed tuples and project owned status from the first eight received tuples.
- Preserve application-selected IDs across full PUBLISH replacements and leave refresh and removal bodyless.
- Extend the lexical XML tree with ordered child editing and exact output sizing for document builders.

## Capabilities

### New Capabilities

- `sip-presence` defines PIDF documents and presence publication bodies.

### Modified Capabilities

- `xml-utilities` adds ordered tree editing and exact checked sizing.

## Impact

Adds the approved `presence` package over `xmltree` and `sip`. The existing publication client accepts the generated SIP body through its ordinary prepared-message API. Handoff presence requirements 23–33 and 49–51 map to this change. XPIDF, rich presence and SUBSCRIBE package bindings are in later changes.
