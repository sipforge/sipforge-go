## Why

The envelope codec exposes ordered field rows. SIP routing and transaction layers need structured address, hop and identity values with the same counted ownership rules.

## What Changes

- Parse From, To, Contact, Route, Record-Route, Via, Call-ID and CSeq as typed rows.
- Expand grouped address and hop rows in wire order and keep separately received singleton rows available to structural readers.
- Encode typed fields with applicable URI contexts, wire validation and a standalone bounded writer.

## Capabilities

### Modified Capabilities

- `sip-header-fields` adds the typed routing and identity fields from handoff requirements 5–24.
- `sip-uris` applies enclosing-field address scope from handoff requirement 15.

## Impact

The standalone SIP package extends its existing `Header` and `Message` representations. Typed routing parameter parsing uses the existing URI and token codecs and adds no dependency.
