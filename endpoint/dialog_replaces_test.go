package endpoint

import (
	"bytes"
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func TestReplacesLookupRetainedIdentityAndCaseCollision(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	const callID = "Call-A@replaces.example.test"
	target, err := sip.ParseURI([]byte("sip:remote@replaces.example.test"), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	newBranch := func(local string, invite bool) *Dialog {
		t.Helper()
		e.mu.Lock()
		d, err := e.registerDialogLocked(DialogInfo{
			Key:    DialogKey{CallID: callID, LocalTag: local, RemoteTag: "Remote"},
			State:  DialogEarly,
			Role:   TransactionClient,
			Target: target.Clone(),
		}, 0)
		if d != nil {
			if invite {
				d.record.activity.BeginInvite()
			}
		}
		e.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Release)
		return d
	}
	terminate := func(d *Dialog) {
		e.mu.Lock()
		d.record.terminateLocked()
		e.mu.Unlock()
	}
	verify := func(call string, status int) ReplacesVerification {
		t.Helper()
		wire := []byte("INVITE sip:local@replaces.example.test SIP/2.0\r\nReplaces: " + call + ";to-tag=NEAR;from-tag=remote\r\nContent-Length: 0\r\n\r\n")
		message, err := sip.Parse(wire)
		if err != nil {
			t.Fatal(err)
		}
		result, err := e.VerifyReplaces(&ReceiveContext{endpoint: e, message: message, wire: wire})
		if err != nil || result.StatusCode != status || (result.Dialog != nil) != (status == 0) {
			result.Release()
			t.Fatalf("VerifyReplaces = %+v, %v, want status %d", result, err, status)
		}
		return result
	}
	original := newBranch("Near", true)
	if found := e.FindDialog(DialogKey{CallID: callID, LocalTag: "NEAR", RemoteTag: "remote"}); found != nil {
		found.Release()
		t.Fatal("ordinary dialog lookup unexpectedly folded tags")
	}
	verify("call-A@replaces.example.test", 481)
	guard := verify(callID, 0)
	t.Cleanup(guard.Release)
	if got := guard.Dialog.Info().Key; got != original.Info().Key {
		t.Fatalf("guard owns %+v, want %+v", got, original.Info().Key)
	}
	if _, err := original.ReplacesHeader(false); err == nil {
		t.Fatal("outgoing replacement accepted the locally originated early dialog")
	}
	collision := newBranch("nEar", false)
	verify(callID, 481)
	terminate(collision)
	verify(callID, 481)
	collision.Release()
	terminate(original)
	original.Release()
	verify(callID, 603)
	guard.Release()
	verify(callID, 481)
}

func TestReplacesPeerBYEEndsInviteUsageAtLocalAcceptance(t *testing.T) {
	for _, mode := range []string{"transaction", "composite", "stateless"} {
		t.Run(mode, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, false)
			dialog, _ := createReplacesCallerDialog(t, e, peer, 200)
			key := dialog.Info().Key
			const refusedSequence, acceptedSequence = 71, 72
			chooseStatus := func(sequence uint32) int {
				if sequence == refusedSequence {
					return 420
				}
				return 200
			}
			submissions := make(chan error, 2)
			if mode == "transaction" {
				usage, err := dialog.AddUsage(DialogUsageOptions{
					Method:  sip.MethodBye,
					Receive: func(*Dialog, *ReceiveContext) bool { return true },
					OnTransaction: func(_ *Dialog, tx *Transaction, event TransactionEvent) {
						if event.Kind != TransactionReceive || event.Previous != TransactionNull {
							return
						}
						response, err := e.NewResponse(event.Receive, chooseStatus(tx.Info().CSeq), "")
						if err == nil {
							defer releaseUnsentDialogUsageDraft(response)
							_, _, err = tx.SendResponse(t.Context(), response)
						}
						submissions <- err
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				defer usage.Release()
			}
			veto := errors.New("test peer BYE response transmit veto")
			vetoes := make(chan struct{}, 1)
			registerEndpointDispatchTest(t, e, Module{
				Name:     "replacement-peer-bye",
				Priority: 10,
				ReceiveRequest: func(in *ReceiveContext) bool {
					if in.message.Method().Kind() != sip.MethodBye || mode == "transaction" {
						return false
					}
					sequence, _, _ := transaction.CSeq(in.message, false)
					status := chooseStatus(sequence)
					var result TransportSendResult
					var err error
					if mode == "stateless" {
						result, _, err = e.Respond(t.Context(), in, status, "", nil, nil, ResponseSendOptions{}, nil)
					} else {
						result, _, err = e.RespondStateful(t.Context(), in, status, "", nil, nil, StatefulResponseOptions{})
					}
					submissions <- errors.Join(err, result.Err)
					return true
				},
				TransmitResponse: func(out *SendContext) error {
					sequence, method, err := transaction.CSeq(out.Message(), false)
					if err == nil && method.Kind() == sip.MethodBye && sequence == acceptedSequence && out.Message().StatusCode() == 200 {
						vetoes <- struct{}{}
						return veto
					}
					return nil
				},
			})

			refused := dialogUsageWireRequest(peer, key, "BYE", "peer-bye-reject", refusedSequence)
			refused = bytes.Replace(refused, []byte("Content-Length:"), []byte("Require: fixture-unsupported\r\nContent-Length:"), 1)
			peer.write(refused)
			if err := endpointAwait(t, submissions); err != nil {
				t.Fatal(err)
			}
			if response := parseInviteACKFixture(t, peer.read()); response.StatusCode() != 420 {
				t.Fatalf("refused BYE sends %d, want 420", response.StatusCode())
			}
			check := verifyReplacesFixture(t, e, key, false)
			defer check.Release()
			if check.Dialog == nil || check.StatusCode != 0 {
				t.Fatalf("refused BYE left original ineligible for replacement: %+v", check)
			}
			peer.write(dialogUsageWireRequest(peer, key, "BYE", "peer-bye-accept", acceptedSequence))
			if err := endpointAwait(t, submissions); err != nil && !errors.Is(err, veto) {
				t.Fatal(err)
			}
			endpointAwait(t, vetoes)
			requireReplacesStatus(t, e, key, false, 603)
			if _, err := dialog.ReplacesHeader(false); !errors.Is(err, ErrDialogState) {
				t.Fatalf("ReplacesHeader after accepting BYE = %v", err)
			}
			if exact := e.FindDialog(key); exact == nil {
				t.Fatal("ending INVITE usage removed the exact dialog identity")
			} else {
				exact.Release()
			}
		})
	}
}
