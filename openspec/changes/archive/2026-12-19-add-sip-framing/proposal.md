## Why

The message codec consumes a selected SIP extent. A framing layer must determine that extent consistently before structural parsing receives a stream prefix or datagram.

## What Changes

- Discover the first stream frame using its sole canonical or compact Content-Length field and expose incomplete, invalid, missing and oversized outcomes.
- Report the datagram packet boundary and separately select its usable SIP extent under the datagram length rules.
- Verify counted body lengths and Content-Type in serialized messages as part of framing acceptance.

## Capabilities

### Modified Capabilities

- `sip-message-envelope` adds frame boundaries, wire entity counts and datagram extent validation from handoff requirements 27–34.

## Impact

The standalone SIP package gains framing operations and typed errors using the approved architecture. The framing layer borrows the caller's exact byte slice. Transport-specific preamble removal, buffering, deadlines and EOF handling belong to transport ingress.
