package routing_test

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/transport"
)

var (
	errTestLocatorClosed   = errors.New("owner closed the locator")
	errTestLocatorCapacity = errors.New("owner has no available location slots")
)

type locatorFixture struct {
	mu      sync.Mutex
	closed  bool
	locator *routing.Locator
}

func newLocatorFixture() *locatorFixture {
	f := new(locatorFixture)
	f.locator = routing.NewLocator(routing.LocatorConfig{
		Changed:        sync.NewCond(&f.mu),
		Closing:        func() bool { return f.closed },
		RequestLimit:   1,
		CandidateLimit: 1,
		ClosedError:    errTestLocatorClosed,
		CapacityError:  errTestLocatorCapacity,
	})
	return f
}

func (f *locatorFixture) pending() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.locator.PendingLocked()
}

func locatorTarget(host string) routing.Target {
	return routing.Target{Host: host, Transport: transport.UDP.Info()}
}

func locatorCandidate() routing.Candidate {
	return routing.Candidate{Name: "candidate.example.test", Address: netip.MustParseAddrPort("192.0.2.1:5060"), Transport: transport.UDP}
}

type locatorResult struct {
	candidates []routing.Candidate
	err        error
}

func observeLocation(results chan<- locatorResult) func([]routing.Candidate, error) {
	return func(candidates []routing.Candidate, err error) {
		results <- locatorResult{candidates, err}
	}
}

func receiveLocatorResult[T any](t *testing.T, events <-chan T, name string) T {
	t.Helper()
	select {
	case event := <-events:
		return event
	default:
		t.Fatalf("missing location event: %s", name)
		var zero T
		return zero
	}
}

func requireNoLocatorEvent[T any](t *testing.T, events <-chan T, name string) {
	t.Helper()
	select {
	case <-events:
		t.Fatalf("unexpected location event: %s", name)
	default:
	}
}

func TestLocatorCompletesInlineWithBoundedOwnedResult(t *testing.T) {
	f := newLocatorFixture()
	l := f.locator
	want := locatorCandidate()
	source := []routing.Candidate{want, {}}
	var called int
	if err := l.SetProvider(func(_ context.Context, target routing.Target, complete func([]routing.Candidate, error)) {
		called++
		if target != locatorTarget("inline.example.test") {
			t.Fatalf("provider received target %+v", target)
		}
		complete(source, nil)
		source[0] = routing.Candidate{}
	}); err != nil {
		t.Fatal(err)
	}
	outcomes := make(chan locatorResult, 2)
	rejected := make(chan locatorResult, 1)
	callback := func(candidates []routing.Candidate, got error) {
		if n := f.pending(); n != 1 {
			t.Fatalf("ordinary callback sees %d pending locations, want 1", n)
		}
		if err := l.Locate(t.Context(), locatorTarget("unused.example.test"), observeLocation(rejected), routing.LocateOptions{}); !errors.Is(err, errTestLocatorCapacity) {
			t.Fatalf("location during ordinary callback = %v, want capacity error", err)
		}
		if err := l.SetProvider(nil); !errors.Is(err, routing.ErrLocationBusy) {
			t.Fatalf("replacement during ordinary callback = %v, want busy error", err)
		}
		outcomes <- locatorResult{candidates, got}
	}
	if err := l.Locate(t.Context(), locatorTarget("inline.example.test"), callback, routing.LocateOptions{}); err != nil {
		t.Fatal(err)
	}
	if result := receiveLocatorResult(t, outcomes, "inline completion"); result.err != nil || !slices.Equal(result.candidates, []routing.Candidate{want}) {
		t.Fatalf("provider result = %+v, want one owned candidate %+v", result, want)
	}
	requireNoLocatorEvent(t, rejected, "completion after an admission refusal")
	if called != 1 || f.pending() != 0 {
		t.Fatalf("after inline completion: provider calls %d, pending %d", called, f.pending())
	}
	if err := l.SetProvider(nil); err != nil {
		t.Fatalf("replace provider after inline completion: %v", err)
	}
}

func TestLocatorCapacityCancellationAndStaleResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newLocatorFixture()
		l := f.locator
		provider := make(chan func([]routing.Candidate, error), 3)
		if err := l.SetProvider(func(_ context.Context, _ routing.Target, complete func([]routing.Candidate, error)) {
			provider <- complete
		}); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		first := make(chan locatorResult, 2)
		second := make(chan locatorResult, 2)
		target := locatorTarget("deferred.example.test")
		if err := l.Locate(ctx, target, observeLocation(first), routing.LocateOptions{}); err != nil {
			t.Fatal(err)
		}
		stale := receiveLocatorResult(t, provider, "first provider invocation")
		if err := l.Locate(t.Context(), target, observeLocation(second), routing.LocateOptions{}); !errors.Is(err, errTestLocatorCapacity) {
			t.Fatalf("second Locate during first operation = %v, want capacity error", err)
		}
		requireNoLocatorEvent(t, provider, "provider called on admission failure")
		requireNoLocatorEvent(t, second, "failure invoked admission callback")

		cause := errors.New("caller stopped waiting")
		cancel(cause)
		synctest.Wait()
		if result := receiveLocatorResult(t, first, "cancellation completion"); len(result.candidates) != 0 ||
			!errors.Is(result.err, cause) || !errors.Is(result.err, context.Canceled) {
			t.Fatalf("cancellation result = %+v, want empty candidates and both cancellation causes", result)
		}
		if f.pending() != 0 {
			t.Fatal("cancellation failed to release its location slot")
		}
		if err := l.Locate(t.Context(), target, observeLocation(second), routing.LocateOptions{}); err != nil {
			t.Fatal(err)
		}
		current := receiveLocatorResult(t, provider, "reused slot provider invocation")
		want := []routing.Candidate{locatorCandidate()}
		stale(want, nil)
		requireNoLocatorEvent(t, first, "late completion of canceled request")
		requireNoLocatorEvent(t, second, "late completion delivered to reused slot")
		if n := f.pending(); n != 1 {
			t.Fatalf("stale completion changed pending count to %d", n)
		}
		current(want, nil)
		current(nil, errors.New("duplicate result"))
		if result := receiveLocatorResult(t, second, "completion of admitted retry"); result.err != nil || !slices.Equal(result.candidates, want) {
			t.Fatalf("retried result = %+v, want %+v", result, want)
		}
		requireNoLocatorEvent(t, second, "duplicate provider result")
		l.Wait()
	})
}

func TestLocatorSequenceReusesSlotAndShutdownJoinsCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newLocatorFixture()
		l := f.locator
		provider := make(chan func([]routing.Candidate, error), 3)
		if err := l.SetProvider(func(_ context.Context, _ routing.Target, complete func([]routing.Candidate, error)) {
			provider <- complete
		}); err != nil {
			t.Fatal(err)
		}
		allowReturn := make(chan struct{})
		finish := sync.OnceFunc(func() { close(allowReturn) })
		defer finish()
		nextResults := make(chan locatorResult, 2)
		type sequenceResult struct {
			initial, changeProvider, next error
		}
		started := make(chan sequenceResult, 1)
		if err := l.Locate(t.Context(), locatorTarget("first.example.test"), func(_ []routing.Candidate, err error) {
			changeProvider := l.SetProvider(nil)
			next := l.Locate(t.Context(), locatorTarget("second.example.test"), observeLocation(nextResults), routing.LocateOptions{})
			started <- sequenceResult{err, changeProvider, next}
			<-allowReturn
		}, routing.LocateOptions{Sequence: true}); err != nil {
			t.Fatal(err)
		}
		first := receiveLocatorResult(t, provider, "initial provider invocation")
		go first([]routing.Candidate{locatorCandidate()}, nil)
		synctest.Wait()
		if got := receiveLocatorResult(t, started, "sequence callback admission"); got.initial != nil || got.next != nil ||
			!errors.Is(got.changeProvider, routing.ErrLocationBusy) {
			t.Fatalf("sequence callback admission or provider guard = %+v", got)
		}
		next := receiveLocatorResult(t, provider, "sequence successor provider invocation")
		if n := f.pending(); n != 1 {
			t.Fatalf("pending locations = %d, want the successor only", n)
		}
		if err := l.SetProvider(nil); !errors.Is(err, routing.ErrLocationBusy) {
			t.Fatalf("provider replacement during active callbacks = %v, want busy error", err)
		}

		var cancelPending func()
		func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.closed = true
			cancelPending = l.PrepareShutdownLocked()
		}()
		rejected := make(chan locatorResult, 1)
		if err := l.Locate(t.Context(), locatorTarget("closed.example.test"), observeLocation(rejected), routing.LocateOptions{}); !errors.Is(err, errTestLocatorClosed) {
			t.Fatalf("admission after shutdown claim = %v, want owner-closed error", err)
		}
		cancelPending()
		waited := make(chan struct{})
		go func() {
			l.Wait()
			close(waited)
		}()
		synctest.Wait()
		if got := receiveLocatorResult(t, nextResults, "shutdown cancellation"); !errors.Is(got.err, errTestLocatorClosed) || len(got.candidates) != 0 {
			t.Fatalf("pending request at shutdown = %+v, want owner-closed error and no candidates", got)
		}
		if n := f.pending(); n != 0 {
			t.Fatalf("pending after shutdown cancellation = %d, want no pending requests", n)
		}
		requireNoLocatorEvent(t, waited, "Wait returned while sequence callback was running")
		next([]routing.Candidate{locatorCandidate()}, nil)
		requireNoLocatorEvent(t, nextResults, "stale provider result after shutdown")
		requireNoLocatorEvent(t, rejected, "callback after closed admission")
		finish()
		synctest.Wait()
		receiveLocatorResult(t, waited, "Wait returns after callback")
	})
}
