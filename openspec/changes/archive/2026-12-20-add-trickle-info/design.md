# Design

## Context

The invite usage owns exact early branches, ordinary and reliable progress, PRACK and ACK, session timers, and Pion descriptions. The dialog owns ordinary in-dialog transactions and replay. Applications own ICE candidate gathering, connectivity and media.

## Decisions

### Application INFO

Expose PrepareInfo on an exact dialog key, with the current dialog as the zero-key default. Allow callers to set application headers and counted bodies, then submit SendInfo with a final result callback. Deliver an owned request to the session's OnInfo callback for a final status disposition. Use existing dialog and non-INVITE transaction correlation, retransmission, replay and lifecycle. INFO carries no dialog target refresh. Reserve the managed trickle-ice package for QueueTrickle and forbid Recv-Info in INFO requests. Advertise Allow INFO for participating sessions.

### Package and fragment

Use one exact Info-Package token and the application/trickle-ice-sdpfrag entity identified by the Info-Package disposition. Omit Recv-Info on INFO requests. Accept a valid applicable fragment with 200 independently of external candidate delivery. Return 469 with the current set when this package has not been announced and 415 for an unsuitable package type. Recognize package entities selected by disposition in multipart bodies. [RFC 6086 §4](https://www.rfc-editor.org/rfc/rfc6086.html#section-4)

TrickleFragment and its TrickleMediaFragment entries expose explicit credentials at their original scope, ordered raw candidate attributes, MID, pseudo media line and completion marker. Parse and marshal bounded CRLF payloads. Pseudo lines default to audio 9 RTP/AVP 0 only when media values are unavailable. Unknown attributes leave matching intact. Candidate identity is normalized address, port, transport and component. [RFC 8840 §§4.4 and 9.2](https://www.rfc-editor.org/rfc/rfc8840.html#section-9.2)

### Early readiness

Use the branch-local SIP and Recv-Info evidence from change 58. Reliable progress on an offered invitation allows the offerer to send. A delayed offer waits for its answer in PRACK or ACK, with ordinary request write confirmation or a matching peer response proving asynchronous PRACK delivery. The reliable answerer waits for matching PRACK. A tagged unreliable provisional can establish the offerer's readiness before the answer. Send its initial candidate snapshot immediately, including empty. Its answerer observes new dialog requests after CSeq admission and repeats the exact provisional at T1 with doubled intervals until the corresponding request or actual final write. INFO leaves PRACK, ACK and offer and answer obligations intact. A final repeating an unreliable answer preserves previously observed candidate state. [RFC 8840 §§4.2–4.4](https://www.rfc-editor.org/rfc/rfc8840.html#section-4.2)

### Application ICE reports and full descriptions

Store bounded candidate and completion state per branch, sending direction, media ID and effective credential pair. Full SDP selects generations and seeds duplicate suppression at each accepted description. Before the remote full answer, return SIP status for valid reports without applying unknown candidate effects. The peer's eventual answer supplies its previously reported candidates. Match announced credential scopes and active media in both directions once both full descriptions exist. Stage incoming effects in dialog receive order and notify the application after the corresponding INFO final settles. Preserve local candidate order in cumulative reports and allow one pending profile INFO across the session's branches. Complete it only from an exact final or terminal local outcome and retain unwritten reports for another readiness event or explicit request.

Full offers and answers include previously conveyed local candidates in the continuing generation, with fresh offer origin version when updating. Use the same preparation for scheduled re-INVITE when UPDATE is unavailable. The application supplies new generations through full Pion descriptions. [RFC 8838 §§13–17](https://www.rfc-editor.org/rfc/rfc8838.html#section-13) · [RFC 8840 §§3.2 and 10.9](https://www.rfc-editor.org/rfc/rfc8840.html#section-3.2)

## Risks / Trade-offs

- Early progress, PRACK, ordinary in-dialog requests and final transmission can overlap. Require the exact branch and transaction for readiness.
- Preserve already delivered candidate state through a repeated answer, conditioned on an unchanged media generation.
- Cumulative bodies remain subject to the existing SIP transport message limits.
