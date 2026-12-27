package socket

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
)

type seamCompletion struct {
	reg    *Registration
	op     *Operation
	result IOResult
}

func seamService(t *testing.T, limits IOLimits, concurrent bool) *IOService {
	t.Helper()
	s, err := NewIOService(limits, concurrent)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func seamRegister(t *testing.T, s *IOService) *Registration {
	t.Helper()
	r, err := s.RegisterConnect()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func seamAdmit(t *testing.T, r *Registration, op *Operation, lane ioLane, charge int, done Completion, run func(context.Context) IOResult) {
	t.Helper()
	result, pending, err := r.submit(context.Background(), op, IOAsync, lane, charge, done, run)
	if err != nil || !pending || result != (IOResult{}) {
		t.Fatalf("async admission = %+v, pending %t, %v", result, pending, err)
	}
}

func seamReject(t *testing.T, r *Registration, op *Operation, lane ioLane, charge int, done Completion, run func(context.Context) IOResult) error {
	t.Helper()
	result, pending, err := r.submit(context.Background(), op, IOAsync, lane, charge, done, run)
	if err == nil || pending || result != (IOResult{}) {
		t.Fatalf("rejected admission = %+v, pending %t, %v", result, pending, err)
	}
	return err
}

func seamTake[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	synctest.Wait()
	select {
	case value := <-ch:
		return value
	default:
		t.Fatal("expected activity at quiescence")
		var zero T
		return zero
	}
}

func seamQuiet[T any](t *testing.T, ch <-chan T) {
	t.Helper()
	synctest.Wait()
	select {
	case value := <-ch:
		t.Fatalf("unexpected activity at quiescence: %+v", value)
	default:
	}
}

func seamRecord(events chan<- seamCompletion) Completion {
	return func(r *Registration, op *Operation, result IOResult) {
		events <- seamCompletion{reg: r, op: op, result: result}
	}
}

func seamCheckCompletion(t *testing.T, got seamCompletion, r *Registration, op *Operation, count int, cause error) {
	t.Helper()
	if got.reg != r || got.op != op || got.result.Count != count || !errors.Is(got.result.Err, cause) {
		t.Fatalf("completion = %+v; want registration %p, operation %p, count %d, error %v", got, r, op, count, cause)
	}
}

func TestIOServiceAdmissionBoundsAndCrossServiceIdentity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := seamService(t, IOLimits{Registrations: 2, Operations: 2, Bytes: 5}, false)
		defer a.Close()
		b := seamService(t, IOLimits{Registrations: 1, Operations: 1, Bytes: 1}, false)
		defer b.Close()
		readWrite := seamRegister(t, a)
		other := seamRegister(t, a)
		foreign := seamRegister(t, b)
		if r, err := a.RegisterConnect(); r != nil || err == nil {
			t.Fatalf("registration budget admitted another owner: %v, %v", r, err)
		}

		var read, write, rejected Operation
		rdStarted, wrStarted := make(chan struct{}), make(chan struct{})
		rdRelease, wrRelease := make(chan struct{}), make(chan struct{})
		events := make(chan seamCompletion, 8)
		rejectionEffects := make(chan struct{}, 16)
		shouldNotRun := func(context.Context) IOResult {
			rejectionEffects <- struct{}{}
			return IOResult{}
		}
		shouldNotNotify := func(*Registration, *Operation, IOResult) { rejectionEffects <- struct{}{} }
		partial := errors.New("partial local stream transfer")
		applicationValue := "old"
		observedApplication := make(chan string, 1)
		seamAdmit(t, readWrite, &read, ioRead, 3, func(r *Registration, op *Operation, result IOResult) {
			observedApplication <- applicationValue
			events <- seamCompletion{reg: r, op: op, result: result}
		}, func(ctx context.Context) IOResult {
			close(rdStarted)
			select {
			case <-rdRelease:
				return IOResult{Count: 2, Err: partial}
			case <-ctx.Done():
				return IOResult{Err: ctx.Err()}
			}
		})
		seamTake(t, rdStarted)
		if !read.Pending() {
			t.Fatal("admitted read token became idle before I/O returned")
		}
		// seamReject checks that the foreign owner cannot reuse a live token.
		_ = seamReject(t, foreign, &read, ioRead, 1, shouldNotNotify, shouldNotRun)
		if err := seamReject(t, readWrite, &rejected, ioRead, 0, shouldNotNotify, shouldNotRun); !errors.Is(err, ErrIOCapacity) {
			t.Fatalf("occupied I/O direction error = %v, want capacity error", err)
		}
		if err := seamReject(t, readWrite, &rejected, ioWrite, 3, shouldNotNotify, shouldNotRun); !errors.Is(err, ErrIOCapacity) {
			t.Fatalf("byte budget rejection = %v, want capacity error", err)
		}
		if rejected.Pending() {
			t.Fatal("rejected work retained its operation token")
		}
		seamQuiet(t, rejectionEffects)

		seamAdmit(t, readWrite, &write, ioWrite, 2, seamRecord(events), func(ctx context.Context) IOResult {
			close(wrStarted)
			select {
			case <-wrRelease:
				return IOResult{Count: 2}
			case <-ctx.Done():
				return IOResult{Err: ctx.Err()}
			}
		})
		seamTake(t, wrStarted)
		if err := seamReject(t, other, &rejected, ioRead, 0, shouldNotNotify, shouldNotRun); !errors.Is(err, ErrIOCapacity) {
			t.Fatalf("service operation rejection = %v, want capacity error", err)
		}
		seamQuiet(t, rejectionEffects)

		close(wrRelease)
		seamCheckCompletion(t, seamTake(t, events), readWrite, &write, 2, nil)
		if write.Pending() || write.Cancel() {
			t.Fatal("completed token did not become idle")
		}
		inline, pending, err := other.submit(context.Background(), &rejected, IOInline, ioRead, 2, shouldNotNotify, func(context.Context) IOResult {
			if !rejected.Pending() {
				t.Error("inline token did not remain charged during execution")
			}
			return IOResult{Count: 1, Err: io.EOF}
		})
		if pending || err != nil || inline.Count != 1 || !errors.Is(inline.Err, io.EOF) || rejected.Pending() {
			t.Fatalf("inline result = %+v, pending %t, admission error %v", inline, pending, err)
		}
		seamQuiet(t, rejectionEffects)

		// The release channel synchronizes application data replacement
		// with I/O return and the eventual completion closure.
		applicationValue = "new"
		close(rdRelease)
		seamCheckCompletion(t, seamTake(t, events), readWrite, &read, 2, partial)
		if got := seamTake(t, observedApplication); got != "new" {
			t.Fatalf("completion observed application value %q; want replacement", got)
		}
		if read.Pending() || read.Cancel() {
			t.Fatal("delivered read token did not retire")
		}
		seamAdmit(t, foreign, &read, ioRead, 1, seamRecord(events), func(context.Context) IOResult { return IOResult{Count: 1} })
		seamCheckCompletion(t, seamTake(t, events), foreign, &read, 1, nil)
		seamQuiet(t, events)
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
		seamTake(t, a.Done())
	})
}

func TestIOServiceCallbackPolicyIsRegistrationLocalAndMutable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := seamService(t, IOLimits{Registrations: 2, Operations: 4, Bytes: 32}, false)
		defer s.Close()
		r := seamRegister(t, s)
		unrelated := seamRegister(t, s)
		var first, second, third, outer Operation
		firstEntered, secondEntered := make(chan struct{}), make(chan struct{})
		firstRelease, secondRelease := make(chan struct{}), make(chan struct{})
		abort := make(chan struct{})
		defer close(abort)
		rest := make(chan seamCompletion, 8)
		result := func(context.Context) IOResult { return IOResult{Count: 1} }
		seamAdmit(t, r, &first, ioRead, 1, func(*Registration, *Operation, IOResult) {
			close(firstEntered)
			select {
			case <-firstRelease:
			case <-abort:
			}
		}, result)
		seamTake(t, firstEntered)
		if !first.Pending() || first.Cancel() {
			t.Fatal("callback must retain the token, but cancellation cannot claim a dispatched result")
		}
		// Its I/O lane is free while the callback remains active.
		seamAdmit(t, r, &second, ioRead, 1, func(*Registration, *Operation, IOResult) {
			close(secondEntered)
			select {
			case <-secondRelease:
			case <-abort:
			}
		}, result)
		seamQuiet(t, secondEntered)
		seamAdmit(t, unrelated, &outer, ioRead, 1, seamRecord(rest), result)
		seamCheckCompletion(t, seamTake(t, rest), unrelated, &outer, 1, nil)

		r.SetConcurrentCallbacks(true)
		seamTake(t, secondEntered)
		if !first.Pending() || !second.Pending() {
			t.Fatal("concurrent callback releases identity before callback returns")
		}
		r.SetConcurrentCallbacks(false)
		seamAdmit(t, r, &third, ioWrite, 1, seamRecord(rest), result)
		seamQuiet(t, rest)
		close(firstRelease)
		seamQuiet(t, rest)
		close(secondRelease)
		seamCheckCompletion(t, seamTake(t, rest), r, &third, 1, nil)
		if first.Pending() || second.Pending() || third.Pending() {
			t.Fatal("callback operation still pending after delivery")
		}
	})
}

func TestIOServiceCancelBeforeDispatchAndCloseFromCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := seamService(t, IOLimits{Registrations: 1, Operations: 3, Bytes: 12}, false)
		defer s.Close()
		r := seamRegister(t, s)
		var first, canceled, retired Operation
		firstEntered, retiring := make(chan struct{}), make(chan error, 1)
		firstRelease, callbackRelease, abort := make(chan struct{}), make(chan struct{}), make(chan struct{})
		defer close(abort)
		events := make(chan seamCompletion, 8)
		seamAdmit(t, r, &first, ioRead, 1, func(*Registration, *Operation, IOResult) {
			close(firstEntered)
			select {
			case <-firstRelease:
			case <-abort:
			}
		}, func(context.Context) IOResult { return IOResult{} })
		seamTake(t, firstEntered)

		seamAdmit(t, r, &canceled, ioWrite, 4, func(reg *Registration, op *Operation, result IOResult) {
			events <- seamCompletion{reg, op, result}
			retiring <- errors.Join(reg.Close(), reg.Close(), s.Close())
			select {
			case <-callbackRelease:
			case <-abort:
			}
		}, func(context.Context) IOResult { return IOResult{Count: 3} })
		// I/O is finished but the serialized callback cannot claim its result.
		seamQuiet(t, events)
		if !canceled.Pending() || !canceled.Cancel() || canceled.Cancel() {
			t.Fatal("cancellation did not exclusively claim the waiting result")
		}

		active := make(chan struct{})
		seamAdmit(t, r, &retired, ioRead, 4, seamRecord(events), func(ctx context.Context) IOResult {
			close(active)
			<-ctx.Done()
			return IOResult{Err: ctx.Err()}
		})
		seamTake(t, active)
		close(firstRelease)
		seamCheckCompletion(t, seamTake(t, events), r, &canceled, 3, context.Canceled)
		if err := seamTake(t, retiring); err != nil {
			t.Fatal(err)
		}
		if !canceled.Pending() || canceled.Cancel() {
			t.Fatal("already claimed callback token has wrong lifetime")
		}
		seamQuiet(t, r.Done())
		seamQuiet(t, s.Done())
		var rejected Operation
		unwanted := make(chan struct{}, 2)
		if err := seamReject(t, r, &rejected, ioRead, 0, func(*Registration, *Operation, IOResult) {
			unwanted <- struct{}{}
		}, func(context.Context) IOResult {
			unwanted <- struct{}{}
			return IOResult{}
		}); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("retired registration rejection = %v, want closed error", err)
		}
		seamQuiet(t, unwanted)
		seamQuiet(t, events)
		close(callbackRelease)
		got := seamTake(t, events)
		if got.reg != r || got.op != &retired || got.result.Count != 0 || got.result.Err == nil {
			t.Fatalf("retirement completion = %+v", got)
		}
		seamTake(t, r.Done())
		seamTake(t, s.Done())
		seamQuiet(t, events)
		if first.Pending() || canceled.Pending() || retired.Pending() || rejected.Pending() {
			t.Fatal("retirement left an operation token pending")
		}
	})
}
