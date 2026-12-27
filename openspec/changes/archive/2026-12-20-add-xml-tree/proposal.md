# Proposal

## Why

Presence, dialog events, composing indications and recording metadata need a shared XML tree that retains ordered lexical bytes and makes the distinction between borrowed and owned data explicit.

## What Changes

- Parse one ordered XML element tree from an exact-length UTF-8 input slice.
- Preserve borrowed element and attribute spelling, quoted bytes, text and reference spelling.
- Construct and duplicate independent subtrees, perform ordered ASCII lookups and serialize with a counted destination.

## Capabilities

### New Capabilities

- `xml-utilities` defines the ordered lexical XML tree and its borrowing, lookup and output contract.

### Modified Capabilities

## Impact

Adds package `xmltree`. Requirements 1–22 map to `handoff/openspec/specs/xml-utilities/spec.md` and the approved Go exact-length and ownership adaptations. The package will be used by later event and recording changes.
