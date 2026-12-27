# Design

## Context

Implement [SIP non-INVITE transaction requirements 1–11](../../../handoff/openspec/specs/sip-non-invite-transactions/spec.md#L9). Use [RFC 3261 §8.2.2.2](https://www.rfc-editor.org/rfc/rfc3261.html#section-8.2.2.2), [§17.1.3](https://www.rfc-editor.org/rfc/rfc3261.html#section-17.1.3), [§17.2.3](https://www.rfc-editor.org/rfc/rfc3261.html#section-17.2.3) and [RFC 6026 §§8.9–8.10](https://www.rfc-editor.org/rfc/rfc6026.html#section-8.9). Apply the approved [Go ownership adaptation](../../../docs/go-requirements.md#narrow-manual-lifetime-management) to handoff 7–8. Keep receipt observation in the existing endpoint traversal.

## Goals / Non-Goals

- Publish ordinary transaction identities before transport submission and handle all registry admission, matching and retirement locally.
- Keep transaction states and lifetimes readable through retained handles.
- Leave initial client sending, response state machines and transaction retransmission to 34. INVITE and ACK matching follows the INVITE transaction roadmap.

## Decisions

### Activation and identity

`Config.EnableTransactions` installs the internal transaction receive module at priority zero during endpoint construction. This endpoint-owned stage uses a module slot and is retired by endpoint close. Lower priorities can observe traffic earlier. A bare endpoint retains its existing dispatch behavior. The registry starts empty and lives until endpoint close. `EndpointLimits.Transactions` defaults to 1,024 registered transactions and `EndpointLimits.TransactionBytes` defaults to 2 MiB of indexed text. Reserve limits and reject duplicate keys before applying client message edits. Enabled reference diagnostics include transaction references.

`TransactionRole` has `TransactionClient` and `TransactionServer`. `TransactionKey` is an opaque comparable value. `ReceiveContext.TransactionKey(role TransactionRole, method sip.Method) (TransactionKey, error)` makes an owned key from its top Via and the supplied role and method. Wire matching derives the method from the CSeq for responses and validated Request-Line and CSeq for requests. Client keys use the branch token and case-sensitive method. Server keys add the sent-by host and port and require the literal magic-cookie prefix on the original branch. Fold branch tokens and hostnames for comparison while retaining the original branch spelling in the message and snapshot. Numeric addresses use typed normalization. Use the Via protocol's default port when omitted. This change covers the ordinary modern matching profile.

`Endpoint.NewClientTransaction(out *SendContext, owner TransactionHandler) (*Transaction, error)` accepts an ordinary prepared request. It stages a top Via branch when one is absent and preserves a supplied branch. The caller retains the prepared send reference. The transaction keeps its owned identity and will use a separate send admission later. A staged Via without a sent-by is inspectable and becomes serializable after the sending transport fills it. `Endpoint.NewServerTransaction(in *ReceiveContext, owner TransactionHandler) (*Transaction, error)` registers an ordinary received request without keeping the whole receive frame. Both constructors return one owned handle in Null without invoking the owner.

### Matching and scoped access

`Endpoint.FindTransaction(key TransactionKey) *Transaction` returns an owned live match or nil. `Endpoint.WithTransaction(key TransactionKey, use func(*Transaction)) bool` calls use within a protected borrow. Both acquire a private resource hold while endpoint membership is guarded. `Transaction.Retain() *Transaction` obtains a separately releasable handle and `Release()` drops its reference. `Transaction.Info() TransactionInfo` returns independent state and identity metadata including `Key`, `Role`, `State`, `Method`, `CSeq`, `Branch` and `StatusCode`. States in this slice are `TransactionNull`, `TransactionTrying`, `TransactionTerminated` and `TransactionDestroyed`.

`Endpoint.FindMergedRequest(in *ReceiveContext) *Transaction` uses an owned secondary index of the ASCII-folded From tag, byte-sensitive Call-ID and method, and numeric CSeq. With absent To tag and no ordinary exact match, it acquires a related server transaction under the endpoint guard. Keep ties in registration order. A tagged request, matching retransmission and unrelated identity return nil. Scope merge selection to active entries. The query has no wire effects.

`TransactionHandler` is `func(*Transaction, TransactionEvent)`. The event contains `Kind TransactionEventKind`, `Previous, State TransactionState`, `StatusCode int` and optional `Receive *ReceiveContext`. The trigger kinds are `TransactionReceive`, `TransactionLocalTermination`, `TransactionTimerTermination` and `TransactionEndpointShutdown`. `Transaction.FeedRequest(in *ReceiveContext) error` validates an ordinary matching server request. An initial feed enters Trying and calls the owner before returning. The wire stage delivers matched inputs to the transaction's owner and advances a matched server request from Null when it is first fed. Other matches leave the state to the next roadmap change. `ReceiveContext.Transaction() *Transaction` borrows the associated transaction during the owner callback. Readable state remains available to preexisting retained handles when lookup ends. The match stage passes unmatched requests and consumes unmatched responses. A bare endpoint has no such stage.

### Retirement and synchronization

`Transaction.Terminate(status int) error` commits local termination, removes lookup eligibility, calls the owner for Terminated and Destroyed in order and releases endpoint ownership. A retained handle observes Destroyed after the call. `Transaction.TerminateAfter(delay time.Duration, status int) error` uses the endpoint timer scheduler with a resource hold and a positive delay. At most one delayed retirement is pending per transaction. Cancel its timer on earlier direct termination. Use zero status for endpoint shutdown. Local retirement sends no protocol message.

Protect indexes and transition claims with the endpoint mutex. Establish the transaction's event lane before releasing the guard. Owner callbacks run outside locks. Use the lane to keep callbacks ordered per transaction and let independent transactions progress concurrently. A due timer records a pending retirement on a busy lane and releases the shared worker immediately. The current lane claims that retirement before admitting another waiting transition. An owner may inspect, retain or arrange delayed retirement during the callback. Synchronous state transition methods on the same transaction require the callback to return first. A synchronous redispatch of a cloned matching receive must resume after the transaction stage. Close joins in-progress timer, receive and owner operations and retires all remaining records before module teardown. The endpoint owns the reference counter. Exercise finalization after all registered, timer, scoped and retained holds are gone.

## Risks / Trade-offs

- Explicit receive redispatch can resume after the transaction stage using the existing module traversal options. Keep application observers before that stage when they need unmatched responses.
- Per-transaction callback serialization preserves event order. Independent callback execution and matching remain concurrent under separate claims.
