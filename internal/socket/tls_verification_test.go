package socket

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestTLSVerificationGateRetainsCapacityAfterTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(tlsVerificationGate, 1)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		type outcome struct {
			verdict bool
			err     error
		}
		result := make(chan outcome, 1)
		entered := make(chan struct{})
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		go func() {
			verdict, err := gate.run(ctx, func(_ context.Context, _ TLSInfo) error {
				close(entered)
				<-release
				return errors.New("late veto")
			}, TLSInfo{})
			result <- outcome{verdict, err}
		}()
		<-entered
		if got := <-result; got.verdict || !errors.Is(got.err, context.DeadlineExceeded) {
			t.Fatalf("first handshake result = %+v, want deadline only", got)
		}
		twice := func(_ context.Context, _ TLSInfo) error {
			t.Error("second verifier ran while capacity was occupied")
			return nil
		}
		if verdict, err := gate.run(t.Context(), twice, TLSInfo{}); verdict || !errors.Is(err, errTLSVerificationCapacity) {
			t.Fatalf("second handshake result = %t, %v, want capacity exhaustion only", verdict, err)
		}
		unblock()
		synctest.Wait()
		veto := errors.New("present veto")
		if verdict, err := gate.run(t.Context(), func(_ context.Context, _ TLSInfo) error { return veto }, TLSInfo{}); !verdict || !errors.Is(err, veto) {
			t.Fatalf("third handshake result = %t, %v, want veto", verdict, err)
		}
	})
}

type tlsOpaqueVerifierError []error

func (tlsOpaqueVerifierError) Error() string { return "custom verifier error" }
func (tlsOpaqueVerifierError) Is(error) bool { panic("library called verifier Is during settlement") }
func (tlsOpaqueVerifierError) Unwrap() error {
	panic("library unwrapped verifier error during settlement")
}

func TestTLSOutcomeCombinesCancellationWithOpaqueVerifierError(t *testing.T) {
	verifierErr := tlsOpaqueVerifierError{ErrIOCapacity}
	var info TLSInfo
	verdict := info.recordApplicationError(verifierErr)
	combined := tlsOutcomeError(context.Canceled, verdict)
	joined, ok := combined.(interface{ Unwrap() []error })
	if !ok || len(joined.Unwrap()) != 2 || joined.Unwrap()[0] != context.Canceled || joined.Unwrap()[1] != verdict { //nolint:errorlint // The join must contain both original errors in order.
		t.Fatal("settlement lost cancellation or verifier error")
	}
	if original := tlsOutcomeError(verdict, verdict); original != verdict { //nolint:errorlint // Identical causes must be returned without a join.
		t.Fatal("settlement duplicated the operation's original verdict")
	}
	if opaque := tlsOutcomeError(verifierErr, verifierErr); opaque == nil {
		t.Fatal("settlement lost non-comparable errors")
	}
}
