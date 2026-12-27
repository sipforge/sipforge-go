## Context

The endpoint already supports independent ordinary requests, application modules, Allow, non-INVITE transactions and exact encoded request validation. Existing dialogs provide target, route and sequence handling. RFC 3994 bodies are available from the message package.

## Goals / Non-Goals

Exercise SIP MESSAGE through its normal entry points, including a core-only endpoint and an application-owned responder. Keep message delivery, sequencing, route knowledge, expiry and composition policy within the application.

## Decisions

1. Reuse NewRequest and SendStatefulRequest for independent MESSAGE and Dialog.PrepareRequest and SendRequest for in-dialog MESSAGE. Generic dialog request preparation normally supplies its Contact. Skip that default for MESSAGE, preserving dialog target, tags, routes and sequence. A tagged success to an independent MESSAGE creates no dialog.
2. Use registered endpoint modules and ordinary stateful response APIs. Applications choose 200, 202 or 415 with a concrete Accept list. Successful MESSAGE responses remain bodyless and omit Contact under the application contract. A new endpoint has no MESSAGE capability or built-in response. Replays during the final-response window reuse the native transaction.
3. Typed and opaque bodies use their normal counted wire representation. Verify plain text, CPIM, built composition and bodyless cases. Preserve Date and Expires as ordinary headers. Use the actual receive time with Expires when Date is absent. A 200 can signal final destination acceptance, 202 signals intermediary acceptance, and neither signals a read receipt.
4. Applications can serialize submissions with native completion events and measure actual request bytes in ValidateEncodedRequest. Exercise 1300, 1301 and a known 1501 MTU route, including the 200-byte margin. A known first hop alone is insufficient to raise the default bound. Application handling of 415 for composition suppresses later indications to that recipient.
5. The native final response and local timer outcome stay distinct. No ACK is generated for MESSAGE finals or expiry.

## Verification

Run controlled local SIP exchanges that observe independent 200/202/415, typed wire size limits, timeout and no ACK. Verify in-dialog target/route/tag and sequence, a no-Contact draft and wire envelope, core-only silence, non-INVITE response replay, application dates and received octets. Provide compiled application examples for expiration and selection of composition and size policy.
