package endpoint

import (
	"bytes"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestTransactionTerminateUnansweredAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{EnableTransactions: true})
		defer e.Close()
		events := make(chan transactionIndexEvent, 8)
		in := transactionIndexReceived(t, e, transactionIndexRequest(
			"NOTIFY", "z9hG4bK-unanswered", "watch.example.test", "from-watch", "to-subscriber", "unanswered", 31,
		))
		tx, err := e.NewServerTransaction(in, transactionIndexOwner(events))
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Release()
		if err := tx.FeedRequest(in); err != nil {
			t.Fatal(err)
		}
		key := tx.Info().Key
		requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionReceive, TransactionNull, TransactionTrying, 0)
		if err := tx.TerminateUnansweredAfter(-time.Nanosecond, 500); !errors.Is(err, ErrInvalidTransaction) {
			t.Fatalf("negative-delay retirement = %v", err)
		}
		if err := tx.TerminateUnansweredAfter(time.Second, 500); err != nil {
			t.Fatal(err)
		}
		if err := tx.TerminateAfter(time.Second, 503); !errors.Is(err, ErrTransactionState) {
			t.Fatalf("second retirement = %v", err)
		}
		requireTransactionIndexHit(t, e, key, TransactionTrying)
		time.Sleep(time.Second) // Advance fake time to the retirement deadline.
		synctest.Wait()
		requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionTimerTermination, TransactionTrying, TransactionTerminated, 500)
		requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionTimerTermination, TransactionTerminated, TransactionDestroyed, 500)
		requireTransactionIndexMiss(t, e, key)
		if err := tx.TerminateUnansweredAfter(time.Second, 500); !errors.Is(err, ErrTransactionState) {
			t.Fatalf("retirement of a destroyed transaction = %v", err)
		}
	})
}

func TestTransactionTerminateUnansweredAfterWithoutTimerSlot(t *testing.T) {
	for _, tt := range []struct {
		name        string
		inCallback  bool
		queuedFinal bool
	}{
		{name: "idle lane"},
		{name: "owner callback", inCallback: true},
		{name: "queued final wins", inCallback: true, queuedFinal: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEndpointTest(t, Config{
					EnableTransactions: true, Limits: EndpointLimits{PendingTimers: 1}, TransactionTimers: inviteClientTestProfile(),
				})
				defer e.Close()
				fillerRequest := transactionIndexReceived(t, e, transactionIndexRequest(
					"OPTIONS", "z9hG4bK-occupied-slot", "watch.example.test", "from-watch", "", "occupy-slot", 33,
				))
				filler, err := e.NewServerTransaction(fillerRequest, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer filler.Release()
				if err := filler.TerminateAfter(time.Hour, 500); err != nil {
					t.Fatal(err)
				}
				events := make(chan transactionIndexEvent, 8)
				owner := transactionIndexOwner(events)
				schedule := func(tx *Transaction) {
					t.Helper()
					if err := tx.TerminateUnansweredAfter(time.Nanosecond, 500); !errors.Is(err, ErrEndpointCapacity) {
						t.Fatalf("positive retirement with full scheduler = %v", err)
					}
					if err := tx.TerminateAfter(0, 500); !errors.Is(err, ErrInvalidTransaction) {
						t.Fatalf("unconditional zero-delay retirement = %v", err)
					}
					if err := tx.TerminateUnansweredAfter(0, 500); err != nil {
						t.Fatalf("conditional retirement with full scheduler = %v", err)
					}
				}
				in := transactionIndexReceived(t, e, transactionIndexRequest(
					"NOTIFY", "z9hG4bK-no-timer-slot", "watch.example.test", "from-watch", "to-subscriber", "no-timer-slot", 34,
				))
				tx, err := e.NewServerTransaction(in, func(tx *Transaction, event TransactionEvent) {
					owner(tx, event)
					if event.Kind != TransactionReceive || !tt.inCallback {
						return
					}
					schedule(tx)
					if tx.Info().State != TransactionTrying {
						t.Fatal("conditional retirement interrupted the owner callback")
					}
					if tt.queuedFinal {
						tx.record.queueProtocolAction(func() {
							// The final's replay lifetime needs the scheduler slot.
							if err := filler.Terminate(500); err != nil {
								t.Fatal(err)
							}
							e.mu.Lock()
							tx.record.server.unreliable = true
							e.mu.Unlock()
							tx.record.completeServerResponse(481, time.Now(), TransportSendResult{}, nil)
						}, nil)
					}
				})
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Release()
				if err := tx.FeedRequest(in); err != nil {
					t.Fatal(err)
				}
				key := tx.Info().Key
				requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionReceive, TransactionNull, TransactionTrying, 0)
				if !tt.inCallback {
					schedule(tx)
				}
				if tt.queuedFinal {
					requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionTransmit, TransactionTrying, TransactionCompleted, 481)
					requireTransactionIndexHit(t, e, key, TransactionCompleted)
				} else {
					requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionLocalTermination, TransactionTrying, TransactionTerminated, 500)
					requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionLocalTermination, TransactionTerminated, TransactionDestroyed, 500)
					requireTransactionIndexMiss(t, e, key)
				}
				endpointQuiet(t, events)
			})
		})
	}
}

func TestTransactionTerminateUnansweredAfterPreservesWireReplay(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	captured := statelessReceiveFixture(t, e)
	wire := transactionIndexRequest(
		"NOTIFY", "z9hG4bK-answered-notify", peer.address.String(), "notifier", "subscriber", "answered-notify", 33,
	)
	peer.write(wire)
	in := endpointAwait(t, captured)
	defer in.Release()
	tx, err := e.NewServerTransaction(in, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Release()
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	if err := tx.TerminateUnansweredAfter(time.Hour, 500); err != nil {
		t.Fatal(err)
	}
	out, err := e.NewResponse(in, 481, "")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Release()
	result, pending, err := tx.SendResponse(t.Context(), out)
	if err != nil || pending || result.Err != nil {
		t.Fatalf("final response: %+v, pending=%t, err=%v", result, pending, err)
	}
	final := peer.read()
	// Deliver the deadline after the completed wire write without a real wait.
	tx.record.expireRetirement(500, true)
	requireTransactionIndexHit(t, e, tx.Info().Key, TransactionCompleted)
	peer.write(wire)
	if replay := peer.read(); !bytes.Equal(replay, final) {
		t.Fatalf("replayed NOTIFY response = %q, want %q", replay, final)
	}
}

func TestTransactionTerminateUnansweredAfterPreservesQueuedFinal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
		defer e.Close()
		events := make(chan transactionIndexEvent, 8)
		in := transactionIndexReceived(t, e, transactionIndexRequest(
			"NOTIFY", "z9hG4bK-before-retirement", "watch.example.test", "from-watch", "to-subscriber", "before-retirement", 32,
		))
		tx, err := e.NewServerTransaction(in, transactionIndexOwner(events))
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Release()
		if err := tx.FeedRequest(in); err != nil {
			t.Fatal(err)
		}
		key := tx.Info().Key
		requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionReceive, TransactionNull, TransactionTrying, 0)
		r := tx.record
		e.mu.Lock()
		r.server.unreliable = true
		hold := r.claimEventLaneLocked()
		e.mu.Unlock()
		released := false
		defer func() {
			if !released {
				r.releaseEventLane(hold)
			}
		}()
		if err := tx.TerminateUnansweredAfter(time.Second, 500); err != nil {
			t.Fatal(err)
		}
		// Model successful transport completion queued behind the current
		// callback while the transaction still reports Trying.
		r.queueProtocolAction(func() {
			r.completeServerResponse(200, time.Now(), TransportSendResult{}, nil)
		}, nil)
		time.Sleep(time.Second) // Advance fake time to the retirement deadline.
		synctest.Wait()
		e.mu.Lock()
		due := r.Lane.PendingRetirement().Kind
		e.mu.Unlock()
		if due != TransactionTimerTermination || tx.Info().State != TransactionTrying {
			t.Fatalf("retirement did not reach the occupied event lane: due=%v, state=%v", due, tx.Info().State)
		}

		released = true
		r.releaseEventLane(hold)
		requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionTransmit, TransactionTrying, TransactionCompleted, 200)
		requireTransactionIndexHit(t, e, key, TransactionCompleted)
		endpointQuiet(t, events)
		if err := tx.TerminateUnansweredAfter(time.Second, 500); !errors.Is(err, ErrTransactionState) {
			t.Fatalf("conditional retirement of answered server = %v", err)
		}
		if err := tx.TerminateAfter(time.Second, 503); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionTimerTermination, TransactionCompleted, TransactionTerminated, 503)
		requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionTimerTermination, TransactionTerminated, TransactionDestroyed, 503)
	})
}
