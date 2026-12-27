package lifetime

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCleanupStackOwnerIsolation(t *testing.T) {
	var first, second CleanupStack
	var firstCalls, secondCalls []string
	cleanupA := func() error { firstCalls = append(firstCalls, "A"); return nil }
	cleanupB := func() error { firstCalls = append(firstCalls, "B"); return nil }
	cleanupC := func() error { firstCalls = append(firstCalls, "C"); return nil }
	if first.Add(nil) || !first.Add(cleanupA) || !first.Add(cleanupB) || !first.Add(cleanupC) ||
		!first.Add(cleanupA) || !first.Add(cleanupC) {
		t.Fatal("first owner did not register the expected cleanups")
	}
	if !second.Add(func() error { secondCalls = append(secondCalls, "independent"); return nil }) {
		t.Fatal("second owner did not register cleanup")
	}

	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	wantFirst := []string{"C", "A", "C", "B", "A"}
	if !slices.Equal(firstCalls, wantFirst) || len(secondCalls) != 0 {
		t.Fatalf("first close ran %v and %v, want %v and no second callbacks", firstCalls, secondCalls, wantFirst)
	}
	if first.Add(cleanupA) {
		t.Fatal("closed owner accepted another registration")
	}
	if err := first.Close(); err != nil || !slices.Equal(firstCalls, wantFirst) {
		t.Fatalf("repeated close returned %v, calls %v", err, firstCalls)
	}
	if err := second.Close(); err != nil || !slices.Equal(secondCalls, []string{"independent"}) {
		t.Fatalf("independent owner close returned %v, calls %v", err, secondCalls)
	}

	var fresh CleanupStack
	if !fresh.Add(func() error { firstCalls = append(firstCalls, "fresh"); return nil }) {
		t.Fatal("fresh owner did not register cleanup")
	}
	if err := fresh.Close(); err != nil || !slices.Equal(firstCalls, append(wantFirst, "fresh")) {
		t.Fatalf("fresh owner close returned %v, calls %v", err, firstCalls)
	}
}

func TestCleanupStackRollback(t *testing.T) {
	var stack CleanupStack
	var order []string
	if !stack.Add(func() error {
		order = append(order, "first")
		return nil
	}) || !stack.Add(func() error {
		order = append(order, "second")
		return fmt.Errorf("close stream: %w", io.ErrClosedPipe)
	}) {
		t.Fatal("partial construction did not register cleanup")
	}

	setupErr := fmt.Errorf("set up listener: %w", io.ErrUnexpectedEOF)
	err := stack.Rollback(setupErr)
	if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, io.ErrClosedPipe) ||
		!strings.Contains(err.Error(), "set up listener") || !strings.Contains(err.Error(), "close stream") {
		t.Fatalf("rollback error %v lacks the wrapped setup or cleanup failure", err)
	}
	closeErr := stack.Close()
	if !errors.Is(closeErr, io.ErrClosedPipe) || errors.Is(closeErr, io.ErrUnexpectedEOF) {
		t.Fatalf("repeated close = %v, want cleanup failure", closeErr)
	}
	if !slices.Equal(order, []string{"second", "first"}) {
		t.Fatalf("cleanup order = %v, want [second first]", order)
	}
}

func TestSharedResourceRetainAndCleanup(t *testing.T) {
	var resource Resource
	if (Ref{}).Valid() || resource.Retired() {
		t.Fatal("a zero reference is empty and a fresh resource is live")
	}
	var calls []string
	callback := func() { calls = append(calls, "repeated") }
	dropped, ok := resource.AddCleanup(callback)
	if !ok || dropped == 0 {
		t.Fatal("first cleanup registration failed")
	}
	kept, ok := resource.AddCleanup(callback)
	if !ok || kept == 0 || kept == dropped {
		t.Fatal("second registration did not receive an independent identifier")
	}
	if _, ok := resource.AddCleanup(func() { calls = append(calls, "other") }); !ok {
		t.Fatal("third cleanup registration failed")
	}
	if _, ok := resource.AddCleanup(nil); ok {
		t.Fatal("nil cleanup registration succeeded")
	}
	if !resource.RemoveCleanup(dropped) || resource.RemoveCleanup(dropped) {
		t.Fatal("registration could not be removed exactly once")
	}

	assertLifetimeRefs(t, &resource, 0)
	first := requireLifetimeRef(t, &resource, "first")
	assertLifetimeRefs(t, &resource, 1)
	second := requireLifetimeRef(t, &resource, "second")
	if !first.Valid() || !second.Valid() {
		t.Fatal("retained references must be present")
	}
	assertLifetimeRefs(t, &resource, 2)
	if first.Release() || resource.Retired() || len(calls) != 0 {
		t.Fatalf("release of nonfinal reference ran %v", calls)
	}
	if !second.Release() {
		t.Fatal("last reference did not finalize")
	}
	if !resource.Retired() {
		t.Fatal("final release left the resource live")
	}
	slices.Sort(calls)
	if !slices.Equal(calls, []string{"other", "repeated"}) {
		t.Fatalf("final cleanup = %v, want exactly one remaining registration per callback", calls)
	}
	if _, ok := resource.Retain("too late"); ok {
		t.Fatal("retired resource accepted a new reference")
	}
	if _, ok := resource.AddCleanup(callback); ok || resource.RemoveCleanup(kept) {
		t.Fatal("retired resource accepted a cleanup edit")
	}
}

func TestSharedResourceConcurrentFinalRelease(t *testing.T) {
	for range 32 {
		var resource Resource
		var calls atomic.Int32
		if _, ok := resource.AddCleanup(func() { calls.Add(1) }); !ok {
			t.Fatal("failed to register cleanup")
		}
		first := requireLifetimeRef(t, &resource, "first")
		second := requireLifetimeRef(t, &resource, "second")
		barrier := make(chan struct{})
		out := make(chan bool, 2)
		for _, ref := range []Ref{first, second} {
			go func() {
				<-barrier
				out <- ref.Release()
			}()
		}
		close(barrier)
		a := receiveLifetimeEvent(t, out)
		b := receiveLifetimeEvent(t, out)
		if a == b || calls.Load() != 1 {
			t.Fatalf("concurrent final results = (%t, %t), cleanup calls = %d", a, b, calls.Load())
		}
	}
}

func TestSharedResourceRemoveCleanupRacesRetirement(t *testing.T) {
	for range 32 {
		var resource Resource
		var removedCalls, keptCalls atomic.Int32
		last := requireLifetimeRef(t, &resource, "last")
		id, ok := resource.AddCleanup(func() { removedCalls.Add(1) })
		if !ok {
			t.Fatal("failed to register removable handler")
		}
		if _, ok := resource.AddCleanup(func() { keptCalls.Add(1) }); !ok {
			t.Fatal("failed to register fixed handler")
		}
		barrier := make(chan struct{})
		removeResult, releaseResult := make(chan bool, 1), make(chan bool, 1)
		go func() {
			<-barrier
			removeResult <- resource.RemoveCleanup(id)
		}()
		go func() {
			<-barrier
			releaseResult <- last.Release()
		}()
		close(barrier)

		removed, finalized := receiveLifetimeEvent(t, removeResult), receiveLifetimeEvent(t, releaseResult)
		var wantRemovedCalls int32 = 1
		if removed {
			wantRemovedCalls = 0
		}
		if !finalized || keptCalls.Load() != 1 || removedCalls.Load() != wantRemovedCalls {
			t.Fatalf("removed=%t finalized=%t, cleanup counts removed=%d kept=%d, want removed=%d kept=1",
				removed, finalized, removedCalls.Load(), keptCalls.Load(), wantRemovedCalls)
		}
	}
}

func TestSharedResourceGuardPins(t *testing.T) {
	var resource Resource
	var calls int
	if _, ok := resource.AddCleanup(func() { calls++ }); !ok {
		t.Fatal("failed to register cleanup")
	}
	owner := requireLifetimeRef(t, &resource, "independent")
	first, ok := resource.Acquire("first guard")
	if !ok {
		t.Fatal("first guard acquisition failed")
	}
	assertLifetimeRefs(t, &resource, 2)
	if first.Release() || calls != 0 {
		t.Fatal("guard release finalized despite independent reference")
	}
	assertLifetimeRefs(t, &resource, 1)

	second, ok := resource.Acquire("last guard")
	if !ok {
		t.Fatal("second guard acquisition failed")
	}
	if owner.Release() || calls != 0 {
		t.Fatal("independent release finalized during guarded access")
	}
	if !second.Release() || calls != 1 {
		t.Fatalf("last guard did not finalize synchronously, cleanup calls = %d", calls)
	}
}

func TestSharedResourceWaitingGuardPinsBeforeBlocking(t *testing.T) {
	diagnostics := NewDiagnostics(4, 0)
	var resource Resource
	resource.Init(diagnostics, "guard", 0)
	first, ok := resource.Acquire("first")
	if !ok {
		t.Fatal("failed to acquire first guard")
	}
	var insideFirst atomic.Bool
	insideFirst.Store(true)
	releaseFirst := make(chan struct{})
	firstFinalized := make(chan bool, 1)
	dropFirst := sync.OnceFunc(func() { close(releaseFirst) })
	defer dropFirst()
	go func() {
		<-releaseFirst
		insideFirst.Store(false)
		firstFinalized <- first.Release()
	}()

	type acquisition struct{ ok, overlap bool }
	waiterEntered := make(chan acquisition, 1)
	waiterExit := make(chan bool, 1)
	releaseWaiter := make(chan struct{})
	dropWaiter := sync.OnceFunc(func() { close(releaseWaiter) })
	defer dropWaiter()
	start := make(chan struct{})
	go func() {
		close(start)
		ref, ok := resource.Acquire("waiter")
		waiterEntered <- acquisition{ok: ok, overlap: insideFirst.Load()}
		if ok {
			<-releaseWaiter
			waiterExit <- ref.Release()
		}
	}()
	receiveLifetimeEvent(t, start)
	waitForLifetimeOwner(t, diagnostics, "waiter")

	select {
	case <-waiterEntered:
		t.Fatal("waiting guard entered before the exclusive guard was released")
	default:
	}
	// The separate reference lock must remain usable while another guard waits.
	temporaryDone := make(chan bool, 1)
	go func() {
		ref, ok := resource.Retain("ordinary")
		temporaryDone <- ok && !ref.Release()
	}()
	if !receiveLifetimeEvent(t, temporaryDone) {
		t.Fatal("an ordinary reference was blocked by or finalized a guarded resource")
	}
	dropFirst()
	if receiveLifetimeEvent(t, firstFinalized) {
		t.Fatal("first guard finalized despite the waiter's pin")
	}
	result := receiveLifetimeEvent(t, waiterEntered)
	if !result.ok || result.overlap {
		t.Fatalf("waiting guard result = %+v, want acquisition after first guard", result)
	}
	dropWaiter()
	if !receiveLifetimeEvent(t, waiterExit) {
		t.Fatal("last waiting guard did not finalize")
	}
	assertEmptyLifetimeReport(t, diagnostics)
}

func TestSharedResourceFinalizerRunsOutsideLocks(t *testing.T) {
	diagnostics := NewDiagnostics(1, 0)
	var resource Resource
	resource.Init(diagnostics, "finalizer", 0)
	guard, ok := resource.Acquire("last guard")
	if !ok {
		t.Fatal("failed to acquire final guard")
	}

	type observation struct {
		retained, acquired, added, removed bool
		guardAvailable                     bool
		report                             Report
	}
	entered := make(chan observation, 1)
	resume := make(chan struct{})
	allowReturn := sync.OnceFunc(func() { close(resume) })
	defer allowReturn()
	var callbackID uint64
	callbackID, ok = resource.AddCleanup(func() {
		_, retained := resource.Retain("reentrant")
		_, acquired := resource.Acquire("reentrant guard")
		_, added := resource.AddCleanup(func() {})
		removed := resource.RemoveCleanup(callbackID)
		guardAvailable := resource.guard.TryLock()
		if guardAvailable {
			resource.guard.Unlock()
		}
		entered <- observation{
			retained:       retained,
			acquired:       acquired,
			added:          added,
			removed:        removed,
			guardAvailable: guardAvailable,
			report:         diagnostics.Snapshot(),
		}
		<-resume
	})
	if !ok {
		t.Fatal("failed to register finalizer")
	}
	finalized := make(chan bool, 1)
	go func() { finalized <- guard.Release() }()

	got := receiveLifetimeEvent(t, entered)
	if got.retained || got.acquired || got.added || got.removed || !got.guardAvailable ||
		len(got.report.References) != 0 || got.report.Omitted != 0 {
		t.Fatalf("finalizer's reentrant observation = %+v", got)
	}
	select {
	case <-finalized:
		t.Fatal("final release returned while finalizer was paused")
	default:
	}
	allowReturn()
	if !receiveLifetimeEvent(t, finalized) {
		t.Fatal("last guard did not report finalization")
	}
}

func TestReferenceDiagnosticsMetadataSnapshot(t *testing.T) {
	const depth = 2
	diagnostics := NewDiagnostics(2, depth)
	var resource Resource
	resource.Init(diagnostics, "frame", 42)
	if got := resource.Generation(); got != 42 {
		t.Fatalf("generation = %d, want 42", got)
	}
	first := requireLifetimeRef(t, &resource, "receiver")
	second := requireLifetimeRef(t, &resource, "worker")

	report := diagnostics.Snapshot()
	if report.Omitted != 0 || len(report.References) != 2 {
		t.Fatalf("tracked report = %+v", report)
	}
	receiver := lifetimeRecordForOwner(t, report, "receiver")
	worker := lifetimeRecordForOwner(t, report, "worker")
	if receiver.ID == worker.ID || receiver.ID == 0 || worker.ID == 0 {
		t.Fatalf("acquisition IDs = %d, %d", receiver.ID, worker.ID)
	}
	for _, record := range report.References {
		if record.Kind != "frame" || record.Generation != 42 || len(record.Stack) == 0 || len(record.Stack) > depth || record.Stack[0] == 0 {
			t.Fatalf("record metadata = %+v", record)
		}
	}
	stack := slices.Clone(receiver.Stack)
	for i := range report.References {
		report.References[i].Stack[0] = 0
		report.References[i].Owner = "modified snapshot"
	}
	unchanged := lifetimeRecordForOwner(t, diagnostics.Snapshot(), "receiver")
	if unchanged.ID != receiver.ID || !slices.Equal(unchanged.Stack, stack) {
		t.Fatalf("mutated snapshot changed live record = %+v, want original ID and stack", unchanged)
	}

	transferred := first.Transfer("sender")
	moved := lifetimeRecordForOwner(t, diagnostics.Snapshot(), "sender")
	if moved.ID != receiver.ID || !slices.Equal(moved.Stack, stack) || moved.Kind != receiver.Kind || moved.Generation != receiver.Generation {
		t.Fatalf("transfer record = %+v, want stable acquisition metadata", moved)
	}
	assertPanickingLifetimeRelease(t, first)
	if transferred.Release() || !second.Release() {
		t.Fatal("transferred handle or sibling changed the final release outcome")
	}
	assertPanickingLifetimeRelease(t, transferred)
	assertEmptyLifetimeReport(t, diagnostics)
}

func TestReferenceDiagnosticsSaturation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit int
	}{
		{"zero capacity", 0},
		{"capacity one", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diagnostics := NewDiagnostics(tc.limit, 0)
			var resource Resource
			resource.Init(diagnostics, "frame", 0)
			var calls int
			if _, ok := resource.AddCleanup(func() { calls++ }); !ok {
				t.Fatal("failed to register cleanup")
			}
			sibling := requireLifetimeRef(t, &resource, "sibling")
			hidden := requireLifetimeRef(t, &resource, "hidden")
			extra := requireLifetimeRef(t, &resource, "extra")
			report := diagnostics.Snapshot()
			if len(report.References) != tc.limit || report.Omitted != 3-tc.limit {
				t.Fatalf("saturated report = %+v, limit = %d", report, tc.limit)
			}
			for _, record := range report.References {
				if len(record.Stack) != 0 {
					t.Fatalf("zero-depth record contains stack frames: %+v", record)
				}
			}

			if extra.Release() {
				t.Fatal("omitted handle finalized despite live siblings")
			}
			assertPanickingLifetimeRelease(t, extra)
			if sibling.Release() || calls != 0 {
				t.Fatal("releasing visible sibling finalized despite omitted handle")
			}
			moved := hidden.Transfer("new owner of omitted handle")
			assertPanickingLifetimeRelease(t, hidden)
			after := diagnostics.Snapshot()
			if len(after.References) != 0 || after.Omitted != 1 || calls != 0 {
				t.Fatalf("omitted ownership after transfer = %+v, cleanup calls = %d", after, calls)
			}
			if !moved.Release() || calls != 1 {
				t.Fatalf("final omitted release failed, cleanup calls = %d", calls)
			}
			assertPanickingLifetimeRelease(t, moved)
			assertEmptyLifetimeReport(t, diagnostics)
		})
	}
}

func TestReferenceDiagnosticsConcurrentDoubleRelease(t *testing.T) {
	for _, tc := range []struct {
		name        string
		keepSibling bool
	}{
		{"omitted with a live sibling", true},
		{"omitted final handle", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for range 32 {
				diagnostics := NewDiagnostics(0, 0)
				var resource Resource
				resource.Init(diagnostics, "contended", 0)
				var calls atomic.Int32
				if _, ok := resource.AddCleanup(func() { calls.Add(1) }); !ok {
					t.Fatal("failed to register cleanup")
				}
				var sibling Ref
				if tc.keepSibling {
					sibling = requireLifetimeRef(t, &resource, "sibling")
				}
				handle := requireLifetimeRef(t, &resource, "one acquisition")
				barrier := make(chan struct{})
				out := make(chan lifetimeReleaseOutcome, 2)
				for range 2 {
					go func() {
						<-barrier
						out <- captureLifetimeRelease(handle)
					}()
				}
				close(barrier)
				a, b := receiveLifetimeEvent(t, out), receiveLifetimeEvent(t, out)
				if a.panicked == b.panicked || (a.finalized || b.finalized) == tc.keepSibling {
					t.Fatalf("competing release results = %+v, %+v with sibling = %t", a, b, tc.keepSibling)
				}
				if tc.keepSibling && (calls.Load() != 0 || !sibling.Release()) {
					t.Fatal("invalid duplicate release affected live sibling")
				}
				if calls.Load() != 1 {
					t.Fatalf("cleanup calls = %d, want 1", calls.Load())
				}
				assertEmptyLifetimeReport(t, diagnostics)
			}
		})
	}
}

func TestSharedResourceUntrackedTransfer(t *testing.T) {
	var resource Resource
	sibling := requireLifetimeRef(t, &resource, "sibling")
	handle := requireLifetimeRef(t, &resource, "first owner")
	moved := handle.Transfer("second owner")
	assertLifetimeRefs(t, &resource, 2)
	if moved.Release() || !sibling.Release() {
		t.Fatal("untracked transfer changed final release outcome")
	}
}

func BenchmarkReferenceLifetime(b *testing.B) {
	for _, tc := range []struct {
		name    string
		tracked bool
	}{
		{"tracking-off", false},
		{"tracking-on", true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var diagnostics *Diagnostics
			if tc.tracked {
				diagnostics = NewDiagnostics(2, 8)
			}
			var resource Resource
			resource.Init(diagnostics, "benchmark", 0)
			anchor, ok := resource.Retain("anchor")
			if !ok {
				b.Fatal("failed to retain anchor")
			}
			b.ReportAllocs()
			for b.Loop() {
				ref, ok := resource.Retain("operation")
				if !ok || ref.Release() {
					b.Fatal("retaining or releasing the operation reference failed")
				}
			}
			if !anchor.Release() {
				b.Fatal("anchor did not finalize")
			}
		})
	}
}

const lifetimeWaitTimeout = 5 * time.Second

func receiveLifetimeEvent[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	ctx := t.Context()
	timer := time.NewTimer(lifetimeWaitTimeout)
	defer timer.Stop()
	select {
	case event := <-events:
		return event
	case <-timer.C:
		t.Fatal("timed out waiting for resource operation")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var zero T
	return zero
}

func assertLifetimeRefs(t *testing.T, resource *Resource, want int) {
	t.Helper()
	resource.mu.Lock()
	got := resource.refs
	resource.mu.Unlock()
	if got != want {
		t.Fatalf("reference count = %d, want %d", got, want)
	}
}

func requireLifetimeRef(t *testing.T, resource *Resource, owner string) Ref {
	t.Helper()
	ref, ok := resource.Retain(owner)
	if !ok {
		t.Fatalf("retain for %q failed", owner)
	}
	return ref
}

func waitForLifetimeOwner(t *testing.T, diagnostics *Diagnostics, want string) {
	t.Helper()
	// An acquisition becomes observable through diagnostics after retaining
	// and before waiting on the exclusive guard.
	ctx := t.Context()
	ready := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			for _, record := range diagnostics.Snapshot().References {
				if record.Owner == want {
					close(ready)
					return
				}
			}
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			default:
				runtime.Gosched()
			}
		}
	}()
	receiveLifetimeEvent(t, ready)
}

func lifetimeRecordForOwner(t *testing.T, report Report, owner string) Info {
	t.Helper()
	for _, record := range report.References {
		if record.Owner == owner {
			return record
		}
	}
	t.Fatalf("owner %q is missing in report %+v", owner, report)
	return Info{}
}

type lifetimeReleaseOutcome struct{ finalized, panicked bool }

func captureLifetimeRelease(ref Ref) (out lifetimeReleaseOutcome) {
	defer func() { out.panicked = recover() != nil }()
	out.finalized = ref.Release()
	return out
}

func assertPanickingLifetimeRelease(t *testing.T, ref Ref) {
	t.Helper()
	if got := captureLifetimeRelease(ref); !got.panicked {
		t.Fatalf("releasing consumed handle produced %+v without panicking", got)
	}
}

func assertEmptyLifetimeReport(t *testing.T, diagnostics *Diagnostics) {
	t.Helper()
	report := diagnostics.Snapshot()
	if len(report.References) != 0 || report.Omitted != 0 {
		t.Fatalf("released resource still has tracked ownership: %+v", report)
	}
}
