## Context

The event framework owns SUBSCRIBE and NOTIFY transactions, dialog matching, timers and acceptance ordering. Presence owns the complete document, format selection and application-visible status. This change maps handoff sip-presence requirements 1–22.

## Decisions

- Register the package with 3600 seconds by default or 600 seconds when compatibility is selected. Keep the generic dialog creation and SIP response paths. A presence notifier maps missing or invalid Event to 400, an unsupported token to 489 and a positive offer with no representation to 406. The caller owns the initial response.
- Use native Accept parsing and specificity with stable offer order. Allow wildcard matches for PIDF and require concrete XPIDF. Track the selected representation as part of the native received offer and publish it when a positive refresh's acceptance is written. For accepted zero expiry, no selection yields a bodyless terminal reply. Generic event hooks select formats and build package content outside shared locks. The configured content provider also handles default confirmation and expiry.
- Keep caller-installed renewal, refresh and timeout callbacks in control of their corresponding submissions. A refresh callback can stage a confirmation on the native lane before returning and owns the required confirmation when it takes over. The default path remains native and ordered. Subscriber-wide extra headers are copied and used on ordinary and automatic SUBSCRIBE. For presence, a shorter grant changes the lease deadline while the stored positive request interval supplies subsequent renewals.
- Present valid full content through a callback-scoped subscriber view and owned snapshot. Store the immutable package value in the admitted native branch at the successful write boundary before publishing its resulting state callback. The ordinary subscriber always reads the committed branch value. Failed responses and stale native outcomes leave committed content unchanged. Bodyless acceptance retains the last full document and returns a typed projection without tuple handles. The opt-in successful unusable-content policy exposes the request to application handling without replacing presence.
- A notifier copies its status and keeps each retained positional tuple ID. Its local dialog identity is the presentity URI. Prepare explicit nonterminal NOTIFY only with status. Current and terminal preparation permit empty status. Use existing PUBLISH document builders and the generic bounded multipart reader.

## Verification

Use independent SIP loopback peers for weighted Accept, rejected and accepted refreshes, expiry, preferred multipart content, snapshot ownership and acceptance ordering. Follow RFC 3856 sections 6.1–6.10 and RFC 6665 sections 4.1–4.2.
