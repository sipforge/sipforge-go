## Context

Implement roadmap 04, all timer-scheduling requirements and runtime-lifecycle 16–23. The approved automatic progress mapping and ADR 0002 replace host participation and caller polling with scheduler-managed delivery. The requirement for a cancellable interval ends at the delivery claim. Change 03 supplies the shared-resource hold.

## Goals / Non-Goals

- Keep due delivery, ordering, cancellation, rearming and shutdown bounded.
- Test internal automatic progress now and endpoint-facing scheduling in its owning changes.

## Decisions

### Internal API and admission

- `newTimerScheduler(limit, workers int) (*timerScheduler, error)` starts one deadline goroutine and a fixed number of workers. Positive limits bound the pending count and live callbacks independently.
- A zero-value `timerEntry` is inactive. `(*timerEntry).active() bool` reports pending ownership. Do not copy entries after use.
- `(*timerScheduler).schedule(entry *timerEntry, delay time.Duration, resource *sharedResource, callback func(*timerScheduler, *timerEntry)) bool` admits one occurrence for an inactive entry. Reject negative delay, nil entry or callback, closed scheduler, capacity exhaustion, retired resource and pending duplicates. Submit relative to a monotonic `time.Now()` within admission. A nil resource needs no hold. Check duplicate and capacity before retaining. A successful retain belongs to that occurrence alone.
- `cancel(entry *timerEntry) bool` removes only an occurrence pending on its owner. It clears entry state and the occurrence's pending slot, then releases the hold outside the scheduler and entry locks before returning true. A visible inactive or foreign occurrence returns false. Track in-flight successful cancellations for shutdown.
- `pending() int`, `earliest() (time.Time, bool)` and `remaining() (time.Duration, bool)` are synchronized snapshots. Pending count and earliest queries include due occurrences until claimed, including occurrences waiting for an earlier callback on the same entry. The remaining delay is zero for a due occurrence and its second result distinguishes an empty scheduler.
- `close()` stops admission, removes pending occurrences, releases their holds, wakes and joins the deadline goroutine and workers, and waits for in-flight cancellation cleanup. It is safe to call concurrently or repeatedly. Owners call close outside callbacks and finalizers running on that scheduler. No new claim may occur after close starts.

### Scheduling and ownership

- An entry lock protects its pending occurrence and running callback across scheduler instances. Acquire the scheduler lock before the entry lock whenever both are held. At claim, remove the occurrence from the pending heap, clear its pending ownership and set the running state under protection. Invoke the callback outside all scheduler and entry locks. The expired occurrence is inactive at claim. A concurrent new schedule creates a separate pending occurrence.
- For an entry already running, place its new occurrence in a second heap until the prior callback and its hold release finish. This permits rearm from a callback and preserves earliest/minimum queries. It also avoids letting that rearm obstruct unrelated due work. When a callback finishes, clear its running state under the entry lock. If a pending rearm exists, notify its owner outside the entry lock and revalidate the occurrence before moving it to the dispatchable heap. This applies when the new owner differs from the original scheduler.
- Use `container/heap` with tracked indices for prompt cancellation and ordering by deadline, then admission sequence. The deadline goroutine uses one reusable `time.Timer` and a coalesced wake signal when pending dispatchable deadlines change. It only makes work eligible or wakes workers. Workers claim at most one currently due occurrence per lock acquisition, recheck time under lock and dispatch without recursively invoking callbacks. A single worker exposes deadline priority in tests. With multiple workers, different entries can complete in a different order.
- Release the original hold after the callback returns and before enabling a same-entry rearm. There is one release on successful cancellation, delivery or close. Claim and cancellation serialize at the scheduler, so only one path owns the release.

### Verification and source dispositions

| Source | Accepted Go behavior |
| --- | --- |
| timer-scheduling 1–3, 5, 7, 9–10 | Preserve initial pending state, relative deadlines, duplicate rejection, no early delivery and owner cancellation. |
| timer-scheduling 4, 6, 8, 11 | Replace polling with automatic one-shot delivery, including zero delay. Pending remains cancellable until claim. Verify inactivity at entry, independent rearm and callback completion using barriers. |
| timer-scheduling 12–16 | Omit processing counts and public polling limits. Verify finite workers and queue size, earlier deadlines selected first and eventual progress when earlier callbacks rearm. |
| timer-scheduling 17–18 | Return deadline or remaining delay and explicit presence without polling. |
| runtime-lifecycle 16–23 | Preserve occurrence-specific holds before claim, during callbacks and through finalization. Use ordinary goroutines and callback barriers. Replace external lock injection with internal synchronization and verify idle shutdown and independence of the caller's unrelated resources. |

Use `testing/synctest` to assert time and quiescence. Saturate workers to control the interval between a deadline and claim without a production dispatch hook. Benchmark schedule/cancel under a fixed capacity and record pending counts and worker shutdown. Public endpoint lifecycle, scheduling budgets and dispatch experiments belong to subsequent changes.

## Risks / Trade-offs

- Each admitted timer has one occurrence allocation and lifecycle. The two heaps keep a pending rearm visible to queries without forcing other entries to wait on that callback.
- Synchronous shutdown waits for claimed callbacks and cancellation finalizers. A caller that holds a barrier must release it before waiting for shutdown.
