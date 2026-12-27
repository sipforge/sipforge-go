# XPIDF compatibility and rich presence

## Why

Presence applications need an explicitly selected legacy document profile and a compact RPID projection that can travel with ordinary PIDF tuples.

## What Changes

- Add standalone XPIDF construction, editing, exact-length parsing and first-record projection.
- Add rich PIDF person occurrences, activity vocabulary and ordered note fallback.
- Carry the first tuple's rich record in typed PIDF generation and project document-level rich values onto the first decoded tuple.

## Capabilities

### Modified Capabilities

- `sip-presence` adds the separate XPIDF compatibility profile and RPID support.

## Impact

Extends the existing presence package and reuses the bounded lexical XML parser. Handoff presence requirements 34–48 and the XPIDF portion of requirement 28 map to this change. Subscription and notifier package integration follow in change 68.
