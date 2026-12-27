## Context

SipForge already owns initial INVITE state, ACK sequencing, SDP processing, MIME parsing and secure transports. The recording package composes these services around a distinct dialog. [RFC 7866 §§6–7, 9, 12](https://www.rfc-editor.org/rfc/rfc7866.html) · [RFC 9806 §§2, 4.1](https://www.rfc-editor.org/rfc/rfc9806.html)

## Goals / Non-Goals

Support initial recording dialog establishment and reusable SDP, role and metadata operations mapped to handoff 1–19 and 34. Applications own authorization, recording and metadata interpretation. Change 76 applies the same primitives to integrated update handling and delivery.

## Decisions

1. Recording requires an explicit endpoint activation for SRC verification. Advertise the siprec option with the activation. Keep default endpoint dispatch and metadata discovery independent. The unclassified result and prepared refusal leave disposition to the application. Required signaling, label checking, recognized metadata checking and legacy reception are separate choices.
2. Recognize an initial invitation only with an exact ASCII case-insensitive siprec Require token and the sender's sole unambiguous role feature on Contact. A URI parameter has a different position. Compose recording Contact markers with existing ownership and URI policy. The SRC and SRS may independently initiate a new native INVITE dialog.
3. Compose the recording invitation and final response using the existing invite session APIs, preserving their adoption, offer, answer, ACK and retransmission ownership. Bind the recording role to the native session. Validate the selected SDP before session establishment, validate outgoing role and metadata at the encoded boundary and validate SRS answers during native staging and receipt. Preserve the initial metadata snapshot through interval and redirect retries. Limit native incoming MIME relaxation to the explicitly selected recording profile. Pion SDP remains the sole full description implementation, including explicit zero-media documents. Existing secure session controls own transport and certificate validation.
4. The recording sender writes application/rs-metadata+xml and a recording-session disposition. Combine SDP and XML as multipart/mixed. Counted discovery accepts both part orders and is independent of disposition. Legacy type reception is explicit. Callers parse and retain XML according to their own policy.
5. Provide recording SDP checks for media-level labels, the SRS answer's direction and section order, and direction and port-zero changes. Preserve application SDP and labels across serialization. A label in an offer creates no answer echo obligation. [RFC 4574 §§4–5](https://www.rfc-editor.org/rfc/rfc4574.html#section-4)
6. ADR 0003 places activation at the endpoint, actual INVITE writes and status at the native transaction, and TLS outcomes at the existing transport owner. Standalone role, SDP and XML inspection has no logging side effect. Verify native context correlation and absence of recording identity, metadata and SDP in diagnostics.

## Risks / Trade-offs

Recording MIME compatibility is an explicit receive choice. Reuse existing multipart and SDP bounds and keep consent and downgrade policy visible to the caller.
