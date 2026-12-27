## Context

Change 21 establishes independent authenticated TLS streams with a TCP registration. The [secure-sockets handoff](../../../../handoff/openspec/specs/secure-sockets/spec.md#L260) defines application data, callback identity, remainder, peer termination and closure. The Go profile uses [owned reservations](../../../../docs/adr/0002-poll-and-lifetime.md) and counted results.

## Goals / Non-Goals

- Transfer application bytes independently of TLS record boundaries.
- Keep one I/O lane per direction, explicit result timing and lifetime through completion.
- Preserve independent accepted streams, terminal read semantics and forced shutdown.
- Support an explicit orderly TLS close. Leave SIP message framing, selection and reuse to 29.

## Decisions

### Stream admission and plaintext operations

Attach the existing internal `Active` owner to each TLS stream. For dial, attach it to the keyless connector before establishment and preserve it on promotion. For accept, attach it to the separately registered TCP stream before publication. Keep the listener's own raw accept gate. Reuse active read/write reservations, configured callback policy, serialization in whole-data mode and shutdown ordering. Only the authenticated TLS connection performs application data reads and writes.

`(*TLSStream).StartRead(ctx context.Context, storage []byte, capacity int, receive TLSReceive) (<-chan struct{}, error)` activates one read with `TLSReceive func(*TLSStream, []byte, error) (remainder int, again bool)`. A positive capacity selects the usable length. The I/O service charges it before allocation for nil storage. Supplied storage must have at least that length. Keep supplied storage exclusively until the returned channel closes. Offer bytes borrowed for the callback, accept a suffix moved to the beginning, and stop on false or invalid remainder. Report actual bytes before a simultaneous error. On peer EOF or other terminal result the callback receives nil data. Closing before callback claim suppresses its delivery.

`(*TLSStream).Send(ctx context.Context, op *Operation, mode IOMode, payload []byte, done TLSSendCompletion) (IOResult, bool, error)` uses `TLSSendCompletion func(*TLSStream, *Operation, IOResult)`. Admission errors return directly. An admitted inline send returns its count and error in the result. An admitted asynchronous send keeps the operation and full requested byte span charged through its callback. The result uses the actual plaintext count even if an error follows a prefix. Whole mode writes the full payload or reports failure. Partial mode exposes the single backend write result. A backend TLS write error makes later sends unsafe. Retire the raw registration and preserve the original error along with the retirement outcome. Cancellation before a write begins releases the operation without corrupting the stream.

### Shutdown ownership

`Close()` stops admission, forces retirement, and suppresses reads that have not claimed a callback. It waits for pending asynchronous send delivery if no application callback is running at the close claim. Active callbacks can request close without waiting for themselves. `Done()` closes once admitted work retires. Service retirement remains forced.

`CloseGracefully(ctx context.Context) error` uses an exclusive write-lane admission and stops further application I/O when admitted. It requires no concurrent admitted write or pending send callback. It sends a TLS `close_notify` through the Go backend, then retires the stream. If the context expires during alert emission, raw retirement interrupts the backend. A rejected orderly-close admission leaves the stream open and the force-close operation available. A concurrent forced close can terminate the orderly attempt.

For TLS 1.2, observe TCP EOF beneath the standard TLS backend. When the TLS backend returns a closure alert before underlying EOF, record it at the read boundary and bar new sends. Reply with `close_notify` on an idle write lane using a bounded stream-owned deadline. Forced retirement interrupts an outstanding backend write if it prevents a valid alert. Once observed, the reply survives cancellation of that read operation. The read claim still delivers any bytes in the last successful data callback. Send the reply even when the data callback stops the chain, and deliver terminal EOF only if the chain continued and obtained the callback claim. TLS 1.3 permits each direction to close independently. Verify alerts through a standard Go TLS peer and a transport EOF observer. [RFC 5246 §7.2.1](https://www.rfc-editor.org/rfc/rfc5246.html#section-7.2.1), [RFC 9846 §6.1](https://www.rfc-editor.org/rfc/rfc9846.html#section-6.1).

## Risks / Trade-offs

- A timed-out Go TLS write makes its record state unusable. Retire it while retaining local plaintext progress for the owner.
- A callback that already claimed delivery may finish during retirement. A non-racing force close delivers a pending send completion before returning.
- An orderly close reports its local alert write outcome. It does not wait for a peer alert or infer that the peer processed application bytes.
