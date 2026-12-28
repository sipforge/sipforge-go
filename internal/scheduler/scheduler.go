// Package scheduler runs bounded, cancellable timer callbacks for endpoint services.
package scheduler

import (
	"container/heap"
	"errors"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go/internal/lifetime"
)

// Entry is initially inactive and must not be copied after first use.
// The lock order is scheduler before entry whenever both are held.
type Entry struct {
	mu      sync.Mutex
	pending *timerOccurrence
	running bool
}

// Active reports whether an occurrence is pending. A claimed callback alone
// leaves the entry inactive.
func (entry *Entry) Active() bool {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.pending != nil
}

// InUse reports whether the entry has a pending occurrence or a callback
// whose execution or finalization is still in progress.
func (entry *Entry) InUse() bool {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.pending != nil || entry.running
}

// Deadline reports the deadline of the entry's pending occurrence.
func (entry *Entry) Deadline() (time.Time, bool) {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.pending == nil {
		return time.Time{}, false
	}
	return entry.pending.deadline, true
}

type timerOccurrence struct {
	owner    *Scheduler
	entry    *Entry
	deadline time.Time
	sequence uint64
	callback func(*Scheduler, *Entry)
	hold     lifetime.Ref
	index    int
	parked   bool
}

func (occ *timerOccurrence) releaseHold() {
	if occ.hold.Valid() {
		occ.hold.Release()
	}
}

type timerHeap []*timerOccurrence

func (h timerHeap) Len() int {
	return len(h)
}

func (h timerHeap) Less(i, j int) bool {
	if order := h[i].deadline.Compare(h[j].deadline); order != 0 {
		return order < 0
	}
	return h[i].sequence < h[j].sequence
}

func (h timerHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}

func (h *timerHeap) Push(value any) {
	occ := value.(*timerOccurrence)
	occ.index = len(*h)
	*h = append(*h, occ)
}

func (h *timerHeap) Pop() any {
	last := len(*h) - 1
	occ := (*h)[last]
	(*h)[last] = nil
	*h = (*h)[:last]
	occ.index = -1
	return occ
}

// Scheduler owns one deadline goroutine and a fixed callback worker pool.
// Its two heaps separate pending work that can be claimed from rearms waiting
// for a prior callback on the same entry.
type Scheduler struct {
	mu           sync.Mutex
	ready        *sync.Cond
	limit        int
	closed       bool
	nextSequence uint64
	dispatchable timerHeap
	parked       timerHeap

	wake     chan struct{}
	stop     chan struct{}
	done     chan struct{}
	inflight sync.WaitGroup
}

// New starts one deadline goroutine and a bounded pool of callback workers.
// The owner must close the scheduler. Both limits must be positive.
func New(limit, workers int) (*Scheduler, error) {
	if limit <= 0 || workers <= 0 {
		return nil, errors.New("timer scheduler requires positive pending and worker limits")
	}
	s := &Scheduler{
		limit: limit,
		wake:  make(chan struct{}, 1),
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
	s.ready = sync.NewCond(&s.mu)
	s.inflight.Go(s.runDeadlines)
	for range workers {
		s.inflight.Go(s.runWorker)
	}
	return s, nil
}

// Schedule admits one occurrence relative to the call time. An optional
// resource is retained until cancellation or callback completion. A callback
// may rearm its entry before returning. A rearm waits for the current
// occurrence to finish before it can enter a worker. Schedule returns false
// for invalid input, a pending entry, exhausted capacity or closed admission.
func (s *Scheduler) Schedule(entry *Entry, delay time.Duration, resource *lifetime.Resource, callback func(*Scheduler, *Entry)) bool {
	if entry == nil || callback == nil || delay < 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(s.dispatchable)+len(s.parked) >= s.limit {
		return false
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.pending != nil {
		return false
	}

	var hold lifetime.Ref
	if resource != nil {
		var ok bool
		hold, ok = resource.Retain("timer occurrence")
		if !ok {
			return false
		}
	}
	s.nextSequence++
	occ := &timerOccurrence{
		owner:    s,
		entry:    entry,
		deadline: time.Now().Add(delay),
		sequence: s.nextSequence,
		callback: callback,
		hold:     hold,
		parked:   entry.running,
	}
	entry.pending = occ
	if occ.parked {
		heap.Push(&s.parked, occ)
	} else {
		s.pushDispatchable(occ)
	}
	return true
}

// Cancel removes an unclaimed occurrence owned by this scheduler and releases
// its resource before returning. It returns false once the occurrence is
// claimed or admission is closed.
func (s *Scheduler) Cancel(entry *Entry) bool {
	if entry == nil {
		return false
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	entry.mu.Lock()
	occ := entry.pending
	if occ == nil || occ.owner != s {
		entry.mu.Unlock()
		s.mu.Unlock()
		return false
	}
	entry.pending = nil
	if occ.parked {
		heap.Remove(&s.parked, occ.index)
	} else {
		first := occ.index == 0
		heap.Remove(&s.dispatchable, occ.index)
		if first {
			s.wakeDeadlines()
		}
	}
	// A successful cancellation owns the release, and close joins it.
	s.inflight.Add(1)
	entry.mu.Unlock()
	s.mu.Unlock()
	defer s.inflight.Done()
	occ.releaseHold()
	return true
}

// Pending returns the number of unclaimed occurrences, including rearms.
func (s *Scheduler) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.dispatchable) + len(s.parked)
}

// Earliest reports the earliest pending deadline, including parked rearms.
func (s *Scheduler) Earliest() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.earliestLocked()
}

func (s *Scheduler) earliestLocked() (time.Time, bool) {
	if len(s.dispatchable) == 0 {
		if len(s.parked) == 0 {
			return time.Time{}, false
		}
		return s.parked[0].deadline, true
	}
	deadline := s.dispatchable[0].deadline
	if len(s.parked) > 0 && s.parked[0].deadline.Before(deadline) {
		return s.parked[0].deadline, true
	}
	return deadline, true
}

// Remaining reports time until the earliest pending deadline, floored at zero.
func (s *Scheduler) Remaining() (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	deadline, ok := s.earliestLocked()
	if !ok {
		return 0, false
	}
	return max(0, time.Until(deadline)), true
}

// Close stops admission and joins both owned goroutines and successful
// cancellations. The owner calls it outside callbacks and finalizers running
// on behalf of this scheduler.
func (s *Scheduler) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.done
		return
	}
	s.closed = true
	close(s.stop)
	s.ready.Broadcast()
	pending := [...]timerHeap{s.dispatchable, s.parked}
	s.dispatchable, s.parked = nil, nil
	for _, h := range pending {
		for _, occ := range h {
			occ.entry.mu.Lock()
			occ.entry.pending = nil
			occ.entry.mu.Unlock()
		}
	}
	s.mu.Unlock()

	for _, h := range pending {
		for _, occ := range h {
			occ.releaseHold()
		}
	}
	s.inflight.Wait()
	close(s.done)
}

// pushDispatchable requires the scheduler lock. Only a new heap minimum
// changes what the deadline goroutine is waiting for.
func (s *Scheduler) pushDispatchable(occ *timerOccurrence) {
	heap.Push(&s.dispatchable, occ)
	if occ.index == 0 {
		s.wakeDeadlines()
	}
}

func (s *Scheduler) wakeDeadlines() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Scheduler) runDeadlines() {
	timer := time.NewTimer(time.Duration(1<<63 - 1))
	timer.Stop()
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		var timerReady <-chan time.Time
		if len(s.dispatchable) > 0 {
			delay := time.Until(s.dispatchable[0].deadline)
			if delay <= 0 {
				s.ready.Broadcast()
			} else {
				timer.Reset(delay)
				timerReady = timer.C
			}
		}
		s.mu.Unlock()

		// Once due work has been signaled, wait for a heap change or
		// close. Occupied workers must not cause repeated due wakeups.
		select {
		case <-s.stop:
			timer.Stop()
			return
		case <-s.wake:
		case <-timerReady:
		}
		if timerReady != nil {
			timer.Stop()
		}
	}
}

func (s *Scheduler) runWorker() {
	for {
		occ := s.claim()
		if occ == nil {
			return
		}
		s.deliver(occ)
	}
}

func (s *Scheduler) claim() *timerOccurrence {
	s.mu.Lock()
	defer s.mu.Unlock()
	for !s.closed {
		if len(s.dispatchable) > 0 && !time.Now().Before(s.dispatchable[0].deadline) {
			occ := heap.Pop(&s.dispatchable).(*timerOccurrence)
			occ.entry.mu.Lock()
			occ.entry.pending = nil
			occ.entry.running = true
			occ.entry.mu.Unlock()
			s.wakeDeadlines()
			return occ
		}
		s.ready.Wait()
	}
	return nil
}

func (s *Scheduler) deliver(occ *timerOccurrence) {
	defer occ.finish()
	occ.callback(s, occ.entry)
}

func (occ *timerOccurrence) finish() {
	occ.releaseHold()
	entry := occ.entry
	entry.mu.Lock()
	entry.running = false
	next := entry.pending
	entry.mu.Unlock()
	if next != nil {
		next.owner.activate(next)
	}
}

func (s *Scheduler) activate(occ *timerOccurrence) {
	s.mu.Lock()
	defer s.mu.Unlock()
	occ.entry.mu.Lock()
	defer occ.entry.mu.Unlock()
	if s.closed || occ.entry.pending != occ || !occ.parked {
		return
	}
	// A rearm can have moved to another scheduler. Revalidate under that
	// owner's lock after releasing the prior callback's entry lock.
	heap.Remove(&s.parked, occ.index)
	occ.parked = false
	s.pushDispatchable(occ)
}
