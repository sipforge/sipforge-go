package transport_test

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/transport"
)

func TestSendQueueSharesInlineAndDeferredWriteLane(t *testing.T) {
	var q transport.SendQueue[string]
	if q.Len() != 0 || q.Writing() || q.Cancel("absent") {
		t.Fatal("zero queue contains pending or claimed work")
	}
	checkSendClaim(t, &q, transport.StreamConnected, true, false, false, nil, "", nil, true)
	if !q.Admit("inline", true) || !q.Writing() || q.Len() != 0 {
		t.Fatal("inline send did not claim the empty lane")
	}
	if q.Admit("first", true) || q.Admit("discard", false) || q.Admit("last", true) || q.Len() != 3 {
		t.Fatal("new sends bypassed the claimed lane")
	}
	if !q.Cancel("discard") || q.Cancel("discard") || q.Cancel("inline") || q.Len() != 2 {
		t.Fatal("cancellation did not remove exactly one pending send")
	}
	checkSendClaim(t, &q, transport.StreamConnected, true, false, false, nil, "", nil, true)
	q.FinishWrite()
	if q.Writing() || q.Admit("next", true) || q.Len() != 3 {
		t.Fatal("a new inline send bypassed queued sends")
	}

	for _, want := range []string{"first", "last", "next"} {
		checkSendClaim(t, &q, transport.StreamConnected, true, false, false, nil, want, nil, false)
		if !q.Writing() || q.Cancel(want) {
			t.Fatalf("pending claim of %q did not reserve the lane exclusively", want)
		}
		checkSendClaim(t, &q, transport.StreamConnected, true, false, false, nil, "", nil, true)
		q.FinishWrite()
	}
	if q.Len() != 0 || q.Writing() {
		t.Fatal("draining sends did not return to idle")
	}
	checkSendClaim(t, &q, transport.StreamConnected, true, false, false, nil, "", nil, true)
}

func TestSendQueueWaitsForPublicationAndDrainsWithTerminalCause(t *testing.T) {
	var q transport.SendQueue[string]
	if q.Admit("first", false) || q.Admit("second", false) || q.Admit("third", false) {
		t.Fatal("a deferred submission wrote inline")
	}
	cause := errors.New("stream disconnected locally")
	checkSendClaim(t, &q, transport.StreamConnecting, true, false, false, nil, "", nil, true)
	checkSendClaim(t, &q, transport.StreamConnected, false, false, false, nil, "", nil, true)
	checkSendClaim(t, &q, transport.StreamConnected, true, false, true, nil, "", nil, true)
	checkSendClaim(t, &q, transport.StreamDisconnected, false, false, true, cause, "", nil, true)
	if q.Len() != 3 || q.Writing() {
		t.Fatal("a blocked claim removed work or reserved the write lane")
	}

	checkSendClaim(t, &q, transport.StreamConnected, true, false, false, nil, "first", nil, false)
	checkSendClaim(t, &q, transport.StreamDisconnected, false, true, true, cause, "", nil, true)
	q.FinishWrite()

	checkSendClaim(t, &q, transport.StreamDisconnected, false, true, true, cause, "second", cause, false)
	checkSendClaim(t, &q, transport.StreamDisconnected, false, true, true, nil, "third", transport.ErrUnavailable, false)
	checkSendClaim(t, &q, transport.StreamDisconnected, false, true, true, cause, "", nil, false)
	if q.Len() != 0 || q.Writing() {
		t.Fatal("terminal drain left pending work or a claimed write")
	}
}

func checkSendClaim(t *testing.T, q *transport.SendQueue[string], phase transport.StreamState, ready, terminalReady, closing bool, cause error, want string, wantErr error, wantWait bool) {
	t.Helper()
	got, err, wait := q.Claim(phase, ready, terminalReady, closing, cause)
	if got != want || err != wantErr || wait != wantWait { //nolint:errorlint // The claim must forward the original termination cause.
		t.Fatalf("claim (phase %v, ready %t, terminal ready %t, closing %t) = (%q, %v, %t), want (%q, %v, %t)",
			phase, ready, terminalReady, closing, got, err, wait, want, wantErr, wantWait)
	}
}
