## Context

The subscriber, package registry and native non-INVITE transactions are available. Notifier usage adds response decisions, application-supplied content and expiry on a supplied dialog. Positive refresh confirmation must wait for the successful SUBSCRIBE response even when staged inside the refresh callback.

## Goals / Non-Goals

Implement the mapped SIP event notifier behavior. Keep package content and authorization with application callbacks. A conforming notifier supplies a GRUU obtained independently. A registrar, GRUU issuance and presence document formats are outside this change.

## Decisions

- An application receives the initial SUBSCRIBE, registers its native server transaction, and supplies a subscription dialog. An untagged request can use an early native notifier branch before a final response is written. Existing legacy dialogs may be shared or refused with 403.
- The notifier preserves the selected Event identity and clamps grants to the package and request. The application can return response metadata and prepare an independently owned NOTIFY. Send acceptance transfers a draft reference. The native write applies its state before the peer final. Expected mandatory fields are verified after outbound hooks.
- Positive initial acceptance leaves notification state unchanged. The application can submit a separate confirmation promptly or send an early NOTIFY. Initial expiry zero invokes the timeout policy after the successful response.
- Capture the refresh proposal and at most one staged notification. A written successful final commits the new deadline, then releases the staged NOTIFY. A rejected or unwritten response preserves the positive grant. Zero refresh exposes local timeout termination to the callback and forces a success response with zero and allowed metadata.
- Each usage owns its timer, native dialog usage and staged sends. Module keys and Go pointers preserve inspection independently of native dialog or transaction ownership. Retiring a notifier leaves separate users of that dialog intact. A terminal NOTIFY keeps its native transaction callbacks through completion.
- A written native response commits its dialog and transaction state before notifier completion and ordinary application transaction callbacks. When an expiry becomes due during a refresh, successful renewal replaces it and a failed refresh releases it once. A required confirmation or timeout notification can replace an older pending send. Routing or writing failure on a required terminal send retires the expired usage.

## Risks / Trade-offs

- Native transaction admission and actual writes are separate events. The server and client write callbacks retain ownership across pending I/O and avoid invoking application callbacks under locks.
- Avoid storing media content globally. NOTIFY content follows the corresponding Accept and the registered package default when the field is absent. A rejected refresh discards its temporary media policy.
- Timeouts and outgoing notification feedback may race. The selected state and retirement are each applied once, with bounded staged work.
