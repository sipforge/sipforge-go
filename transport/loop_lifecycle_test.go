package transport_test

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/transport"
)

func TestLoopLifecycleKeepsDelayedReceiveAfterSuccessfulSend(t *testing.T) {
	life := transport.NewLoopLifecycle()
	if life.Committed() {
		t.Fatal("new delivery is already committed")
	}
	life.Commit(transport.LoopReceive|transport.LoopComplete, false, true)
	if !life.Committed() {
		t.Fatal("accepted delivery did not commit")
	}

	checkLoopClaim(t, &life, transport.LoopComplete, nil, nil, false, transport.LoopComplete, nil)
	checkLoopClaim(t, &life, transport.LoopComplete, nil, nil, false, 0, nil)
	checkLoopClaim(t, &life, 0, errors.New("caller canceled after completion"), nil, true, 0, nil)
	for range 3 {
		if life.Finish() {
			t.Fatal("successful send and its watcher released the delayed receive")
		}
	}
	checkLoopClaim(t, &life, transport.LoopReceive, nil, nil, true, transport.LoopReceive, nil)
	checkLoopClaim(t, &life, transport.LoopReceive, nil, nil, false, 0, nil)
	if !life.Finish() {
		t.Fatal("delayed receive left the delivery's final hold charged")
	}
}

func TestLoopLifecycleDefersCompletionWhileInlineReceiveRuns(t *testing.T) {
	for _, tc := range []struct {
		name     string
		canceled bool
	}{
		{name: "timer delivery"},
		{name: "opaque caller cancellation", canceled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			life := transport.NewLoopLifecycle()
			life.Commit(transport.LoopComplete, true, tc.canceled)
			var cause error
			if tc.canceled {
				checkLoopClaim(t, &life, transport.LoopComplete, nil, nil, true, 0, nil)
				cause = new(loopCallerCause)
				checkLoopClaim(t, &life, 0, cause, nil, true, 0, nil)
			} else {
				checkLoopClaim(t, &life, transport.LoopComplete, nil, nil, false, 0, nil)
			}
			if !life.FinishInlineReceive() {
				t.Fatal("ending inline receive lost the deferred completion")
			}
			checkLoopClaim(t, &life, transport.LoopComplete, nil, nil, tc.canceled, transport.LoopComplete, cause)
			checkLoopClaim(t, &life, transport.LoopComplete, nil, nil, tc.canceled, 0, nil)
			if life.Finish() {
				t.Fatal("delivery finalized while a completion was still active")
			}
			if tc.canceled && life.Finish() {
				t.Fatal("delivery finalized before the final cancellation-path hold was released")
			}
			if !life.Finish() {
				t.Fatal("delivery retained a hold after all work finished")
			}
		})
	}
}

func TestLoopLifecycleShutdownWinsPendingCancellationAndDrainsOnce(t *testing.T) {
	life := transport.NewLoopLifecycle()
	both := transport.LoopReceive | transport.LoopComplete
	life.Commit(both, false, true)
	if life.Finish() {
		t.Fatal("submitter released a delivery with pending receive and completion")
	}

	canceled := new(loopCallerCause)
	shutdown := errors.New("endpoint closed")
	checkLoopClaim(t, &life, transport.LoopReceive, canceled, shutdown, true, both, shutdown)
	checkLoopClaim(t, &life, transport.LoopComplete, canceled, shutdown, true, 0, nil)
	if life.Finish() {
		t.Fatal("terminal claim failed to preserve the watcher's hold")
	}
	if !life.Finish() {
		t.Fatal("terminal delivery leaked a hold")
	}
}

type loopCallerCause struct{}

func (*loopCallerCause) Error() string { panic("loop lifecycle formatted the caller's error") }

func (*loopCallerCause) Is(error) bool { panic("loop lifecycle inspected the caller's error") }

func checkLoopClaim(t *testing.T, life *transport.LoopLifecycle, event transport.LoopEvent, cause, shutdown error, contextDone bool, want transport.LoopEvent, wantCause error) {
	t.Helper()
	got, gotCause := life.Claim(event, cause, shutdown, contextDone)
	sameCause := gotCause == wantCause //nolint:errorlint // The claim must forward the original termination cause.
	if got != want || !sameCause {
		t.Fatalf("claim for %v delivered %v with expected cause %t, want %v", event, got, sameCause, want)
	}
}
