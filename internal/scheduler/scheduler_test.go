package scheduler

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/internal/lifetime"
)

func TestTimerRelativeDeadlinesAndOwnership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTimerTestScheduler(t, 3, 1)
		defer s.Close()
		foreign := newTimerTestScheduler(t, 3, 1)
		defer foreign.Close()
		var late, early Entry
		requireNoPendingTimers(t, s)
		if late.InUse() || late.Active() || s.Cancel(&late) {
			t.Fatal("new entry is in use, active, or cancellable")
		}

		type delivery struct {
			scheduler *Scheduler
			entry     *Entry
			at        time.Time
			active    bool
		}
		delivered := make(chan delivery, 4)
		record := func(s *Scheduler, entry *Entry) {
			delivered <- delivery{s, entry, time.Now(), entry.Active()}
		}
		time.Sleep(10 * time.Second) // Advance fake time since entry initialization.
		lateDeadline := time.Now().Add(10 * time.Second)
		if !s.Schedule(&late, 10*time.Second, nil, record) {
			t.Fatal("late timer was rejected")
		}
		if !late.InUse() {
			t.Fatal("pending occurrence did not mark its entry in use")
		}
		synctest.Wait() // Let the scheduler settle with its old earliest deadline.
		requireTimerSnapshot(t, s, 1, lateDeadline, 10*time.Second)

		time.Sleep(2 * time.Second)
		earlyDeadline := time.Now().Add(3 * time.Second)
		if !s.Schedule(&early, 3*time.Second, nil, record) || !late.Active() || !early.Active() {
			t.Fatal("independent timers were not both pending")
		}
		if s.Schedule(&early, 0, nil, record) || foreign.Schedule(&early, 0, nil, record) || foreign.Cancel(&early) {
			t.Fatal("duplicate scheduling or foreign cancellation succeeded")
		}
		requireTimerSnapshot(t, s, 2, earlyDeadline, 3*time.Second)
		requireNoPendingTimers(t, foreign)

		time.Sleep(3*time.Second - time.Nanosecond)
		synctest.Wait()
		requireNoTimerEvent(t, delivered, "early delivery")
		requireTimerSnapshot(t, s, 2, earlyDeadline, time.Nanosecond)

		time.Sleep(time.Nanosecond)
		synctest.Wait()
		next := requireTimerEvent(t, delivered, "first deadline")
		if next.scheduler != s || next.entry != &early || next.active || !next.at.Equal(earlyDeadline) {
			t.Fatalf("first delivery = %+v, want inactive early entry at %v", next, earlyDeadline)
		}
		requireTimerSnapshot(t, s, 1, lateDeadline, 5*time.Second)

		time.Sleep(5 * time.Second)
		synctest.Wait()
		next = requireTimerEvent(t, delivered, "second deadline")
		if next.scheduler != s || next.entry != &late || next.active || !next.at.Equal(lateDeadline) {
			t.Fatalf("second delivery = %+v, want inactive late entry at %v", next, lateDeadline)
		}
		requireNoPendingTimers(t, s)
		if early.InUse() || late.InUse() || early.Active() || late.Active() || s.Cancel(&early) {
			t.Fatal("delivered occurrence remained pending or in use")
		}

		time.Sleep(time.Hour)
		synctest.Wait()
		requireNoTimerEvent(t, delivered, "repeated one-shot delivery")
		if !s.Schedule(&late, time.Second, nil, record) || !late.Active() {
			t.Fatal("entry cannot be rescheduled after delivery")
		}
	})
}

func TestTimerAdmissionValidationAndCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, invalid := range [][2]int{{0, 1}, {-1, 1}, {1, 0}, {1, -1}} {
			if s, err := New(invalid[0], invalid[1]); err == nil {
				if s != nil {
					s.Close()
				}
				t.Fatalf("scheduler accepted limit %d and workers %d", invalid[0], invalid[1])
			}
		}

		s := newTimerTestScheduler(t, 1, 1)
		defer s.Close()
		var first, second Entry
		var resource, retired lifetime.Resource
		owner := requireLifetimeRef(t, &resource, "caller")
		if !requireLifetimeRef(t, &retired, "temporary").Release() {
			t.Fatal("test resource did not retire")
		}
		fired := make(chan struct{}, 4)
		callback := func(*Scheduler, *Entry) { fired <- struct{}{} }
		if s.Schedule(nil, time.Second, &resource, callback) ||
			s.Schedule(&first, -time.Nanosecond, &resource, callback) ||
			s.Schedule(&first, time.Second, &resource, nil) ||
			s.Schedule(&first, time.Second, &retired, callback) {
			t.Fatal("scheduler accepted invalid input or retired resource")
		}
		if first.Active() {
			t.Fatal("rejected admission activated the entry")
		}
		requireNoPendingTimers(t, s)
		assertLifetimeRefs(t, &resource, 1)

		deadline := time.Now().Add(time.Second)
		if !s.Schedule(&first, time.Second, nil, callback) || s.Schedule(&second, 0, &resource, callback) || second.Active() {
			t.Fatal("capacity did not admit exactly one timer")
		}
		assertLifetimeRefs(t, &resource, 1)
		requireTimerSnapshot(t, s, 1, deadline, time.Second)
		if !s.Cancel(&first) || first.Active() || !s.Schedule(&first, 0, nil, callback) {
			t.Fatal("canceled entry could not reuse capacity")
		}
		synctest.Wait()
		requireTimerEvent(t, fired, "zero-delay callback")
		requireNoPendingTimers(t, s)
		time.Sleep(time.Second)
		synctest.Wait()
		requireNoTimerEvent(t, fired, "canceled occurrence")
		if !owner.Release() {
			t.Fatal("rejected admissions retained caller resource")
		}
	})
}

func TestTimerDuplicatePreservesResourceAndFutureCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTimerTestScheduler(t, 3, 1)
		defer s.Close()
		foreign := newTimerTestScheduler(t, 1, 1)
		defer foreign.Close()
		var entry Entry
		var original, replacement lifetime.Resource
		originalOwner := requireLifetimeRef(t, &original, "caller original")
		replacementOwner := requireLifetimeRef(t, &replacement, "caller replacement")
		var fired atomic.Int32
		callback := func(*Scheduler, *Entry) { fired.Add(1) }

		deadline := time.Now().Add(time.Second)
		if !s.Schedule(&entry, time.Second, &original, callback) {
			t.Fatal("original association rejected")
		}
		if s.Schedule(&entry, time.Minute, &replacement, callback) ||
			foreign.Schedule(&entry, time.Minute, &replacement, callback) || foreign.Cancel(&entry) {
			t.Fatal("duplicate or foreign cancellation succeeded")
		}
		assertLifetimeRefs(t, &original, 2)
		assertLifetimeRefs(t, &replacement, 1)
		requireTimerSnapshot(t, s, 1, deadline, time.Second)
		requireNoPendingTimers(t, foreign)

		if !s.Cancel(&entry) || s.Cancel(&entry) || entry.Active() {
			t.Fatal("owner did not cancel pending occurrence exactly once")
		}
		assertLifetimeRefs(t, &original, 1)
		assertLifetimeRefs(t, &replacement, 1)
		requireNoPendingTimers(t, s)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if fired.Load() != 0 {
			t.Fatal("future cancellation failed to suppress delivery")
		}
		if !originalOwner.Release() || !replacementOwner.Release() {
			t.Fatal("cancellation or duplicate changed caller ownership")
		}
	})
}

func TestTimerDueCancellationBeforeClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTimerTestScheduler(t, 2, 1)
		defer s.Close()
		resume := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(resume) })
		defer unblock()
		entered := make(chan struct{}, 2)
		var blocker, victim Entry
		if !s.Schedule(&blocker, 0, nil, func(*Scheduler, *Entry) {
			entered <- struct{}{}
			<-resume
		}) {
			t.Fatal("blocking callback was rejected")
		}
		synctest.Wait()
		requireTimerEvent(t, entered, "worker blocked in zero-delay callback")
		if blocker.Active() || s.Cancel(&blocker) {
			t.Fatal("claimed blocker remained pending")
		}
		if !blocker.InUse() {
			t.Fatal("claimed callback no longer holds its entry")
		}

		var resource lifetime.Resource
		finalized := make(chan struct{}, 2)
		if _, ok := resource.AddCleanup(func() { finalized <- struct{}{} }); !ok {
			t.Fatal("failed to register resource cleanup")
		}
		fired := make(chan struct{}, 2)
		deadline := time.Now().Add(time.Second)
		if !s.Schedule(&victim, time.Second, &resource, func(*Scheduler, *Entry) { fired <- struct{}{} }) {
			t.Fatal("victim admission failed")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		requireTimerSnapshot(t, s, 1, deadline, 0)
		requireNoTimerEvent(t, fired, "claim while sole worker was occupied")
		if !victim.Active() || !s.Cancel(&victim) || s.Cancel(&victim) || victim.Active() || victim.InUse() {
			t.Fatal("due occurrence was not cancellable exactly once")
		}
		requireTimerEvent(t, finalized, "synchronous associated resource cleanup")
		requireNoPendingTimers(t, s)
		unblock()
		time.Sleep(time.Second)
		synctest.Wait()
		requireNoTimerEvent(t, fired, "canceled due occurrence")
		requireNoTimerEvent(t, finalized, "duplicate associated resource cleanup")
	})
}

func TestTimerDispatchUsesDeadlinePriority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTimerTestScheduler(t, 4, 1)
		defer s.Close()
		resume := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(resume) })
		defer unblock()
		entered := make(chan struct{}, 2)
		var blocker Entry
		if !s.Schedule(&blocker, 0, nil, func(*Scheduler, *Entry) {
			entered <- struct{}{}
			<-resume
		}) {
			t.Fatal("blocking callback was rejected")
		}
		synctest.Wait()
		requireTimerEvent(t, entered, "worker blocked before backlog")

		var entries [4]Entry
		order := make(chan int, 8)
		for index, delay := range []time.Duration{4 * time.Second, time.Second, time.Second / 2, time.Second} {
			if !s.Schedule(&entries[index], delay, nil, func(*Scheduler, *Entry) { order <- index }) {
				t.Fatalf("backlog entry %d was rejected", index)
			}
		}
		earliest := time.Now().Add(time.Second / 2)
		requireTimerSnapshot(t, s, 4, earliest, time.Second/2)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		requireTimerSnapshot(t, s, 4, earliest, 0)
		requireNoTimerEvent(t, order, "delivery while all slots were occupied")

		unblock()
		synctest.Wait()
		got := make([]int, 0, len(entries))
		for range entries {
			got = append(got, requireTimerEvent(t, order, "eligible backlog callback"))
		}
		if !slices.Equal(got, []int{2, 1, 3, 0}) {
			t.Fatalf("delivery order = %v, want earliest first and admission order for ties", got)
		}
		requireNoPendingTimers(t, s)
	})
}

func TestTimerWorkerBoundAndIdleOwnerIsolation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		saturated := newTimerTestScheduler(t, 4, 2)
		defer saturated.Close()
		idle := newTimerTestScheduler(t, 1, 1)
		defer idle.Close()
		resume := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(resume) })
		defer unblock()

		var entries [3]Entry
		busy := make(chan struct{}, 6)
		for i := range entries {
			if !saturated.Schedule(&entries[i], 0, nil, func(*Scheduler, *Entry) {
				busy <- struct{}{}
				<-resume
			}) {
				t.Fatalf("entry %d rejected", i)
			}
		}
		synctest.Wait()
		if len(busy) != 2 || saturated.Pending() != 1 {
			t.Fatalf("callbacks started = %d, pending = %d, want 2 and 1", len(busy), saturated.Pending())
		}

		var independent lifetime.Resource
		owner := requireLifetimeRef(t, &independent, "caller")
		var one Entry
		other := make(chan struct{}, 2)
		if !idle.Schedule(&one, 0, &independent, func(*Scheduler, *Entry) { other <- struct{}{} }) {
			t.Fatal("independent timer was rejected")
		}
		synctest.Wait()
		requireTimerEvent(t, other, "independent scheduler while first is saturated")
		requireNoPendingTimers(t, idle)
		idle.Close()

		guard, ok := independent.Acquire("caller after close")
		if !ok || guard.Release() || !owner.Release() {
			t.Fatal("closing the idle scheduler affected caller-owned resource")
		}
		if len(busy) != 2 || saturated.Pending() != 1 {
			t.Fatal("idle closure affected the other scheduler")
		}
		unblock()
		synctest.Wait()
		if len(busy) != 3 {
			t.Fatalf("saturated callbacks = %d after draining, want 3", len(busy))
		}
		requireNoPendingTimers(t, saturated)
	})
}

func TestTimerRearmSerializesThroughOriginalHold(t *testing.T) {
	for _, tc := range []struct {
		name         string
		anotherOwner bool
	}{
		{"same owner", false},
		{"different owner", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first := newTimerTestScheduler(t, 4, 2)
				defer first.Close()
				target := first
				if tc.anotherOwner {
					target = newTimerTestScheduler(t, 4, 2)
					defer target.Close()
				}

				rearm := make(chan struct{})
				allowRearm := sync.OnceFunc(func() { close(rearm) })
				defer allowRearm()
				finishFirst := make(chan struct{})
				allowFirstReturn := sync.OnceFunc(func() { close(finishFirst) })
				defer allowFirstReturn()
				finishCleanup := make(chan struct{})
				allowCleanupReturn := sync.OnceFunc(func() { close(finishCleanup) })
				defer allowCleanupReturn()
				finishSecond := make(chan struct{})
				allowSecondReturn := sync.OnceFunc(func() { close(finishSecond) })
				defer allowSecondReturn()

				var oldResource, newResource lifetime.Resource
				caller := requireLifetimeRef(t, &newResource, "caller")
				oldCleanup := make(chan bool, 2)
				firstReturned := make(chan struct{})
				oldCleaned := make(chan struct{})
				if _, ok := oldResource.AddCleanup(func() {
					oldCleanup <- timerSignalPresent(firstReturned)
					<-finishCleanup
					close(oldCleaned)
				}); !ok {
					t.Fatal("failed to register original occurrence cleanup")
				}

				var entry Entry
				firstActive := make(chan bool, 2)
				rearmAccepted := make(chan bool, 2)
				type secondDelivery struct {
					owner      *Scheduler
					entry      *Entry
					active     bool
					oldCleaned bool
				}
				second := make(chan secondDelivery, 2)
				if !first.Schedule(&entry, 0, &oldResource, func(_ *Scheduler, e *Entry) {
					firstActive <- e.Active()
					<-rearm
					rearmAccepted <- target.Schedule(e, 0, &newResource, func(owner *Scheduler, again *Entry) {
						second <- secondDelivery{owner, again, again.Active(), timerSignalPresent(oldCleaned)}
						<-finishSecond
					})
					<-finishFirst
					close(firstReturned)
				}) {
					t.Fatal("first occurrence was rejected")
				}

				synctest.Wait()
				if requireTimerEvent(t, firstActive, "first callback") || first.Cancel(&entry) || target.Cancel(&entry) {
					t.Fatal("already claimed occurrence remained cancellable")
				}
				requireNoPendingTimers(t, first)
				assertLifetimeRefs(t, &oldResource, 1)
				requireNoTimerEvent(t, oldCleanup, "cleanup while original callback runs")

				allowRearm()
				synctest.Wait()
				if !requireTimerEvent(t, rearmAccepted, "rearm acceptance") || !entry.Active() {
					t.Fatal("callback could not independently rearm its entry")
				}
				requireTimerSnapshot(t, target, 1, time.Now(), 0)
				assertLifetimeRefs(t, &newResource, 2)
				requireNoTimerEvent(t, second, "recursive or concurrent delivery of same entry")

				var unrelated Entry
				independent := make(chan struct{}, 2)
				if !target.Schedule(&unrelated, 0, nil, func(*Scheduler, *Entry) {
					independent <- struct{}{}
				}) {
					t.Fatal("unrelated entry rejected")
				}
				synctest.Wait()
				requireTimerEvent(t, independent, "unrelated callback bypassed blocked rearm")

				allowFirstReturn()
				synctest.Wait()
				if !requireTimerEvent(t, oldCleanup, "original hold finalization") {
					t.Fatal("original resource began finalization before callback completion")
				}
				requireNoTimerEvent(t, second, "delivery before original resource cleanup returned")
				requireTimerSnapshot(t, target, 1, time.Now(), 0)

				allowCleanupReturn()
				synctest.Wait()
				got := requireTimerEvent(t, second, "rearmed callback")
				if got.owner != target || got.entry != &entry || got.active || !got.oldCleaned {
					t.Fatalf("rearmed callback = %+v, want new owner, inactive entry and finished original cleanup", got)
				}
				assertLifetimeRefs(t, &newResource, 2)
				allowSecondReturn()
				synctest.Wait()
				assertLifetimeRefs(t, &newResource, 1)
				requireNoTimerEvent(t, second, "duplicate rearmed callback")
				requireNoPendingTimers(t, target)
				if !caller.Release() {
					t.Fatal("rearmed occurrence retained its hold after delivery")
				}
			})
		})
	}
}

func TestTimerCancelRearmedOccurrenceAfterOriginalCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTimerTestScheduler(t, 2, 1)
		defer s.Close()
		var entry Entry
		var original, replacement lifetime.Resource
		caller := requireLifetimeRef(t, &replacement, "caller")
		cleaned := make(chan struct{}, 2)
		if _, ok := original.AddCleanup(func() { cleaned <- struct{}{} }); !ok {
			t.Fatal("failed to register original cleanup")
		}
		accepted := make(chan bool, 2)
		replacementFired := make(chan struct{}, 2)
		if !s.Schedule(&entry, 0, &original, func(owner *Scheduler, e *Entry) {
			accepted <- owner.Schedule(e, time.Second, &replacement, func(*Scheduler, *Entry) {
				replacementFired <- struct{}{}
			})
		}) {
			t.Fatal("original timer admission failed")
		}
		synctest.Wait()
		if !requireTimerEvent(t, accepted, "acceptance of replacement occurrence") {
			t.Fatal("replacement timer admission failed")
		}
		requireTimerEvent(t, cleaned, "original cleanup after callback")
		assertLifetimeRefs(t, &replacement, 2)
		if !s.Cancel(&entry) || entry.Active() {
			t.Fatal("rearmed occurrence not cancellable")
		}
		assertLifetimeRefs(t, &replacement, 1)
		time.Sleep(time.Second)
		synctest.Wait()
		requireNoTimerEvent(t, replacementFired, "canceled rearm")
		if !caller.Release() {
			t.Fatal("canceled replacement retained its hold")
		}
	})
}

func TestTimerCancelParkedRearmOnOtherScheduler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		originalOwner := newTimerTestScheduler(t, 1, 1)
		defer originalOwner.Close()
		newOwner := newTimerTestScheduler(t, 1, 1)
		defer newOwner.Close()
		finishOriginal := make(chan struct{})
		resume := sync.OnceFunc(func() { close(finishOriginal) })
		defer resume()

		var entry, unrelated Entry
		var original, replacement lifetime.Resource
		originalCleaned := make(chan struct{}, 2)
		replacementCleaned := make(chan struct{}, 2)
		if _, ok := original.AddCleanup(func() { originalCleaned <- struct{}{} }); !ok {
			t.Fatal("failed to register original occurrence cleanup")
		}
		if _, ok := replacement.AddCleanup(func() { replacementCleaned <- struct{}{} }); !ok {
			t.Fatal("failed to register parked occurrence cleanup")
		}
		accepted := make(chan bool, 2)
		replacementFired, unrelatedFired := make(chan struct{}, 2), make(chan struct{}, 2)
		if !originalOwner.Schedule(&entry, 0, &original, func(_ *Scheduler, current *Entry) {
			accepted <- newOwner.Schedule(current, 0, &replacement, func(*Scheduler, *Entry) {
				replacementFired <- struct{}{}
			})
			<-finishOriginal
		}) {
			t.Fatal("original occurrence was rejected")
		}
		synctest.Wait()
		if !requireTimerEvent(t, accepted, "parked rearm admission") || !entry.Active() {
			t.Fatal("zero-delay rearm was not pending on the second scheduler")
		}
		requireTimerSnapshot(t, newOwner, 1, time.Now(), 0)
		requireNoTimerEvent(t, replacementFired, "parked occurrence before cancellation")
		assertLifetimeRefs(t, &original, 1)
		assertLifetimeRefs(t, &replacement, 1)

		runUnrelated := func(*Scheduler, *Entry) { unrelatedFired <- struct{}{} }
		if newOwner.Schedule(&unrelated, 0, nil, runUnrelated) || originalOwner.Cancel(&entry) {
			t.Fatal("parked rearm did not occupy capacity or was cancellable by the original owner")
		}
		if !newOwner.Cancel(&entry) || entry.Active() || newOwner.Cancel(&entry) {
			t.Fatal("second scheduler did not cancel its parked rearm exactly once")
		}
		requireTimerEvent(t, replacementCleaned, "synchronous cleanup on parked cancellation")
		requireNoTimerEvent(t, originalCleaned, "original hold released by parked cancellation")
		assertLifetimeRefs(t, &original, 1)
		requireNoPendingTimers(t, newOwner)

		if !newOwner.Schedule(&unrelated, 0, nil, runUnrelated) {
			t.Fatal("parked cancellation failed to free the pending slot")
		}
		synctest.Wait()
		requireTimerEvent(t, unrelatedFired, "unrelated callback used the freed slot")
		resume()
		synctest.Wait()
		requireTimerEvent(t, originalCleaned, "original cleanup after callback completion")
		requireNoTimerEvent(t, replacementFired, "canceled rearm after original completion")
		requireNoTimerEvent(t, replacementCleaned, "duplicate cleanup of canceled rearm")
		requireNoPendingTimers(t, originalOwner)
		requireNoPendingTimers(t, newOwner)
	})
}

func TestTimerCloseWaitsForClaimedCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTimerTestScheduler(t, 2, 1)
		defer s.Close()
		finish := make(chan struct{})
		resume := sync.OnceFunc(func() { close(finish) })
		defer resume()

		var running, pending Entry
		var current, waiting lifetime.Resource
		runningFinalized, pendingFinalized := make(chan struct{}, 2), make(chan struct{}, 2)
		if _, ok := current.AddCleanup(func() { runningFinalized <- struct{}{} }); !ok {
			t.Fatal("failed to register claimed occurrence cleanup")
		}
		if _, ok := waiting.AddCleanup(func() { pendingFinalized <- struct{}{} }); !ok {
			t.Fatal("failed to register pending occurrence cleanup")
		}
		started, fired := make(chan struct{}, 2), make(chan struct{}, 2)
		if !s.Schedule(&running, 0, &current, func(*Scheduler, *Entry) {
			started <- struct{}{}
			<-finish
		}) || !s.Schedule(&pending, time.Second, &waiting, func(*Scheduler, *Entry) {
			fired <- struct{}{}
		}) {
			t.Fatal("schedule failed before close")
		}
		synctest.Wait()
		requireTimerEvent(t, started, "claimed callback before close")
		time.Sleep(2 * time.Second)
		synctest.Wait()

		closed := make(chan struct{}, 2)
		for range 2 {
			go func() {
				s.Close()
				closed <- struct{}{}
			}()
		}
		synctest.Wait()
		requireTimerEvent(t, pendingFinalized, "pending occurrence finalization at close")
		requireNoTimerEvent(t, runningFinalized, "finalization while claimed callback is running")
		requireNoTimerEvent(t, closed, "close while callback is running")
		requireNoPendingTimers(t, s)

		var afterClosed Entry
		if pending.Active() || s.Schedule(&afterClosed, 0, nil, func(*Scheduler, *Entry) { fired <- struct{}{} }) {
			t.Fatal("shutdown left pending state or admitted a new callback")
		}
		resume()
		synctest.Wait()
		requireTimerEvent(t, runningFinalized, "claimed occurrence finalization")
		requireTimerEvent(t, closed, "first close completed")
		requireTimerEvent(t, closed, "concurrent close completed")
		requireNoTimerEvent(t, fired, "pending or new callback after close")
		s.Close()
	})
}

func TestTimerCloseWaitsForCancellationFinalizer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTimerTestScheduler(t, 1, 1)
		defer s.Close()
		finish := make(chan struct{})
		resume := sync.OnceFunc(func() { close(finish) })
		defer resume()

		var entry Entry
		var resource lifetime.Resource
		finalizerEntered := make(chan bool, 2)
		finalizationFinished := make(chan struct{})
		if _, ok := resource.AddCleanup(func() {
			finalizerEntered <- s.Pending() == 0 && !entry.Active()
			<-finish
			close(finalizationFinished)
		}); !ok {
			t.Fatal("failed to register cancellation cleanup")
		}
		fired := make(chan struct{}, 2)
		if !s.Schedule(&entry, time.Hour, &resource, func(*Scheduler, *Entry) { fired <- struct{}{} }) {
			t.Fatal("timer admission failed")
		}

		type cancelResult struct{ removed, finalized bool }
		canceled := make(chan cancelResult, 1)
		go func() {
			removed := s.Cancel(&entry)
			canceled <- cancelResult{removed, timerSignalPresent(finalizationFinished)}
		}()
		synctest.Wait()
		if !requireTimerEvent(t, finalizerEntered, "cancellation finalizer reentered scheduler and entry") {
			t.Fatal("queued state remained visible in cancellation finalizer")
		}

		closed := make(chan bool, 1)
		go func() {
			s.Close()
			closed <- timerSignalPresent(finalizationFinished)
		}()
		synctest.Wait()
		requireNoTimerEvent(t, canceled, "cancel return while its finalizer blocked")
		requireNoTimerEvent(t, closed, "close while an in-flight cancellation finalizer blocked")
		requireNoPendingTimers(t, s)

		resume()
		synctest.Wait()
		if got := requireTimerEvent(t, canceled, "cancellation after finalization"); !got.removed || !got.finalized {
			t.Fatalf("cancellation outcome = %+v, want removed after finalization", got)
		}
		if !requireTimerEvent(t, closed, "close after finalization") {
			t.Fatal("close returned before cancellation cleanup finished")
		}
		requireNoTimerEvent(t, fired, "callback suppressed by cancellation")
	})
}

func BenchmarkTimerScheduleCancel(b *testing.B) {
	s := newTimerTestScheduler(b, 64, 1)
	defer s.Close()
	var entry Entry
	var calls atomic.Int32
	callback := func(*Scheduler, *Entry) { calls.Add(1) }
	b.ReportAllocs()
	for b.Loop() {
		if !s.Schedule(&entry, time.Hour, nil, callback) || !s.Cancel(&entry) {
			b.Fatal("schedule or cancel failed")
		}
	}
	s.Close()
	if calls.Load() != 0 || entry.Active() || s.Pending() != 0 {
		b.Fatalf("after drain: callbacks = %d, active = %t, pending = %d", calls.Load(), entry.Active(), s.Pending())
	}
}

func newTimerTestScheduler(t testing.TB, limit, workers int) *Scheduler {
	t.Helper()
	s, err := New(limit, workers)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func requireTimerSnapshot(t *testing.T, s *Scheduler, count int, deadline time.Time, delay time.Duration) {
	t.Helper()
	n := s.Pending()
	at, atOK := s.Earliest()
	remaining, remainingOK := s.Remaining()
	if n != count || !atOK || !at.Equal(deadline) || !remainingOK || remaining != delay {
		t.Fatalf("timer snapshot = count %d, deadline (%v, %t), remaining (%v, %t), want %d, %v, %v",
			n, at, atOK, remaining, remainingOK, count, deadline, delay)
	}
}

func requireNoPendingTimers(t *testing.T, s *Scheduler) {
	t.Helper()
	n := s.Pending()
	_, atOK := s.Earliest()
	_, remainingOK := s.Remaining()
	if n != 0 || atOK || remainingOK {
		t.Fatalf("empty timer snapshot = count %d, deadline present %t, remaining present %t", n, atOK, remainingOK)
	}
}

// Check events after synctest.Wait so an absent delivery cannot move fake time
// forward while the test waits for an observation that should already be ready.
func requireTimerEvent[T any](t *testing.T, event <-chan T, name string) T {
	t.Helper()
	select {
	case value := <-event:
		return value
	default:
		t.Fatalf("missing timer event: %s", name)
		var zero T
		return zero
	}
}

func requireNoTimerEvent[T any](t *testing.T, event <-chan T, name string) {
	t.Helper()
	select {
	case value := <-event:
		t.Fatalf("unexpected timer event: %s (%+v)", name, value)
	default:
	}
}

func timerSignalPresent(signal <-chan struct{}) bool {
	select {
	case <-signal:
		return true
	default:
		return false
	}
}

func assertLifetimeRefs(t *testing.T, resource *lifetime.Resource, want int) {
	t.Helper()
	got := resource.RefCount()
	if got != want {
		t.Fatalf("reference count = %d, want %d", got, want)
	}
}

func requireLifetimeRef(t *testing.T, resource *lifetime.Resource, owner string) lifetime.Ref {
	t.Helper()
	ref, ok := resource.Retain(owner)
	if !ok {
		t.Fatalf("retain for %q failed", owner)
	}
	return ref
}
