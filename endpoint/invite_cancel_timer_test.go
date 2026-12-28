package endpoint

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func inviteCancelPrepared(t *testing.T, tx *Transaction) *SendContext {
	t.Helper()
	out, err := tx.PrepareCancel()
	if err != nil || out == nil {
		t.Fatalf("prepare CANCEL = %v, %v", out, err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	return out
}

func inviteCancelProtocolDeadline(t *testing.T, tx *Transaction) time.Time {
	t.Helper()
	timer := &tx.record.protocolTimer
	deadline, ok := timer.Deadline()
	if !ok {
		t.Fatal("transaction has no scheduled protocol deadline")
	}
	return deadline
}

func expireCancelClientAt(t *testing.T, tx *Transaction, deadline time.Time) {
	t.Helper()
	r := tx.record
	e := r.endpoint
	e.mu.Lock()
	if err := r.waitEventLaneLocked(); err != nil {
		e.mu.Unlock()
		t.Fatalf("claim CANCEL timer test lane = %v", err)
	}
	hold := r.claimEventLaneLocked()
	e.mu.Unlock()
	defer r.releaseEventLane(hold)
	r.expireNonInviteClient(deadline)
}

func TestInviteCancelWaitDeadlineIsIndependent(t *testing.T) {
	for _, outcome := range []string{"cancel-200", "cancel-times-out", "invite-proceeding-timeout", "invite-final"} {
		t.Run(outcome, func(t *testing.T) {
			profile := inviteClientTestProfile()
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, false)
			invite := newInviteClientTestTransaction(t, e, outcome)
			invite.options.UseConfiguredTimeouts = true
			original, _, _ := invite.submit(t, peer)
			callingDeadline := invite.timers().timeout
			inviteClientTestReply(t, peer, original, 180, "cancel-wait")
			invite.requireReceived(t, TransactionCalling, TransactionProceeding, 180, "cancel-wait")
			if !invite.timers().timeout.IsZero() {
				t.Fatal("first provisional did not clear the INVITE Calling timeout")
			}
			const cancelTimeout = 11 * time.Second
			if err := e.SetTransactionTimers(TransactionTimers{T1: time.Second, TD: cancelTimeout}); err != nil {
				t.Fatal(err)
			}
			out := inviteCancelPrepared(t, invite.tx)
			events := make(chan TransactionEvent, 8)
			before := time.Now()
			cancel, err := invite.tx.StartCancel(t.Context(), out, TransactionClientOptions{}, func(_ *Transaction, event TransactionEvent) {
				event.Receive = nil
				events <- event
			})
			after := time.Now()
			if err != nil || cancel == nil || out.Message() != nil {
				t.Fatalf("start CANCEL = %v, %v, caller live %t", cancel, err, out.Message() != nil)
			}
			t.Cleanup(cancel.Release)
			request, err := sip.Parse(peer.read())
			if err != nil || request.Method().Kind() != sip.MethodCancel {
				t.Fatalf("sent CANCEL = %v, %v", request, err)
			}
			if got := endpointAwait(t, events); got.Kind != TransactionTransmit || got.State != TransactionCalling {
				t.Fatalf("CANCEL transmit event = %+v", got)
			}
			deadline := inviteCancelProtocolDeadline(t, invite.tx)
			requireInviteClientDeadline(t, deadline, before, after, 64*profile.T1)
			cTimer := nonInviteClientTimers(e, cancel).timeoutAt
			requireInviteClientDeadline(t, cTimer, before, after, cancelTimeout)
			if !cTimer.Before(callingDeadline) || !callingDeadline.Before(deadline) {
				t.Fatalf("want separate CANCEL F, INVITE B and cancellation deadline, got %v, %v, %v", cTimer, callingDeadline, deadline)
			}

			if outcome == "cancel-times-out" {
				expireCancelClientAt(t, cancel, cTimer)
				if got := endpointAwait(t, events); got.State != TransactionTerminated || !errors.Is(got.Err, ErrTransactionTimeout) {
					t.Fatalf("CANCEL timeout = %+v", got)
				}
			} else {
				inviteClientTestReply(t, peer, request, 200, "cancel-wait")
				if got := endpointAwait(t, events); got.Kind != TransactionReceive || got.State != TransactionCompleted || got.StatusCode != 200 {
					t.Fatalf("CANCEL completion = %+v", got)
				}
			}
			if got := invite.tx.Info(); got.State != TransactionProceeding || got.StatusCode != 180 {
				t.Fatalf("INVITE state after CANCEL's outcome = %+v", got)
			}
			invite.requireNoEvent(t)
			switch outcome {
			case "invite-proceeding-timeout":
				if err := invite.tx.SetInviteProceedingTimeout(9 * time.Second); err != nil {
					t.Fatal(err)
				}
				invite.expireAt(t, invite.timers().timeout)
				invite.requireRetired(t, TransactionProceeding, 408, ErrTransactionTimeout)
			case "invite-final":
				inviteClientTestReply(t, peer, original, 487, "cancel-wait")
				invite.requireReceived(t, TransactionProceeding, TransactionCompleted, 487, "cancel-wait")
				requireInviteClientACK(t, peer, "cancel-wait")
				invite.expireAt(t, invite.timers().retain)
				invite.requireRetired(t, TransactionCompleted, 487, nil)
			default:
				if outcome == "cancel-200" {
					if err := invite.tx.SetInviteProceedingTimeout(2 * 64 * profile.T1); err != nil {
						t.Fatal(err)
					}
					if got := inviteCancelProtocolDeadline(t, invite.tx); !got.Before(invite.timers().timeout) {
						t.Fatalf("later Proceeding deadline displaced cancellation timer, scheduled %v", got)
					}
				}
				invite.expireAt(t, deadline.Add(-time.Millisecond))
				invite.requireNoEvent(t)
				invite.expireAt(t, deadline.Add(time.Millisecond))
				invite.requireRetired(t, TransactionProceeding, 0, ErrInviteCancelled)
			}
			peer.requireQuiet()
		})
	}
}

type inviteCancelStartResult struct {
	tx  *Transaction
	err error
}

func TestInviteCancelStartsFromProvisionalCallback(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	invite := newInviteClientTestTransaction(t, e, "provisional-callback-cancel")
	callback := invite.options.OnResponse
	started := make(chan inviteCancelStartResult, 1)
	prepared := make(chan *SendContext, 1)
	ctx := t.Context()
	invite.options.OnResponse = func(tx *Transaction, in *ReceiveContext) {
		if in.Message().StatusCode() == 180 {
			c, err := tx.StartCancel(ctx, <-prepared, TransactionClientOptions{}, nil)
			started <- inviteCancelStartResult{c, err}
		}
		callback(tx, in)
	}
	original, _, _ := invite.submit(t, peer)
	out := inviteCancelPrepared(t, invite.tx)
	prepared <- out
	inviteClientTestReply(t, peer, original, 180, "callback-cancel")
	got := endpointAwait(t, started)
	if got.err != nil || got.tx == nil || out.Message() != nil {
		t.Fatalf("start CANCEL from callback = %+v, caller live %t", got, out.Message() != nil)
	}
	t.Cleanup(got.tx.Release)
	request, err := sip.Parse(peer.read())
	if err != nil || request.Method().Kind() != sip.MethodCancel {
		t.Fatalf("callback did not send a CANCEL, got %v, %v", request, err)
	}
	invite.requireReceived(t, TransactionCalling, TransactionProceeding, 180, "callback-cancel")
}

func TestInviteCancelRejectedAdmissionReleasesScheduledRetirement(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	invite := newInviteClientTestTransaction(t, e, "cancel-rollback")
	key := invite.initial.Key
	key = key.WithMethod("CANCEL")
	refused := errors.New("test refused encoded CANCEL")
	var discarded *Transaction
	_, err := e.RegisterModule(Module{Name: "cancel-rollback-gate", EncodedRequest: func(out *SendContext) error {
		if out.Message().Method().Kind() != sip.MethodCancel || discarded != nil {
			return nil
		}
		discarded = e.FindTransaction(key)
		if discarded == nil {
			return errors.New("CANCEL transaction was invisible during encoded hook")
		}
		if err := discarded.TerminateAfter(time.Hour, 0); err != nil {
			return err
		}
		return refused
	}})
	if err != nil {
		t.Fatal(err)
	}
	original, _, _ := invite.submit(t, peer)
	inviteClientTestReply(t, peer, original, 180, "cancel-rollback")
	invite.requireReceived(t, TransactionCalling, TransactionProceeding, 180, "cancel-rollback")
	out := inviteCancelPrepared(t, invite.tx)
	cancel, err := invite.tx.StartCancel(t.Context(), out, TransactionClientOptions{}, nil)
	if discarded != nil {
		t.Cleanup(discarded.Release)
	}
	if cancel != nil {
		t.Cleanup(cancel.Release)
	}
	if cancel != nil || !errors.Is(err, refused) || out.Message() == nil || discarded == nil {
		t.Fatalf("refused CANCEL = %v, %v, caller live %t, observed transaction %v", cancel, err, out.Message() != nil, discarded)
	}
	if discarded.record.retirement.Active() || discarded.Info().State != TransactionDestroyed {
		t.Fatal("discarded CANCEL retained its scheduled retirement")
	}
	requireTransactionIndexMiss(t, e, key)
	retry, err := invite.tx.StartCancel(t.Context(), out, TransactionClientOptions{}, nil)
	if err != nil || retry == nil || out.Message() != nil {
		t.Fatalf("retry CANCEL = %v, %v, caller live %t", retry, err, out.Message() != nil)
	}
	t.Cleanup(retry.Release)
	request, err := sip.Parse(peer.read())
	if err != nil || request.Method().Kind() != sip.MethodCancel {
		t.Fatalf("retry did not send a CANCEL, got %v, %v", request, err)
	}
}

func TestInviteCancelDerivedRequestRequiresInviteSubmission(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	spec := preparationRequest(t)
	spec.Method = preparationMethod(t, []byte("INVITE"))
	spec.TargetText = []byte("sip:" + peer.address.String())
	original := preparationSend(t, e, spec)
	t.Cleanup(func() {
		if original.Message() != nil {
			original.Release()
		}
	})
	invite, err := e.NewInviteClientTransaction(original, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(invite.Release)
	result, pending, err := invite.SendInvite(t.Context(), original, peer.transport, peer.address, InviteClientOptions{})
	if err != nil || pending || result.Err != nil {
		t.Fatalf("submit INVITE = %+v, pending %t, %v", result, pending, err)
	}
	peer.read()
	out := inviteCancelPrepared(t, invite)
	retained := out.Retain()
	t.Cleanup(func() {
		if retained.Message() != nil {
			retained.Release()
		}
	})
	before := encodePrepared(t, out.Message())
	for _, use := range []struct {
		name string
		call func() (*Transaction, error)
	}{
		{"register", func() (*Transaction, error) { return e.NewClientTransaction(retained, nil) }},
		{"start", func() (*Transaction, error) { return e.StartClientTransaction(t.Context(), retained, nil) }},
		{"stateless", func() (*Transaction, error) {
			_, _, err := e.SendRequest(t.Context(), retained, StatelessOptions{Transport: peer.transport}, nil)
			return nil, err
		}},
		{"transport", func() (*Transaction, error) {
			_, _, err := peer.transport.Send(t.Context(), retained, peer.address, nil)
			return nil, err
		}},
	} {
		tx, err := use.call()
		if tx != nil {
			t.Cleanup(tx.Release)
		}
		if tx != nil || err == nil || retained.Message() == nil || !bytes.Equal(before, encodePrepared(t, retained.Message())) {
			t.Fatalf("%s derived CANCEL in Calling = %v, %v, caller live %t", use.name, tx, err, retained.Message() != nil)
		}
	}
	peer.requireQuiet()
}

func TestInviteCancelAdmissionLosesToFinalWhileEncoding(t *testing.T) {
	for _, reliable := range []bool{false, true} {
		name := "UDP"
		if reliable {
			name = "TCP"
		}
		t.Run(name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
			t.Cleanup(func() { _ = e.Close() })
			entered := make(chan struct{})
			unblocked := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(unblocked) })
			t.Cleanup(unblock)
			_, err := e.RegisterModule(Module{Name: "cancel-encoding-gate", EncodedRequest: func(out *SendContext) error {
				if out.Message().Method().Kind() == sip.MethodCancel {
					close(entered)
					<-unblocked
				}
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			peer := newInviteClientTestPeer(t, e, reliable)
			invite := newInviteClientTestTransaction(t, e, name+"-final-wins")
			original, _, _ := invite.submit(t, peer)
			inviteClientTestReply(t, peer, original, 180, "final-wins")
			invite.requireReceived(t, TransactionCalling, TransactionProceeding, 180, "final-wins")
			out := inviteCancelPrepared(t, invite.tx)
			// Run start independently so a real network final can win while
			// the CANCEL is frozen but has not reached socket admission.
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			var got inviteCancelStartResult
			go func() {
				defer close(done)
				tx, err := invite.tx.StartCancel(ctx, out, TransactionClientOptions{}, nil)
				got = inviteCancelStartResult{tx, err}
			}()
			t.Cleanup(func() {
				cancel()
				unblock()
				<-done
			})
			endpointAwait(t, entered)
			inviteClientTestReply(t, peer, original, 200, "final-wins")
			invite.requireReceived(t, TransactionProceeding, TransactionAccepted, 200, "final-wins")
			unblock()
			endpointAwait(t, done)
			if got.tx != nil {
				t.Cleanup(got.tx.Release)
			}
			if got.tx != nil || !errors.Is(got.err, ErrTransactionState) || out.Message() == nil {
				t.Fatalf("CANCEL after final won = %+v, caller live %t", got, out.Message() != nil)
			}
			peer.requireQuiet()
		})
	}
}
