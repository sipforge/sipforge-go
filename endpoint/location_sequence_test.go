package endpoint

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestLocationSequenceReusesRequestSlot(t *testing.T) {
	for _, withProvider := range []bool{false, true} {
		name := "built-in"
		if withProvider {
			name = "inline-provider"
		}
		t.Run(name, func(t *testing.T) {
			e := newEndpointTest(t, Config{Limits: EndpointLimits{LocationRequests: 1}})
			t.Cleanup(func() { _ = e.Close() })
			if withProvider {
				candidate := locationTestCandidate("fixture", "192.0.2.1:5060", TransportUDP)
				if err := e.SetLocationProvider(func(_ context.Context, _ RouteTarget, complete func([]LocationCandidate, error)) {
					complete([]LocationCandidate{candidate}, nil)
				}); err != nil {
					t.Fatal(err)
				}
			}
			ctx := t.Context()
			first, next := RouteTarget{Host: "192.0.2.1"}, RouteTarget{Host: "192.0.2.2"}
			var completed int
			if err := e.LocateSequence(ctx, first, func(candidates []LocationCandidate, err error) {
				if len(candidates) != 1 || err != nil {
					t.Fatalf("first outcome = %+v, %v", candidates, err)
				}
				completed++
				if err := e.SetLocationProvider(nil); !errors.Is(err, ErrLocationBusy) {
					t.Fatalf("provider replacement during completion = %v", err)
				}
				if err := e.LocateSequence(ctx, next, func(candidates []LocationCandidate, err error) {
					if len(candidates) != 1 || err != nil {
						t.Fatalf("next outcome = %+v, %v", candidates, err)
					}
					completed++
				}); err != nil {
					t.Fatalf("locate next target from completion = %v", err)
				}
			}); err != nil {
				t.Fatal(err)
			}
			if completed != 2 {
				t.Fatalf("inline sequence completed %d requests, want 2", completed)
			}
			if err := e.Locate(ctx, first, func(_ []LocationCandidate, err error) {
				if err != nil {
					t.Fatal(err)
				}
				if err := e.LocateSequence(ctx, next, func([]LocationCandidate, error) {
					t.Error("over-limit location completed")
				}); !errors.Is(err, ErrEndpointCapacity) {
					t.Fatalf("ordinary Locate released its slot during completion: %v", err)
				}
			}); err != nil {
				t.Fatal(err)
			}
			if err := e.SetLocationProvider(nil); err != nil {
				t.Fatalf("provider replacement after callbacks returned = %v", err)
			}
		})
	}
}

func TestLocationSequenceCloseWaitsForCompletion(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{LocationRequests: 1}})
	t.Cleanup(func() { _ = e.Close() })
	calls := locationTestDeferred(t, e, 2)
	entered, resumed, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resumed) })
	defer release()
	firstResult := make(chan locationTestOutcome, 1)
	if err := e.LocateSequence(t.Context(), RouteTarget{Host: "first.sequence.example.test"}, func(candidates []LocationCandidate, err error) {
		firstResult <- locationTestOutcome{candidates: candidates, err: err}
		close(entered)
		<-resumed
	}); err != nil {
		t.Fatal(err)
	}
	first := endpointAwait(t, calls)
	candidate := locationTestCandidate("fixture", "192.0.2.1:5060", TransportUDP)
	go func() {
		defer close(finished)
		first.complete([]LocationCandidate{candidate}, nil)
	}()
	endpointAwait(t, entered)
	if got := endpointAwait(t, firstResult); len(got.candidates) != 1 || got.candidates[0] != candidate || got.err != nil {
		t.Fatalf("claimed result = %+v", got)
	}
	if err := e.SetLocationProvider(nil); !errors.Is(err, ErrLocationBusy) {
		t.Fatalf("provider replacement with only an active completion = %v", err)
	}

	nextResult := make(chan locationTestOutcome, 1)
	if err := e.LocateSequence(t.Context(), RouteTarget{Host: "next.sequence.example.test"}, locationTestRecord(nextResult)); err != nil {
		t.Fatalf("admission while the first completion still runs = %v", err)
	}
	next := endpointAwait(t, calls)
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	if got := endpointAwait(t, nextResult); len(got.candidates) != 0 || !errors.Is(got.err, ErrEndpointClosed) {
		t.Fatalf("pending sequence shutdown result = %+v", got)
	}
	select {
	case err := <-closed:
		t.Fatalf("Close returned before the sequence completion: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	release()
	endpointAwait(t, finished)
	if err := endpointAwait(t, closed); err != nil {
		t.Fatal(err)
	}
	next.complete([]LocationCandidate{candidate}, nil)
	endpointQuiet(t, nextResult)
}

func TestLocationSequenceCallerCancellation(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{LocationRequests: 1}})
	t.Cleanup(func() { _ = e.Close() })
	calls := locationTestDeferred(t, e, 2)
	caller, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	first, next := RouteTarget{Host: "cancel.sequence.example.test"}, RouteTarget{Host: "next.sequence.example.test"}
	results := make(chan locationTestOutcome, 2)
	admission := make(chan error, 1)
	if err := e.LocateSequence(caller, first, func(candidates []LocationCandidate, err error) {
		results <- locationTestOutcome{candidates: candidates, err: err}
		admission <- e.LocateSequence(t.Context(), next, locationTestRecord(results))
	}); err != nil {
		t.Fatal(err)
	}
	original := endpointAwait(t, calls)
	cause := errors.New("stop first location")
	cancel(cause)
	if got := endpointAwait(t, results); len(got.candidates) != 0 || !errors.Is(got.err, cause) {
		t.Fatalf("caller cancellation result = %+v", got)
	}
	if err := endpointAwait(t, admission); err != nil {
		t.Fatalf("next admission from cancellation = %v", err)
	}
	continued := endpointAwait(t, calls)
	candidate := locationTestCandidate("fixture", "192.0.2.1:5060", TransportUDP)
	original.complete([]LocationCandidate{candidate}, nil)
	continued.complete([]LocationCandidate{candidate}, nil)
	if got := endpointAwait(t, results); len(got.candidates) != 1 || got.candidates[0] != candidate || got.err != nil {
		t.Fatalf("continued sequence result = %+v", got)
	}
	endpointQuiet(t, results)
}
