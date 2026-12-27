# Design

## Context

The endpoint owns SIP modules and capabilities. The SIP codec owns standard header fields. The event package coordinates registry lookup, initial admission and prepared subscription requests. Later changes own transaction-driven subscription state and notifier generation.

## Decisions

### Header model

Expose EventValue and SubscriptionStateValue from typed SIP headers with owned byte slices and HeaderParameter extensions. Event-type uses dot-separated nonempty token components. Keep the Event token and ID spelling, with a nil ID indicating omission. Expiry and retry delay use uint32 with explicit presence flags. Allow-Events uses a list of event names and compact u. A missing notifier list omits the field. Registry lookup uses ASCII case folding. On-wire subscription identity uses exact token and ID comparison. [RFC 6665 §§4.4.4, 8.2 and 8.4](https://www.rfc-editor.org/rfc/rfc6665.html#section-8.2)

### Package registration and initial admission

A service belongs to one endpoint. Register an owned Package value and expose ordered owned snapshots. Only packages configured for notifier use appear in Allow-Events. The endpoint Accept capability includes distinct configured media. Complete endpoint capability publication before inserting the package, so capacity or validation failures preserve the registry.

The receive module offers initial SUBSCRIBE to the application first. VerifySubscribe exposes package identity and optionally an owned unsent rejection. If custom handling declines, default verification selects 489 for a missing or unsupported Event and 400 for malformed or duplicate Event. With endpoint transactions enabled, the default refusal uses the ordinary non-INVITE server transaction for replay and establishes no notifier usage. Supported unhandled requests and those that require a disabled transaction stage can continue through endpoint modules. [RFC 6665 §§4.2 and 8.3.2](https://www.rfc-editor.org/rfc/rfc6665.html#section-4.2)

### Subscriber preparation

NewSubscriber takes a supplied dialog, typed Event and callback options. It admits the usage only while the service is live and holds its own dialog reference. A missing ID generates an opaque token that stays constant across drafts. On a new untagged client dialog, PrepareInitialSubscribe uses its existing parties, Contact, URI, Call-ID and local CSeq. Established dialog preparation uses the ordinary method facilities. PrepareSubscribe returns an editable owned draft and stores an explicitly supplied expiry only after preparation succeeds. Application headers may supplement the request. The core owns its identity, route, CSeq and required event fields.

Sending, branch selection by NOTIFY, GRUU sharing restrictions and notifier usage are handled by later changes. This change exposes the state and callbacks needed by those changes while preparation leaves the usage in Null.

## Risks / Trade-offs

- Application admission callbacks must return promptly and retain receive or transaction handles through the existing ownership APIs when needed.
- Package admission and wire identity need independent case rules to preserve the incoming subscription ID and exact event spelling.
- Existing endpoint capability limits bound package advertisement and registration media.
