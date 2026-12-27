## Context

Roadmap 03 covers `handoff/openspec/specs/runtime-lifecycle/spec.md` requirements 1–8 and 11–15. The Go adaptations replace host startup and thread registration with per-owner services and standard errors. ADRs 0001 and 0002 specify reference tracking and service termination. Endpoint wiring, the diagnostics sink and published frame ownership are tested with their consumers.

## Goals / Non-Goals

- Establish private lifecycle primitives in the owning root `sipforge` package for the timer scheduler and endpoint services.
- Preserve synchronous per-registration service cleanup and exactly-once final resource cleanup.
- Keep diagnostic metadata separate from payloads and shared state.

## Decisions

### Services and errors

A zero-value `cleanupStack` belongs to one construction or teardown path. Its owner serializes use. `add(fn func() error) bool` accepts a non-nil callback before closure. `close() error` detaches the callback list, runs it in reverse order, joins teardown errors with `errors.Join` and returns the recorded result on subsequent calls. Closures may capture the resources they own. `rollback(cause error) error` calls the same close path and joins the construction error with any cleanup errors. Callbacks run synchronously. As with endpoint close, the owner invokes close outside callbacks.

Use ordinary Go errors with `%w` and standard error inspection. Test the returned error after teardown using a failing operation and a wrapped cause. The package uses no process-wide status table, encoded errno, host participation or terminated buffer formatter.

### Shared resources and guards

`sharedResource` is zero-value ready and initialized before concurrent use. Optional fields `diagnostics *referenceDiagnostics`, `kind string` and `generation uint64` supply stable resource metadata. Initialize these fields before publishing the resource. Kind and ownership strings are internal classifications and carry no application data.

- `retain(owner string) (resourceRef, bool)` acquires one independent reference while the resource is live. A new resource has zero references. Releasing the last reference retires it permanently.
- `addCleanup(fn func()) (uint64, bool)` registers a non-nil callback while the resource is live. `removeCleanup(id uint64) bool` withdraws a registration by identifier, including when a callback value was registered more than once. Registration identifiers begin above zero. Store only active callbacks. Retirement claims the list under the reference lock and runs it outside the lock. A removal racing with retirement either removes before the claim or reports failure. The last release returns after all claimed callbacks.
- `acquire(owner string) (resourceRef, bool)` retains first and obtains a separate exclusive guard. Waiters pin the resource. Guard release unlocks before dropping its reference. The reference-count lock never spans guard waits or callbacks. Complete guarded access before release.
- `resourceRef.release() bool` returns true only for the release that synchronously finalizes. Each handle is valid for one release. Handle acquisition and release can cross goroutines with synchronization. Copying a handle does not add ownership.
- `resourceRef.transfer(owner string) resourceRef` moves the obligation without changing the resource count. It applies to ordinary references. In tracking mode it atomically consumes the submitted handle and returns a fresh tracked owner state. Guarded references stay local to the operation that obtained the guard.

### Reference diagnostics

- `newReferenceDiagnostics(limit, depth int) *referenceDiagnostics` creates a bounded registry. A nil registry disables tracking. Zero record capacity still tracks per-handle ownership and counts omitted entries. Depth caps stack frames collected with `runtime.Callers`.
- Every acquisition allocates a unique tracked ownership state when tracking is enabled. Releasing or transferring claims the state atomically before decrement, unlock or transfer. Acquisitions whose records are omitted still have that state. Double release and release after transfer panic in tracking mode even during contention or with another live reference. Disabled mode has no per-handle tracking entry or stack capture.
- `snapshot() referenceReport` returns independent metadata with `records []referenceRecord` and `omitted int`. Each record has `id uint64`, `kind string`, `generation uint64`, `owner string` and `stack []uintptr`. The report is incomplete when omitted exceeds zero. Active entries leave the registry on release. Transfer updates the owner in the existing record and consumes the original handle, preserving the acquisition ID and stack. Omitted records stay omitted across transfer. The registry does not hold a resource pointer, message or user callback.

## Handoff dispositions

| Source | Accepted Go behavior |
| --- | --- |
| 1–2, 5–6 | Omit startup balance, thread identity, and worker registration. Check owner isolation, partial rollback, and independent ordinary goroutines. Endpoint-level repetition remains in 23. |
| 3–4 | Check synchronous reverse cleanup per registration, fresh instances and harmless repeated close. |
| 7–8 | Omit startup-dependent and bounded terminated status formatters. Check stable wrapping and cause inspection after cleanup. |
| 11–15 | Preserve reference counts internally, synchronous finalization, handler removal and guarded access using ordinary goroutines. Verify opt-in diagnostics independently of report saturation. |

## Risks / Trade-offs

- A resource that has never been retained is still live. The resource creator keeps it private until it first creates an owned reference.
- Optional diagnosis adds ownership state even if the bounded report omits a specific handle. Measure both modes and keep that cost out of ordinary handles.
