# Design

## Context

The [baseline](../2027-01-02-add-performance-load-harness/evidence.md#supplemental-focused-probes) identifies the per-registration write lane as the immediate rejection source. Both structured and raw endpoint sends use `Registration.WriteUDPPrepared`. The current `withIODeadline` owns the UDP socket write deadline for the duration of a syscall, including cancellation cleanup. Keep that exclusivity.

Relevant handoff requirements are [network-io](../../../../handoff/openspec/specs/network-io/spec.md) 4, 10–16, 19–20 and [sip-transports](../../../../handoff/openspec/specs/sip-transports/spec.md) UDP transmission and pause/restart. Preserve [ADR 0001](../../../../docs/adr/0001-shared-buffers.md), [ADR 0002](../../../../docs/adr/0002-poll-and-lifetime.md) and [ADR 0003](../../../../docs/adr/0003-structured-logging.md).

## Goals / Non-Goals

Remove transient lane refusal for independent endpoint UDP submissions when true budgets permit. Keep actual socket writes and deadline changes serialized. No public API, new queue configuration, protocol timing, stream changes or new dependency.

## Decisions

Admit prepared UDP work against the existing socket operation and byte limits before waiting. Use registration-local bounded FIFO waiters or an equivalent no-starvation mechanism under the service lock. A waiter holds its charged occurrence and waits without holding a lock needed by endpoint commits. Genuine quota exhaustion rejects immediately. Once the write slot is granted, invoke the existing commit outside the service lock, retaining its checks for current transport generation and ownership. Only a successful commit transfers the send reference.

A waiting context cancellation, UDP quiesce or registration retirement wakes waiters and prevents their commit. Release exactly one operation and byte charge per admission on every path. Preserve the existing active write cancellation mechanism and join admitted work at quiesce and shutdown. Ensure deadline reset completes before another write owns the slot. Keep generic internal socket lanes and active socket send semantics unchanged. Waiting applies to a lane occupied by another prepared send. An ordinary asynchronous write may need the submitting callback to return before releasing the lane, so a prepared submission encountering a generic owner keeps the existing immediate capacity refusal.

Use a direct uncontended fast path. Existing endpoint diagnostics classify quota failures and cancellation without sensitive wire data. No per-wait logging or new telemetry dependency. Verify both local capacity errors and preserved inline completion semantics.

## Risks / Trade-offs

- Waiting is synchronous for inline sends. Cancellation and retirement must wake blocked writers, and calls must never wait while owning endpoint admission locks.
- Bounded queue charges should limit contention and memory. Do not create a goroutine per queued write beyond the caller's existing execution.
- A prepared commit may race close or pause. Existing endpoint generation checks and socket cancellation must preserve ownership and counted completion.
