## Context

Change 75 established SRC and SRS recording dialogs. The existing native session owns UPDATE and re-INVITE sequencing, replay, reliable provisional exchange and dialog shutdown. [RFC 7865 §§5–8](https://www.rfc-editor.org/rfc/rfc7865.html) · [RFC 7866 §9](https://www.rfc-editor.org/rfc/rfc7866.html#section-9) · [RFC 9806](https://www.rfc-editor.org/rfc/rfc9806.html)

## Goals / Non-Goals

Deliver verified recording XML in native signaling order. Expose bounded metadata document and snapshot request helpers. Applications own prior metadata and identity policy, including shared identifiers across SRCs, full and partial snapshots and restoration after a request.

## Decisions

1. Recording metadata processing is bound to the existing native recording session role. Keep raw media-type discovery independent of SIP acceptance. Native content selection recognizes recording MIME only in the enabled profile and reports unsupported required content separately from unacceptable SDP. An ordinary endpoint can return the shared 420 with Unsupported on an initial INVITE that requires unavailable siprec.
2. Select recognized metadata after ordinary admission and SDP checks. A request with no recognized XML follows native control without running a metadata callback. For combined offers, apply independent recording update label policy and application verification before native offer publication. The verifier may return an owned rejection. Native response validation and replay retain transaction identity. A failed verification without a usable response uses 500.
3. Use native transaction ownership for accepted metadata. An accepted metadata-only UPDATE calls the application before submitting the bodyless 200, with the original receive or an equivalent owned request snapshot. Combined UPDATE runs the callback after the native successful write commits SDP. A re-INVITE callbacks only when a final success and the associated offer/answer are complete, including the reliable provisional path. Application callbacks run outside session and endpoint shared locks. Matching retransmissions use existing replay.
4. The recording package prepares metadata-only and combined requests through the native recording dialog. Preserve the role marker, exact staged metadata, SDP and routing ownership after edits and across native retries. Snapshot requests are metadata-only UPDATE. The SRC application initiates its separate full snapshot transaction immediately when SDP sequencing permits.
5. Reuse the bounded lexical XML tree. A parsed metadata or snapshot request is a separate application operation. Offer labels remain opaque media identifiers. Full and partial semantic merging and cross-source identity conflicts remain application-owned.
6. ADR 0003 applies to admission, rejection, transport write and settlement diagnostics. Reuse existing native transaction status and captured trace; no second protocol outcome log is needed. Software failures and overload stay at their native owner. Tests use XML, SDP and identity canaries.

## Risks / Trade-offs

Metadata-only UPDATE has an intentionally earlier application boundary than negotiated changes. Its notification precedes the 200 write. Combined and offerless updates require native media success and an accepted final response.
