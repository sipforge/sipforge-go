## Context

A non-INVITE server response may resolve a Via maddr hostname while owning its transaction lane. A cache hit or resolver admission refusal may invoke the configured resolver's own sink synchronously. Endpoint lane diagnostics already defer through native lane release, while externally supplied DNS historically had its own boundary.

## Decisions

1. Attach a bounded diagnostic batch to the native server response's configured hostname path. The outermost active lane that owns synchronous response processing releases the batch outside endpoint locks after relinquishing protocol ownership. A queued child uses its own lane, while an immediately run child shares the active outer batch. The batch freezes neutral trace, severity, stable messages and typed fields. It starts no worker and stores no caller context, packet, address or raw error.
2. Forward the batch through the owned location and service contexts. Scope its diagnostic admission to the endpoint's neutral trace snapshot. Avoid calling the resolver backend for trace extraction on the protected path. Synchronous resolver cache, capacity and aggregate completion records use the batch. Events after lane release can emit directly. SIP fallback events share the same batch.
3. Preserve inline cached results, normal send outcomes, existing cancellation and bounded pending work. Standalone resolver use and location provider precedence retain their existing contract. Closing a resolver still disables its sink, including records that were staged by another owner.
4. Verify an actual local UDP server transaction responding through Via maddr using cached positive A and negative AAAA. Hold the DNS sink on its cache diagnostic and require independent transaction termination before allowing the sink to return. Verify that cached routing still delivers the response and preserves the admission trace. Exercise the synchronous CANCEL 200 and INVITE 487 sequence with the latter using cached Via maddr and preserve normal native admission order.

## Risks / Trade-offs

The batch preserves diagnostic payloads only within a fixed bound. Excess detailed records may be omitted under load without affecting query, send or termination results.
