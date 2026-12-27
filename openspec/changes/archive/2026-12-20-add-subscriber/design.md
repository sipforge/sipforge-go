## Context

The event service owns logical subscriptions. The endpoint already handles non-INVITE matching, retransmission, response writes, transport selection and bounded timers. A SUBSCRIBE response and its first NOTIFY can reach independent native transactions in either order.

## Goals / Non-Goals

Implement the subscriber lifecycle from handoff 11–28 and 45–46. Preserve the existing package registry and immutable handoff. Notifier usage, package extensions and media-specific interpretation follow separately.

## Decisions

- A prepared request belongs to its dialog. SendSubscribe transfers one reference on acceptance and offers optional Digest continuation with the same logical identity. Provisional, final and local failures remain available through native transaction callbacks.
- Keep the original untagged dialog as the subscription basis. A matching accepted nonterminal NOTIFY establishes a branch from its Contact and Record-Route. Existing dialog usages retain their routes. Each exact tag and Event identity has independent state and bounds.
- Dispatch valid NOTIFY through a native server transaction. Provide the application with an owned read-only request and prior state. Apply the reported state after the selected successful final is written. Responses can use package bodies only if the request accepts that media type.
- Track the original Timer N branch cutoff separately from per-request confirmation and local final/replacement waits. Keep the granted renewal interval independent of the effective deadline. Use endpoint timer ownership and release branch usages independently of other dialog users.
- Accept peer 202 for interoperability. Prevent local 202 on subscription transactions. CANCEL uses an independent response and leaves the original transaction intact.

## Risks / Trade-offs

- Multiple branches are enabled by package policy. Bound the service index and number of tracked branch identities, including terminal identities during the original window.
- Route discovery can complete asynchronously. Native write evidence starts Timer N, while admitted requests expose SENT and ordinary transaction events.
- Application callbacks run without the subscription mutex. A native final and an incoming notification on another transaction can settle in either order.
