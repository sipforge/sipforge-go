# Design

## Context

The session service owns INVITE offer and answer, early dialog selection, final response submission and success ACK. The root endpoint provides ordered transaction callbacks, normal in-dialog requests and an endpoint-bounded exact wire replay scheduler.

## Goals / Non-Goals

Implement reliable provisional progress and automatic PRACK for an initial or in-dialog INVITE that negotiates 100rel. Preserve the base INVITE failure, cancellation, fork and confirmation lifecycle. UPDATE and negotiated session refresh remain separate changes.

## Decisions

### Initialization and policy

Add `Service.EnableReliableProgress() error`, which initializes endpoint Supported 100rel and Allow PRACK advertisement as one operation. Initialization is idempotent and a capacity failure preserves both existing lists. Use `ReliabilityPolicy` with `ReliabilityDisabled` as zero, `ReliabilitySupported` and `ReliabilityRequired`. Add the `Reliability` field to `SessionOptions` and `VerifyOptions`. Explicit enabled policies require initialized support. Verification operates before initial dialog creation. A required policy tests the peer's Supported list. A disabled policy rejects peer Require 100rel. Keep unrelated application options and methods.

### Exact transaction ownership

Use the existing INVITE server path and a replay capture for admitted 101–199 responses. Capture actual wire with independent ownership while preserving the root server transaction's ordinary response duties. Validate encoded reliability fields before admission. Keep one reliable provisional on the wire and accept a bounded FIFO of later progress and gated final submissions. Each admitted reliable response uses a positive RSeq within the specified range and increases by exactly one for its INVITE. The replay starts at T1, doubles independently of T2 and ends at the original 64 × T1 deadline. Missing PRACK while an INVITE is pending uses 504. If a re-INVITE has already applied a reliable offer and answer and later bodyless progress expires, success preserves the executed change. After an INVITE final, cancel provisional repeats and retire queued later progress. Keep a bounded outstanding acknowledgment record after a final so independently routed PRACK can still be answered. [RFC 3262 §3](https://www.rfc-editor.org/rfc/rfc3262.html#section-3) · [RFC 6141 §3.3](https://www.rfc-editor.org/rfc/rfc6141.html#section-3.3)

Track PRACK with the normal non-INVITE dialog transaction path. Use an exact extension method filter for PRACK and preserve its extension method classification. The request correlation includes full dialog identity, RSeq, original sequence and exact method bytes. Match only a tagged dialog. A duplicate transaction gets its cached result, while a distinct stale transaction receives 481. If a valid PRACK names an unknown dialog, the initialized service supplies the ordinary transaction response. Use an owned response draft when application media negotiation outlives the borrowed receive context.

### Client reception and media

Track RSeq per branch and exact INVITE. The first accepted sequence is in the initial range. Bound the number and storage of ahead-of-sequence snapshots and drain consecutive values in order. A repeated or stale sequence creates no new PRACK. Use the branch routing and TLS reference policy for each independently sequenced PRACK.

A reliable answer can resolve the INVITE offer after a compatible ordinary preview. The first reliable response to an offerless INVITE supplies an offer, delivered through the existing offer callback. `SetAnswer` routes an answer to the corresponding pending PRACK exchange and preserves the existing non-negotiated paths. A matching PRACK may contain a fresh offer after the reliable response answers an offered INVITE. Use the existing offer callback and answer staging to prepare PRACK success with full SDP. Reliable SDP acknowledgment can unblock INVITE success before the independent PRACK result reaches the client. After reliable offer and answer go through, INVITE success and ACK may omit SDP and must preserve newer accepted descriptions. [RFC 3262 §§3–7](https://www.rfc-editor.org/rfc/rfc3262.html#section-3) · [RFC 6337 §3.1](https://www.rfc-editor.org/rfc/rfc6337.html#section-3.1)

## Risks / Trade-offs

- Reliable progress ownership can overlap INVITE final, PRACK, CANCEL and endpoint shutdown. Preserve borrowed and owned handle boundaries and clear exact entries by transaction and branch identity.
- Match and validate the application description before releasing any gated final. Leave the PRACK final and INVITE final in their independent transaction lanes.
- Bound both the number of pending gap entries and their cumulative storage.
